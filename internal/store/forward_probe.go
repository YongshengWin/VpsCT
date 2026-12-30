package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/reachability"
)

// Reachability of fixed forwards and of the hops of lines built from them.
//
// The agent measures a TCP handshake from the forwarding server to the
// forward's own target and reports it in its heartbeat. This file stores the
// latest derived state per subject and a downsampled history. Nothing here is
// read by internal/desired: a probe result cannot change what an agent is
// told to apply.

const (
	// ProbeBucket is the resolution of the stored history.
	ProbeBucket = 10 * time.Minute
	// ProbeHistoryRetention bounds the history: at most 288 rows per subject.
	ProbeHistoryRetention = 48 * time.Hour
	// ProbeRequestTTL is how long an on-demand probe waits for its agent. It
	// covers two heartbeats at the longest poll interval.
	ProbeRequestTTL = 11 * time.Minute
	// ProbeRequestRetention keeps finished on-demand probes pollable.
	ProbeRequestRetention = 24 * time.Hour
	// FailoverEventRetention keeps the record of switches. It is far longer
	// than the hour the switch cap looks back over.
	FailoverEventRetention = 30 * 24 * time.Hour
	// probeSparkline is the window of the series embedded in list views.
	probeSparkline = 6 * time.Hour
)

// Unknown-state reasons derived by the controller; the others are the agent's
// (agentproto.ProbeResult.Reason).
const (
	ProbeReasonDisabled     = "disabled"
	ProbeReasonRetired      = "retired"
	ProbeReasonAgentUpgrade = "agent_upgrade_required"
	ProbeReasonAgentOffline = "agent_offline"
	ProbeReasonPending      = "pending"
	ProbeReasonStale        = "stale"
	ProbeReasonQuotaBlocked = "quota_blocked"
	ProbeReasonNotApplied   = "not_applied"
	ProbeReasonWireGuard    = "wireguard_udp"
)

var (
	// ErrProbeUnavailable: the subject cannot be probed on demand right now.
	// The wrapped text says why.
	ErrProbeUnavailable = errors.New("当前无法发起探测")
	// ErrProbeAgentUpgrade: the server's agent does not implement probing.
	ErrProbeAgentUpgrade = errors.New("此服务器的 agent 不支持连通性探测，请先升级 agent")
	// ErrProbeBusy: too many on-demand probes are waiting for this server.
	ErrProbeBusy = errors.New("此服务器等待中的即时探测过多，请稍后重试")
	// ErrProbeRequestConflict: the request id belongs to another subject.
	ErrProbeRequestConflict = errors.New("探测请求编号已用于其他对象")
)

// Reachability is the derived state of one probed subject.
type Reachability struct {
	SubjectKind string `json:"subject_kind"` // forward | node
	SubjectID   int64  `json:"subject_id"`
	ServerID    int64  `json:"server_id"`
	// State is unknown, reachable, degraded, unreachable or unsupported. It
	// is independent of whether the configuration is applied.
	State string `json:"state"`
	// Reason is a stable code; Message explains it to an operator.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message"`
	// Method names what was measured. Only "tcp_connect" exists.
	Method string `json:"method"`
	// Since is when State was entered; CheckedAt the latest probe.
	Since     *time.Time `json:"since,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// LatencyMS is the TCP handshake time of the latest successful probe.
	LatencyMS           *float64   `json:"latency_ms,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	FailingSince        *time.Time `json:"failing_since,omitempty"`
	LastOKAt            *time.Time `json:"last_ok_at,omitempty"`
	// Revision is the forward revision the state was measured for.
	Revision int64 `json:"revision,omitempty"`
	// Recent is a short series for a sparkline; only list views fill it.
	Recent []ProbePoint `json:"recent,omitempty"`
}

// ProbePoint is one history bucket.
type ProbePoint struct {
	Bucket time.Time `json:"bucket"`
	OK     int       `json:"ok"`
	Fail   int       `json:"fail"`
	// Latencies of the successful probes in the bucket; absent without one.
	LatencyMS    *float64 `json:"latency_ms,omitempty"`
	LatencyMinMS *float64 `json:"latency_min_ms,omitempty"`
	LatencyMaxMS *float64 `json:"latency_max_ms,omitempty"`
}

