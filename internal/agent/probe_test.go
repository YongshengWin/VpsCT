package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/networkguard"
)

func loopbackTarget(t *testing.T, addr net.Addr) probeTarget {
	t.Helper()
	tcp := addr.(*net.TCPAddr)
	return probeTarget{key: probeKey{agentproto.ProbeForward, 1}, revision: 1, address: tcp.IP.String(), port: tcp.Port}
}

func TestProbeDialMeasuresHandshakeAndSendsNoPayload(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	received := make(chan int, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			received <- -1
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		payload, err := io.ReadAll(conn)
		if err != nil {
			received <- -1
			return
		}
		received <- len(payload)
	}()
	latency, err := probeDial(context.Background(), loopbackTarget(t, ln.Addr()), 2*time.Second)
	if err != nil || latency <= 0 || latency > 2*time.Second {
		t.Fatalf("reachable listener: latency=%v err=%v", latency, err)
	}
	if n := <-received; n != 0 {
		t.Fatalf("the probe sent %d bytes, or the listener never saw a clean close", n)
	}
}

func TestProbeDialClassifiesRefusedTimeoutAndLocalBinding(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := loopbackTarget(t, ln.Addr())
	open := closed
	ln.Close()
	if _, err := probeDial(context.Background(), closed, 2*time.Second); err == nil || probeFailureReason(err) != "refused" {
		t.Fatalf("closed port: %v", err)
	}
	ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	open = loopbackTarget(t, ln.Addr())
	// A deadline which has already passed is the deterministic local form of
	// a target which never answers the SYN.
	if _, err := probeDial(context.Background(), open, time.Nanosecond); err == nil || probeFailureReason(err) != "timeout" {
		t.Fatalf("expired deadline: %v", err)
	}
	mismatched := open
	mismatched.source = "2001:db8::1"
	if _, err := probeDial(context.Background(), mismatched, time.Second); err == nil || probeFailureReason(err) != "bind" {
		t.Fatalf("source of another family: %v", err)
	}
	// The forward's interface is honoured or the probe fails; it never falls
	// back to the default route.
	bound := open
	bound.iface = "ctlvpsnone0"
	if _, err := probeDial(context.Background(), bound, time.Second); err == nil || probeFailureReason(err) != "bind" {
		t.Fatalf("missing interface (%s): %v", runtime.GOOS, err)
	}
	if _, err := probeDial(context.Background(), probeTarget{address: "target.example", port: 443}, time.Second); err == nil {
		t.Fatal("a hostname was dialled")
	}
	for reason, err := range map[string]error{
		"refused": syscall.ECONNREFUSED, "unreachable": syscall.EHOSTUNREACH, "timeout": context.DeadlineExceeded, "bind": syscall.EADDRNOTAVAIL, "error": errors.New("other"),
	} {
		if got := probeFailureReason(&net.OpError{Op: "dial", Err: err}); got != reason {
			t.Fatalf("%v classified as %s, want %s", err, got, reason)
		}
	}
}

// fakeProber has a manual clock, no jitter and a scripted dial.
type fakeProber struct {
	*prober
	clock  time.Time
	mu     sync.Mutex
	dials  []probeKey
	result func(probeTarget) error
}

func newFakeProber(cfg probeConfig) *fakeProber {
	f := &fakeProber{clock: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), result: func(probeTarget) error { return nil }}
	f.prober = newProber(cfg)
	f.now = func() time.Time { return f.clock }
	f.rand = func() float64 { return 0.5 } // jitter factor exactly 1
	f.dial = func(_ context.Context, t probeTarget, _ time.Duration) (time.Duration, error) {
		f.mu.Lock()
		f.dials = append(f.dials, t.key)
		result := f.result
		f.mu.Unlock()
		return 3 * time.Millisecond, result(t)
	}
	f.setEnabled(true)
	return f
}

// tick advances the clock and runs every probe which became due.
func (f *fakeProber) tick(d time.Duration) {
	f.clock = f.clock.Add(d)
	f.step(context.Background())
	f.wg.Wait()
}

func (f *fakeProber) dialCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.dials)
}

func forwardTarget(id int64) probeTarget {
	return probeTarget{key: probeKey{agentproto.ProbeForward, id}, revision: 1, address: "203.0.113.10", port: 443}
}

