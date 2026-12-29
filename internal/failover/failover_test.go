package failover

import (
	"testing"
	"time"

	"ctlvps/internal/reachability"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// base is a healthy forward on its primary target with nothing recorded.
func base() Input {
	return Input{Now: t0, Configured: true, Enabled: true, AgentOnline: true, Active: Primary,
		ActiveProbe: Probe{State: reachability.Reachable, Since: t0.Add(-time.Hour)}, StandbyProbe: Probe{State: reachability.Reachable, Since: t0.Add(-time.Hour)}}
}

func probe(state string, age time.Duration) Probe { return Probe{State: state, Since: t0.Add(-age)} }

func TestDecide(t *testing.T) {
	minutes := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	autos := func(ages ...time.Duration) []time.Time {
		var out []time.Time
		for _, age := range ages {
			out = append(out, t0.Add(-age))
		}
		return out
	}
	for _, tc := range []struct {
		name string
		edit func(*Input)
		// want is the target switched to, empty for no switch.
		want      string
		code      string
		wanted    string
		capped    bool
		notBefore time.Time
	}{
		{name: "healthy primary", edit: func(*Input) {}, code: HoldHealthy},
		{name: "degraded is not an outage", edit: func(in *Input) { in.ActiveProbe = probe(reachability.Degraded, time.Minute) }, code: HoldHealthy},
		{name: "confirmed outage fails over", edit: func(in *Input) { in.ActiveProbe = probe(reachability.Unreachable, time.Minute) },
			want: Backup, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},
		{name: "standby not yet measured is not known to be down", edit: func(in *Input) {
			in.ActiveProbe, in.StandbyProbe = probe(reachability.Unreachable, time.Minute), Probe{State: reachability.Unknown}
		}, want: Backup, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},
		{name: "never onto a dead standby", edit: func(in *Input) {
			in.ActiveProbe, in.StandbyProbe = probe(reachability.Unreachable, time.Minute), probe(reachability.Unreachable, time.Minute)
		}, code: HoldStandbyUnreachable},
		{name: "nor onto a failing one", edit: func(in *Input) {
			in.ActiveProbe, in.StandbyProbe = probe(reachability.Unreachable, time.Minute), probe(reachability.Degraded, time.Second)
		}, code: HoldStandbyUnconfirmed},
		{name: "nor onto one which cannot be measured", edit: func(in *Input) {
			in.ActiveProbe, in.StandbyProbe = probe(reachability.Unreachable, time.Minute), Probe{State: reachability.Unsupported}
		}, code: HoldStandbyUnmeasured},
		// Stale results, results of another revision and an unsupported path
		// all reach Decide as unknown or unsupported: never an outage.
		{name: "stale active", edit: func(in *Input) { in.ActiveProbe = Probe{State: reachability.Unknown} }, code: HoldActiveUnmeasured},
		{name: "unsupported active", edit: func(in *Input) { in.ActiveProbe = Probe{State: reachability.Unsupported} }, code: HoldActiveUnmeasured},
		{name: "agent offline", edit: func(in *Input) {
			in.AgentOnline, in.ActiveProbe = false, probe(reachability.Unreachable, time.Minute)
		}, code: HoldAgentOffline},
		{name: "paused", edit: func(in *Input) {
			in.Paused, in.ActiveProbe = true, probe(reachability.Unreachable, time.Minute)
		}, code: HoldPaused},
		{name: "disabled", edit: func(in *Input) {
			in.Enabled, in.ActiveProbe = false, probe(reachability.Unreachable, time.Minute)
		}, code: HoldDisabled},
		{name: "blocked by its quota", edit: func(in *Input) {
			in.QuotaBlocked, in.ActiveProbe = true, probe(reachability.Unreachable, time.Minute)
		}, code: HoldQuotaBlocked},
		{name: "blocked by its quota on the backup", edit: func(in *Input) {
			in.QuotaBlocked, in.Active, in.StandbyProbe = true, Backup, probe(reachability.Reachable, time.Hour)
		}, code: HoldQuotaBlocked},
		{name: "no backup", edit: func(in *Input) {
			in.Configured, in.ActiveProbe = false, probe(reachability.Unreachable, time.Minute)
		}, code: HoldNotConfigured},

		{name: "back to the primary after the dwell", edit: func(in *Input) {
			in.Active, in.StandbyProbe, in.LastSwitchAt = Backup, probe(reachability.Reachable, SwitchBackDwell), t0.Add(-minutes(30))
		}, want: Primary, code: SwitchPrimaryRecovered, wanted: SwitchPrimaryRecovered},
		{name: "not before the dwell", edit: func(in *Input) {
			in.Active, in.StandbyProbe, in.LastSwitchAt = Backup, probe(reachability.Reachable, SwitchBackDwell-time.Second), t0.Add(-minutes(30))
		}, code: HoldDwell, notBefore: t0.Add(time.Second)},
		{name: "primary recovering is not confirmed", edit: func(in *Input) {
			in.Active, in.StandbyProbe = Backup, probe(reachability.Degraded, minutes(10))
		}, code: HoldPrimaryUnconfirmed},
		{name: "primary unmeasured is not confirmed", edit: func(in *Input) {
			in.Active, in.StandbyProbe = Backup, Probe{State: reachability.Unknown}
		}, code: HoldPrimaryUnconfirmed},
		{name: "backup fails, primary not known down", edit: func(in *Input) {
			in.Active, in.ActiveProbe, in.StandbyProbe = Backup, probe(reachability.Unreachable, time.Minute), probe(reachability.Reachable, time.Second)
			in.LastSwitchAt = t0.Add(-minutes(30))
		}, want: Primary, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},

		{name: "manual move to the backup is not undone", edit: func(in *Input) {
			in.Active, in.ManualHold, in.StandbyProbe = Backup, true, probe(reachability.Reachable, time.Hour)
		}, code: HoldManual},
		{name: "but a dead backup still fails over", edit: func(in *Input) {
			in.Active, in.ManualHold, in.ActiveProbe = Backup, true, probe(reachability.Unreachable, time.Minute)
		}, want: Primary, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},

		{name: "minimum interval", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Minute), t0.Add(-MinSwitchInterval+time.Second)
		}, code: HoldMinInterval, wanted: SwitchActiveUnreachable, notBefore: t0.Add(time.Second)},
		{name: "interval over", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Minute), t0.Add(-MinSwitchInterval)
		}, want: Backup, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},
		{name: "interval also after a manual switch", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Second), t0.Add(-time.Minute)
		}, code: HoldMinInterval, wanted: SwitchActiveUnreachable, notBefore: t0.Add(MinSwitchInterval - time.Minute)},
		{name: "a switch stamped in the future waits", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Minute), t0.Add(time.Minute)
		}, code: HoldMinInterval, wanted: SwitchActiveUnreachable, notBefore: t0.Add(time.Minute + MinSwitchInterval)},

		{name: "hourly cap", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Minute), t0.Add(-minutes(5))
			in.AutoSwitches = autos(minutes(5), minutes(20), minutes(35), minutes(50))
		}, code: HoldHourlyCap, wanted: SwitchActiveUnreachable, capped: true, notBefore: t0.Add(minutes(10))},
		{name: "cap counts the sliding hour only", edit: func(in *Input) {
			in.ActiveProbe, in.LastSwitchAt = probe(reachability.Unreachable, time.Minute), t0.Add(-minutes(5))
			in.AutoSwitches = autos(minutes(5), minutes(20), minutes(35), minutes(60))
		}, want: Backup, code: SwitchActiveUnreachable, wanted: SwitchActiveUnreachable},
		{name: "cap is reported while healthy", edit: func(in *Input) {
			in.AutoSwitches = autos(minutes(5), minutes(20), minutes(35), minutes(50))
		}, code: HoldHealthy, capped: true},
		{name: "cap also holds the return", edit: func(in *Input) {
			in.Active, in.StandbyProbe, in.LastSwitchAt = Backup, probe(reachability.Reachable, minutes(10)), t0.Add(-minutes(10))
			in.AutoSwitches = autos(minutes(10), minutes(20), minutes(35), minutes(50))
		}, code: HoldHourlyCap, wanted: SwitchPrimaryRecovered, capped: true, notBefore: t0.Add(minutes(10))},
	} {
		in := base()
		tc.edit(&in)
		got := Decide(in)
		if got.Switch != (tc.want != "") || got.To != tc.want || got.Code != tc.code || got.Wanted != tc.wanted || got.SuspendedByCap != tc.capped || !got.NotBefore.Equal(tc.notBefore) {
			t.Errorf("%s: %+v", tc.name, got)
		}
		// Pure: the same state gives the same answer, as after a restart.
		if again := Decide(in); again != got {
			t.Errorf("%s: not repeatable: %+v then %+v", tc.name, got, again)
		}
	}
}