// ProbeHistory is the stored series of one subject, oldest first.
type ProbeHistory struct {
	SubjectKind   string       `json:"subject_kind"`
	SubjectID     int64        `json:"subject_id"`
	BucketSeconds int          `json:"bucket_seconds"`
	Hours         int          `json:"hours"`
	Points        []ProbePoint `json:"points"`
}

// LineHop is one measured segment of a line.
type LineHop struct {
	Index int `json:"index"`
	// Label names the segment for operators, e.g. "入口 → 中转".
	Label     string `json:"label"`
	ForwardID int64  `json:"forward_id,omitempty"`
	NodeID    int64  `json:"node_id,omitempty"`
	Reachability
}

// LineReachability composes the hops of an access route or managed transit.
type LineReachability struct {
	Kind    string `json:"kind"` // access_route | transit
	ID      string `json:"id"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message"`
	// DecidingHop is the index of the first hop which keeps the line from
	// being reachable; absent when every hop is reachable.
	DecidingHop *int `json:"deciding_hop,omitempty"`
	// LatencyMS adds the hops' handshake times when all of them are
	// reachable. It is not an end-to-end measurement.
	LatencyMS *float64  `json:"latency_ms,omitempty"`
	Hops      []LineHop `json:"hops"`
}

// ServerReachability is everything measured for one server in one read.
type ServerReachability struct {
	ServerID int64 `json:"server_id"`
	// AgentSupported is false while the server's agent reports no probes.
	AgentSupported bool               `json:"agent_supported"`
	Forwards       []Reachability     `json:"forwards"`
	Routes         []LineReachability `json:"routes"`
	Transits       []LineReachability `json:"transits"`
}

// ProbeTransition is a change of a subject's stored state.
type ProbeTransition struct {
	SubjectKind string
	SubjectID   int64
	ServerID    int64
	Revision    int64
	From, To    string
	Reason      string
	At          time.Time
	// Failures and FailingSince describe the failure streak after the change.
	Failures     int
	FailingSince time.Time
}

// ProbeObserver is called once per transition, after the transaction which
// stored it has committed, on the goroutine ingesting the heartbeat. It must
// not block; work which takes time belongs in the observer's own queue.
type ProbeObserver func(context.Context, ProbeTransition)

type probeObservers struct {
	mu   sync.RWMutex
	list []ProbeObserver
}

// OnProbeTransition registers an observer of reachability transitions. This
// is the event point for automatic failover: a later change subscribes here
// and reads ForwardFailure to decide.
func (s *Store) OnProbeTransition(fn ProbeObserver) {
	if fn == nil {
		return
	}
	s.probeObservers.mu.Lock()
	s.probeObservers.list = append(s.probeObservers.list, fn)
	s.probeObservers.mu.Unlock()
}

func (s *Store) notifyProbeTransitions(ctx context.Context, transitions []ProbeTransition) {
	s.probeObservers.mu.RLock()
	observers := append([]ProbeObserver(nil), s.probeObservers.list...)
	s.probeObservers.mu.RUnlock()
	for _, t := range transitions {
		for _, fn := range observers {
			fn(ctx, t)
		}
	}
}