func TestProberIntervalConfirmationAndBackoff(t *testing.T) {
	f := newFakeProber(defaultProbeConfig())
	f.setTargets([]probeTarget{forwardTarget(7)})
	f.tick(time.Second)
	if f.dialCount() != 0 {
		t.Fatal("a new subject was dialled before its initial spread")
	}
	f.tick(8 * time.Second) // 2s + 0.5*13s after registration
	results := f.collect()
	if f.dialCount() != 1 || len(results) != 1 || results[0].Status != agentproto.ProbeOK || results[0].LatencyUS != 3000 || results[0].Kind != "" || results[0].ID != 7 || results[0].Revision != 1 || results[0].Failures != 0 {
		t.Fatalf("first probe: %+v", results)
	}
	if err := agentproto.ValidateProbeResults(results); err != nil {
		t.Fatal(err)
	}
	// A healthy subject is probed once per interval.
	f.tick(59 * time.Second)
	if f.dialCount() != 1 {
		t.Fatal("probed again before the interval elapsed")
	}
	f.tick(time.Second)
	if f.dialCount() != 2 {
		t.Fatal("interval elapsed without a probe")
	}
	// Failures: two quick confirmations, then exponential backoff to the cap.
	f.mu.Lock()
	f.result = func(probeTarget) error { return &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED} }
	f.mu.Unlock()
	f.tick(60 * time.Second)
	want := []time.Duration{15 * time.Second, 15 * time.Second, 60 * time.Second, 120 * time.Second, 240 * time.Second, 300 * time.Second, 300 * time.Second}
	for i, delay := range want {
		results = f.collect()
		if len(results) != 1 || results[0].Status != agentproto.ProbeFail || results[0].Reason != "refused" || results[0].Failures != i+1 || results[0].LatencyUS != 0 {
			t.Fatalf("failure %d: %+v", i+1, results)
		}
		if err := agentproto.ValidateProbeResults(results); err != nil {
			t.Fatal(err)
		}
		before := f.dialCount()
		f.tick(delay - time.Second)
		if f.dialCount() != before {
			t.Fatalf("failure %d retried before %v", i+1, delay)
		}
		f.tick(time.Second)
		if f.dialCount() != before+1 {
			t.Fatalf("failure %d was not retried after %v", i+1, delay)
		}
	}
	// Recovery returns to the regular interval and clears the streak.
	f.mu.Lock()
	f.result = func(probeTarget) error { return nil }
	f.mu.Unlock()
	f.tick(300 * time.Second)
	if results = f.collect(); results[0].Status != agentproto.ProbeOK || results[0].Failures != 0 {
		t.Fatalf("recovery: %+v", results)
	}
	before := f.dialCount()
	f.tick(60 * time.Second)
	if f.dialCount() != before+1 {
		t.Fatal("recovered subject did not return to the regular interval")
	}
	// A changed path starts over; a removed subject is forgotten.
	changed := forwardTarget(7)
	changed.port, changed.revision = 8443, 2
	f.setTargets([]probeTarget{changed})
	if len(f.collect()) != 0 {
		t.Fatal("a result of the previous target survived the change")
	}
	f.tick(9 * time.Second)
	if results = f.collect(); len(results) != 1 || results[0].Revision != 2 {
		t.Fatalf("changed target: %+v", results)
	}
	f.setTargets(nil)
	if len(f.collect()) != 0 || len(f.entries) != 0 {
		t.Fatal("removed subject kept state")
	}
}

