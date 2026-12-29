"""Exercise the nftables forward engine in a disposable container.

Every address lives in a private namespace pair created here. Nothing outside
the container is reached.
"""

import atexit
import json
import subprocess
import sys
import time
from pathlib import Path

fixtures = Path(sys.argv[1])
procs = []

HOST, HOST2 = "192.0.2.1", "192.0.2.3"
ALLOWED, DENIED, TARGET = "192.0.2.10", "192.0.2.20", "192.0.2.50"
LAN_HOST, LAN_PEER = "198.51.100.1", "198.51.100.2"

SERVER = r"""
import socket, sys, threading
def tcp(port):
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((sys.argv[1], port)); s.listen(64)
    def serve(c, peer):
        try:
            while True:
                data = c.recv(65536)
                if not data: break
                c.sendall(peer[0].encode() + b" " + data)
        except OSError: pass
        finally: c.close()
    while True:
        c, peer = s.accept()
        threading.Thread(target=serve, args=(c, peer), daemon=True).start()
def udp(port):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind((sys.argv[1], port))
    while True:
        data, peer = s.recvfrom(65536)
        s.sendto(peer[0].encode() + b" " + data, peer)
for port in map(int, sys.argv[2:]):
    threading.Thread(target=tcp, args=(port,), daemon=True).start()
    threading.Thread(target=udp, args=(port,), daemon=True).start()
print("ready", flush=True)
threading.Event().wait()
"""