// ForwardFailure answers the failover question for one forward.
type ForwardFailure struct {
	ForwardID int64 `json:"forward_id"`
	// Revision is the forward revision the answer applies to.
	Revision int64 `json:"revision"`
	// Unreachable is true only for a confirmed outage which is still current:
	// measured for this revision, fresh, and past the failure threshold.
	Unreachable bool `json:"unreachable"`
	// Since is the first failed probe of the current streak; zero when the
	// forward is not failing.
	Since time.Time `json:"since"`
	// ConfirmedAt is when the state became unreachable; zero otherwise.
	ConfirmedAt         time.Time `json:"confirmed_at"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	// State and Reason are the effective reachability behind the answer.
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	CheckedAt time.Time `json:"checked_at"`
}

// ForwardFailure reports whether a forward is currently unreachable, since
// when, and how many consecutive probes failed. A forward which is disabled,
// unmeasured, unsupported or whose last result is stale is never Unreachable.
func (s *Store) ForwardFailure(ctx context.Context, forwardID int64) (ForwardFailure, error) {
	r, err := s.ForwardReachability(ctx, forwardID)
	if err != nil {
		return ForwardFailure{}, err
	}
	out := ForwardFailure{ForwardID: forwardID, Revision: r.Revision, State: r.State, Reason: r.Reason, ConsecutiveFailures: r.ConsecutiveFailures}
	if r.CheckedAt != nil {
		out.CheckedAt = *r.CheckedAt
	}
	if r.FailingSince != nil {
		out.Since = *r.FailingSince
	}
	if r.State == reachability.Unreachable {
		out.Unreachable = true
		if r.Since != nil {
			out.ConfirmedAt = *r.Since
		}
	}
	return out, nil
}

type probeSubject struct {
	kind string
	id   int64
}

type probeRow struct {
	serverID int64
	revision int64
	status   reachability.Status
}

func scanProbeRow(sc interface{ Scan(...any) error }) (probeSubject, probeRow, error) {
	var key probeSubject
	var row probeRow
	var since, checked, failing, lastOK string
	err := sc.Scan(&key.kind, &key.id, &row.serverID, &row.revision, &row.status.State, &row.status.Reason, &since, &checked,
		&row.status.LatencyUS, &row.status.Failures, &row.status.Successes, &failing, &lastOK)
	row.status.Since, row.status.CheckedAt = parseTime(since), parseTime(checked)
	row.status.FailingSince, row.status.LastOKAt = parseTime(failing), parseTime(lastOK)
	return key, row, err
}

const probeStateCols = `subject_kind,subject_id,server_id,revision,state,reason,since,checked_at,latency_us,failures,successes,failing_since,last_ok_at`

func probeTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmtTime(t)
}

// ProbeIngest summarizes one accepted report.
type ProbeIngest struct {
	Stored      int               // results which updated a state
	Dropped     int               // results for subjects this server does not own, or of another revision
	Transitions []ProbeTransition // state changes, already delivered to the observers
}

// IngestForwardProbes stores the results of one heartbeat. Only subjects the
// reporting server owns are accepted. The caller validates the wire format
// (agentproto.ValidateProbeResults).
func (s *Store) IngestForwardProbes(ctx context.Context, serverID int64, results []agentproto.ProbeResult) (ProbeIngest, error) {
	var out ProbeIngest
	if len(results) == 0 {
		return out, nil
	}
	now := s.Now().UTC()
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		out = ProbeIngest{}
		forwards, nodes, err := probeSubjectsOf(ctx, tx, serverID)
		if err != nil {
			return err
		}
		var standbys map[int64]bool
		for _, p := range results {
			kind := p.Subject()
			if p.Request != "" {
				// The request names its own subject; an answer for another
				// one, or from another server, completes nothing.
				raw, _ := json.Marshal(probeRequestResult{Outcome: p.Status, Reason: p.Reason, LatencyUS: p.LatencyUS, Failures: p.Failures, At: now})
				if _, err := tx.ExecContext(ctx, `UPDATE forward_probe_requests SET status='done',finished_at=?,result=? WHERE id=? AND server_id=? AND subject_kind=? AND subject_id=? AND status IN ('queued','sent')`,
					fmtTime(now), string(raw), p.Request, serverID, kind, p.ID); err != nil {
					return err
				}
			}
			revision := int64(0)
			if kind == agentproto.ProbeForward || kind == agentproto.ProbeForwardStandby {
				current, owned := forwards[p.ID]
				if owned && kind == agentproto.ProbeForwardStandby {
					// Only a forward which has a backup target has a standby.
					if standbys == nil {
						if standbys, err = standbySubjectsOf(ctx, tx, serverID); err != nil {
							return err
						}
					}
					owned = standbys[p.ID]
				}
				if !owned || current != p.Revision {
					out.Dropped++
					continue
				}
				revision = current
			} else if !nodes[p.ID] {
				out.Dropped++
				continue
			}
			// The agent's clock orders results; the controller's clock bounds
			// them, so a skewed agent cannot write the future or the past.
			at := p.At.UTC()
			if at.After(now) || now.Sub(at) > 10*time.Minute {
				at = now
			}
			var prev probeRow
			_, prev, err = scanProbeRow(tx.QueryRowContext(ctx, `SELECT `+probeStateCols+` FROM forward_probe_states WHERE subject_kind=? AND subject_id=?`, kind, p.ID))
			if err != nil && !isNoRows(err) {
				return err
			}
			if isNoRows(err) || prev.revision != revision || prev.serverID != serverID {
				prev = probeRow{} // another target: its streak says nothing about this one
			}
			next, changed := reachability.Next(prev.status, reachability.Sample{Outcome: p.Status, Reason: p.Reason, At: at, LatencyUS: p.LatencyUS, Failures: p.Failures})
			if next.CheckedAt.Equal(prev.status.CheckedAt) {
				out.Dropped++ // a replay
				continue
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO forward_probe_states(`+probeStateCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(subject_kind,subject_id) DO UPDATE SET server_id=excluded.server_id,revision=excluded.revision,state=excluded.state,reason=excluded.reason,since=excluded.since,checked_at=excluded.checked_at,
latency_us=excluded.latency_us,failures=excluded.failures,successes=excluded.successes,failing_since=excluded.failing_since,last_ok_at=excluded.last_ok_at`,
				kind, p.ID, serverID, revision, next.State, next.Reason, fmtTime(next.Since), fmtTime(next.CheckedAt), next.LatencyUS, next.Failures, next.Successes, probeTimeText(next.FailingSince), probeTimeText(next.LastOKAt)); err != nil {
				return err
			}
			// The standby has no history: the role moves between the two
			// targets with every switch, so a series would mix them.
			if kind != agentproto.ProbeForwardStandby && (p.Status == agentproto.ProbeOK || p.Status == agentproto.ProbeFail) {
				ok, fail := 0, 1
				if p.Status == agentproto.ProbeOK {
					ok, fail = 1, 0
				}
				if _, err = tx.ExecContext(ctx, `INSERT INTO forward_probe_history(subject_kind,subject_id,bucket,ok,fail,latency_sum_us,latency_min_us,latency_max_us) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(subject_kind,subject_id,bucket) DO UPDATE SET ok=ok+excluded.ok,fail=fail+excluded.fail,latency_sum_us=latency_sum_us+excluded.latency_sum_us,
latency_min_us=CASE WHEN excluded.ok=0 THEN latency_min_us WHEN ok=0 THEN excluded.latency_min_us ELSE MIN(latency_min_us,excluded.latency_min_us) END,
latency_max_us=MAX(latency_max_us,excluded.latency_max_us)`,
					kind, p.ID, at.Truncate(ProbeBucket).Unix(), ok, fail, p.LatencyUS, p.LatencyUS, p.LatencyUS); err != nil {
					return err
				}
			}
			out.Stored++
			if changed {
				from := prev.status.State
				if from == "" {
					from = reachability.Unknown
				}
				out.Transitions = append(out.Transitions, ProbeTransition{SubjectKind: kind, SubjectID: p.ID, ServerID: serverID, Revision: revision,
					From: from, To: next.State, Reason: next.Reason, At: next.Since, Failures: next.Failures, FailingSince: next.FailingSince})
			}
		}
		return nil
	})
	if err != nil {
		return ProbeIngest{}, err
	}
	s.notifyProbeTransitions(ctx, out.Transitions)
	return out, nil
}

// probeSubjectsOf lists what a server may report: its enabled forwards with
// their revision, and the entry nodes of its live managed transits.
func probeSubjectsOf(ctx context.Context, q querier, serverID int64) (map[int64]int64, map[int64]bool, error) {
	forwards, nodes := map[int64]int64{}, map[int64]bool{}
	rows, err := q.QueryContext(ctx, `SELECT id,revision FROM port_forwards WHERE server_id=? AND enabled=1 AND retired=0`, serverID)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id, revision int64
		if err = rows.Scan(&id, &revision); err != nil {
			rows.Close()
			return nil, nil, err
		}
		forwards[id] = revision
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	rows, err = q.QueryContext(ctx, `SELECT entry_node_id FROM managed_transits WHERE entry_server_id=? AND stage<>'retired'`, serverID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, nil, err
		}
		nodes[id] = true
	}
	return forwards, nodes, rows.Err()
}

// probeAgent is what the reachability view needs to know about a server's
// agent: whether it probes at all, and whether it is reporting.
type probeAgent struct {
	supported, online bool
}

func (s *Store) probeAgentOf(ctx context.Context, q querier, serverID int64) (probeAgent, error) {
	var raw sql.NullString
	var seen sql.NullString
	err := q.QueryRowContext(ctx, `SELECT diagnostics,last_seen_at FROM agents WHERE server_id=?`, serverID).Scan(&raw, &seen)
	if isNoRows(err) {
		return probeAgent{}, nil
	}
	if err != nil {
		return probeAgent{}, err
	}
	var diag struct {
		Version int `json:"forward_probe_version"`
	}
	_ = json.Unmarshal([]byte(raw.String), &diag)
	last := parseTimePtr(seen)
	return probeAgent{supported: diag.Version >= agentproto.ForwardProbeVersion,
		online: last != nil && s.Now().Sub(*last) <= NetworkReadinessMaxAge}, nil
}

var probeFailureText = map[string]string{
	"refused": "目标拒绝连接", "timeout": "握手超时", "unreachable": "目标网络不可达", "bind": "本机出口网卡或源地址不可用", "error": "连接失败",
}

var probeReasonText = map[string]string{
	"udp_only":              "仅 UDP 的转发没有可判定的握手信号，不做探测",
	"tunnel_egress":         "出口是隧道或代理（SOCKS5、SSH、WireGuard、SS-2022 或代理节点），目标只能经内核内的隧道到达，agent 不从宿主机另走一条路探测",
	"budget":                "超过单台服务器的探测上限，这条转发未被探测",
	"platform":              "此 agent 所在平台不支持按网卡探测",
	"standby_target":        "待命目标是未获本机授权的内网或受限地址，agent 不探测",
	ProbeReasonNotApplied:   "本机尚未应用这条转发，未探测",
	"unknown_subject":       "agent 上没有这条转发，未探测",
	ProbeReasonDisabled:     "已停用，不探测",
	ProbeReasonRetired:      "正在清理，不探测",
	ProbeReasonAgentUpgrade: "需要新版 agent 才能探测连通性，请升级此服务器的 agent",
	ProbeReasonAgentOffline: "agent 离线，暂无探测结果",
	ProbeReasonPending:      "等待 agent 对当前配置的首次探测",
	ProbeReasonStale:        "超过 15 分钟没有新的探测结果",
	ProbeReasonQuotaBlocked: "流量配额已用尽，转发被阻断，不探测；账期重置、调高或取消配额后恢复",
	ProbeReasonWireGuard:    "WireGuard 中转使用 UDP，TCP 握手无法代表它是否连通，不做探测",
}

// probeSubjectMeta is the configuration side of a subject.
type probeSubjectMeta struct {
	subject  probeSubject
	serverID int64
	revision int64 // forwards only
	enabled  bool
	retired  bool
	network  string // forwards only: tcp | udp | both
	// quotaBlocked: the forward is held by its traffic quota. The agent does
	// not probe a blocked forward, so a stored state describes the time
	// before the block and must not be reported as the present.
	quotaBlocked bool
}

// quotaBlockedForwards names the forwards of a server which their traffic
// quota blocks right now, judged the way the desired state judges it.
// forwardID narrows the question to one forward; zero asks for all.
func quotaBlockedForwards(ctx context.Context, q querier, serverID, forwardID int64, now time.Time) (map[int64]bool, error) {
	var resetDay int
	if err := q.QueryRowContext(ctx, `SELECT quota_reset_day FROM servers WHERE id=?`, serverID).Scan(&resetDay); err != nil && !isNoRows(err) {
		return nil, err
	}
	quotas, err := ForwardQuotas(ctx, q, serverID, resetDay, forwardID, now)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for id, usage := range quotas {
		if usage.Exhausted {
			out[id] = true
		}
	}
	return out, nil
}

func usToMS(us int64) *float64 {
	ms := float64(us) / 1000
	return &ms
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// effectiveReachability combines the stored state with what the controller
// knows on its own: whether the subject is enabled, whether the agent probes
// at all, and whether the stored state still describes the present.
func effectiveReachability(meta probeSubjectMeta, row *probeRow, agent probeAgent, now time.Time) Reachability {
	out := Reachability{SubjectKind: meta.subject.kind, SubjectID: meta.subject.id, ServerID: meta.serverID, State: reachability.Unknown, Method: "tcp_connect", Revision: meta.revision}
	unknown := func(reason string) Reachability {
		out.Reason, out.Message = reason, probeReasonText[reason]
		return out
	}
	switch {
	case meta.retired:
		return unknown(ProbeReasonRetired)
	case !meta.enabled:
		return unknown(ProbeReasonDisabled)
	case meta.quotaBlocked:
		return unknown(ProbeReasonQuotaBlocked)
	}
	current := row != nil && row.serverID == meta.serverID && row.revision == meta.revision && reachability.Fresh(row.status, now)
	if !current {
		switch {
		case !agent.supported:
			return unknown(ProbeReasonAgentUpgrade)
		case !agent.online:
			return unknown(ProbeReasonAgentOffline)
		case row != nil && row.serverID == meta.serverID && row.revision == meta.revision:
			return unknown(ProbeReasonStale)
		}
		return unknown(ProbeReasonPending)
	}
	st := row.status
	out.State, out.Reason = st.State, st.Reason
	out.Since, out.CheckedAt = timePtr(st.Since), timePtr(st.CheckedAt)
	out.FailingSince, out.LastOKAt = timePtr(st.FailingSince), timePtr(st.LastOKAt)
	out.ConsecutiveFailures = st.Failures
	tcpOnly := ""
	if meta.network == "both" {
		tcpOnly = "；只探测 TCP，UDP 未探测"
	}
	switch st.State {
	case reachability.Reachable:
		out.LatencyMS = usToMS(st.LatencyUS)
		out.Message = "从这台服务器到目标的 TCP 握手成功" + tcpOnly
	case reachability.Degraded:
		if st.Reason == "recovering" {
			out.LatencyMS = usToMS(st.LatencyUS)
			out.Message = "刚恢复，等待连续成功后确认" + tcpOnly
		} else {
			out.Message = fmt.Sprintf("最近 %d 次探测失败（%s），尚未确认中断%s", st.Failures, probeFailureText[st.Reason], tcpOnly)
		}
	case reachability.Unreachable:
		out.Message = fmt.Sprintf("连续 %d 次探测失败（%s）%s", st.Failures, probeFailureText[st.Reason], tcpOnly)
	default:
		out.Message = probeReasonText[st.Reason]
	}
	return out
}

func forwardProbeMeta(ctx context.Context, q querier, forwardID int64, now time.Time) (probeSubjectMeta, error) {
	meta := probeSubjectMeta{subject: probeSubject{agentproto.ProbeForward, forwardID}}
	var enabled, retired int
	var network sql.NullString
	err := q.QueryRowContext(ctx, `SELECT server_id,revision,enabled,retired,json_extract(config,'$.network') FROM port_forwards WHERE id=?`, forwardID).Scan(&meta.serverID, &meta.revision, &enabled, &retired, &network)
	if isNoRows(err) {
		return meta, ErrNotFound
	}
	meta.enabled, meta.retired, meta.network = enabled == 1, retired == 1, network.String
	if err != nil || !meta.enabled || meta.retired {
		return meta, err
	}
	blocked, err := quotaBlockedForwards(ctx, q, meta.serverID, forwardID, now)
	meta.quotaBlocked = blocked[forwardID]
	return meta, err
}

func probeStateOf(ctx context.Context, q querier, subject probeSubject) (*probeRow, error) {
	_, row, err := scanProbeRow(q.QueryRowContext(ctx, `SELECT `+probeStateCols+` FROM forward_probe_states WHERE subject_kind=? AND subject_id=?`, subject.kind, subject.id))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Store) reachabilityOf(ctx context.Context, q querier, meta probeSubjectMeta) (Reachability, error) {
	row, err := probeStateOf(ctx, q, meta.subject)
	if err != nil {
		return Reachability{}, err
	}
	agent, err := s.probeAgentOf(ctx, q, meta.serverID)
	if err != nil {
		return Reachability{}, err
	}
	return effectiveReachability(meta, row, agent, s.Now()), nil
}

// ForwardReachability returns the current reachability of one forward.
func (s *Store) ForwardReachability(ctx context.Context, forwardID int64) (Reachability, error) {
	meta, err := forwardProbeMeta(ctx, s.db, forwardID, s.Now())
	if err != nil {
		return Reachability{}, err
	}
	return s.reachabilityOf(ctx, s.db, meta)
}

func probePoint(bucket, ok, fail, sum, lo, hi int64) ProbePoint {
	p := ProbePoint{Bucket: time.Unix(bucket, 0).UTC(), OK: int(ok), Fail: int(fail)}
	if ok > 0 {
		p.LatencyMS, p.LatencyMinMS, p.LatencyMaxMS = usToMS(sum/ok), usToMS(lo), usToMS(hi)
	}
	return p
}

// ForwardProbeHistory returns the stored series of a forward, oldest first.
// hours is clamped to the retention.
func (s *Store) ForwardProbeHistory(ctx context.Context, forwardID int64, hours int) (ProbeHistory, error) {
	if _, err := forwardProbeMeta(ctx, s.db, forwardID, s.Now()); err != nil {
		return ProbeHistory{}, err
	}
	return s.probeHistory(ctx, probeSubject{agentproto.ProbeForward, forwardID}, hours)
}

func (s *Store) probeHistory(ctx context.Context, subject probeSubject, hours int) (ProbeHistory, error) {
	limit := int(ProbeHistoryRetention / time.Hour)
	if hours < 1 || hours > limit {
		hours = 24
	}
	out := ProbeHistory{SubjectKind: subject.kind, SubjectID: subject.id, BucketSeconds: int(ProbeBucket / time.Second), Hours: hours, Points: []ProbePoint{}}
	since := s.Now().Add(-time.Duration(hours) * time.Hour).Truncate(ProbeBucket).Unix()
	rows, err := s.db.QueryContext(ctx, `SELECT bucket,ok,fail,latency_sum_us,latency_min_us,latency_max_us FROM forward_probe_history WHERE subject_kind=? AND subject_id=? AND bucket>=? ORDER BY bucket`, subject.kind, subject.id, since)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket, ok, fail, sum, lo, hi int64
		if err = rows.Scan(&bucket, &ok, &fail, &sum, &lo, &hi); err != nil {
			return out, err
		}
		out.Points = append(out.Points, probePoint(bucket, ok, fail, sum, lo, hi))
	}
	return out, rows.Err()
}

// PruneForwardProbes enforces the history retention, drops finished
// on-demand requests, and forgets the state of subjects which no longer
// exist. It runs with the other retention jobs.
func (s *Store) PruneForwardProbes(ctx context.Context) error {
	now := s.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM forward_probe_history WHERE bucket<?`, now.Add(-ProbeHistoryRetention).Truncate(ProbeBucket).Unix()); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM forward_probe_requests WHERE created_at<?`, fmtTime(now.Add(-ProbeRequestRetention))); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM forward_failover_events WHERE at<?`, fmtTime(now.Add(-FailoverEventRetention))); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM forward_probe_states WHERE (subject_kind='forward' AND subject_id NOT IN (SELECT id FROM port_forwards))
 OR (subject_kind='forward_standby' AND subject_id NOT IN (SELECT id FROM port_forwards WHERE backup_host<>''))
 OR (subject_kind='node' AND subject_id NOT IN (SELECT entry_node_id FROM managed_transits WHERE stage<>'retired'))`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM forward_probe_history WHERE (subject_kind='forward' AND subject_id NOT IN (SELECT id FROM port_forwards))
 OR (subject_kind='node' AND subject_id NOT IN (SELECT entry_node_id FROM managed_transits WHERE stage<>'retired'))`)
	return err
}
