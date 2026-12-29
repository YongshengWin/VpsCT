"""Measure the bandwidth ceiling and the quota block of fixed forwards.

Runs in the disposable privileged meter-test container. Forward 11 is carried
by the kernel engine. Forward 12 is carried by a userspace relay which marks
its outbound sockets the way the shared proxy process does, so the accounting
rules see the same two marked connections; it stands in for sing-box, which
is not part of the test image. Every address lives in a namespace created
here.
"""

import atexit
import json
import subprocess
import sys
import time
from pathlib import Path

fixtures = Path(sys.argv[1])
LOW, HIGH = int(sys.argv[2]), int(sys.argv[3])
BUCKET = {LOW: int(sys.argv[4]), HIGH: int(sys.argv[5])}
procs = []

HOST, CLIENT, TARGET = "192.0.2.1", "192.0.2.10", "192.0.2.50"
KERNEL_PORT, RELAY_PORT, TARGET_PORT = 24011, 24012, 9001
RELAY_MARK = 0x4500000C
SECONDS = 6

# Source: sends for as long as asked. Sink: counts what arrives.
TARGET_SERVER = r"""
import socket, sys, threading, time
host, port = sys.argv[1], int(sys.argv[2])
def tcp():
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((host, port)); s.listen(16)
    def serve(c):
        try:
            mode = c.recv(1)
            if mode == b"D":
                block = b"d" * 65536
                while True: c.sendall(block)
            total = 0; start = time.monotonic()
            while True:
                data = c.recv(65536)
                if not data: break
                total += len(data)
            # The sender's socket buffer drains after it stopped writing, so
            # the receiving side times the transfer.
            print("tcp_up", total, time.monotonic() - start, flush=True)
        except OSError: pass
        finally: c.close()
    while True:
        c, _ = s.accept()
        threading.Thread(target=serve, args=(c,), daemon=True).start()
def udp():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind((host, port))
    total = 0
    while True:
        data, peer = s.recvfrom(65536)
        if data[:1] == b"D":
            _, rate, seconds = data.decode().split()
            threading.Thread(target=flood, args=(s, peer, int(rate), float(seconds)), daemon=True).start()
        elif data[:1] == b"E":
            if total: print("udp_up", total, flush=True)
            total = 0
        else:
            total += len(data)
def flood(s, peer, rate, seconds):
    payload = b"u" * 1200
    start = time.monotonic(); sent = 0
    while True:
        elapsed = time.monotonic() - start
        if elapsed >= seconds: break
        if sent < rate * elapsed:
            try: s.sendto(payload, peer)
            except OSError: pass
            sent += len(payload)
        else:
            time.sleep(0.0005)
threading.Thread(target=tcp, daemon=True).start()
threading.Thread(target=udp, daemon=True).start()
print("ready", flush=True)
threading.Event().wait()
"""

RELAY = r"""
import socket, sys, threading
port, target, target_port, mark = int(sys.argv[1]), sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
SO_MARK = 36
def pump(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data: break
            b.sendall(data)
    except OSError: pass
    finally:
        for s in (a, b):
            try: s.shutdown(socket.SHUT_RDWR)
            except OSError: pass
def tcp():
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("0.0.0.0", port)); s.listen(16)
    while True:
        c, _ = s.accept()
        up = socket.socket(); up.setsockopt(socket.SOL_SOCKET, SO_MARK, mark)
        try: up.connect((target, target_port))
        except OSError:
            c.close(); continue
        threading.Thread(target=pump, args=(c, up), daemon=True).start()
        threading.Thread(target=pump, args=(up, c), daemon=True).start()
def udp():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("0.0.0.0", port))
    sessions = {}
    def back(up, peer):
        try:
            while True: s.sendto(up.recv(65536), peer)
        except OSError: pass
    while True:
        data, peer = s.recvfrom(65536)
        up = sessions.get(peer)
        if up is None:
            up = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); up.setsockopt(socket.SOL_SOCKET, SO_MARK, mark)
            up.connect((target, target_port)); sessions[peer] = up
            threading.Thread(target=back, args=(up, peer), daemon=True).start()
        try: up.send(data)
        except OSError: pass
threading.Thread(target=tcp, daemon=True).start()
threading.Thread(target=udp, daemon=True).start()
print("ready", flush=True)
threading.Event().wait()
"""