func TestProberBoundsSubjectsRateAndConcurrency(t *testing.T) {
	cfg := defaultProbeConfig()
	f := newFakeProber(cfg)
	release := make(chan struct{})
	var running, peak atomic.Int32
	f.dial = func(context.Context, probeTarget, time.Duration) (time.Duration, error) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		<-release
		running.Add(-1)
		return time.Millisecond, nil
	}
	var targets []probeTarget
	for id := int64(1); id <= 600; id++ {
		targets = append(targets, forwardTarget(id))
	}
	f.setTargets(targets)
	budget := 0
	for _, e := range f.entries {
		if !e.target.dialable() {
			if e.target.status != agentproto.ProbeUnsupported || e.target.reason != "budget" || e.target.key.id <= int64(cfg.MaxSubjects) {
				t.Fatalf("over-budget subject: %+v", e.target)
			}
			budget++
		}
	}
	if budget != 600-cfg.MaxSubjects {
		t.Fatalf("%d subjects were refused, want %d", budget, 600-cfg.MaxSubjects)
	}
	// Everything is due at once; one tick starts at most PerTick connects and
	// no tick exceeds the concurrency bound while they hang.
	f.clock = f.clock.Add(time.Minute)
	for i := 0; i < 5; i++ {
		f.step(context.Background())
	}
	deadline := time.Now().Add(5 * time.Second)
	for running.Load() < int32(cfg.Concurrency) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := running.Load(); got != int32(cfg.Concurrency) || cfg.PerTick > cfg.Concurrency {
		t.Fatalf("%d connects are running, want exactly %d", got, cfg.Concurrency)
	}
	close(release)
	f.wg.Wait()
	// Subjects which are not dialled were all reported without a connect.
	reported := f.collect()
	unsupported := 0
	for _, r := range reported {
		if r.Status == agentproto.ProbeUnsupported {
			unsupported++
		}
	}
	if unsupported != budget || len(reported) > agentproto.MaxProbeResults {
		t.Fatalf("reported %d unsupported of %d results", unsupported, len(reported))
	}
	// Draining the backlog: every further tick starts at most PerTick.
	for i := 0; i < 200; i++ {
		f.step(context.Background())
		f.wg.Wait()
	}
	if got := peak.Load(); got > int32(cfg.Concurrency) {
		t.Fatalf("peak concurrency %d exceeds %d", got, cfg.Concurrency)
	}
	f.ack(f.collect())
	f.mu.Lock()
	entries := len(f.entries)
	f.mu.Unlock()
	if entries != 600 {
		t.Fatalf("%d entries", entries)
	}
}

func TestProberReportsLatestResultUntilAcknowledged(t *testing.T) {
	f := newFakeProber(defaultProbeConfig())
	f.setTargets([]probeTarget{forwardTarget(1), forwardTarget(2)})
	f.tick(9 * time.Second)
	first := f.collect()
	if len(first) != 2 {
		t.Fatalf("results: %+v", first)
	}
	// The heartbeat failed: nothing is lost, and a newer result replaces the
	// unreported one instead of queueing behind it.
	f.tick(60 * time.Second)
	second := f.collect()
	if len(second) != 2 || !second[0].At.After(first[0].At) {
		t.Fatalf("results after a failed heartbeat: %+v", second)
	}
	f.ack(first) // a late acknowledgement of the superseded results
	if len(f.collect()) != 2 {
		t.Fatal("an old acknowledgement dropped newer results")
	}
	f.ack(second)
	if len(f.collect()) != 0 {
		t.Fatal("acknowledged results were reported again")
	}
	// A controller which stops declaring the contract stops the probing.
	f.setEnabled(false)
	before := f.dialCount()
	f.tick(10 * time.Minute)
	if f.dialCount() != before || f.collect() != nil {
		t.Fatal("probing continued for a controller which does not ingest it")
	}
}

func TestProberOnDemandRequests(t *testing.T) {
	f := newFakeProber(defaultProbeConfig())
	f.result = func(probeTarget) error { return &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED} }
	f.setTargets([]probeTarget{forwardTarget(1)})
	for i := 0; i < 8; i++ {
		f.tick(300 * time.Second)
	}
	f.ack(f.collect())
	select {
	case <-f.wake:
		t.Fatal("a periodic result woke the heartbeat")
	default:
	}
	before := f.dialCount()
	id, other := strings.Repeat("a", 32), strings.Repeat("b", 32)
	requests := []agentproto.ProbeRequest{{ID: id, Subject: 1}, {ID: other, Kind: agentproto.ProbeNode, Subject: 99}, {ID: "bad", Subject: 1}}
	f.request(requests)
	f.request(requests) // the controller may repeat a request
	f.tick(time.Second) // far inside the five-minute backoff
	if f.dialCount() != before+1 {
		t.Fatalf("on-demand probe dialled %d times", f.dialCount()-before)
	}
	select {
	case <-f.wake:
	default:
		t.Fatal("the on-demand result did not wake the heartbeat")
	}
	results := f.collect()
	if len(results) != 2 || results[0].Request == "" || results[1].Request == "" {
		t.Fatalf("on-demand results: %+v", results)
	}
	byRequest := map[string]agentproto.ProbeResult{}
	for _, r := range results {
		byRequest[r.Request] = r
	}
	if r := byRequest[id]; r.Status != agentproto.ProbeFail || r.ID != 1 || r.Failures < 9 {
		t.Fatalf("requested probe: %+v", r)
	}
	if r := byRequest[other]; r.Status != agentproto.ProbeSkipped || r.Reason != "unknown_subject" || r.Kind != agentproto.ProbeNode || r.ID != 99 {
		t.Fatalf("request for an unknown subject: %+v", r)
	}
	if err := agentproto.ValidateProbeResults(results); err != nil {
		t.Fatal(err)
	}
	f.ack(results)
	if len(f.collect()) != 0 {
		t.Fatal("answered requests were reported again")
	}
	// The number of outstanding requests is bounded.
	var many []probeTarget
	var flood []agentproto.ProbeRequest
	for i := int64(1); i <= 64; i++ {
		many = append(many, forwardTarget(i))
		flood = append(flood, agentproto.ProbeRequest{ID: strings.Repeat("c", 30) + string(rune('a'+i/26)) + string(rune('a'+i%26)), Subject: i})
	}
	f.setTargets(many)
	f.request(flood)
	accepted := 0
	for _, e := range f.entries {
		if e.request != "" {
			accepted++
		}
	}
	if accepted != f.cfg.MaxRequests {
		t.Fatalf("%d requests accepted, want %d", accepted, f.cfg.MaxRequests)
	}
	disabled := newFakeProber(defaultProbeConfig())
	disabled.setEnabled(false)
	disabled.setTargets([]probeTarget{forwardTarget(1)})
	disabled.request([]agentproto.ProbeRequest{{ID: id, Subject: 1}})
	if disabled.entries[probeKey{agentproto.ProbeForward, 1}].request != "" {
		t.Fatal("a disabled prober accepted a request")
	}
}