// apply is what carrying a switch out does to the persisted state: the
// target changes, the switch is recorded, and both targets are unmeasured
// for the new revision.
func apply(in Input, d Decision) Input {
	in.Active, in.LastSwitchAt = d.To, in.Now
	in.AutoSwitches = append(append([]time.Time(nil), in.AutoSwitches...), in.Now)
	in.ActiveProbe, in.StandbyProbe = Probe{State: reachability.Unknown}, Probe{State: reachability.Unknown}
	return in
}

// A decision carried out is not made again: neither by a second evaluation
// of the new state, nor by a controller which restarts in between.
func TestSwitchIsNotRepeated(t *testing.T) {
	in := base()
	in.ActiveProbe = probe(reachability.Unreachable, time.Minute)
	first := Decide(in)
	if !first.Switch || first.To != Backup {
		t.Fatalf("%+v", first)
	}
	after := apply(in, first)
	for i := 0; i < 3; i++ {
		if d := Decide(after); d.Switch {
			t.Fatalf("switched again from the state the switch produced: %+v", d)
		}
	}
	// The new active target is confirmed down before the interval is over.
	after.ActiveProbe, after.StandbyProbe = Probe{State: reachability.Unreachable, Since: after.Now}, Probe{State: reachability.Reachable, Since: after.Now}
	after.Now = after.Now.Add(time.Minute)
	if d := Decide(after); d.Switch || d.Code != HoldMinInterval {
		t.Fatalf("thrashed inside the interval: %+v", d)
	}
}

