// Package reachability derives the reachability state of a probed path from
// individual probe samples and composes hop states into a line state.
//
// It is pure: the agent measures, the store persists, this package decides.
// "已应用" (the agent acknowledged a configuration) is a different fact and is
// never an input here.
package reachability

import "time"

// States of a probed path.
const (
	Unknown     = "unknown"     // nothing recent was measured
	Reachable   = "reachable"   // the latest probes connected
	Degraded    = "degraded"    // failing but not confirmed down, or recovering
	Unreachable = "unreachable" // confirmed by consecutive failures
	Unsupported = "unsupported" // the path cannot be measured truthfully
)

// Sample outcomes, as reported by the agent.
const (
	OK          = "ok"
	Fail        = "fail"
	NotMeasured = "unsupported"
	Skipped     = "skipped"
)

const (
	// FailureThreshold consecutive failures confirm Unreachable, so one lost
	// probe never flaps a healthy path.
	FailureThreshold = 3
	// RecoveryThreshold consecutive successes are needed to leave Unreachable
	// for Reachable; the path is Degraded in between.
	RecoveryThreshold = 2
	// StaleAfter is how long a state stays meaningful without a new sample.
	// It exceeds the agent's longest interval between two probes of a subject.
	StaleAfter = 15 * time.Minute
)

// Status is the derived state of one subject.
type Status struct {
	State  string
	Reason string // sample reason behind a non-reachable state
	// Since is when State was entered.
	Since time.Time
	// CheckedAt is the time of the latest accepted sample.
	CheckedAt time.Time
	// Failures and Successes count the current streak.
	Failures, Successes int
	// FailingSince is the first failure of the current failure streak, kept
	// until the path is Reachable again.
	FailingSince time.Time
	LastOKAt     time.Time
	LatencyUS    int64 // of the latest successful sample
}

// Sample is one probe observation.
type Sample struct {
	Outcome   string
	Reason    string
	At        time.Time
	LatencyUS int64
	// Failures is the consecutive failure count on the agent. The controller
	// only receives the latest result per heartbeat, so the agent's streak
	// may be ahead of the number of samples the controller has seen.
	Failures int
}

// Next applies a sample. changed reports a State transition. A sample which
// is not newer than the status is ignored.
func Next(prev Status, s Sample) (next Status, changed bool) {
	if prev.State == "" {
		prev.State = Unknown
	}
	if !prev.CheckedAt.IsZero() && !s.At.After(prev.CheckedAt) {
		return prev, false
	}
	next = prev
	next.CheckedAt = s.At
	switch s.Outcome {
	case OK:
		next.Successes, next.Failures = prev.Successes+1, 0
		next.LastOKAt, next.LatencyUS = s.At, s.LatencyUS
		next.Reason = ""
		if prev.State == Unreachable && next.Successes < RecoveryThreshold {
			next.State, next.Reason = Degraded, "recovering"
		} else if prev.State == Degraded && prev.Reason == "recovering" && next.Successes < RecoveryThreshold {
			next.State, next.Reason = Degraded, "recovering"
		} else {
			next.State, next.FailingSince = Reachable, time.Time{}
		}
	case Fail:
		next.Failures, next.Successes = max(prev.Failures+1, s.Failures), 0
		next.Reason = s.Reason
		if next.FailingSince.IsZero() {
			next.FailingSince = s.At
		}
		if next.Failures >= FailureThreshold || prev.State == Unreachable || (prev.State == Degraded && prev.Reason == "recovering") {
			next.State = Unreachable
		} else {
			next.State = Degraded
		}
	case NotMeasured:
		next = Status{State: Unsupported, Reason: s.Reason, Since: prev.Since, CheckedAt: s.At, LastOKAt: prev.LastOKAt}
	default:
		next = Status{State: Unknown, Reason: s.Reason, Since: prev.Since, CheckedAt: s.At, LastOKAt: prev.LastOKAt}
	}
	changed = next.State != prev.State
	if changed || next.Since.IsZero() {
		next.Since = s.At
	}
	return next, changed
}

// Fresh reports whether a status still describes the present.
func Fresh(s Status, now time.Time) bool {
	return !s.CheckedAt.IsZero() && now.Sub(s.CheckedAt) <= StaleAfter
}

// rank orders states by how much they decide about a line: a confirmed
// failure wins, a hop which cannot be measured only prevents "reachable".
var rank = map[string]int{Reachable: 0, Unsupported: 1, Unknown: 2, Degraded: 3, Unreachable: 4}

// Compose derives a line state from its hops, in path order. hop is the index
// of the first hop which decides the state, -1 when every hop is Reachable.
// A line without hops is Unknown.
func Compose(hops []string) (state string, hop int) {
	if len(hops) == 0 {
		return Unknown, -1
	}
	state, hop = Reachable, -1
	for i, h := range hops {
		if _, known := rank[h]; !known {
			h = Unknown
		}
		if rank[h] > rank[state] {
			state, hop = h, i
		}
	}
	return state, hop
}
