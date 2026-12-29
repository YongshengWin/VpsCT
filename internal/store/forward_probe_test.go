package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/reachability"
)

type probeFixture struct {
	s       *Store
	clock   time.Time
	server  domain.Server
	diag    agentproto.Diagnostics
	forward domain.PortForward
}

// newProbeFixture has one enabled forward on a server whose agent declares
// probing, and a controllable clock.
func newProbeFixture(t *testing.T) *probeFixture {
	t.Helper()
	f := &probeFixture{s: openTest(t), clock: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	f.s.Now = func() time.Time { return f.clock }
	f.server, f.diag = emptyForwardServer(t, f.s, "203.0.113.11")
	f.diag.ForwardProbeVersion = agentproto.ForwardProbeVersion
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	f.forward = f.addForward(t, f.server.ID, 25201)
	return f
}

func (f *probeFixture) addForward(t *testing.T, serverID int64, port int) domain.PortForward {
	t.Helper()
	forward := forwardFixture(serverID, port)
	forward.Config.TargetHost, forward.Config.SourceMode, forward.Config.SourceCIDRs = "203.0.113.10", "all", nil
	if err := f.s.Tx(context.Background(), func(tx *sql.Tx) error {
		var err error
		forward, err = f.s.createPortForward(context.Background(), tx, forward)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return forward
}

// heartbeat advances the clock and keeps the agent online, as a real
// heartbeat does before its probes are ingested.
func (f *probeFixture) heartbeat(t *testing.T, d time.Duration) {
	t.Helper()
	f.clock = f.clock.Add(d)
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
}

func (f *probeFixture) ingest(t *testing.T, results ...agentproto.ProbeResult) ProbeIngest {
	t.Helper()
	for i := range results {
		if results[i].At.IsZero() {
			results[i].At = f.clock
		}
	}
	if err := agentproto.ValidateProbeResults(results); err != nil {
		t.Fatal(err)
	}
	out, err := f.s.IngestForwardProbes(context.Background(), f.server.ID, results)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *probeFixture) ok(latencyUS int64) agentproto.ProbeResult {
	return agentproto.ProbeResult{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeOK, LatencyUS: latencyUS}
}

func (f *probeFixture) fail(reason string, failures int) agentproto.ProbeResult {
	return agentproto.ProbeResult{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeFail, Reason: reason, Failures: failures}
}

func (f *probeFixture) state(t *testing.T) Reachability {
	t.Helper()
	r, err := f.s.ForwardReachability(context.Background(), f.forward.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestForwardReachabilityDerivesStateWithHysteresis(t *testing.T) {
	f := newProbeFixture(t)
	ctx := context.Background()
	var seen []ProbeTransition
	f.s.OnProbeTransition(func(_ context.Context, tr ProbeTransition) { seen = append(seen, tr) })
	f.s.OnProbeTransition(nil)
	generation, err := f.s.NetworkGeneration(ctx, f.server.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonPending || r.Message == "" || r.Method != "tcp_connect" || r.LatencyMS != nil {
		t.Fatalf("before the first probe: %+v", r)
	}
	if in := f.ingest(t, f.ok(4200)); in.Stored != 1 || len(in.Transitions) != 1 {
		t.Fatalf("first result: %+v", in)
	}
	r := f.state(t)
	if r.State != reachability.Reachable || r.LatencyMS == nil || *r.LatencyMS != 4.2 || r.Revision != f.forward.Revision || r.ConsecutiveFailures != 0 || r.Since == nil || r.FailingSince != nil {
		t.Fatalf("reachable: %+v", r)
	}
	// One lost probe does not flap the state to unreachable, and failover
	// sees nothing to act on.
	f.heartbeat(t, time.Minute)
	f.ingest(t, f.fail("timeout", 1))
	firstFailure := f.clock
	if r = f.state(t); r.State != reachability.Degraded || r.ConsecutiveFailures != 1 || r.LatencyMS != nil || !strings.Contains(r.Message, "握手超时") {
		t.Fatalf("one failure: %+v", r)
	}
	failure, err := f.s.ForwardFailure(ctx, f.forward.ID)
	if err != nil || failure.Unreachable || failure.ConsecutiveFailures != 1 || !failure.Since.Equal(firstFailure) || !failure.ConfirmedAt.IsZero() {
		t.Fatalf("failover after one failure: %+v %v", failure, err)
	}
	f.heartbeat(t, 15*time.Second)
	f.ingest(t, f.fail("timeout", 2))
	f.heartbeat(t, 15*time.Second)
	if in := f.ingest(t, f.fail("refused", 3)); len(in.Transitions) != 1 || in.Transitions[0].To != reachability.Unreachable || in.Transitions[0].Failures != 3 || !in.Transitions[0].FailingSince.Equal(firstFailure) {
		t.Fatalf("third failure: %+v", in)
	}
	confirmed := f.clock
	if r = f.state(t); r.State != reachability.Unreachable || r.ConsecutiveFailures != 3 || r.Reason != "refused" || r.FailingSince == nil || !r.FailingSince.Equal(firstFailure) || !strings.Contains(r.Message, "目标拒绝连接") {
		t.Fatalf("confirmed outage: %+v", r)
	}
	failure, _ = f.s.ForwardFailure(ctx, f.forward.ID)
	if !failure.Unreachable || failure.ConsecutiveFailures != 3 || !failure.Since.Equal(firstFailure) || !failure.ConfirmedAt.Equal(confirmed) || failure.Revision != f.forward.Revision || failure.Reason != "refused" {
		t.Fatalf("failover hook: %+v", failure)
	}
	// The agent's streak may be ahead of what the controller has seen.
	f.heartbeat(t, time.Minute)
	f.ingest(t, f.fail("refused", 9))
	if failure, _ = f.s.ForwardFailure(ctx, f.forward.ID); failure.ConsecutiveFailures != 9 || !failure.ConfirmedAt.Equal(confirmed) {
		t.Fatalf("agent streak: %+v", failure)
	}
	// One success is not yet a recovery.
	f.heartbeat(t, time.Minute)
	f.ingest(t, f.ok(3000))
	if r = f.state(t); r.State != reachability.Degraded || r.Reason != "recovering" || r.LatencyMS == nil {
		t.Fatalf("recovering: %+v", r)
	}
	if failure, _ = f.s.ForwardFailure(ctx, f.forward.ID); failure.Unreachable {
		t.Fatal("a recovering forward is still reported for failover")
	}
	f.heartbeat(t, time.Minute)
	f.ingest(t, f.ok(3000))
	if r = f.state(t); r.State != reachability.Reachable || r.FailingSince != nil {
		t.Fatalf("recovered: %+v", r)
	}
	var transitions []string
	for _, tr := range seen {
		if tr.SubjectKind != agentproto.ProbeForward || tr.SubjectID != f.forward.ID || tr.ServerID != f.server.ID || tr.Revision != f.forward.Revision || tr.At.IsZero() {
			t.Fatalf("transition identity: %+v", tr)
		}
		transitions = append(transitions, tr.From+">"+tr.To)
	}
	if got := strings.Join(transitions, " "); got != "unknown>reachable reachable>degraded degraded>unreachable unreachable>degraded degraded>reachable" {
		t.Fatal("transitions:", got)
	}
	// Observation never changes what the agent is told to apply.
	if after, err := f.s.NetworkGeneration(ctx, f.server.ID); err != nil || after != generation {
		t.Fatalf("probe results advanced the network generation: %d -> %d (%v)", generation, after, err)
	}
	if got, err := f.s.GetPortForward(ctx, f.forward.ID); err != nil || got.Revision != f.forward.Revision || !got.UpdatedAt.Equal(f.forward.UpdatedAt) {
		t.Fatal("probe results touched the forward", err)
	}
	if _, err := f.s.ForwardFailure(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal("unknown forward", err)
	}
}

func TestForwardReachabilityOwnershipRevisionAndFreshness(t *testing.T) {
	f := newProbeFixture(t)
	ctx := context.Background()
	other, diag := emptyForwardServer(t, f.s, "203.0.113.12")
	diag.ForwardProbeVersion = 1
	writeNetworkDiagnostics(t, f.s, other.ID, diag)
	// Another server cannot report this forward, nor an unknown one.
	in, err := f.s.IngestForwardProbes(ctx, other.ID, []agentproto.ProbeResult{{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeOK, LatencyUS: 1, At: f.clock}, {ID: 4242, Status: agentproto.ProbeOK, LatencyUS: 1, At: f.clock}, {Kind: agentproto.ProbeNode, ID: 1, Status: agentproto.ProbeOK, LatencyUS: 1, At: f.clock}})
	if err != nil || in.Stored != 0 || in.Dropped != 3 || f.state(t).Reason != ProbeReasonPending {
		t.Fatalf("foreign results: %+v %v", in, err)
	}
	// A result for a revision the controller no longer has is dropped.
	stale := f.ok(1000)
	stale.Revision = f.forward.Revision + 1
	if in := f.ingest(t, stale); in.Stored != 0 || in.Dropped != 1 {
		t.Fatalf("other revision: %+v", in)
	}
	f.ingest(t, f.fail("timeout", 3))
	if r := f.state(t); r.State != reachability.Unreachable {
		t.Fatalf("confirmed by the agent's streak: %+v", r)
	}
	// A replayed heartbeat is not counted twice.
	replay := f.fail("timeout", 3)
	if in := f.ingest(t, replay); in.Stored != 0 || in.Dropped != 1 {
		t.Fatalf("replay: %+v", in)
	}
	history, err := f.s.ForwardProbeHistory(ctx, f.forward.ID, 1)
	if err != nil || len(history.Points) != 1 || history.Points[0].Fail != 1 || history.Points[0].OK != 0 || history.Points[0].LatencyMS != nil {
		t.Fatalf("history after a replay: %+v %v", history, err)
	}
	// Editing the forward (a new revision, possibly a new target) discards
	// the old target's streak: the state is unknown until the agent probes it.
	if _, err := f.s.db.Exec(`UPDATE port_forwards SET revision=revision+1,updated_at=? WHERE id=?`, fmtTime(f.clock), f.forward.ID); err != nil {
		t.Fatal(err)
	}
	f.forward.Revision++
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonPending {
		t.Fatalf("after an edit: %+v", r)
	}
	if failure, _ := f.s.ForwardFailure(ctx, f.forward.ID); failure.Unreachable || failure.ConsecutiveFailures != 0 {
		t.Fatalf("the old target's outage survived the edit: %+v", failure)
	}
	f.heartbeat(t, time.Minute)
	f.ingest(t, f.fail("timeout", 1))
	if r := f.state(t); r.State != reachability.Degraded || r.ConsecutiveFailures != 1 {
		t.Fatalf("new revision inherited the streak: %+v", r)
	}
	// Without new results the state expires instead of staying red or green.
	f.ingest(t, agentproto.ProbeResult{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeFail, Reason: "timeout", Failures: 3, At: f.clock.Add(time.Second)})
	f.heartbeat(t, reachability.StaleAfter+time.Minute)
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonStale {
		t.Fatalf("stale: %+v", r)
	}
	if failure, _ := f.s.ForwardFailure(ctx, f.forward.ID); failure.Unreachable {
		t.Fatal("a stale outage is reported for failover")
	}
	f.clock = f.clock.Add(time.Hour) // and the agent stopped reporting
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonAgentOffline {
		t.Fatalf("offline: %+v", r)
	}
	// A skewed agent clock cannot write into the future.
	f.heartbeat(t, time.Minute)
	future := f.ok(900)
	future.At = f.clock.Add(48 * time.Hour)
	f.ingest(t, future)
	if r := f.state(t); r.CheckedAt == nil || !r.CheckedAt.Equal(f.clock) {
		t.Fatalf("clock skew: %+v", r)
	}
	// Disabled and retired forwards are not probed and say so.
	if _, err := f.s.db.Exec(`UPDATE port_forwards SET enabled=0 WHERE id=?`, f.forward.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonDisabled {
		t.Fatalf("disabled: %+v", r)
	}
	if in := f.ingest(t, f.ok(1)); in.Stored != 0 {
		t.Fatal("a disabled forward accepted a result")
	}
	if _, err := f.s.db.Exec(`UPDATE port_forwards SET retired=1 WHERE id=?`, f.forward.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.state(t); r.Reason != ProbeReasonRetired {
		t.Fatalf("retired: %+v", r)
	}
}

func TestForwardReachabilityUnsupportedAndOldAgent(t *testing.T) {
	f := newProbeFixture(t)
	for reason, want := range map[string]string{"udp_only": "仅 UDP", "tunnel_egress": "隧道或代理", "budget": "上限"} {
		f.heartbeat(t, time.Minute)
		f.ingest(t, agentproto.ProbeResult{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeUnsupported, Reason: reason})
		if r := f.state(t); r.State != reachability.Unsupported || r.Reason != reason || !strings.Contains(r.Message, want) || r.LatencyMS != nil {
			t.Fatalf("%s: %+v", reason, r)
		}
	}
	history, err := f.s.ForwardProbeHistory(context.Background(), f.forward.ID, 48)
	if err != nil || len(history.Points) != 0 {
		t.Fatalf("an unmeasured path has a latency history: %+v %v", history, err)
	}
	f.heartbeat(t, time.Minute)
	f.ingest(t, agentproto.ProbeResult{ID: f.forward.ID, Revision: f.forward.Revision, Status: agentproto.ProbeSkipped, Reason: "not_applied"})
	if r := f.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonNotApplied || r.Message == "" {
		t.Fatalf("not applied: %+v", r)
	}
	if failure, _ := f.s.ForwardFailure(context.Background(), f.forward.ID); failure.Unreachable {
		t.Fatal("an unmeasured forward is reported for failover")
	}
	// An agent which predates probing sends nothing; the state is unknown
	// with an explicit reason, and stays so whatever was stored before.
	old := newProbeFixture(t)
	old.diag.ForwardProbeVersion = 0
	old.heartbeat(t, time.Minute)
	if in, err := old.s.IngestForwardProbes(context.Background(), old.server.ID, nil); err != nil || in.Stored != 0 {
		t.Fatal(in, err)
	}
	if r := old.state(t); r.State != reachability.Unknown || r.Reason != ProbeReasonAgentUpgrade || !strings.Contains(r.Message, "需要新版 agent") {
		t.Fatalf("old agent: %+v", r)
	}
	view, err := old.s.ServerReachability(context.Background(), old.server.ID)
	if err != nil || view.AgentSupported || len(view.Forwards) != 1 || view.Forwards[0].Reason != ProbeReasonAgentUpgrade {
		t.Fatalf("old agent server view: %+v %v", view, err)
	}
	if _, _, err := old.s.RequestForwardProbe(context.Background(), old.forward.ID, ""); !errors.Is(err, ErrProbeAgentUpgrade) {
		t.Fatal("an old agent accepted an on-demand probe", err)
	}
}

func TestForwardProbeHistoryIsDownsampledAndPruned(t *testing.T) {
	f := newProbeFixture(t)
	ctx := context.Background()
	f.clock = f.clock.Truncate(ProbeBucket)
	start := f.clock
	// Three hours of one probe a minute, with a failure every tenth probe.
	for i := 0; i < 180; i++ {
		f.heartbeat(t, time.Minute)
		if i%10 == 9 {
			f.ingest(t, f.fail("timeout", 1))
		} else {
			f.ingest(t, f.ok(int64(1000+i%10*100)))
		}
	}
	var rows int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM forward_probe_history`).Scan(&rows); err != nil || rows != 19 {
		t.Fatalf("180 samples were stored as %d rows (%v), want 19 ten-minute buckets", rows, err)
	}
	history, err := f.s.ForwardProbeHistory(ctx, f.forward.ID, 6)
	if err != nil || history.BucketSeconds != 600 || history.Hours != 6 || len(history.Points) != 19 {
		t.Fatalf("history: %+v %v", history, err)
	}
	full := history.Points[1]
	if !full.Bucket.Equal(start.Add(ProbeBucket)) || full.OK != 9 || full.Fail != 1 || full.LatencyMS == nil || full.LatencyMinMS == nil || full.LatencyMaxMS == nil ||
		*full.LatencyMinMS != 1.0 || *full.LatencyMaxMS != 1.8 || *full.LatencyMS < 1.3 || *full.LatencyMS > 1.5 {
		t.Fatalf("bucket: %+v", full)
	}
	for i := 1; i < len(history.Points); i++ {
		if !history.Points[i].Bucket.After(history.Points[i-1].Bucket) {
			t.Fatal("history is not ordered")
		}
	}
	if h, _ := f.s.ForwardProbeHistory(ctx, f.forward.ID, 0); h.Hours != 24 {
		t.Fatal("unbounded window", h.Hours)
	}
	if h, _ := f.s.ForwardProbeHistory(ctx, f.forward.ID, 1000); h.Hours != 24 {
		t.Fatal("window beyond the retention", h.Hours)
	}
	if _, err := f.s.ForwardProbeHistory(ctx, 999999, 24); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// The server view carries the recent series for a sparkline.
	view, err := f.s.ServerReachability(ctx, f.server.ID)
	if err != nil || !view.AgentSupported || len(view.Forwards) != 1 || len(view.Forwards[0].Recent) != 19 || view.Forwards[0].State != reachability.Degraded {
		t.Fatalf("server view: %+v %v", view, err)
	}
	// Retention: nothing older than the window survives, however long the
	// forward keeps being probed.
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM forward_probe_history`).Scan(&rows); err != nil || rows != 19 {
		t.Fatal("pruning removed history inside the window", rows, err)
	}
	f.heartbeat(t, ProbeHistoryRetention-time.Hour)
	f.ingest(t, f.ok(1000))
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM forward_probe_history`).Scan(&rows); err != nil || rows != 8 {
		t.Fatalf("%d rows after pruning (%v), want the last hour of the old run (seven buckets) plus the new one", rows, err)
	}
	// A week of continuous probing never exceeds the per-subject bound.
	for i := 0; i < 7*24*6; i++ {
		f.heartbeat(t, ProbeBucket)
		f.ingest(t, f.ok(1000))
		if i%36 == 0 {
			if err := f.s.PruneForwardProbes(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	limit := int(ProbeHistoryRetention/ProbeBucket) + 1
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM forward_probe_history`).Scan(&rows); err != nil || rows > limit || rows < limit-2 {
		t.Fatalf("%d rows after a week, bound is %d (%v)", rows, limit, err)
	}
	// State and history of a deleted forward are forgotten.
	if _, err := f.s.db.Exec(`PRAGMA foreign_keys=OFF; DELETE FROM port_forwards WHERE id=?`, f.forward.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	var states int
	if err := f.s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM forward_probe_history),(SELECT COUNT(*) FROM forward_probe_states)`).Scan(&rows, &states); err != nil || rows != 0 || states != 0 {
		t.Fatalf("a deleted forward kept %d history rows and %d states (%v)", rows, states, err)
	}
}

func TestForwardProbeRequestLifecycle(t *testing.T) {
	f := newProbeFixture(t)
	ctx := context.Background()
	id := strings.Repeat("e", 32)
	req, created, err := f.s.RequestForwardProbe(ctx, f.forward.ID, id)
	if err != nil || !created || req.ID != id || req.Status != "queued" || req.ForwardID != f.forward.ID || req.ServerID != f.server.ID || req.Result != nil || !req.ExpiresAt.Equal(f.clock.Add(ProbeRequestTTL)) {
		t.Fatalf("request: %+v %v", req, err)
	}
	// Repeating the call, with the same key or without one, never queues a
	// second probe while the first one is waiting.
	for _, key := range []string{id, "", strings.Repeat("d", 32)} {
		again, created, err := f.s.RequestForwardProbe(ctx, f.forward.ID, key)
		if key == id && (err != nil || created || again.ID != id) {
			t.Fatalf("replay: %+v %v", again, err)
		}
		if key != id && (err != nil || created || again.ID != id) {
			t.Fatalf("second request while waiting (%q): %+v %v", key, again, err)
		}
	}
	if _, _, err := f.s.RequestForwardProbe(ctx, f.forward.ID, "not-an-id"); !errors.Is(err, ErrProbeUnavailable) {
		t.Fatal(err)
	}
	second := f.addForward(t, f.server.ID, 25202)
	if _, _, err := f.s.RequestForwardProbe(ctx, second.ID, id); !errors.Is(err, ErrProbeRequestConflict) {
		t.Fatal("a request id was reused for another forward", err)
	}
	if _, _, err := f.s.RequestForwardProbe(ctx, 999999, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// Another server's heartbeat does not receive it.
	other, _ := emptyForwardServer(t, f.s, "203.0.113.12")
	if pending, err := f.s.PendingProbeRequests(ctx, other.ID); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	pending, err := f.s.PendingProbeRequests(ctx, f.server.ID)
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].Subject != f.forward.ID || pending[0].Kind != "" || pending[0].Validate() != nil {
		t.Fatalf("delivery: %+v %v", pending, err)
	}
	if again, err := f.s.PendingProbeRequests(ctx, f.server.ID); err != nil || len(again) != 0 {
		t.Fatal("a request was delivered twice", again, err)
	}
	if got, err := f.s.ForwardProbeRequest(ctx, id); err != nil || got.Status != "sent" || got.SentAt == nil || got.Result != nil || got.Reachability == nil || got.Reachability.Reason != ProbeReasonPending {
		t.Fatalf("sent: %+v %v", got, err)
	}
	// An answer from the wrong server, or for the wrong forward, completes
	// nothing.
	answer := f.ok(2500)
	answer.Request = id
	if _, err := f.s.IngestForwardProbes(ctx, other.ID, []agentproto.ProbeResult{answer}); err != nil {
		t.Fatal(err)
	}
	wrong := agentproto.ProbeResult{ID: second.ID, Revision: second.Revision, Status: agentproto.ProbeOK, LatencyUS: 1, At: f.clock, Request: id}
	f.ingest(t, wrong)
	if got, _ := f.s.ForwardProbeRequest(ctx, id); got.Status != "sent" {
		t.Fatalf("completed by a foreign answer: %+v", got)
	}
	f.heartbeat(t, 5*time.Second)
	f.ingest(t, answer)
	got, err := f.s.ForwardProbeRequest(ctx, id)
	if err != nil || got.Status != "done" || got.FinishedAt == nil || got.Result == nil || got.Result.Outcome != agentproto.ProbeOK || got.Result.LatencyMS == nil || *got.Result.LatencyMS != 2.5 ||
		got.Reachability == nil || got.Reachability.State != reachability.Reachable {
		t.Fatalf("done: %+v %v", got, err)
	}
	// A finished request stays addressable by its key and no longer blocks a
	// new probe.
	if replay, created, err := f.s.RequestForwardProbe(ctx, f.forward.ID, id); err != nil || created || replay.Status != "done" {
		t.Fatalf("replay after completion: %+v %v", replay, err)
	}
	next, created, err := f.s.RequestForwardProbe(ctx, f.forward.ID, "")
	if err != nil || !created || next.ID == id || len(next.ID) != 32 {
		t.Fatalf("next request: %+v %v", next, err)
	}
	// The agent never answers: the request expires and says that nothing was
	// measured; a 202 was never a result.
	f.heartbeat(t, ProbeRequestTTL+time.Second)
	if got, _ := f.s.ForwardProbeRequest(ctx, next.ID); got.Status != "expired" || got.Result != nil || !strings.Contains(got.Message, "没有测得") {
		t.Fatalf("expired: %+v", got)
	}
	if pending, _ := f.s.PendingProbeRequests(ctx, f.server.ID); len(pending) != 0 {
		t.Fatal("an expired request was delivered")
	}
	var status string
	if err := f.s.db.QueryRow(`SELECT status FROM forward_probe_requests WHERE id=?`, next.ID).Scan(&status); err != nil || status != "expired" {
		t.Fatal("expiry was not persisted", status, err)
	}
	late := f.fail("timeout", 1)
	late.Request = next.ID
	f.ingest(t, late)
	if got, _ := f.s.ForwardProbeRequest(ctx, next.ID); got.Status != "expired" {
		t.Fatal("a late answer revived an expired request")
	}
	// A failing probe is a result too.
	failing, _, err := f.s.RequestForwardProbe(ctx, f.forward.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PendingProbeRequests(ctx, f.server.ID); err != nil {
		t.Fatal(err)
	}
	f.heartbeat(t, time.Second)
	refused := f.fail("refused", 2)
	refused.Request = failing.ID
	f.ingest(t, refused)
	if got, _ := f.s.ForwardProbeRequest(ctx, failing.ID); got.Status != "done" || got.Result.Outcome != agentproto.ProbeFail || got.Result.Reason != "refused" || !strings.Contains(got.Result.Message, "拒绝") || got.Result.LatencyMS != nil {
		t.Fatalf("failed probe: %+v", got)
	}
	// Bounded per server.
	for i := 0; i < agentproto.MaxProbeRequests; i++ {
		extra := f.addForward(t, f.server.ID, 25300+i)
		if _, _, err := f.s.RequestForwardProbe(ctx, extra.ID, ""); err != nil {
			t.Fatal(i, err)
		}
	}
	over := f.addForward(t, f.server.ID, 25400)
	if _, _, err := f.s.RequestForwardProbe(ctx, over.ID, ""); !errors.Is(err, ErrProbeBusy) {
		t.Fatal("unbounded on-demand probes", err)
	}
	if pending, _ := f.s.PendingProbeRequests(ctx, f.server.ID); len(pending) != agentproto.MaxProbeRequests {
		t.Fatal(len(pending))
	}
	// Disabled forwards are refused; old requests are pruned.
	if _, err := f.s.db.Exec(`UPDATE port_forwards SET enabled=0 WHERE id=?`, over.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.RequestForwardProbe(ctx, over.ID, ""); !errors.Is(err, ErrProbeUnavailable) {
		t.Fatal(err)
	}
	f.heartbeat(t, ProbeRequestRetention+time.Hour)
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ForwardProbeRequest(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatal("finished requests are kept forever", err)
	}
	if _, err := f.s.ForwardProbeRequest(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestAccessRouteReachabilityNamesTheFailingHop(t *testing.T) {
	f := &probeFixture{s: openTest(t)}
	s, ctx := f.s, context.Background()
	entry, diag := emptyForwardServer(t, s, "203.0.113.11")
	ix, _ := emptyForwardServer(t, s, "203.0.113.20")
	diag.ForwardProbeVersion = 1
	writeNetworkDiagnostics(t, s, entry.ID, diag)
	writeNetworkDiagnostics(t, s, ix.ID, diag)
	in := AccessRouteRequest{ID: strings.Repeat("f", 32), Name: "relay", EntryServerID: entry.ID, IXServerID: ix.ID, LandingHost: "203.0.113.30", LandingPort: 443, Network: "tcp", SourceMode: "all"}
	r := createTestRoute(t, s, in)
	line, err := s.AccessRouteReachability(ctx, r.ID)
	if err != nil || line.State != reachability.Unknown || line.Reason != ProbeReasonNotApplied || len(line.Hops) != 2 || line.Hops[0].ForwardID != r.EntryForwardID || line.Hops[1].ForwardID != r.IXForwardID {
		t.Fatalf("before application: %+v %v", line, err)
	}
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.IXServerID)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.EntryServerID)
	if r = advanceRoute(t, s, r); r.Stage != "applied" {
		t.Fatal(r.Stage, r.Message)
	}
	writeNetworkDiagnostics(t, s, entry.ID, diag)
	writeNetworkDiagnostics(t, s, ix.ID, diag)
	// Applied says nothing about reachability.
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Unknown || line.DecidingHop == nil || *line.DecidingHop != 0 || line.Hops[0].Label != "入口 → 中转" || line.Hops[1].Label != "中转 → 落地" {
		t.Fatalf("applied but unmeasured: %+v", line)
	}
	report := func(serverID, forwardID int64, status, reason string, failures int, latency int64) {
		t.Helper()
		forward, err := s.GetPortForward(ctx, forwardID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.IngestForwardProbes(ctx, serverID, []agentproto.ProbeResult{{ID: forwardID, Revision: forward.Revision, Status: status, Reason: reason, Failures: failures, LatencyUS: latency, At: s.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	base := s.Now()
	step := 0
	s.Now = func() time.Time { return base.Add(time.Duration(step) * time.Second) }
	report(entry.ID, r.EntryForwardID, agentproto.ProbeOK, "", 0, 20000)
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Unknown || *line.DecidingHop != 1 {
		t.Fatalf("one hop measured: %+v", line)
	}
	step++
	report(ix.ID, r.IXForwardID, agentproto.ProbeOK, "", 0, 35000)
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Reachable || line.DecidingHop != nil || line.LatencyMS == nil || *line.LatencyMS != 55 {
		t.Fatalf("both hops reachable: %+v", line)
	}
	// The relay loses the landing: the line is down and says where.
	step++
	report(ix.ID, r.IXForwardID, agentproto.ProbeFail, "timeout", 3, 0)
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Unreachable || line.DecidingHop == nil || *line.DecidingHop != 1 || line.Reason != "timeout" || line.LatencyMS != nil ||
		!strings.Contains(line.Message, "第 2 段") || !strings.Contains(line.Message, "中转 → 落地") || line.Hops[0].State != reachability.Reachable {
		t.Fatalf("relay hop down: %+v", line)
	}
	// Both down: the hop nearest the entry is named.
	step++
	report(entry.ID, r.EntryForwardID, agentproto.ProbeFail, "refused", 3, 0)
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Unreachable || *line.DecidingHop != 0 || !strings.Contains(line.Message, "入口 → 中转") {
		t.Fatalf("both hops down: %+v", line)
	}
	// A hop which cannot be measured keeps the line from being "reachable".
	step++
	report(entry.ID, r.EntryForwardID, agentproto.ProbeUnsupported, "tunnel_egress", 0, 0)
	step++
	report(ix.ID, r.IXForwardID, agentproto.ProbeOK, "", 0, 1000)
	step++
	report(ix.ID, r.IXForwardID, agentproto.ProbeOK, "", 0, 1000)
	line, _ = s.AccessRouteReachability(ctx, r.ID)
	if line.State != reachability.Unsupported || *line.DecidingHop != 0 || line.Reason != "tunnel_egress" || line.LatencyMS != nil {
		t.Fatalf("unmeasurable hop: %+v", line)
	}
	view, err := s.ServerReachability(ctx, ix.ID)
	if err != nil || len(view.Routes) != 1 || view.Routes[0].ID != r.ID || view.Routes[0].State != reachability.Unsupported || len(view.Forwards) != 1 || view.Forwards[0].SubjectID != r.IXForwardID {
		t.Fatalf("relay server view: %+v %v", view, err)
	}
	if _, err := s.AccessRouteReachability(ctx, strings.Repeat("0", 32)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestManagedTransitReachabilityMeasuresOnlyTCPTunnels(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	entry, profile, node := egressFixture(t, s)
	landing, diag := emptyForwardServer(t, s, "203.0.113.40")
	diag.ForwardProbeVersion = 1
	writeNetworkDiagnostics(t, s, entry.ID, diag)
	now := fmtTime(s.Now())
	insert := func(id string, profileID, landingNode int64, stage string) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO managed_transits(id,request_hash,entry_server_id,landing_server_id,entry_node_id,landing_node_id,profile_id,stage,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, "hash", entry.ID, landing.ID, node.ID, landingNode, profileID, stage, now, now); err != nil {
			t.Fatal(err)
		}
	}
	// The protocol of a transit is the kind of its egress profile; a profile
	// which is not WireGuard is a TCP tunnel endpoint the entry can probe.
	tcp := strings.Repeat("a", 32)
	insert(tcp, profile.ID, 9001, "applied")
	line, err := s.ManagedTransitReachability(ctx, tcp)
	if err != nil || line.Kind != "transit" || line.State != reachability.Unknown || len(line.Hops) != 1 || line.Hops[0].NodeID != node.ID || line.Hops[0].Reason != ProbeReasonPending {
		t.Fatalf("unmeasured transit: %+v %v", line, err)
	}
	if in, err := s.IngestForwardProbes(ctx, entry.ID, []agentproto.ProbeResult{{Kind: agentproto.ProbeNode, ID: node.ID, Status: agentproto.ProbeOK, LatencyUS: 12000, At: s.Now()}}); err != nil || in.Stored != 1 {
		t.Fatal(in, err)
	}
	// The landing server cannot report the entry's hop.
	if in, err := s.IngestForwardProbes(ctx, landing.ID, []agentproto.ProbeResult{{Kind: agentproto.ProbeNode, ID: node.ID, Status: agentproto.ProbeFail, Reason: "timeout", Failures: 3, At: s.Now().Add(time.Second)}}); err != nil || in.Stored != 0 {
		t.Fatal(in, err)
	}
	line, _ = s.ManagedTransitReachability(ctx, tcp)
	if line.State != reachability.Reachable || line.LatencyMS == nil || *line.LatencyMS != 12 || line.Hops[0].SubjectKind != agentproto.ProbeNode {
		t.Fatalf("measured transit: %+v", line)
	}
	view, err := s.ServerReachability(ctx, landing.ID)
	if err != nil || len(view.Transits) != 1 || view.Transits[0].State != reachability.Reachable {
		t.Fatalf("landing server view: %+v %v", view, err)
	}
	if _, err := s.db.Exec(`UPDATE managed_transits SET stage='retired' WHERE id=?`, tcp); err != nil {
		t.Fatal(err)
	}
	if line, _ = s.ManagedTransitReachability(ctx, tcp); line.State != reachability.Unknown || line.Reason != ProbeReasonNotApplied {
		t.Fatalf("retired transit: %+v", line)
	}
	// WireGuard is UDP: reported as unsupported, never as reachable.
	wg := strings.Repeat("b", 32)
	insert(wg, 987654, 9002, "applied")
	line, err = s.ManagedTransitReachability(ctx, wg)
	if err != nil || line.State != reachability.Unsupported || line.Reason != ProbeReasonWireGuard || line.DecidingHop == nil || !strings.Contains(line.Message, "WireGuard") {
		t.Fatalf("wireguard transit: %+v %v", line, err)
	}
	if _, err := s.ManagedTransitReachability(ctx, strings.Repeat("0", 32)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// The probe tables carry no trigger and are not inputs of desired state.
func TestProbeTablesStayOutsideTheGenerationManifest(t *testing.T) {
	db := openTest(t).DB()
	for _, table := range generationTables {
		if strings.HasPrefix(table.Table, "forward_probe") {
			t.Fatal("a probe table feeds desired state:", table.Table)
		}
	}
	rows, err := db.Query(`SELECT name,tbl_name FROM sqlite_master WHERE type='trigger' AND (tbl_name LIKE 'forward_probe%' OR sql LIKE '%forward_probe%')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, table string
		_ = rows.Scan(&name, &table)
		t.Errorf("trigger %s on %s involves the probe tables", name, table)
	}
	for _, table := range []string{"forward_probe_states", "forward_probe_history", "forward_probe_requests"} {
		if columns, err := tableColumns(db, table); err != nil || len(columns) == 0 {
			t.Fatal("missing table", table, err)
		}
	}
	if columns, _ := tableColumns(db, "port_forwards"); strings.Contains(strings.Join(columns, ","), "probe") || strings.Contains(strings.Join(columns, ","), "reach") {
		t.Fatal("probe state was added to port_forwards, whose every column advances the generation")
	}
}