// Two targets which are never up at the same time: the forward follows them
// no faster than the interval, and stops at the cap.
func TestFlappingPairIsBounded(t *testing.T) {
	in := base()
	switches := 0
	var times []time.Time
	for step := 0; step < 240; step++ { // two hours in 30 s steps
		in.Now = t0.Add(time.Duration(step) * 30 * time.Second)
		// Whatever is in use is down, the other one looks fine.
		in.ActiveProbe = Probe{State: reachability.Unreachable, Since: in.Now.Add(-time.Minute)}
		in.StandbyProbe = Probe{State: reachability.Reachable, Since: in.Now.Add(-time.Minute)}
		d := Decide(in)
		if !d.Switch {
			continue
		}
		if len(times) > 0 && in.Now.Sub(times[len(times)-1]) < MinSwitchInterval {
			t.Fatalf("two switches %s apart", in.Now.Sub(times[len(times)-1]))
		}
		times = append(times, in.Now)
		switches++
		now := in.Now
		in = apply(in, d)
		in.Now = now
	}
	for i := range times {
		inHour := 0
		for _, other := range times[i:] {
			if other.Sub(times[i]) < Window {
				inHour++
			}
		}
		if inHour > MaxSwitchesPerHour {
			t.Fatalf("%d switches within an hour", inHour)
		}
	}
	if switches != 2*MaxSwitchesPerHour {
		t.Fatalf("%d switches in two hours, want the cap of each hour", switches)
	}
}

func TestOther(t *testing.T) {
	if Other(Primary) != Backup || Other(Backup) != Primary || Other("") != Backup || !Valid(Primary) || !Valid(Backup) || Valid("") || Valid("both") {
		t.Fatal("targets")
	}
}