func TestProbeTargetsFollowTheAppliedEgress(t *testing.T) {
	forward := func(id int64, network string) agentproto.ForwardSpec {
		cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 20000 + int(id), Network: network, TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all"}
		if network != "udp" {
			cfg.MaxTCPConnections = 8
		}
		if network != "tcp" {
			cfg.MaxUDPSessions, cfg.UDPIdleSeconds = 8, 30
		}
		return agentproto.ForwardSpec{ForwardID: id, Revision: id + 10, Config: cfg}
	}
	wan := networkconfig.Interface{ID: strings.Repeat("1", 32), Name: "wan1", Index: 3}
	direct := networkconfig.Direct{InterfaceID: wan.ID, Family: "dual",
		SourceIPv4: &networkconfig.Address{InterfaceID: wan.ID, Address: "198.51.100.7"}, SourceIPv6: &networkconfig.Address{InterfaceID: wan.ID, Address: "2001:db8::7"}}
	plain, both, udp, tunnel, bound, v6, pendingForward, unhealthy, blocked, retired, domain, unbound := forward(1, "tcp"), forward(2, "both"), forward(3, "udp"), forward(4, "tcp"), forward(5, "tcp"), forward(6, "tcp"), forward(7, "tcp"), forward(8, "tcp"), forward(9, "tcp"), forward(10, "tcp"), forward(11, "tcp"), forward(12, "tcp")
	tunnel.Config.EgressProfileID, tunnel.Config.EgressRevision = 3, 1
	tunnel.SOCKS5 = &agentproto.SOCKS5Egress{}
	bound.Config.EgressProfileID, bound.Config.EgressRevision, bound.Direct = 4, 1, &direct
	v6.Config.TargetHost, v6.Config.EgressProfileID, v6.Config.EgressRevision, v6.Direct = "2001:db8:1::10", 4, 1, &direct
	blocked.Blocked = true
	retired.Blocked, retired.Retired = true, true
	domain.Config.TargetHost, domain.Config.EgressProfileID, domain.Config.EgressRevision, domain.Direct = "target.example", 4, 1, &direct
	resolved := networkconfig.Resolved{Direct: &networkconfig.ResolvedDirect{Config: direct, Interface: &wan, Owners: []networkconfig.Interface{wan}}}
	pinned := resolved
	pinned.ForwardTarget = &networkconfig.ResolvedForwardTarget{ResolvedSOCKS5: networkconfig.ResolvedSOCKS5{Host: "target.example", Address: "203.0.113.77", Port: 443}}
	pinned.ForwardTarget.SetDNSLifetime(time.Now(), 60)
	binding := func(id int64, applied networkconfig.Resolved, pending bool) networkguard.Binding {
		return networkguard.Binding{ForwardID: id, Pending: pending, Applied: applied}
	}
	node := agentproto.NodeSpec{NodeID: 21, Network: &agentproto.NodeNetworkSpec{SS2022: &agentproto.SS2022Egress{}}}
	wireguard := agentproto.NodeSpec{NodeID: 22, Network: &agentproto.NodeNetworkSpec{WireGuard: &agentproto.WireGuardEgress{}}}
	unapplied := agentproto.NodeSpec{NodeID: 23, Network: &agentproto.NodeNetworkSpec{SS2022: &agentproto.SS2022Egress{}}}
	transit := resolved
	transit.SOCKS5 = &networkconfig.ResolvedSOCKS5{Address: "203.0.113.50", Port: 8388}
	plan := &networkguard.Plan{Bindings: []networkguard.Binding{
		binding(1, networkconfig.Resolved{}, false), binding(2, networkconfig.Resolved{}, false), binding(3, networkconfig.Resolved{}, false), binding(4, networkconfig.Resolved{}, false),
		binding(5, resolved, false), binding(6, resolved, false), binding(7, networkconfig.Resolved{}, true), binding(8, networkconfig.Resolved{}, false), binding(11, pinned, false),
		{NodeID: 21, Applied: transit}, {NodeID: 22, Applied: transit},
	}}
	ds := &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{plain, both, udp, tunnel, bound, v6, pendingForward, unhealthy, blocked, retired, domain, unbound}, Nodes: []agentproto.NodeSpec{node, wireguard, unapplied, {NodeID: 24}}}
	got := map[probeKey]probeTarget{}
	for _, target := range desiredProbeTargets(ds, plan, map[int64]string{8: "interface lost"}, nil) {
		if _, dup := got[target.key]; dup {
			t.Fatal("duplicate subject", target.key)
		}
		got[target.key] = target
	}
	fw := func(id int64) probeKey { return probeKey{agentproto.ProbeForward, id} }
	want := map[probeKey]probeTarget{
		fw(1):                      {key: fw(1), revision: 11, address: "203.0.113.10", port: 443},
		fw(2):                      {key: fw(2), revision: 12, address: "203.0.113.10", port: 443}, // the TCP half of a TCP+UDP forward
		fw(3):                      {key: fw(3), revision: 13, status: agentproto.ProbeUnsupported, reason: "udp_only"},
		fw(4):                      {key: fw(4), revision: 14, status: agentproto.ProbeUnsupported, reason: "tunnel_egress"},
		fw(5):                      {key: fw(5), revision: 15, address: "203.0.113.10", port: 443, iface: "wan1", source: "198.51.100.7"},
		fw(6):                      {key: fw(6), revision: 16, address: "2001:db8:1::10", port: 443, iface: "wan1", source: "2001:db8::7"},
		fw(7):                      {key: fw(7), revision: 17, status: agentproto.ProbeSkipped, reason: "not_applied"},
		fw(8):                      {key: fw(8), revision: 18, status: agentproto.ProbeSkipped, reason: "not_applied"},
		fw(11):                     {key: fw(11), revision: 21, address: "203.0.113.77", port: 443, iface: "wan1", source: "198.51.100.7"}, // the address the core was pinned to
		fw(12):                     {key: fw(12), revision: 22, status: agentproto.ProbeSkipped, reason: "not_applied"},
		{agentproto.ProbeNode, 21}: {key: probeKey{agentproto.ProbeNode, 21}, address: "203.0.113.50", port: 8388, iface: "wan1", source: "198.51.100.7"},
		{agentproto.ProbeNode, 23}: {key: probeKey{agentproto.ProbeNode, 23}, status: agentproto.ProbeSkipped, reason: "not_applied"},
	}
	if !reflect.DeepEqual(got, want) {
		for key, target := range want {
			if got[key] != target {
				t.Errorf("%v:\n got %+v\nwant %+v", key, got[key], target)
			}
		}
		for key := range got {
			if _, ok := want[key]; !ok {
				t.Errorf("unexpected subject %v: %+v", key, got[key])
			}
		}
		t.FailNow()
	}
	if desiredProbeTargets(&agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{plain}}, nil, nil, nil)[0].reason != "not_applied" {
		t.Fatal("a forward without a binding plan was dialled")
	}
}