# once: one exchange. hold: connect, then exchange once per line on stdin.
CLIENT = r"""
import socket, sys
mode, proto, source, host, port = sys.argv[1:6]
kind = socket.SOCK_DGRAM if proto == "udp" else socket.SOCK_STREAM
s = socket.socket(socket.AF_INET, kind); s.settimeout(2); s.bind((source, 0))
try:
    s.connect((host, int(port)))
    def exchange(payload):
        s.sendall(payload)
        got = b""
        while len(got) < len(payload) + 1:
            chunk = s.recv(65536)
            if not chunk: break
            got += chunk
            if proto == "udp": break
        return got
    if mode == "once":
        print(exchange(b"x" * 1000).decode(), flush=True)
    else:
        print("connected", flush=True)
        for line in sys.stdin:
            try: print(exchange(line.strip().encode()).decode(), flush=True)
            except OSError as e: print("error " + type(e).__name__, flush=True)
except OSError as e:
    print("error " + type(e).__name__, flush=True)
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
    for ns in ("kf-peer", "kf-lan"):
        subprocess.run(["ip", "netns", "del", ns], capture_output=True)


def spawn(ns, source, *args, stdin=None):
    proc = subprocess.Popen(["ip", "netns", "exec", ns, "python3", "-c", source, *args], stdin=stdin, stdout=subprocess.PIPE, text=True)
    procs.append(proc)
    return proc


def once(proto, source, host, port, ns="kf-peer"):
    proc = spawn(ns, CLIENT, "once", proto, source, host, str(port))
    out = proc.stdout.readline().strip()
    proc.wait()
    return out


def hold(source, host, port):
    proc = spawn("kf-peer", CLIENT, "hold", "tcp", source, host, str(port), stdin=subprocess.PIPE)
    return proc, proc.stdout.readline().strip()


def say(proc, word):
    proc.stdin.write(word + "\n")
    proc.stdin.flush()
    return proc.stdout.readline().strip()


def expect(what, got, want):
    if (callable(want) and not want(got)) or (not callable(want) and got != want):
        raise SystemExit(f"FAIL {what}: got {got!r}")
    print(f"ok   {what}: {got[:40]!r}")


def ok(source):
    return lambda got: got.startswith(source + " ") and len(got) > len(source) + 1


def failed(got):
    return got.startswith("error ")


atexit.register(cleanup)
for ns in ("kf-peer", "kf-lan"):
    run("ip", "netns", "add", ns)
run("ip", "link", "add", "v-wan", "type", "veth", "peer", "name", "p-wan")
run("ip", "link", "add", "v-lan", "type", "veth", "peer", "name", "p-lan")
run("ip", "link", "set", "p-wan", "netns", "kf-peer")
run("ip", "link", "set", "p-lan", "netns", "kf-lan")
for address in (HOST, HOST2):
    run("ip", "addr", "add", address + "/24", "dev", "v-wan")
run("ip", "addr", "add", LAN_HOST + "/24", "dev", "v-lan")
for dev in ("v-wan", "v-lan"):
    run("ip", "link", "set", dev, "up")
for address in (ALLOWED, DENIED, TARGET):
    run("ip", "netns", "exec", "kf-peer", "ip", "addr", "add", address + "/24", "dev", "p-wan")
run("ip", "netns", "exec", "kf-lan", "ip", "addr", "add", LAN_PEER + "/24", "dev", "p-lan")
for ns, dev in (("kf-peer", "p-wan"), ("kf-lan", "p-lan")):
    run("ip", "netns", "exec", ns, "ip", "link", "set", dev, "up")
    run("ip", "netns", "exec", ns, "ip", "link", "set", "lo", "up")
run("ip", "netns", "exec", "kf-peer", "ip", "route", "add", "198.51.100.0/24", "via", HOST)
run("ip", "netns", "exec", "kf-lan", "ip", "route", "add", "default", "via", LAN_HOST)
for proc in (spawn("kf-peer", SERVER, TARGET, "8443", "8444"), spawn("kf-lan", SERVER, LAN_PEER, "9000")):
    expect("echo server", proc.stdout.readline().strip(), "ready")
time.sleep(0.3)

forwarding = Path("/proc/sys/net/ipv4/conf/v-wan/forwarding")
glob = Path("/proc/sys/net/ipv4/ip_forward")
# The container runtime turns routing on in this private namespace. A host
# that does not route is the case to prove, so start from there.
glob.write_text("0\n")
expect("global forwarding off", glob.read_text().strip(), "0")
expect("interface forwarding off", forwarding.read_text().strip(), "0")

apply("meters.nft")
apply("fenced.nft")
expect("forwarding switch off: no delivery", once("tcp", ALLOWED, HOST, 24001), failed)
forwarding.write_text("1\n")
expect("global forwarding still off", glob.read_text().strip(), "0")

before = counters()
expect("tcp from an allowed source, masqueraded", once("tcp", ALLOWED, HOST, 24001), ok(HOST))
after = counters()
rx, tx = after["f1_rx"] - before["f1_rx"], after["f1_tx"] - before["f1_tx"]
if rx != tx or rx < 2000:
    raise SystemExit(f"FAIL counters: rx {rx} tx {tx}")
print(f"ok   both directions charged once to each counter: rx {rx} tx {tx}")

before = counters()
expect("tcp from a denied source", once("tcp", DENIED, HOST, 24001), failed)
expect("udp from a denied source", once("udp", DENIED, HOST, 24001), failed)
expect("denied sources are not charged", str(counters() == before), "True")

expect("udp from an allowed source", once("udp", ALLOWED, HOST, 24001), ok(HOST))
if counters()["f1_rx"] <= before["f1_rx"]:
    raise SystemExit("FAIL udp was not charged")
expect("provider NAT local port", once("tcp", ALLOWED, HOST, 31001), ok(HOST))
expect("provider NAT port is tcp only here", once("udp", ALLOWED, HOST, 31001), failed)
expect("second forward, fixed source address", once("tcp", DENIED, HOST, 24002), ok(HOST2))
if counters()["f2_rx"] == 0:
    raise SystemExit("FAIL second forward was not charged")

first, a = hold(ALLOWED, HOST, 24001)
second, b = hold(ALLOWED, HOST, 24001)
expect("two held connections", a + "," + b, "connected,connected")
expect("third connection over the limit", once("tcp", ALLOWED, HOST, 24001), failed)
expect("held connection still works", say(first, "ping"), ok(HOST))
second.stdin.close()
second.wait()
time.sleep(0.5)
expect("a slot is free again", once("tcp", ALLOWED, HOST, 24001), ok(HOST))

Path("/proc/sys/net/ipv4/conf/v-lan/forwarding").write_text("1\n")
expect("fenced interface routes nothing else", once("tcp", ALLOWED, LAN_PEER, 9000), failed)
apply("open.nft")
expect("without the fence the host would route it", once("tcp", ALLOWED, LAN_PEER, 9000), ok(ALLOWED))
apply("fenced.nft")

# The table was replaced twice while one connection was held.
expect("replacing the table keeps an established connection", say(first, "ping"), ok(HOST))
# The limit counts connections opened under the current table only: the held
# one is not counted again, so two more fit beside it. Documented, not hidden.
fifth, e = hold(ALLOWED, HOST, 24001)
sixth, f = hold(ALLOWED, HOST, 24001)
expect("after a replacement the limit counts new connections only", e + "," + f, "connected,connected")
expect("and is enforced again for them", once("tcp", ALLOWED, HOST, 24001), failed)
for proc in (first, fifth, sixth):
    proc.stdin.close()
    proc.wait()
time.sleep(0.5)

# One UDP session at a time, reclaimed after two idle seconds.
a_udp = spawn("kf-peer", CLIENT, "hold", "udp", ALLOWED, HOST, "24003", stdin=subprocess.PIPE)
expect("udp session", a_udp.stdout.readline().strip(), "connected")
expect("first udp session", say(a_udp, "ping"), ok(HOST))
expect("second udp session over the limit", once("udp", ALLOWED, HOST, 24003), failed)
time.sleep(4)
expect("idle udp session reclaimed by its timeout", once("udp", ALLOWED, HOST, 24003), ok(HOST))
a_udp.stdin.close()
a_udp.wait()

# Rules of other owners: a per-interface VPN fence and a ban list on input.
foreign = """add table ip filter
add chain ip filter FORWARD { type filter hook forward priority 0; policy accept; }
add chain ip filter ts-forward
add rule ip filter FORWARD counter jump ts-forward
add rule ip filter ts-forward oifname "tailscale0" ip saddr 100.64.0.0/10 counter drop
add rule ip filter ts-forward oifname "tailscale0" counter accept
add table inet f2b-table
add set inet f2b-table addr-set-sshd { type ipv4_addr; }
add chain inet f2b-table f2b-chain { type filter hook input priority -1; policy accept; }
add rule inet f2b-table f2b-chain meta l4proto tcp ip saddr @addr-set-sshd reject
add element inet f2b-table addr-set-sshd { 192.0.2.20 }
"""
subprocess.run(["nft", "-f", "-"], input=foreign, text=True, check=True)
expect("alongside foreign forward and input rules", once("tcp", ALLOWED, HOST, 24001), ok(HOST))
expect("a ban list on input does not see forwarded flows", once("tcp", DENIED, HOST, 24002), ok(HOST2))

third, c = hold(ALLOWED, HOST, 24001)
expect("connection before blocking", c, "connected")
before = counters()
apply("blocked.nft")
expect("blocked forward cuts the established flow", say(third, "ping"), failed)
expect("blocked forward refuses new flows", once("tcp", ALLOWED, HOST, 24001), failed)
after = counters()
expect("blocked forward is not charged", str(after["f1_rx"] == before["f1_rx"] and after["f1_tx"] == before["f1_tx"]), "True")
expect("the other forward keeps working", once("tcp", ALLOWED, HOST, 24002), ok(HOST2))

fourth, d = hold(ALLOWED, HOST, 24002)
expect("connection before removal", d, "connected")
run("nft", "delete", "table", "inet", "ctlvps_kforward")
apply("retired.nft")
expect("removed table: translated flow is dropped", say(fourth, "ping"), failed)
expect("removed table: port closed", once("tcp", ALLOWED, HOST, 24002), failed)
final = counters()
expect("final reading kept for the receipt", str(final["f2_rx"] > 0 and final["f1_rx"] == after["f1_rx"]), "True")
print("kernel forward verified")
