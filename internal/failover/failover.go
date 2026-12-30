// Package failover decides when a fixed forward with a backup target moves
// between its two targets.
//
// It is pure. The agent measures both targets, the store keeps what was
// measured and what was switched, and Decide turns that persisted state into
// at most one action. Nothing is remembered between calls, so the answer is
// the same before and after a controller restart, and calling it twice for
// the same state switches at most once: a switch changes the state it reads.
package failover

import (
	"time"

	"ctlvps/internal/reachability"
)

// The limits of automatic switching. They are constants, not settings: a
// flapping pair of targets must not be able to keep reloading a server, and
// the bound has to hold whatever an operator typed somewhere.
const (
	// MinSwitchInterval is the shortest time between two switches of one
	// forward when the second one is automatic. It exceeds the time an agent
	// needs to confirm the state of both targets after a switch (first probe
	// within 15 s, then two retries 15 s apart), so the decision after a
	// switch is made on measurements of the new arrangement.
	MinSwitchInterval = 3 * time.Minute
	// SwitchBackDwell is how long the primary target has to be continuously
	// reachable, as the standby, before the forward returns to it.
	SwitchBackDwell = 5 * time.Minute
	// MaxSwitchesPerHour caps automatic switches of one forward in any
	// sliding hour. At the cap automatic switching is suspended until the
	// oldest of them is an hour old; manual switching stays available.
	MaxSwitchesPerHour = 4
	// Window is the period MaxSwitchesPerHour counts over.
	Window = time.Hour
)

// Targets of a forward.
const (
	Primary = "primary"
	Backup  = "backup"
)

// Causes of a switch.
const (
	CauseAuto   = "auto"
	CauseManual = "manual"
	// CauseConfig: the backup target was removed while it was in use.
	CauseConfig = "config"
)

// Codes of a decision. The Switch* codes are the reason an automatic switch
// is made and are stored with it; the Hold* codes say why none is made now.
const (
	SwitchActiveUnreachable = "active_unreachable"
	SwitchPrimaryRecovered  = "primary_recovered"

	HoldNotConfigured = "not_configured"
	HoldDisabled      = "disabled"
	// HoldQuotaBlocked: the forward is blocked because its traffic quota is
	// used up. It passes nothing and is not probed, so there is nothing to
	// decide on until it runs again.
	HoldQuotaBlocked       = "quota_blocked"
	HoldPaused             = "paused"
	HoldAgentOffline       = "agent_offline"
	HoldHealthy            = "healthy"
	HoldActiveUnmeasured   = "active_unmeasured"
	HoldStandbyUnreachable = "standby_unreachable"
	HoldStandbyUnconfirmed = "standby_unconfirmed"
	HoldStandbyUnmeasured  = "standby_unmeasurable"
	HoldManual             = "manual_hold"
	HoldPrimaryUnconfirmed = "primary_unconfirmed"
	HoldDwell              = "dwell"
	HoldMinInterval        = "min_interval"
	HoldHourlyCap          = "hourly_cap"
)

// Probe is the effective reachability of one target: what the store reports
// after it has discarded results of another revision and stale ones. A target
// without a current measurement is reachability.Unknown.
type Probe struct {
	State string
	// Since is when State was entered.
	Since time.Time
}

// Input is everything a decision depends on. All of it is read from the
// database at the moment of the decision.
type Input struct {
	Now time.Time
	// Configured: the forward has a backup target. Enabled: it is enabled
	// and not being retired.
	Configured, Enabled bool
	// QuotaBlocked: enabled, but blocked by its used-up traffic quota.
	QuotaBlocked bool
	// Paused: the operator paused automatic switching.
	Paused bool
	// ManualHold: the operator moved the forward to the backup by hand. The
	// automatic return to the primary is off until they move it back; a
	// failure of the backup still fails over.
	ManualHold bool
	// AgentOnline: the forwarding server's agent reported recently. Without
	// it nothing measured is current and nothing could be applied.
	AgentOnline bool
	// Active is the target in use.
	Active string
	// ActiveProbe and StandbyProbe are the two targets as measured for the
	// forward's current revision.
	ActiveProbe, StandbyProbe Probe
	// LastSwitchAt is the latest switch of any cause; zero when there was none.
	LastSwitchAt time.Time
	// AutoSwitches are the times of the automatic switches within Window.
	AutoSwitches []time.Time
}