LOAD = r"""
import socket, sys, time
mode, source, host, port, seconds, rate = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4]), float(sys.argv[5]), int(sys.argv[6])
udp = mode.startswith("udp")
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM if udp else socket.SOCK_STREAM)
s.settimeout(3); s.bind((source, 0))
total = 0
start = time.monotonic()
try:
    s.connect((host, port))
    start = time.monotonic()
    if mode == "tcp_down":
        s.sendall(b"D")
        while time.monotonic() - start < seconds:
            data = s.recv(65536)
            if not data: break
            total += len(data)
    elif mode == "tcp_up":
        s.sendall(b"U"); s.settimeout(1)
        block = b"c" * 65536
        while time.monotonic() - start < seconds:
            try: s.send(block)
            except socket.timeout: pass
    elif mode == "udp_down":
        s.send(("D %d %f" % (rate, seconds)).encode()); s.settimeout(1)
        while time.monotonic() - start < seconds + 0.5:
            try: total += len(s.recv(65536))
            except socket.timeout: pass
    elif mode == "udp_up":
        payload = b"c" * 1200; sent = 0
        while True:
            elapsed = time.monotonic() - start
            if elapsed >= seconds: break
            if sent < rate * elapsed:
                try: s.send(payload)
                except OSError: pass
                sent += len(payload)
            else:
                time.sleep(0.0005)
        time.sleep(0.5)
        for _ in range(3):
            s.send(b"E"); time.sleep(0.05)
except OSError as e:
    print("error", type(e).__name__, flush=True); sys.exit(0)
print("ok", total, time.monotonic() - start, flush=True)
"""


def run(*args):
    return subprocess.check_output(args, text=True)


def apply(filename):
    run("nft", "--check", "-f", str(fixtures / filename))
    run("nft", "-f", str(fixtures / filename))


def counters():
    doc = json.loads(run("nft", "-j", "list", "counters", "table", "inet", "ctlvps_forwards"))
    return {row["counter"]["name"]: row["counter"]["bytes"] for row in doc["nftables"] if "counter" in row}


def cleanup():
    for proc in procs:
        if proc.poll() is None:
            proc.kill()
        proc.wait()
    subprocess.run(["ip", "netns", "del", "kl-peer"], capture_output=True)


def spawn(ns, source, *args):
    command = ["python3", "-c", source, *args]
    if ns:
        command = ["ip", "netns", "exec", ns] + command
    proc = subprocess.Popen(command, stdout=subprocess.PIPE, text=True)
    procs.append(proc)
    return proc


def load(mode, port, seconds=SECONDS, rate=0):
    """Bytes delivered end to end in one direction, and the seconds it took."""
    before = time.monotonic()
    proc = spawn("kl-peer", LOAD, mode, CLIENT, HOST, str(port), str(seconds), str(rate))
    line = proc.stdout.readline().split()
    proc.wait()
    if not line or line[0] != "ok":
        return None, time.monotonic() - before
    total, elapsed = int(line[1]), float(line[2])
    if mode.endswith("_up"):
        # The target reports what reached it.
        word = mode
        while True:
            got = target.stdout.readline().split()
            if not got:
                raise SystemExit("FAIL target stopped reporting")
            if got[0] == word:
                total = int(got[1])
                if len(got) > 2:
                    elapsed = float(got[2])
                break
    return total, elapsed


def fail(message):
    raise SystemExit("FAIL " + message)


atexit.register(cleanup)
print("kernel", run("uname", "-r").strip(), "nft", run("nft", "--version").strip())
run("ip", "netns", "add", "kl-peer")
run("ip", "link", "add", "l-wan", "type", "veth", "peer", "name", "q-wan")
run("ip", "link", "set", "q-wan", "netns", "kl-peer")
run("ip", "addr", "add", HOST + "/24", "dev", "l-wan")
run("ip", "link", "set", "l-wan", "up")
for address in (CLIENT, TARGET):
    run("ip", "netns", "exec", "kl-peer", "ip", "addr", "add", address + "/24", "dev", "q-wan")
