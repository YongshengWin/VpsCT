package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/failover"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/reachability"
)

const (
	failoverPrimary = "203.0.113.10"
	failoverBackup  = "203.0.113.20"
)

type failoverFixture struct {
	t        *testing.T
	s        *Store
	clock    time.Time
	server   domain.Server
	diag     agentproto.Diagnostics
	sequence int64
	id       int64
	ops      int
}

// newFailoverFixture has a server whose agent probes both targets, a
// controllable clock, and one enabled TCP forward with a backup target
// created through the reviewed path.
func newFailoverFixture(t *testing.T) *failoverFixture {
	t.Helper()
	f := &failoverFixture{t: t, s: openTest(t), clock: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), sequence: 1}
	f.s.Now = func() time.Time { return f.clock }
	f.server, f.diag = emptyForwardServer(t, f.s, "203.0.113.11")
	f.diag.ForwardProbeVersion, f.diag.ForwardFailoverVersion, f.diag.ForwardPrivateVersion = agentproto.ForwardProbeVersion, networkconfig.ForwardFailoverVersion, 1
	f.advance(0)
	op := f.request(f.create(), true)
	f.id = op.ResourceID
	return f
}

// advance moves the clock and keeps the agent online with a fresh inventory,
// as its heartbeats do.
func (f *failoverFixture) advance(d time.Duration) {
	f.t.Helper()
	f.clock = f.clock.Add(d)
	writeNetworkDiagnostics(f.t, f.s, f.server.ID, f.diag)
	f.sequence++
	snapshot := networkFixture()
	snapshot.Sequence, snapshot.SampledAt = f.sequence, f.clock
	nic := &snapshot.Interfaces[0]
	nic.Up, nic.Carrier, nic.Addresses = true, true, []string{"192.0.2.1/24"}
	nic.UsableAddresses = nic.Addresses
	if err := f.s.IngestNetwork(context.Background(), f.server.ID, snapshot); err != nil {
		f.t.Fatal(err)
	}
}

func (f *failoverFixture) operationID() string {
	f.ops++
	return strings.Repeat("0", 28) + strings.Repeat(string(rune('a'+f.ops%6)), 2) + string(rune('0'+f.ops/6%10)) + string(rune('0'+f.ops%10))
}

func (f *failoverFixture) create() PortForwardRequest {
	in := firstForwardRequest(f.server.ID)
	in.ID = f.operationID()
	in.Config.TargetHost, in.Config.TargetPort = failoverPrimary, 443
	in.Config.SourceMode, in.Config.SourceCIDRs = "all", nil
	in.Failover = &ForwardFailoverRequest{BackupHost: failoverBackup, BackupPort: 8443}
	return in
}

// request previews and submits, as the HTTP handlers do.
func (f *failoverFixture) request(in PortForwardRequest, wantReady bool) NetworkOperation {
	f.t.Helper()
	ctx := context.Background()
	view, err := f.s.PreviewPortForward(ctx, in)
	if err != nil {
		f.t.Fatal(err)
	}
	if view.Ready != wantReady {
		f.t.Fatalf("ready=%v: %+v", view.Ready, view.Checks)
	}
	if !wantReady {
		return NetworkOperation{}
	}
	if in.Action == "create" && in.Config.ListenPort == 0 {
		config := *in.Config
		config.ListenPort = view.ResolvedListenPort
		in.Config = &config
		if view, err = f.s.PreviewPortForward(ctx, in); err != nil {
			f.t.Fatal(err)
		}
	}
	in.ExpectedImpact = view.Impact.Token
	op, err := f.s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{Username: "operator"})
	if err != nil {
		f.t.Fatal(err)
	}
	return op
}