// The standby of a forward is one more subject, dialled the way the active
// target is: same interface, same source address, the forward's own grant
// for a private address. Where the active target is not dialled, neither is
// the standby.
func TestStandbyProbeTargets(t *testing.T) {
	forward := func(id int64, network, standby string) agentproto.ForwardSpec {
		cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 20000 + int(id), Network: network, TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all"}
		if network != "udp" {
			cfg.MaxTCPConnections = 8
		}
		if network != "tcp" {
			cfg.MaxUDPSessions, cfg.UDPIdleSeconds = 8, 30
		}
		f := agentproto.ForwardSpec{ForwardID: id, Revision: id + 10, Config: cfg}
		if standby != "" {
			f.Standby = &agentproto.ForwardStandby{Host: standby, Port: 8443}
		}
		return f
	}
	wan := networkconfig.Interface{ID: strings.Repeat("1", 32), Name: "wan1", Index: 3}
	direct := networkconfig.Direct{InterfaceID: wan.ID, Family: "dual",
		SourceIPv4: &networkconfig.Address{InterfaceID: wan.ID, Address: "198.51.100.7"}, SourceIPv6: &networkconfig.Address{InterfaceID: wan.ID, Address: "2001:db8::7"}}
	resolved := networkconfig.Resolved{Direct: &networkconfig.ResolvedDirect{Config: direct, Interface: &wan, Owners: []networkconfig.Interface{wan}}}
	plain, bound, v6, udp, tunnel, pending, private, granted, none := forward(1, "tcp", "203.0.113.20"), forward(2, "both", "203.0.113.20"), forward(3, "tcp", "2001:db8:1::20"),
		forward(4, "udp", "203.0.113.20"), forward(5, "tcp", "203.0.113.20"), forward(6, "tcp", "203.0.113.20"), forward(7, "tcp", "10.42.0.9"), forward(8, "tcp", "10.42.0.9"), forward(9, "tcp", "")
	bound.Config.EgressProfileID, bound.Config.EgressRevision, bound.Direct = 4, 1, &direct
	v6.Config.EgressProfileID, v6.Config.EgressRevision, v6.Direct = 4, 1, &direct
	tunnel.Config.EgressProfileID, tunnel.Config.EgressRevision, tunnel.SOCKS5 = 3, 1, &agentproto.SOCKS5Egress{}
	granted.ForwardGrants = []networkconfig.ForwardGrant{{ForwardID: 8, Address: "10.42.0.9", Port: 8443}}
	// A grant for the same address on another port, or of another forward,
	// does not open the standby.
	private.ForwardGrants = []networkconfig.ForwardGrant{{ForwardID: 7, Address: "10.42.0.9", Port: 443}, {ForwardID: 8, Address: "10.42.0.9", Port: 8443}}
	binding := func(id int64, applied networkconfig.Resolved, pending bool) networkguard.Binding {
		return networkguard.Binding{ForwardID: id, Pending: pending, Applied: applied}
	}
	plan := &networkguard.Plan{Bindings: []networkguard.Binding{binding(1, networkconfig.Resolved{}, false), binding(2, resolved, false), binding(3, resolved, false), binding(4, networkconfig.Resolved{}, false),
		binding(5, networkconfig.Resolved{}, false), binding(6, networkconfig.Resolved{}, true), binding(7, networkconfig.Resolved{}, false), binding(8, networkconfig.Resolved{}, false), binding(9, networkconfig.Resolved{}, false)}}
	ds := &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{plain, bound, v6, udp, tunnel, pending, private, granted, none}}
	got := map[int64]probeTarget{}
	active := 0
	for _, target := range desiredProbeTargets(ds, plan, nil, nil) {
		if target.key.kind != agentproto.ProbeForwardStandby {
			active++
			continue
		}
		if _, dup := got[target.key.id]; dup {
			t.Fatal("standby listed twice", target.key)
		}
		got[target.key.id] = target
	}
	sb := func(id int64) probeKey { return probeKey{agentproto.ProbeForwardStandby, id} }
	want := map[int64]probeTarget{
		1: {key: sb(1), revision: 11, address: "203.0.113.20", port: 8443},
		2: {key: sb(2), revision: 12, address: "203.0.113.20", port: 8443, iface: "wan1", source: "198.51.100.7"},
		3: {key: sb(3), revision: 13, address: "2001:db8:1::20", port: 8443, iface: "wan1", source: "2001:db8::7"},
		4: {key: sb(4), revision: 14, status: agentproto.ProbeUnsupported, reason: "udp_only"},
		5: {key: sb(5), revision: 15, status: agentproto.ProbeUnsupported, reason: "tunnel_egress"},
		6: {key: sb(6), revision: 16, status: agentproto.ProbeSkipped, reason: "not_applied"},
		7: {key: sb(7), revision: 17, status: agentproto.ProbeUnsupported, reason: "standby_target"},
		8: {key: sb(8), revision: 18, address: "10.42.0.9", port: 8443},
	}
	if active != len(ds.Forwards) || !reflect.DeepEqual(got, want) {
		for id, target := range want {
			if got[id] != target {
				t.Errorf("standby of %d:\n got %+v\nwant %+v", id, got[id], target)
			}
		}
		t.Fatalf("%d active subjects, %d standby subjects", active, len(got))
	}
}

