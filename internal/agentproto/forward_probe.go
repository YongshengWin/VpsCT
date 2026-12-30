package agentproto

import (
	"errors"
	"time"

	"ctlvps/internal/networkconfig"
)

// ForwardProbeVersion is the reachability report contract. An agent declares
// it in heartbeat diagnostics and the controller answers with the same number
// in HeartbeatResponse; neither side ever requires it for config delivery.
const ForwardProbeVersion = 1

// Budgets of one heartbeat. Results are deltas since the last accepted
// heartbeat, so a full report only follows a restart or a long outage.
const (
	MaxProbeResults  = 384
	MaxProbeRequests = 16
)

// Probe subjects. A forward is probed at its own fixed target. A node is
// probed at the endpoint of its TCP tunnel egress, which is how one hop of a
// managed transit is observed.
//
// A forward with failover has a second subject, its standby target, reported
// under the same forward id. Only an agent with the forward_failover
// capability reports it, and only a controller which sent a standby gets it.
const (
	ProbeForward        = "forward"
	ProbeNode           = "node"
	ProbeForwardStandby = "forward_standby"
)

// Probe outcomes. Only ok and fail were measured by a TCP connect.
const (
	ProbeOK          = "ok"
	ProbeFail        = "fail"
	ProbeUnsupported = "unsupported" // the agent cannot measure this path truthfully
	ProbeSkipped     = "skipped"     // nothing was dialled, see Reason
)

// probeReasons is the closed vocabulary of ProbeResult.Reason per status.
// The controller owns the operator-facing wording.
var probeReasons = map[string]map[string]bool{
	ProbeOK:          {"": true},
	ProbeFail:        {"refused": true, "timeout": true, "unreachable": true, "bind": true, "error": true},
	ProbeUnsupported: {"udp_only": true, "tunnel_egress": true, "budget": true, "platform": true, "standby_target": true},
	ProbeSkipped:     {"not_applied": true, "unknown_subject": true},
}

// ProbeResult is one observation. No payload is ever sent to the target: the
// latency is the duration of the TCP handshake from the probing server.
type ProbeResult struct {
	Kind      string    `json:"kind,omitempty"` // empty means forward
	ID        int64     `json:"id"`
	Revision  int64     `json:"rev,omitempty"` // forward revision the probed target belongs to
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	LatencyUS int64     `json:"latency_us,omitempty"`
	Failures  int       `json:"failures,omitempty"` // consecutive failed probes on the agent
	At        time.Time `json:"at"`
	Request   string    `json:"request,omitempty"` // on-demand request this result answers
}

// Subject returns the normalized subject kind.
func (p ProbeResult) Subject() string {
	if p.Kind == "" {
		return ProbeForward
	}
	return p.Kind
}

func (p ProbeResult) Validate() error {
	kind := p.Subject()
	if kind != ProbeForward && kind != ProbeNode && kind != ProbeForwardStandby {
		return errors.New("探测对象类型无效")
	}
	if p.ID < 1 || p.ID > 1<<53-1 || p.Revision < 0 || p.Revision > 1<<53-1 {
		return errors.New("探测对象编号无效")
	}
	if kind == ProbeForward || kind == ProbeForwardStandby {
		if _, err := (ResourceIdentity{Kind: "forward", ID: p.ID}).Mark(); err != nil {
			return err
		}
	}
	if reasons, ok := probeReasons[p.Status]; !ok || !reasons[p.Reason] {
		return errors.New("探测结果状态或原因无效")
	}
	if p.LatencyUS < 0 || p.LatencyUS > int64(time.Minute/time.Microsecond) || (p.Status != ProbeOK && p.LatencyUS != 0) {
		return errors.New("探测时延无效")
	}
	if p.Failures < 0 || p.Failures > 1<<20 || (p.Status == ProbeFail) != (p.Failures > 0) {
		return errors.New("探测连续失败次数无效")
	}
	if p.At.IsZero() {
		return errors.New("探测时间无效")
	}
	if p.Request != "" && !networkconfig.ValidIdentity(p.Request) {
		return errors.New("探测请求编号无效")
	}
	return nil
}

// ValidateProbeResults bounds one heartbeat. A subject appears at most once:
// the agent reports the latest observation, not a log.
func ValidateProbeResults(results []ProbeResult) error {
	if len(results) > MaxProbeResults {
		return errors.New("探测结果超出预算")
	}
	type subject struct {
		kind string
		id   int64
	}
	seen := map[subject]bool{}
	for _, p := range results {
		if err := p.Validate(); err != nil {
			return err
		}
		key := subject{p.Subject(), p.ID}
		if seen[key] {
			return errors.New("探测结果重复")
		}
		seen[key] = true
	}
	return nil
}

// ProbeRequest asks for one immediate probe of a subject the agent already
// probes. It carries no address: the agent only ever dials its own applied
// configuration.
type ProbeRequest struct {
	ID      string `json:"id"`
	Kind    string `json:"kind,omitempty"`
	Subject int64  `json:"subject"`
}

func (r ProbeRequest) Validate() error {
	if !networkconfig.ValidIdentity(r.ID) || r.Subject < 1 || (r.Kind != "" && r.Kind != ProbeForward && r.Kind != ProbeNode) {
		return errors.New("探测请求无效")
	}
	return nil
}

// AcceptProbeResults keeps the results a controller can use and counts the
// rest. A heartbeat is never refused because of its probe section: an agent
// of another version may report something this controller does not know.
func AcceptProbeResults(results []ProbeResult) (accepted []ProbeResult, rejected int) {
	type subject struct {
		kind string
		id   int64
	}
	seen := map[subject]bool{}
	for _, p := range results {
		key := subject{p.Subject(), p.ID}
		if len(accepted) >= MaxProbeResults || p.Validate() != nil || seen[key] {
			rejected++
			continue
		}
		seen[key] = true
		accepted = append(accepted, p)
	}
	return accepted, rejected
}