func (f *failoverFixture) forward() domain.PortForward {
	f.t.Helper()
	forward, err := f.s.GetPortForward(context.Background(), f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return forward
}

func (f *failoverFixture) update(edit func(*PortForwardRequest)) PortForwardRequest {
	current := f.forward()
	config := current.Config
	in := PortForwardRequest{ID: f.operationID(), Action: "update", ForwardID: current.ID, ExpectedRevision: current.Revision, Name: current.Name, Enabled: current.Enabled, Config: &config}
	if edit != nil {
		edit(&in)
	}
	return in
}

// probes reports the two targets for the forward's current revision, through
// the ingestion the heartbeat handler uses. An empty outcome reports nothing
// for that target.
func (f *failoverFixture) probes(active, standby string) ProbeIngest {
	f.t.Helper()
	revision := f.forward().Revision
	result := func(kind, outcome string) (agentproto.ProbeResult, bool) {
		p := agentproto.ProbeResult{Kind: kind, ID: f.id, Revision: revision, At: f.clock}
		switch outcome {
		case "":
			return p, false
		case "ok":
			p.Status, p.LatencyUS = agentproto.ProbeOK, 12000
		case "down":
			// The agent's own streak confirms the outage in one report.
			p.Status, p.Reason, p.Failures = agentproto.ProbeFail, "timeout", reachability.FailureThreshold
		case "fail":
			p.Status, p.Reason, p.Failures = agentproto.ProbeFail, "refused", 1
		default:
			p.Status, p.Reason = agentproto.ProbeUnsupported, outcome
		}
		return p, true
	}
	var results []agentproto.ProbeResult
	if p, ok := result("", active); ok {
		results = append(results, p)
	}
	if p, ok := result(agentproto.ProbeForwardStandby, standby); ok {
		results = append(results, p)
	}
	if err := agentproto.ValidateProbeResults(results); err != nil {
		f.t.Fatal(err)
	}
	out, err := f.s.IngestForwardProbes(context.Background(), f.server.ID, results)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *failoverFixture) evaluate() (*ForwardSwitch, failover.Decision) {
	f.t.Helper()
	done, decision, err := f.s.EvaluateForwardFailover(context.Background(), f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return done, decision
}

func (f *failoverFixture) state() ForwardFailoverState {
	f.t.Helper()
	state, err := f.s.ForwardFailoverState(context.Background(), f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return state
}

func (f *failoverFixture) generation() int64 {
	f.t.Helper()
	generation, err := networkGeneration(context.Background(), f.s.db, f.server.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return generation
}

func (f *failoverFixture) desired() agentproto.ForwardSpec {
	f.t.Helper()
	specs, err := f.s.DesiredForwards(context.Background(), f.server.ID)
	if err != nil || len(specs) != 1 {
		f.t.Fatal(specs, err)
	}
	return specs[0]
}

func checkOf(v NetworkReadiness, code string) (NetworkReadinessCheck, bool) {
	for _, c := range v.Checks {
		if c.Code == code {
			return c, true
		}
	}
	return NetworkReadinessCheck{}, false
}

// The whole cycle on the real paths: configure, a confirmed outage switches
// to the backup, the primary returns after its dwell time. Probe results do
// not move the generation; a switch does.
func TestForwardFailoverSwitchesAndReturns(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	forward := f.forward()
	if forward.Failover == nil || forward.Failover.Active != domain.ForwardTargetPrimary || forward.Failover.BackupHost != failoverBackup || forward.Failover.BackupPort != 8443 || forward.Config.TargetHost != failoverPrimary {
		t.Fatalf("stored: %+v %+v", forward, forward.Failover)
	}
	spec := f.desired()
	if spec.Config.TargetHost != failoverPrimary || spec.Standby == nil || spec.Standby.Host != failoverBackup || spec.Standby.Port != 8443 || spec.Validate() != nil {
		t.Fatalf("desired: %+v %+v", spec.Config, spec.Standby)
	}
	state := f.state()
	if !state.Configured || state.Active != "primary" || state.ActiveHost != failoverPrimary || state.ActiveSince != nil || state.LastSwitch != nil || state.SwitchesLastHour != 0 || state.SuspendedByCap || state.Paused ||
		len(state.Targets) != 2 || !state.Targets[0].Active || state.Targets[1].Reachability.Reason != ProbeReasonPending || state.Automatic.Code != failover.HoldActiveUnmeasured ||
		state.Limits.MaxSwitchesPerHour != failover.MaxSwitchesPerHour || state.Limits.MinSwitchIntervalSeconds != 180 || state.Limits.SwitchBackDwellSeconds != 300 {
		t.Fatalf("initial state: %+v", state)
	}
	generation := f.generation()

	// Nothing measured, one failure, a healthy pair: nothing to do.
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldActiveUnmeasured {
		t.Fatalf("unmeasured: %+v %+v", done, d)
	}
	f.probes("fail", "ok")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldHealthy {
		t.Fatalf("one failure: %+v %+v", done, d)
	}
	f.advance(15 * time.Second)
	ingested := f.probes("down", "ok")
	if len(ingested.Transitions) != 1 || ingested.Transitions[0].To != reachability.Unreachable || f.generation() != generation {
		t.Fatalf("ingest: %+v generation %d->%d", ingested, generation, f.generation())
	}
	if state = f.state(); state.Targets[0].Reachability.State != reachability.Unreachable || state.Targets[1].Reachability.State != reachability.Reachable || state.Automatic.Code != failover.SwitchActiveUnreachable {
		t.Fatalf("before the switch: %+v", state)
	}
	done, _ := f.evaluate()
	if done == nil || done.From != "primary" || done.To != "backup" || done.Cause != failover.CauseAuto || done.Reason != failover.SwitchActiveUnreachable || done.TargetHost != failoverBackup || done.TargetPort != 8443 ||
		done.Operation.Kind != "forward_update" || done.Operation.Status != "queued" || done.Operation.ResourceRevision != forward.Revision+1 {
		t.Fatalf("switch: %+v", done)
	}
	if f.generation() <= generation {
		t.Fatal("a switch did not advance the network generation")
	}
	switched := f.forward()
	if switched.Revision != forward.Revision+1 || switched.Failover.Active != "backup" || switched.Config.TargetHost != failoverPrimary || switched.EffectiveEngine != forward.EffectiveEngine {
		t.Fatalf("after the switch: %+v %+v", switched, switched.Failover)
	}
	if spec = f.desired(); spec.Config.TargetHost != failoverBackup || spec.Config.TargetPort != 8443 || spec.Standby.Host != failoverPrimary || spec.Standby.Port != 443 || spec.Revision != switched.Revision {
		t.Fatalf("desired after the switch: %+v %+v", spec.Config, spec.Standby)
	}
	audits, err := f.s.ListAudit(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		OperationID string `json:"operation_id"`
		Switch      struct {
			From, To, Cause, Reason, Message string
			Automatic                        bool
		} `json:"switch"`
	}
	found := false
	for _, e := range audits {
		if e.Action == "forward.switch" {
			if found || e.Username != "system" || json.Unmarshal(e.Detail, &detail) != nil {
				t.Fatalf("audit: %+v", e)
			}
			found = true
		}
	}
	if !found || !detail.Switch.Automatic || detail.Switch.Cause != "auto" || detail.Switch.To != "backup" || detail.Switch.Reason != failover.SwitchActiveUnreachable || detail.Switch.Message == "" || detail.OperationID != done.Operation.ID {
		t.Fatalf("audit detail: %+v", detail)
	}
	state = f.state()
	if state.Active != "backup" || state.ActiveHost != failoverBackup || state.ActiveCause != "auto" || state.ActiveReason != failover.SwitchActiveUnreachable || state.ActiveSince == nil || !state.ActiveSince.Equal(f.clock) ||
		state.LastSwitch == nil || state.LastSwitch.OperationID != done.Operation.ID || state.SwitchesLastHour != 1 || len(state.Events) != 1 || !state.Targets[1].Active ||
		state.Targets[0].Reachability.Reason != ProbeReasonPending || state.Targets[1].Reachability.Reason != ProbeReasonPending {
		t.Fatalf("state after the switch: %+v", state)
	}

	// The same evaluation again, and results of the old revision arriving
	// late, change nothing.
	if again, d := f.evaluate(); again != nil || d.Code != failover.HoldPrimaryUnconfirmed {
		t.Fatalf("switched twice: %+v %+v", again, d)
	}
	late, err := f.s.IngestForwardProbes(ctx, f.server.ID, []agentproto.ProbeResult{{ID: f.id, Revision: forward.Revision, Status: agentproto.ProbeFail, Reason: "timeout", Failures: 9, At: f.clock}})
	if err != nil || late.Stored != 0 || late.Dropped != 1 {
		t.Fatalf("late result: %+v %v", late, err)
	}

	// The backup works; the primary answers again but has to stay up.
	f.advance(30 * time.Second)
	f.probes("ok", "fail")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldPrimaryUnconfirmed {
		t.Fatalf("primary failing: %+v %+v", done, d)
	}
	f.advance(30 * time.Second)
	f.probes("ok", "ok")
	recovered := f.clock
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldDwell || !d.NotBefore.Equal(recovered.Add(failover.SwitchBackDwell)) {
		t.Fatalf("dwell: %+v %+v", done, d)
	}
	f.advance(failover.SwitchBackDwell - time.Second)
	f.probes("ok", "ok")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldDwell {
		t.Fatalf("one second early: %+v %+v", done, d)
	}
	if state = f.state(); state.Automatic.Code != failover.HoldDwell || state.Automatic.NotBefore == nil || !state.Automatic.NotBefore.Equal(recovered.Add(failover.SwitchBackDwell)) {
		t.Fatalf("dwell in the state: %+v", state.Automatic)
	}
	f.advance(time.Second)
	back, _ := f.evaluate()
	if back == nil || back.To != "primary" || back.Reason != failover.SwitchPrimaryRecovered || back.TargetHost != failoverPrimary {
		t.Fatalf("return: %+v", back)
	}
	if spec = f.desired(); spec.Config.TargetHost != failoverPrimary || spec.Standby.Host != failoverBackup {
		t.Fatalf("desired after the return: %+v %+v", spec.Config, spec.Standby)
	}
	if state = f.state(); state.Active != "primary" || state.ActiveReason != failover.SwitchPrimaryRecovered || state.SwitchesLastHour != 2 || len(state.Events) != 2 || state.Events[0].To != "primary" {
		t.Fatalf("state after the return: %+v", state)
	}
}

// No switch on what is not a current measurement: stale results, an agent
// which went away, a path the agent reports it cannot measure.
func TestForwardFailoverNeedsCurrentMeasurements(t *testing.T) {
	f := newFailoverFixture(t)
	f.probes("down", "ok")
	// The agent stops reporting: its last word is not acted on.
	f.clock = f.clock.Add(NetworkReadinessMaxAge + time.Second)
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldAgentOffline {
		t.Fatalf("offline: %+v %+v", done, d)
	}
	// It reports again, but has not probed for longer than a result lasts.
	f.advance(reachability.StaleAfter)
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldActiveUnmeasured {
		t.Fatalf("stale: %+v %+v", done, d)
	}
	if state := f.state(); state.Targets[0].Reachability.Reason != ProbeReasonStale || !state.AgentOnline {
		t.Fatalf("stale state: %+v", state.Targets[0])
	}
	// Fresh again, but the standby cannot be measured or is itself down.
	f.probes("down", "budget")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldStandbyUnmeasured {
		t.Fatalf("unmeasurable standby: %+v %+v", done, d)
	}
	f.advance(time.Second)
	f.probes("", "down")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldStandbyUnreachable {
		t.Fatalf("dead standby: %+v %+v", done, d)
	}
	// The agent itself cannot apply anything: the normal checks refuse, the
	// refusal is kept, and nothing was switched.
	f.advance(time.Second)
	f.probes("", "ok")
	f.advance(time.Second)
	f.probes("", "ok")
	f.diag.NetworkConfigureAllowed = false
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	if _, _, err := f.s.EvaluateForwardFailover(context.Background(), f.id); !errors.Is(err, ErrNetworkNotReady) {
		t.Fatal("switched past a failing readiness check:", err)
	}
	if state := f.state(); state.Active != "primary" || state.Automatic.LastError == "" || state.Automatic.LastErrorAt == nil || state.LastSwitch != nil {
		t.Fatalf("refused switch: %+v", state)
	}
	f.diag.NetworkConfigureAllowed = true
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	if done, _ := f.evaluate(); done == nil || done.To != "backup" {
		t.Fatalf("switch once the check passes: %+v", done)
	}
	if state := f.state(); state.Automatic.LastError != "" {
		t.Fatalf("stale refusal kept: %+v", state.Automatic)
	}
}

// A pair which is never up together follows the limits, the cap suspends
// automatic switching only, and none of it depends on the running process.
func TestForwardFailoverLimitsSurviveRestart(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	switches := 0
	for step := 0; step < 30; step++ {
		f.probes("down", "ok")
		done, d := f.evaluate()
		switch {
		case done != nil:
			switches++
			// Evaluated again at once, as after a crash before the event
			// was announced: the stored switch is not repeated.
			if again, _ := f.evaluate(); again != nil {
				t.Fatal("repeated a stored switch")
			}
		case d.Code != failover.HoldMinInterval && d.Code != failover.HoldHourlyCap && d.Code != failover.HoldActiveUnmeasured:
			t.Fatalf("step %d: %+v", step, d)
		}
		f.advance(time.Minute)
	}
	if switches != failover.MaxSwitchesPerHour {
		t.Fatalf("%d automatic switches in half an hour", switches)
	}
	f.probes("down", "ok")
	state := f.state()
	if !state.SuspendedByCap || state.SwitchesLastHour != failover.MaxSwitchesPerHour || state.Automatic.Code != failover.HoldHourlyCap || state.Automatic.Wanted != failover.SwitchActiveUnreachable || state.Automatic.NotBefore == nil {
		t.Fatalf("capped: %+v", state)
	}
	// The limits are also enforced where the switch is written, so a second
	// evaluator which read the state before the cap was reached cannot pass.
	current := f.forward()
	if _, err := f.s.switchForwardTarget(ctx, current, failover.Other(current.Failover.Active), "", forwardSwitchMeta{cause: failover.CauseAuto, reason: failover.SwitchActiveUnreachable}, domain.AuditEvent{}); !errors.Is(err, ErrFailoverSuppressed) {
		t.Fatal("automatic switch past the cap:", err)
	}
	// The operator is not limited.
	manual, err := f.s.SwitchForwardTarget(ctx, f.id, failover.Other(current.Failover.Active), "", domain.AuditEvent{Username: "operator"})
	if err != nil || manual.Cause != failover.CauseManual {
		t.Fatal(manual, err)
	}
	if state = f.state(); state.SwitchesLastHour != failover.MaxSwitchesPerHour || !state.SuspendedByCap || state.LastSwitch.Cause != "manual" {
		t.Fatalf("manual switch counted as automatic: %+v", state)
	}
	// The oldest automatic switch ages out and switching resumes by itself.
	f.advance(failover.Window)
	f.probes("down", "ok")
	if state = f.state(); state.SuspendedByCap || state.SwitchesLastHour != 0 {
		t.Fatalf("cap did not lift: %+v", state)
	}
	if done, _ := f.evaluate(); done == nil {
		t.Fatal("no switch after the cap lifted")
	}
}

// Pause stops automatic switching and nothing else; a manual move to the
// backup is not undone automatically, but a dead backup still fails over.
func TestForwardFailoverPauseAndManualOverride(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	generation := f.generation()
	state, err := f.s.SetForwardFailoverPaused(ctx, f.id, true, domain.AuditEvent{Username: "operator"})
	if err != nil || !state.Paused || state.PausedAt == nil || state.Automatic.Code != failover.HoldPaused || f.generation() != generation || f.forward().Revision != 1 {
		t.Fatalf("pause: %+v %v", state, err)
	}
	f.probes("down", "ok")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldPaused {
		t.Fatalf("switched while paused: %+v %+v", done, d)
	}
	// Manual switching stays available, and is idempotent by operation id.
	id := strings.Repeat("9", 32)
	manual, err := f.s.SwitchForwardTarget(ctx, f.id, "backup", id, domain.AuditEvent{Username: "operator"})
	if err != nil || manual.To != "backup" || manual.Operation.ID != id || manual.TargetHost != failoverBackup {
		t.Fatal(manual, err)
	}
	retry, err := f.s.SwitchForwardTarget(ctx, f.id, "backup", id, domain.AuditEvent{Username: "operator"})
	if err != nil || retry.Operation.ID != id || retry.To != "backup" || f.forward().Revision != 2 {
		t.Fatal("retry switched again", retry, err)
	}
	if _, err = f.s.SwitchForwardTarget(ctx, f.id, "primary", id, domain.AuditEvent{}); !errors.Is(err, ErrNetworkOperationConflict) {
		t.Fatal("operation id reused for another target:", err)
	}
	if _, err = f.s.SwitchForwardTarget(ctx, f.id, "backup", "", domain.AuditEvent{}); !errors.Is(err, ErrFailoverAlreadyActive) {
		t.Fatal(err)
	}
	if _, err = f.s.SwitchForwardTarget(ctx, f.id, "elsewhere", "", domain.AuditEvent{}); !errors.Is(err, ErrForwardFailover) {
		t.Fatal(err)
	}
	if state = f.state(); !state.ManualHold || !state.Paused || state.Active != "backup" || state.ActiveCause != "manual" || state.SwitchesLastHour != 0 {
		t.Fatalf("manual: %+v", state)
	}
	if state, err = f.s.SetForwardFailoverPaused(ctx, f.id, false, domain.AuditEvent{Username: "operator"}); err != nil || state.Paused || state.PausedAt != nil || !state.ManualHold {
		t.Fatalf("resume: %+v %v", state, err)
	}
	// The primary is fine for as long as anyone likes: it is not returned to.
	f.advance(time.Minute)
	f.probes("ok", "ok")
	f.advance(failover.SwitchBackDwell * 2)
	f.probes("ok", "ok")
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldManual {
		t.Fatalf("manual choice undone: %+v %+v", done, d)
	}
	// The backup dies: that is an outage, hold or not.
	f.advance(time.Second)
	f.probes("down", "")
	done, _ := f.evaluate()
	if done == nil || done.To != "primary" || done.Reason != failover.SwitchActiveUnreachable {
		t.Fatalf("no failover from a dead backup: %+v", done)
	}
	if state = f.state(); state.ManualHold {
		t.Fatal("hold kept after returning to the primary")
	}
	audits, _ := f.s.ListAudit(ctx, 50, 0)
	seen := map[string]int{}
	for _, e := range audits {
		seen[e.Action]++
	}
	if seen["forward.failover_pause"] != 1 || seen["forward.failover_resume"] != 1 || seen["forward.switch"] != 2 {
		t.Fatalf("audit: %v", seen)
	}
}

// Failover is accepted only where both targets can be measured and where the
// backup passes what the primary has to pass.
func TestForwardFailoverPreviewRejections(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	rejected := func(name, code, text string, in PortForwardRequest) {
		t.Helper()
		view, err := f.s.PreviewPortForward(ctx, in)
		if err != nil {
			t.Fatal(name, err)
		}
		check, ok := checkOf(view, code)
		if view.Ready || !ok || check.Ready || !strings.Contains(check.Message, text) {
			t.Fatalf("%s: ready=%v %+v", name, view.Ready, view.Checks)
		}
		in.ExpectedImpact = view.Impact.Token
		if _, err = f.s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrNetworkNotReady) {
			t.Fatal(name, "submitted past the preview:", err)
		}
	}
	malformed := func(name, text string, in PortForwardRequest) {
		t.Helper()
		if _, err := f.s.PreviewPortForward(ctx, in); !errors.Is(err, ErrForwardRequest) || !strings.Contains(err.Error(), text) {
			t.Fatal(name, err)
		}
	}
	accepted := f.update(nil)
	if view, err := f.s.PreviewPortForward(ctx, accepted); err != nil || !view.Ready {
		t.Fatal(view.Checks, err)
	} else {
		for _, code := range []string{"failover_agent", "failover_measurable", "failover_backup_target", "failover_backup_engine"} {
			if check, ok := checkOf(view, code); !ok || !check.Ready {
				t.Fatalf("missing check %s: %+v", code, view.Checks)
			}
		}
	}

	rejected("udp only", "failover_measurable", "仅 UDP", f.update(func(in *PortForwardRequest) {
		in.Config.Network, in.Config.MaxTCPConnections, in.Config.MaxUDPSessions, in.Config.UDPIdleSeconds = "udp", 0, 16, 30
	}))
	rejected("domain primary", "failover_measurable", "主目标也须为 IP", f.update(func(in *PortForwardRequest) { in.Config.TargetHost = "target.example.com" }))
	malformed("domain backup", "备用目标须为 IP 地址", f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: "backup.example.com", BackupPort: 443}
	}))
	malformed("backup port", "端口", f.update(func(in *PortForwardRequest) { in.Failover = &ForwardFailoverRequest{BackupHost: failoverBackup} }))
	malformed("half a removal", "同时留空", f.update(func(in *PortForwardRequest) { in.Failover = &ForwardFailoverRequest{BackupPort: 443} }))
	rejected("same as the primary", "failover_backup_target", "不能与主目标相同", f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: failoverPrimary, BackupPort: 443}
	}))
	rejected("private backup without a grant", "failover_backup_target", "备用目标不可用", f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: "10.42.0.9", BackupPort: 443}
	}))
	rejected("backup pointing at the host", "failover_backup_target", "备用目标不可用", f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: "192.0.2.1", BackupPort: 443}
	}))
	// A private backup with its own grant is a target like any other.
	f.diag.ForwardGrants = []networkconfig.ForwardGrant{{ForwardID: f.id, Address: "10.42.0.9", Port: 443}}
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	if view, err := f.s.PreviewPortForward(ctx, f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: "10.42.0.9", BackupPort: 443}
	})); err != nil || !view.Ready {
		t.Fatal("granted private backup:", view.Checks, err)
	}

	// An agent which probes but not the standby, and one which does not probe.
	f.diag.ForwardFailoverVersion = 0
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	rejected("agent without standby probing", "failover_agent", "升级", f.update(nil))
	f.diag.ForwardFailoverVersion, f.diag.ForwardProbeVersion = networkconfig.ForwardFailoverVersion, 0
	writeNetworkDiagnostics(t, f.s, f.server.ID, f.diag)
	rejected("agent without probing", "failover_agent", "升级", f.update(nil))
	// The same old agent still takes edits which have nothing to do with it,
	// and removing the backup target is one of them.
	view, err := f.s.PreviewPortForward(ctx, f.update(func(in *PortForwardRequest) { in.Failover = &ForwardFailoverRequest{} }))
	if _, has := checkOf(view, "failover_agent"); err != nil || !view.Ready || has {
		t.Fatal("removing the backup needs the capability:", view.Checks, err)
	}
	// A disabled forward may keep its backup: stopping must stay possible.
	if view, err = f.s.PreviewPortForward(ctx, f.update(func(in *PortForwardRequest) { in.Enabled = false })); err != nil || !view.Ready {
		t.Fatal("disable:", view.Checks, err)
	}
	// Requests which can never carry failover.
	malformed("activate on an edit to nowhere", "primary 或 backup", f.update(func(in *PortForwardRequest) { in.Activate = "both" }))
	current := f.forward()
	if _, err = f.s.PreviewPortForward(ctx, PortForwardRequest{ID: f.operationID(), Action: "delete", ForwardID: f.id, ExpectedRevision: current.Revision, Failover: &ForwardFailoverRequest{}}); !errors.Is(err, ErrForwardRequest) {
		t.Fatal("delete carrying failover:", err)
	}
}