func TestAgentHeartbeatCarriesProbesOnlyForADeclaringController(t *testing.T) {
	a := &Agent{probes: newProber(defaultProbeConfig())}
	a.probes.dial = func(context.Context, probeTarget, time.Duration) (time.Duration, error) { return time.Millisecond, nil }
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a.probes.now = func() time.Time { return clock }
	a.probes.rand = func() float64 { return 0 }
	udp := agentproto.ForwardSpec{ForwardID: 3, Revision: 1, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 20003, Network: "udp", TargetHost: "203.0.113.10", TargetPort: 53, SourceMode: "all", MaxUDPSessions: 8, UDPIdleSeconds: 30}}
	a.desired = &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{udp}}
	var hb agentproto.Heartbeat
	a.probeHeartbeat(&hb)
	clock = clock.Add(time.Minute)
	a.probes.step(context.Background())
	a.probeHeartbeat(&hb)
	if hb.ForwardProbes != nil {
		t.Fatal("results were sent before the controller declared the contract")
	}
	a.probeResponse(nil, agentproto.HeartbeatResponse{ForwardProbeVersion: agentproto.ForwardProbeVersion})
	a.probes.step(context.Background())
	a.probeHeartbeat(&hb)
	if len(hb.ForwardProbes) != 1 || hb.ForwardProbes[0].Status != agentproto.ProbeUnsupported || hb.ForwardProbes[0].Reason != "udp_only" || hb.ForwardProbes[0].ID != 3 {
		t.Fatalf("heartbeat: %+v", hb.ForwardProbes)
	}
	a.probeResponse(hb.ForwardProbes, agentproto.HeartbeatResponse{ForwardProbeVersion: agentproto.ForwardProbeVersion})
	hb = agentproto.Heartbeat{}
	a.probeHeartbeat(&hb)
	if len(hb.ForwardProbes) != 0 {
		t.Fatal("an acknowledged result was sent again")
	}
	// An older controller answers without the field.
	a.probeResponse(nil, agentproto.HeartbeatResponse{})
	clock = clock.Add(time.Hour)
	a.probes.step(context.Background())
	a.probeHeartbeat(&hb)
	if hb.ForwardProbes != nil {
		t.Fatal("results were sent to a controller which does not ingest them")
	}
	none := &Agent{}
	none.probeHeartbeat(&hb)
	none.probeResponse(nil, agentproto.HeartbeatResponse{})
	if none.probeWake() != nil {
		t.Fatal("an agent without a prober exposed a wake channel")
	}
}