// Decision is the outcome for one forward.
type Decision struct {
	// Switch: move the forward to To now. Code then is a Switch* code.
	Switch bool
	To     string
	// Code says why: a Switch* code, or the Hold* code of what prevents an
	// automatic switch at the moment.
	Code string
	// Wanted is the Switch* code of the switch the limits are holding back;
	// empty when no switch is called for.
	Wanted string
	// SuspendedByCap: the hourly cap is reached, whether or not a switch is
	// wanted right now.
	SuspendedByCap bool
	// NotBefore is when a decision held by a limit or by the dwell time can
	// first change; zero when it does not depend on time alone.
	NotBefore time.Time
}

// Other returns the other target.
func Other(target string) string {
	if target == Backup {
		return Primary
	}
	return Backup
}

// Valid reports whether target names a target.
func Valid(target string) bool { return target == Primary || target == Backup }

// Decide returns the action for one forward.
func Decide(in Input) Decision {
	var d Decision
	recent := 0
	var oldest time.Time
	for _, at := range in.AutoSwitches {
		if at.After(in.Now) || in.Now.Sub(at) >= Window {
			continue
		}
		recent++
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	d.SuspendedByCap = recent >= MaxSwitchesPerHour
	hold := func(code string) Decision {
		d.Code = code
		return d
	}
	switch {
	case !in.Configured:
		return hold(HoldNotConfigured)
	case !in.Enabled:
		return hold(HoldDisabled)
	case in.QuotaBlocked:
		return hold(HoldQuotaBlocked)
	case in.Paused:
		return hold(HoldPaused)
	case !in.AgentOnline:
		return hold(HoldAgentOffline)
	}
	active := in.Active
	if !Valid(active) {
		active = Primary
	}
	var wanted string
	switch {
	case in.ActiveProbe.State == reachability.Unreachable:
		// Fail over, unless the other target is known to be no better. A
		// standby which is failing or only just answering again is not
		// switched onto: it would be a second outage a moment later.
		switch in.StandbyProbe.State {
		case reachability.Unreachable:
			return hold(HoldStandbyUnreachable)
		case reachability.Degraded:
			return hold(HoldStandbyUnconfirmed)
		case reachability.Unsupported:
			return hold(HoldStandbyUnmeasured)
		}
		wanted = SwitchActiveUnreachable
	case active == Backup:
		// Return to the primary once it has stayed reachable long enough.
		switch {
		case in.ManualHold:
			return hold(HoldManual)
		case in.StandbyProbe.State != reachability.Reachable || in.StandbyProbe.Since.IsZero():
			return hold(HoldPrimaryUnconfirmed)
		}
		if ready := in.StandbyProbe.Since.Add(SwitchBackDwell); in.Now.Before(ready) {
			d.NotBefore = ready
			return hold(HoldDwell)
		}
		wanted = SwitchPrimaryRecovered
	case in.ActiveProbe.State == reachability.Reachable || in.ActiveProbe.State == reachability.Degraded:
		return hold(HoldHealthy)
	default:
		return hold(HoldActiveUnmeasured)
	}
	d.Wanted = wanted
	if !in.LastSwitchAt.IsZero() && !in.LastSwitchAt.After(in.Now) {
		if ready := in.LastSwitchAt.Add(MinSwitchInterval); in.Now.Before(ready) {
			d.NotBefore = ready
			return hold(HoldMinInterval)
		}
	} else if in.LastSwitchAt.After(in.Now) {
		// A switch stamped in the future means the clock went backwards;
		// wait for it rather than switch on an unknown interval.
		d.NotBefore = in.LastSwitchAt.Add(MinSwitchInterval)
		return hold(HoldMinInterval)
	}
	if d.SuspendedByCap {
		d.NotBefore = oldest.Add(Window)
		return hold(HoldHourlyCap)
	}
	d.Switch, d.To, d.Code = true, Other(active), wanted
	return d
}