// A proxied egress cannot be probed from the host, so it cannot fail over.
func TestForwardFailoverRejectsTransportEgress(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	dns := networkconfig.Resolver{Transport: "udp", Address: "203.0.113.53", Port: 53}
	eg := EgressProfileRequest{Action: "create", ID: strings.Repeat("b", 32), ServerID: f.server.ID, Name: "exit", Kind: "ss2022", Enabled: true,
		Credentials: &networkconfig.SOCKS5Credentials{Password: base64.StdEncoding.EncodeToString(make([]byte, 16))}}
	eg.Config, _ = json.Marshal(networkconfig.SS2022{Server: "198.51.100.2", ServerPort: 8388, Method: "2022-blake3-aes-128-gcm", Family: "ipv4", DNS: dns,
		Outer: networkconfig.Direct{Family: "ipv4", DNS: dns}, ConnectTimeoutSeconds: 10})
	profile, err := f.s.RequestEgressProfile(ctx, eg, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.s.PreviewPortForward(ctx, f.update(func(in *PortForwardRequest) {
		in.Config.EgressProfileID, in.Config.EgressRevision = profile.ResourceID, profile.ResourceRevision
	}))
	if err != nil {
		t.Fatal(err)
	}
	if check, ok := checkOf(view, "failover_measurable"); view.Ready || !ok || check.Ready || !strings.Contains(check.Message, "隧道或代理") {
		t.Fatalf("transport egress accepted: %+v", view.Checks)
	}
}

// Forwards owned by an access route have no failover.
func TestForwardFailoverRejectsManagedForwards(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	route := createTestRoute(t, s, accessRouteFixture(t, s))
	state, err := s.ForwardFailoverState(ctx, route.EntryForwardID)
	if err != nil || state.Configured || !state.Managed || !strings.Contains(state.Message, "专线") {
		t.Fatalf("%+v %v", state, err)
	}
	if _, err = s.SwitchForwardTarget(ctx, route.EntryForwardID, "backup", "", domain.AuditEvent{}); !errors.Is(err, ErrRouteOwned) {
		t.Fatal(err)
	}
	if _, err = s.SetForwardFailoverPaused(ctx, route.EntryForwardID, true, domain.AuditEvent{}); !errors.Is(err, ErrRouteOwned) {
		t.Fatal(err)
	}
	f, _ := s.GetPortForward(ctx, route.EntryForwardID)
	config := f.Config
	in := PortForwardRequest{ID: strings.Repeat("c", 32), Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Name: f.Name, Enabled: f.Enabled, Config: &config, Failover: &ForwardFailoverRequest{BackupHost: failoverBackup, BackupPort: 443}}
	if _, err = s.PreviewPortForward(ctx, in); !errors.Is(err, ErrRouteOwned) {
		t.Fatal("a managed forward took a backup target:", err)
	}
	if done, _, err := s.EvaluateForwardFailover(ctx, f.ID); done != nil || err != nil {
		t.Fatal(done, err)
	}
	if _, err = s.ForwardFailoverState(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// Editing the pair: replacing the backup keeps the target in use, removing
// it returns to the primary and forgets pause and hold. The standby is only
// accepted from a forward which has one.
func TestForwardFailoverEditsAndStandbyOwnership(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	if _, err := f.s.SwitchForwardTarget(ctx, f.id, "backup", "", domain.AuditEvent{Username: "operator"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetForwardFailoverPaused(ctx, f.id, true, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	// An unrelated edit keeps the backup and the target in use.
	f.request(f.update(func(in *PortForwardRequest) { in.Name = "renamed" }), true)
	if current := f.forward(); current.Failover == nil || current.Failover.Active != "backup" || current.Name != "renamed" {
		t.Fatalf("edit lost failover: %+v", current.Failover)
	}
	// Another backup address: traffic follows it, still on the backup.
	f.request(f.update(func(in *PortForwardRequest) {
		in.Failover = &ForwardFailoverRequest{BackupHost: "203.0.113.21", BackupPort: 9443}
	}), true)
	if spec := f.desired(); spec.Config.TargetHost != "203.0.113.21" || spec.Config.TargetPort != 9443 || spec.Standby.Host != failoverPrimary {
		t.Fatalf("replaced backup: %+v %+v", spec.Config, spec.Standby)
	}
	// A standby result is stored without history; without a backup it is
	// not accepted at all.
	if out := f.probes("ok", "ok"); out.Stored != 2 {
		t.Fatalf("%+v", out)
	}
	var history int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM forward_probe_history WHERE subject_id=?`, f.id).Scan(&history); err != nil || history != 1 {
		t.Fatal("standby history:", history, err)
	}
	f.request(f.update(func(in *PortForwardRequest) { in.Failover = &ForwardFailoverRequest{} }), true)
	current := f.forward()
	if current.Failover != nil {
		t.Fatalf("backup kept: %+v", current.Failover)
	}
	if spec := f.desired(); spec.Config.TargetHost != failoverPrimary || spec.Standby != nil {
		t.Fatalf("desired without a backup: %+v %+v", spec.Config, spec.Standby)
	}
	state := f.state()
	if state.Configured || state.Paused || state.ManualHold || len(state.Targets) != 0 {
		t.Fatalf("state without a backup: %+v", state)
	}
	var cause, reason string
	if err := f.s.db.QueryRow(`SELECT cause,reason FROM forward_failover_events WHERE forward_id=? ORDER BY id DESC LIMIT 1`, f.id).Scan(&cause, &reason); err != nil || cause != failover.CauseConfig || reason != "backup_removed" {
		t.Fatal(cause, reason, err)
	}
	if out := f.probes("ok", "ok"); out.Stored != 1 || out.Dropped != 1 {
		t.Fatalf("standby of a forward without a backup: %+v", out)
	}
	if _, err := f.s.SwitchForwardTarget(ctx, f.id, "backup", "", domain.AuditEvent{}); !errors.Is(err, ErrFailoverNotConfigured) {
		t.Fatal(err)
	}
	if _, err := f.s.SetForwardFailoverPaused(ctx, f.id, true, domain.AuditEvent{}); !errors.Is(err, ErrFailoverNotConfigured) {
		t.Fatal(err)
	}
	if err := f.s.PruneForwardProbes(ctx); err != nil {
		t.Fatal(err)
	}
	var standby int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM forward_probe_states WHERE subject_kind='forward_standby'`).Scan(&standby); err != nil || standby != 0 {
		t.Fatal("standby state kept after the backup was removed:", standby, err)
	}
	// A disabled forward is not looked at and names no standby.
	f.request(f.update(func(in *PortForwardRequest) {
		in.Failover, in.Enabled = &ForwardFailoverRequest{BackupHost: failoverBackup, BackupPort: 8443}, false
	}), true)
	if ids, err := f.s.FailoverForwards(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	if spec := f.desired(); spec.Standby != nil || !spec.Blocked {
		t.Fatalf("disabled forward names a standby: %+v", spec.Standby)
	}
	f.request(f.update(func(in *PortForwardRequest) { in.Enabled = true }), true)
	if ids, err := f.s.FailoverForwards(ctx); err != nil || len(ids) != 1 || ids[0] != f.id {
		t.Fatal(ids, err)
	}
}

// The upgrade keeps probe states and gives every existing forward no backup.
func TestForwardFailoverMigrationKeepsProbeStates(t *testing.T) {
	s, path := historicalStore(t, 58)
	ctx := context.Background()
	server := domain.Server{Name: "upgraded", PublicHost: "203.0.113.11", Enabled: true}
	if err := s.CreateServer(ctx, &server); err != nil {
		t.Skip("the v58 fixture cannot create a server with current code:", err)
	}
	now := fmtTime(time.Now())
	if _, err := s.db.Exec(`INSERT INTO forward_probe_states(subject_kind,subject_id,server_id,revision,state,since,checked_at) VALUES('forward',7,?,3,'reachable',?,?)`, server.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var state string
	var revision int64
	if err = upgraded.db.QueryRow(`SELECT state,revision FROM forward_probe_states WHERE subject_kind='forward' AND subject_id=7`).Scan(&state, &revision); err != nil || state != "reachable" || revision != 3 {
		t.Fatal("probe state lost in the upgrade:", state, revision, err)
	}
	if _, err = upgraded.db.Exec(`INSERT INTO forward_probe_states(subject_kind,subject_id,server_id,revision,state,since,checked_at) VALUES('forward_standby',7,?,3,'reachable',?,?)`, server.ID, now, now); err != nil {
		t.Fatal("standby subject not accepted after the upgrade:", err)
	}
	problems, err := manifestProblems(upgraded.DB())
	if err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
}

// Quota and failover on one forward. A switch, automatic or manual, keeps the
// limits. While the quota blocks the forward nothing is forwarded or probed:
// the desired state carries no standby, nothing switches by itself, and the
// state says why. Automatic switching continues once the block is lifted.
func TestForwardFailoverWithQuota(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	f.diag.ForwardLimitVersion = networkconfig.ForwardLimitVersion
	f.advance(0)
	limits := domain.ForwardLimits{QuotaBytes: 1000, QuotaBilling: domain.BillingUp, RateUp: 1 << 20, RateDown: 2 << 20}
	f.request(f.update(func(in *PortForwardRequest) { in.Limits = &limits }), true)
	usage := func(up int64) {
		t.Helper()
		if _, err := f.s.db.Exec(`DELETE FROM traffic_daily WHERE subject=? AND subject_id=?`, SubjectForward, f.id); err != nil {
			t.Fatal(err)
		}
		if up > 0 {
			addForwardTraffic(t, f.s, f.id, f.clock, up, 0)
		}
	}
	events := func() int { return len(f.state().Events) }

	// An automatic switch resubmits the forward without naming the limits.
	f.probes("down", "ok")
	if done, _ := f.evaluate(); done == nil || done.To != "backup" {
		t.Fatalf("switch: %+v", done)
	}
	if got := f.forward(); got.Limits != limits || got.Failover.Active != "backup" {
		t.Fatalf("limits after an automatic switch: %+v %+v", got.Limits, got.Failover)
	}
	if spec := f.desired(); spec.Blocked || spec.Limit == nil || spec.Limit.UpBytesPerSecond != 1<<20 || spec.Limit.DownBytesPerSecond != 2<<20 ||
		spec.Config.TargetHost != failoverBackup || spec.Standby == nil || spec.Standby.Host != failoverPrimary || spec.Validate() != nil {
		t.Fatalf("desired after the switch: %+v %+v %+v", spec, spec.Limit, spec.Standby)
	}

	// The primary is back for its whole dwell time, so the return is due.
	f.advance(30 * time.Second)
	f.probes("ok", "ok")
	f.advance(failover.SwitchBackDwell)
	f.probes("ok", "ok")
	if state := f.state(); state.QuotaBlocked || state.Automatic.Code != failover.SwitchPrimaryRecovered {
		t.Fatalf("before the quota: %+v", state.Automatic)
	}

	// The quota is used up first: the forward is blocked, and stays where
	// it is.
	usage(1000)
	before := f.forward()
	spec := f.desired()
	if !spec.Blocked || spec.Standby != nil || spec.Limit != nil || spec.Config.TargetHost != failoverBackup || spec.Validate() != nil {
		t.Fatalf("desired while blocked: %+v %+v %+v", spec, spec.Limit, spec.Standby)
	}
	state := f.state()
	if !state.QuotaBlocked || !state.Enabled || !state.Configured || state.Active != "backup" || state.Automatic.Code != failover.HoldQuotaBlocked || !strings.Contains(state.Automatic.Message, "配额") || state.Automatic.Wanted != "" {
		t.Fatalf("state while blocked: %+v", state)
	}
	if done, d := f.evaluate(); done != nil || d.Code != failover.HoldQuotaBlocked || d.Switch {
		t.Fatalf("switched while blocked: %+v %+v", done, d)
	}
	// A decision taken just before the block does not get through either.
	if _, err := f.s.switchForwardTarget(ctx, before, "primary", "", forwardSwitchMeta{cause: failover.CauseAuto, reason: failover.SwitchPrimaryRecovered}, domain.AuditEvent{}); !errors.Is(err, ErrFailoverSuppressed) {
		t.Fatalf("automatic switch of a blocked forward: %v", err)
	}
	if got := f.forward(); got.Revision != before.Revision || got.Failover.Active != "backup" || events() != 1 {
		t.Fatalf("blocked forward moved: %+v %+v events=%d", got, got.Failover, events())
	}

	// The block is lifted: the pending return happens.
	usage(0)
	if state = f.state(); state.QuotaBlocked || state.Automatic.Code != failover.SwitchPrimaryRecovered {
		t.Fatalf("after the block: %+v", state.Automatic)
	}
	if done, _ := f.evaluate(); done == nil || done.To != "primary" {
		t.Fatalf("return: %+v", done)
	}
	if got := f.forward(); got.Limits != limits || got.Failover.Active != "primary" {
		t.Fatalf("limits after the return: %+v %+v", got.Limits, got.Failover)
	}

	// The operator may still move a blocked forward by hand. It stays blocked,
	// keeps its limits and uses the chosen target once it runs again.
	usage(1000)
	manual, err := f.s.SwitchForwardTarget(ctx, f.id, "backup", "", domain.AuditEvent{Username: "operator"})
	if err != nil || manual.Cause != failover.CauseManual || manual.To != "backup" {
		t.Fatalf("manual switch while blocked: %+v %v", manual, err)
	}
	if got := f.forward(); got.Limits != limits || got.Failover.Active != "backup" {
		t.Fatalf("limits after a manual switch: %+v %+v", got.Limits, got.Failover)
	}
	if spec = f.desired(); !spec.Blocked || spec.Standby != nil || spec.Limit != nil || spec.Config.TargetHost != failoverBackup || spec.Validate() != nil {
		t.Fatalf("desired after a manual switch: %+v %+v", spec, spec.Standby)
	}
	usage(0)
	if spec = f.desired(); spec.Blocked || spec.Limit == nil || spec.Standby == nil || spec.Standby.Host != failoverPrimary || spec.Config.TargetHost != failoverBackup || spec.Validate() != nil {
		t.Fatalf("desired once it runs again: %+v %+v %+v", spec, spec.Limit, spec.Standby)
	}
}

// The agent does not probe a quota-blocked forward, so the last result from
// before the block must not be reported as its present reachability.
func TestReachabilityOfQuotaBlockedForward(t *testing.T) {
	f := newFailoverFixture(t)
	ctx := context.Background()
	f.diag.ForwardLimitVersion = networkconfig.ForwardLimitVersion
	f.advance(0)
	limits := domain.ForwardLimits{QuotaBytes: 1000, QuotaBilling: domain.BillingUp}
	f.request(f.update(func(in *PortForwardRequest) { in.Limits = &limits }), true)
	f.probes("ok", "ok")
	current := func() Reachability {
		t.Helper()
		r, err := f.s.ForwardReachability(ctx, f.id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	listed := func() Reachability {
		t.Helper()
		all, err := f.s.ServerReachability(ctx, f.forward().ServerID)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all.Forwards {
			if r.SubjectID == f.id {
				return r
			}
		}
		t.Fatal("forward missing from the server view")
		return Reachability{}
	}
	if r := current(); r.State != reachability.Reachable {
		t.Fatalf("before the quota: %+v", r)
	}

	addForwardTraffic(t, f.s, f.id, f.clock, 1000, 0)
	views := map[string]Reachability{"single": current(), "server": listed()}
	for _, target := range f.state().Targets {
		views["failover "+target.Role] = target.Reachability
	}
	if len(views) != 4 {
		t.Fatalf("views: %v", views)
	}
	for name, r := range views {
		if r.State != reachability.Unknown || r.Reason != ProbeReasonQuotaBlocked || r.Message == "" || r.LatencyMS != nil {
			t.Fatalf("%s view of a blocked forward: %+v", name, r)
		}
	}
	if _, _, err := f.s.RequestForwardProbe(ctx, f.id, strings.Repeat("a", 32)); !errors.Is(err, ErrProbeUnavailable) {
		t.Fatalf("on-demand probe of a blocked forward: %v", err)
	}

	// Raising the quota unblocks it; the stored result is current again.
	limits.QuotaBytes = 5000
	f.request(f.update(func(in *PortForwardRequest) { in.Limits = &limits }), true)
	f.probes("ok", "ok")
	if r := current(); r.State != reachability.Reachable {
		t.Fatalf("after raising the quota: %+v", r)
	}
}