run("ip", "netns", "exec", "kl-peer", "ip", "link", "set", "q-wan", "up")
run("ip", "netns", "exec", "kl-peer", "ip", "link", "set", "lo", "up")
Path("/proc/sys/net/ipv4/ip_forward").write_text("0\n")
Path("/proc/sys/net/ipv4/conf/l-wan/forwarding").write_text("1\n")
target = spawn("kl-peer", TARGET_SERVER, TARGET, str(TARGET_PORT))
relay = spawn("", RELAY, str(RELAY_PORT), TARGET, str(TARGET_PORT), str(RELAY_MARK))
for proc in (target, relay):
    if proc.stdout.readline().strip() != "ready":
        fail("helper did not start")
time.sleep(0.3)
apply("kforward.nft")

results = []
for engine, port in (("nftables", KERNEL_PORT), ("shared process", RELAY_PORT)):
    apply("unlimited.nft")
    base, elapsed = load("tcp_down", port, seconds=3)
    if not base:
        fail(f"{engine}: unlimited forward delivered nothing")
    base_rate = base / elapsed
    print(f"ok   {engine}: unlimited tcp download {base_rate / 1048576:.1f} MiB/s")
    for fixture, rate, modes in (("limit_low.nft", LOW, ("tcp_down", "tcp_up", "udp_down", "udp_up")), ("limit_high.nft", HIGH, ("tcp_down",))):
        if base_rate < 4 * rate:
            fail(f"{engine}: the path itself is too slow ({base_rate:.0f} B/s) to show a {rate} B/s ceiling")
        for mode in modes:
            apply(fixture)  # a fresh, full token bucket for every measurement
            before = counters()
            total, elapsed = load(mode, port, rate=4 * rate)
            if total is None:
                fail(f"{engine} {mode}: no delivery under the limit")
            after = counters()
            ceiling = rate * (elapsed + 0.6) + BUCKET[rate]
            ratio = total / (rate * elapsed)
            results.append((engine, mode, rate, total, elapsed, ratio))
            if total > ceiling:
                fail(f"{engine} {mode} at {rate} B/s: {total} bytes in {elapsed:.2f}s exceeds the ceiling {ceiling:.0f}")
            floor = 0.75 if mode.startswith("udp") else 0.4
            if ratio < floor:
                fail(f"{engine} {mode} at {rate} B/s: only {ratio:.2f} of the rate was delivered")
            charged = after[f"f{port - 24000}_rx"] - before[f"f{port - 24000}_rx"]
            # Dropped packets are not charged: the ledger cannot run far ahead
            # of what the two buckets let through.
            if charged > 2 * (rate * (elapsed + 1.6) + BUCKET[rate]) * 1.1 + 65536:
                fail(f"{engine} {mode}: charged {charged} bytes, more than both buckets admit")
            print(f"ok   {engine} {mode} limit {rate} B/s: {total} bytes in {elapsed:.2f}s = {ratio:.2f} of the rate (ceiling held)")

    apply("blocked.nft")
    before = counters()
    total, _ = load("tcp_down", port, seconds=2)
    if total:
        fail(f"{engine}: a blocked forward delivered {total} bytes")
    total, _ = load("udp_down", port, seconds=1, rate=LOW)
    if total:
        fail(f"{engine}: a blocked forward delivered {total} bytes of udp")
    after = counters()
    name = f"f{port - 24000}"
    if after[name + "_rx"] != before[name + "_rx"] or after[name + "_tx"] != before[name + "_tx"]:
        fail(f"{engine}: a blocked forward was charged")
    print(f"ok   {engine}: blocked forward passes no tcp or udp and is not charged")
    apply("unlimited.nft")
    total, _ = load("tcp_down", port, seconds=1)
    if not total:
        fail(f"{engine}: forward did not resume after the block was lifted")
    print(f"ok   {engine}: forward resumes when the block is lifted")

print("RESULT engine mode rate_bytes_per_second delivered_bytes seconds delivered/rate")
for engine, mode, rate, total, elapsed, ratio in results:
    print(f"RESULT {engine.replace(' ', '_')} {mode} {rate} {total} {elapsed:.2f} {ratio:.3f}")
print("forward limit verified")