// The kernel engine keeps no binding in the plan, so its forwards are dialled
// on the engine's word: only those it serves without a complaint.
func TestKernelForwardProbeTarget(t *testing.T) {
	f := agentproto.ForwardSpec{ForwardID: 8, Revision: 3, Engine: networkconfig.ForwardEngineNftables}
	f.Config.Network, f.Config.ListenPort, f.Config.TargetHost, f.Config.TargetPort = "both", 443, "203.0.113.10", 8443
	ds := &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{f}}
	got := desiredProbeTargets(ds, nil, nil, map[int64]bool{8: true})[0]
	if got.reason != "" || got.address != "203.0.113.10" || got.port != 8443 || got.iface != "" || got.source != "" {
		t.Fatalf("served kernel forward: %+v", got)
	}
	if got := desiredProbeTargets(ds, nil, nil, nil)[0]; got.reason != "not_applied" || got.address != "" {
		t.Fatalf("kernel forward which is not served: %+v", got)
	}
	// The engine's word covers only forwards which ask for it.
	f.Engine = ""
	ds.Forwards[0] = f
	if got := desiredProbeTargets(ds, nil, nil, map[int64]bool{8: true})[0]; got.reason != "not_applied" {
		t.Fatalf("proxied forward without a binding: %+v", got)
	}
}
