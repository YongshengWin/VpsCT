package reachability

import (
	"testing"
	"time"
)

func TestHysteresisNeedsConsecutiveFailuresAndSuccesses(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tick := func() time.Time { at = at.Add(time.Minute); return at }
	var s Status
	step := func(outcome string, wantState string, wantChanged bool) {
		t.Helper()
		var changed bool
		s, changed = Next(s, Sample{Outcome: outcome, Reason: map[string]string{Fail: "timeout"}[outcome], At: tick(), LatencyUS: 1500})
		if s.State != wantState || changed != wantChanged {
			t.Fatalf("after %s: state=%s changed=%v, want %s %v (%+v)", outcome, s.State, changed, wantState, wantChanged, s)
		}
	}
	step(OK, Reachable, true)
	reachableSince := s.Since
	step(OK, Reachable, false)
	if s.Since != reachableSince || s.LatencyUS != 1500 || s.Successes != 2 {
		t.Fatalf("steady state moved: %+v", s)
	}
	// One lost probe never reports the path as down.
	step(Fail, Degraded, true)
	firstFailure := s.CheckedAt
	step(OK, Reachable, true)
	if !s.FailingSince.IsZero() || s.Failures != 0 {
		t.Fatalf("recovery kept the failure streak: %+v", s)
	}
	step(Fail, Degraded, true)
	firstFailure = s.CheckedAt
	step(Fail, Degraded, false)
	step(Fail, Unreachable, true)
	if s.Failures != 3 || s.FailingSince != firstFailure || s.Reason != "timeout" || s.Since != s.CheckedAt {
		t.Fatalf("confirmed failure: %+v", s)
	}
	down := s.Since
	step(Fail, Unreachable, false)
	if s.Since != down || s.Failures != 4 {
		t.Fatalf("unreachable streak: %+v", s)
	}
	// One success is not a recovery, and a relapse returns without a new streak.
	step(OK, Degraded, true)
	if s.Reason != "recovering" || s.FailingSince != firstFailure {
		t.Fatalf("recovering: %+v", s)
	}
	step(Fail, Unreachable, true)
	if s.FailingSince != firstFailure {
		t.Fatalf("relapse restarted the outage: %+v", s)
	}
	step(OK, Degraded, true)
	step(OK, Reachable, true)
	if !s.FailingSince.IsZero() || s.Reason != "" {
		t.Fatalf("recovered: %+v", s)
	}
}

func TestAgentStreakStaleSamplesAndUnmeasuredOutcomes(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// The controller saw one sample, the agent already counted three.
	s, changed := Next(Status{}, Sample{Outcome: Fail, Reason: "refused", At: at, Failures: 3})
	if !changed || s.State != Unreachable || s.Failures != 3 || s.FailingSince != at {
		t.Fatalf("agent streak ignored: %+v", s)
	}
	// An agent restart resets its own streak; the outage continues.
	s, changed = Next(s, Sample{Outcome: Fail, Reason: "refused", At: at.Add(time.Minute), Failures: 1})
	if changed || s.State != Unreachable || s.Failures != 4 {
		t.Fatalf("restart ended the outage: %+v", s)
	}
	for _, old := range []time.Time{at, at.Add(time.Minute)} {
		if again, changed := Next(s, Sample{Outcome: OK, At: old}); changed || again != s {
			t.Fatal("a replayed sample changed the state")
		}
	}
	u, changed := Next(s, Sample{Outcome: NotMeasured, Reason: "udp_only", At: at.Add(2 * time.Minute)})
	if !changed || u.State != Unsupported || u.Reason != "udp_only" || u.Failures != 0 || !u.FailingSince.IsZero() {
		t.Fatalf("unsupported: %+v", u)
	}
	k, changed := Next(u, Sample{Outcome: Skipped, Reason: "not_applied", At: at.Add(3 * time.Minute)})
	if !changed || k.State != Unknown || k.Reason != "not_applied" {
		t.Fatalf("skipped: %+v", k)
	}
	if !Fresh(k, at.Add(3*time.Minute+StaleAfter)) || Fresh(k, at.Add(4*time.Minute+StaleAfter)) || Fresh(Status{}, at) {
		t.Fatal("freshness window")
	}
}

func TestComposeNamesTheDecidingHop(t *testing.T) {
	for _, tc := range []struct {
		hops  []string
		state string
		hop   int
	}{
		{nil, Unknown, -1},
		{[]string{Reachable}, Reachable, -1},
		{[]string{Reachable, Reachable}, Reachable, -1},
		{[]string{Reachable, Unreachable}, Unreachable, 1},
		{[]string{Unreachable, Unreachable}, Unreachable, 0},
		{[]string{Degraded, Unreachable}, Unreachable, 1},
		{[]string{Reachable, Degraded}, Degraded, 1},
		{[]string{Unknown, Degraded}, Degraded, 1},
		{[]string{Reachable, Unknown}, Unknown, 1},
		{[]string{Unsupported, Unknown}, Unknown, 1},
		{[]string{Unsupported, Reachable}, Unsupported, 0},
		{[]string{Unsupported, Unsupported}, Unsupported, 0},
		{[]string{Reachable, "bogus"}, Unknown, 1},
	} {
		if state, hop := Compose(tc.hops); state != tc.state || hop != tc.hop {
			t.Fatalf("%v: got %s/%d, want %s/%d", tc.hops, state, hop, tc.state, tc.hop)
		}
	}
}
