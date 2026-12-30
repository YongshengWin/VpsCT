package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/failover"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
)

// Failover of a fixed forward between its primary and one backup target.
//
// What the agent forwards is configuration: the backup target and the target
// in use are columns of port_forwards, so changing either advances the
// forward revision and the server's network generation like any other edit.
// What was measured and what was switched is kept apart from it:
// forward_probe_states holds the standby target as a second probe subject,
// forward_failover_states the operator's pause and hold, and
// forward_failover_events the switches. None of those three is watched by a
// generation trigger.
//
// A switch, automatic or manual, is an ordinary reviewed update of the
// forward: the same preview, a new revision, a network operation the agent
// acknowledges. internal/failover decides; this file reads the inputs and
// carries a decision out.
const forwardFailoverSchema = `
ALTER TABLE port_forwards ADD COLUMN backup_host TEXT NOT NULL DEFAULT '' CHECK(length(backup_host)<=64);
ALTER TABLE port_forwards ADD COLUMN backup_port INTEGER NOT NULL DEFAULT 0 CHECK(backup_port BETWEEN 0 AND 65535);
ALTER TABLE port_forwards ADD COLUMN active_target TEXT NOT NULL DEFAULT 'primary' CHECK(active_target IN ('primary','backup'));
CREATE TABLE forward_failover_states (
 forward_id INTEGER PRIMARY KEY REFERENCES port_forwards(id) ON DELETE CASCADE,
 paused INTEGER NOT NULL DEFAULT 0 CHECK(paused IN (0,1)),
 paused_at TEXT NOT NULL DEFAULT '',
 manual_hold INTEGER NOT NULL DEFAULT 0 CHECK(manual_hold IN (0,1)),
 last_error TEXT NOT NULL DEFAULT '' CHECK(length(last_error)<=1024),
 last_error_at TEXT NOT NULL DEFAULT '',
 updated_at TEXT NOT NULL
);
CREATE TABLE forward_failover_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 forward_id INTEGER NOT NULL REFERENCES port_forwards(id) ON DELETE CASCADE,
 at TEXT NOT NULL,
 from_target TEXT NOT NULL CHECK(from_target IN ('primary','backup')),
 to_target TEXT NOT NULL CHECK(to_target IN ('primary','backup')),
 cause TEXT NOT NULL CHECK(cause IN ('auto','manual','config')),
 reason TEXT NOT NULL DEFAULT '',
 operation_id TEXT NOT NULL DEFAULT '',
 revision INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_forward_failover_events ON forward_failover_events(forward_id,id);
CREATE TABLE forward_probe_states_v60 (
 subject_kind TEXT NOT NULL CHECK(subject_kind IN ('forward','node','forward_standby')),
 subject_id INTEGER NOT NULL CHECK(subject_id>0),
 server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL CHECK(state IN ('unknown','reachable','degraded','unreachable','unsupported')),
 reason TEXT NOT NULL DEFAULT '',
 since TEXT NOT NULL,
 checked_at TEXT NOT NULL,
 latency_us INTEGER NOT NULL DEFAULT 0 CHECK(latency_us>=0),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures>=0),
 successes INTEGER NOT NULL DEFAULT 0 CHECK(successes>=0),
 failing_since TEXT NOT NULL DEFAULT '',
 last_ok_at TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(subject_kind,subject_id)
) WITHOUT ROWID;
INSERT INTO forward_probe_states_v60 SELECT * FROM forward_probe_states;
DROP TABLE forward_probe_states;
ALTER TABLE forward_probe_states_v60 RENAME TO forward_probe_states;
CREATE INDEX idx_forward_probe_states_server ON forward_probe_states(server_id);
`

var (
	// ErrForwardFailover: the backup target or the requested switch is not
	// acceptable. The wrapped text says why.
	ErrForwardFailover = errors.New("转发故障切换配置无效")
	// ErrFailoverNotConfigured: the forward has no backup target.
	ErrFailoverNotConfigured = errors.New("此转发没有配置备用目标")
	// ErrFailoverAlreadyActive: the requested target is the one in use.
	ErrFailoverAlreadyActive = errors.New("该目标已经是当前使用的目标")
	// ErrFailoverSuppressed: an automatic switch lost a race with the pause
	// or with the limits; nothing was changed.
	ErrFailoverSuppressed = errors.New("自动切换已暂停或受切换频率限制")
)

// ForwardFailoverRequest sets or removes the backup target of a forward.
// An empty host with port 0 removes it.
type ForwardFailoverRequest struct {
	BackupHost string `json:"backup_host"`
	BackupPort int    `json:"backup_port"`
}

// forwardFailoverEdit is what a request changes about failover.
type forwardFailoverEdit struct {
	set      bool // replace the backup target; an empty host removes it
	host     string
	port     int
	activate string // the target to use from now on; empty keeps it
}

func (in PortForwardRequest) failoverEdit() forwardFailoverEdit {
	edit := forwardFailoverEdit{activate: in.Activate}
	if in.Failover != nil {
		edit.set, edit.host, edit.port = true, in.Failover.BackupHost, in.Failover.BackupPort
	}
	return edit
}

// apply returns the failover configuration after the edit. Replacing the
// backup keeps the target in use; removing it returns to the primary.
func (e forwardFailoverEdit) apply(current *domain.ForwardFailover) (*domain.ForwardFailover, error) {
	var out *domain.ForwardFailover
	if current != nil {
		cp := *current
		out = &cp
	}
	if e.set {
		if e.host == "" {
			out = nil
		} else {
			active := domain.ForwardTargetPrimary
			if current != nil {
				active = current.Active
			}
			out = &domain.ForwardFailover{BackupHost: e.host, BackupPort: e.port, Active: active}
		}
	}
	if e.activate != "" {
		if out == nil {
			return nil, ErrFailoverNotConfigured
		}
		out.Active = e.activate
	}
	return out, nil
}

// normalizeFailover validates the failover part of a request and brings the
// backup address into canonical form. It never touches the caller's struct.
func (in *PortForwardRequest) normalizeFailover() error {
	if in.Action == "delete" && (in.Failover != nil || in.Activate != "") {
		return errors.New("删除请求不能携带备用目标")
	}
	if in.Activate != "" && (in.Action != "update" || !failover.Valid(in.Activate)) {
		return errors.New("切换目标须为 primary 或 backup，且只能用于已有转发")
	}
	if in.Failover == nil {
		return nil
	}
	request := *in.Failover
	request.BackupHost = strings.TrimSpace(request.BackupHost)
	if request.BackupHost == "" {
		if request.BackupPort != 0 {
			return errors.New("移除备用目标时 backup_host 与 backup_port 须同时留空")
		}
		if in.Action == "create" {
			in.Failover = nil
			return nil
		}
		in.Failover = &request
		return nil
	}
	ip, err := networkconfig.HostAddress(request.BackupHost)
	if err != nil {
		return errors.New("备用目标须为 IP 地址：备用目标只在待命时被探测，域名在待命时不会被解析，无法判断它是否可用")
	}
	if request.BackupPort < 1 || request.BackupPort > 65535 {
		return errors.New("备用目标端口须为 1–65535")
	}
	request.BackupHost = ip.String()
	in.Failover = &request
	return nil
}

func forwardFailoverColumns(f domain.PortForward) (string, int, string) {
	if f.Failover == nil {
		return "", 0, domain.ForwardTargetPrimary
	}
	return f.Failover.BackupHost, f.Failover.BackupPort, f.Failover.Active
}

// backupAsTarget returns the forward as it would be stored with the backup as
// its only target. It is how the backup gets exactly the checks the primary
// gets.
func backupAsTarget(f domain.PortForward) domain.PortForward {
	alt := f
	alt.Config.TargetHost, alt.Config.TargetPort = f.Failover.BackupHost, f.Failover.BackupPort
	alt.Failover = nil
	return alt
}

// validateForwardFailover checks what must hold of a stored forward whatever
// the host looks like.
func validateForwardFailover(f domain.PortForward) error {
	if f.Failover == nil {
		return nil
	}
	fo := f.Failover
	ip, err := networkconfig.HostAddress(fo.BackupHost)
	if err != nil || ip.String() != fo.BackupHost || fo.BackupPort < 1 || fo.BackupPort > 65535 || !failover.Valid(fo.Active) {
		return fmt.Errorf("%w: 备用目标须为 IP 地址和 1–65535 的端口", ErrForwardFailover)
	}
	if _, err := networkconfig.HostAddress(f.Config.TargetHost); err != nil {
		return fmt.Errorf("%w: 配置备用目标时主目标也须为 IP 地址，域名目标在待命时无法探测", ErrForwardFailover)
	}
	if fo.BackupHost == f.Config.TargetHost && fo.BackupPort == f.Config.TargetPort {
		return fmt.Errorf("%w: 备用目标不能与主目标相同", ErrForwardFailover)
	}
	// Only the configuration: the name and the server are the forward's own
	// and are checked with it.
	raw, err := json.Marshal(backupAsTarget(f).Config)
	if err == nil {
		_, err = networkconfig.DecodeForward(raw)
	}
	if err != nil {
		return fmt.Errorf("%w: %s", ErrForwardFailover, err)
	}
	return nil
}

// checkForwardFailover is the commit-side check of an enabled forward: the
// structure, and that the engine carrying the forward can carry it to the
// backup as well. The engine never changes with a switch.
func (s *Store) checkForwardFailover(ctx context.Context, q querier, f domain.PortForward, choice ForwardEngineChoice) error {
	if err := validateForwardFailover(f); err != nil || f.Failover == nil || !f.Enabled {
		return err
	}
	alt, err := s.resolveForwardEngine(ctx, q, backupAsTarget(f), f.Engine)
	if err != nil {
		return err
	}
	if problem := failoverEngineProblem(choice, alt); problem != "" {
		return fmt.Errorf("%w: %s", ErrForwardFailover, problem)
	}
	return nil
}

func failoverEngineProblem(primary, backup ForwardEngineChoice) string {
	switch {
	case backup.Unavailable != "":
		return "所选转发引擎无法承载备用目标：" + backup.Unavailable
	case backup.Effective != primary.Effective:
		return "主目标与备用目标须由同一转发引擎承载（主目标为 " + primary.Effective + "，备用目标为 " + backup.Effective + "）；可把引擎明确设为 sing-box"
	}
	return ""
}

// previewForwardFailover adds the failover checks of an enabled candidate.
// Failover is only accepted where both targets can be measured: the agent
// must probe the standby, and the path must be one a TCP handshake from the
// host represents.
func (s *Store) previewForwardFailover(v *NetworkReadiness, state networkReadinessState, forwardID int64, candidate domain.PortForward, requested, egress string, engineDirect, direct *networkconfig.Direct, transport bool, choice ForwardEngineChoice) {
	if candidate.Failover == nil || !candidate.Enabled {
		return
	}
	v.check("failover_agent", state.forwardProbeVersion >= agentproto.ForwardProbeVersion && state.forwardFailoverVersion == networkconfig.ForwardFailoverVersion,
		"故障切换需要能同时探测主目标与备用目标的 agent，请先升级此服务器的 agent")
	message := "主目标与备用目标都可以由 agent 的 TCP 握手探测"
	measurable := true
	_, primaryErr := networkconfig.HostAddress(candidate.Config.TargetHost)
	switch {
	case candidate.Config.Network == "udp":
		measurable, message = false, "仅 UDP 的转发没有可判定的握手信号，无法探测，不能启用故障切换"
	case transport:
		measurable, message = false, "出口是隧道或代理（SOCKS5、SSH、WireGuard、SS-2022 或代理节点）时 agent 无法从宿主机探测目标，不能启用故障切换"
	case primaryErr != nil:
		measurable, message = false, "配置备用目标时主目标也须为 IP 地址：域名目标在待命时不会被解析，无法探测"
	}
	if measurable && candidate.Config.Network == "both" {
		message += "；只探测 TCP，UDP 一侧不参与切换判断"
	}
	v.check("failover_measurable", measurable, message)
	if err := validateForwardFailover(candidate); err != nil {
		v.check("failover_backup_target", false, strings.TrimPrefix(err.Error(), ErrForwardFailover.Error()+": "))
		return
	}
	alt := backupAsTarget(candidate)
	ip, _ := networkconfig.HostAddress(alt.Config.TargetHost)
	var targetErr error
	if networkconfig.NeedsTransportGrant(ip) {
		v.check("failover_backup_private", v.ForwardPrivateVersion == 1, "内网备用目标需要 agent 支持固定转发的独立本机授权")
		_, targetErr = netinventory.ResolveForwardLiteral(agentproto.ForwardSpec{ForwardID: forwardID, Config: alt.Config, Direct: direct, ForwardGrants: state.forwardGrants}, state.inventory)
	} else {
		targetErr = netinventory.ValidateForwardSelection(alt.Config, direct, state.inventory)
	}
	if targetErr == nil {
		family := "dual"
		if direct != nil {
			family = direct.Family
		}
		if (ip.Is6() && (state.server.IPv4Only || family == "ipv4")) || (ip.Is4() && family == "ipv6") {
			targetErr = errors.New("备用目标的 IP 地址族与服务器或所选出口的限制冲突")
		}
	}
	message = "备用目标满足与主目标相同的地址、授权与出口限制"
	if targetErr != nil {
		message = "备用目标不可用：" + targetErr.Error()
	}
	v.check("failover_backup_target", targetErr == nil, message)
	problem := failoverEngineProblem(choice, chooseForwardEngine(alt, requested, egress, engineDirect, state))
	message = "备用目标由与主目标相同的转发引擎承载，切换不改变引擎"
	if problem != "" {
		message = problem
	}
	v.check("failover_backup_engine", problem == "", message)
}

// ForwardSwitchEvent is one recorded change of the target in use.
type ForwardSwitchEvent struct {
	At   time.Time `json:"at"`
	From string    `json:"from"`
	To   string    `json:"to"`
	// Cause is auto, manual or config (the backup target was removed).
	Cause string `json:"cause"`
	// Reason is a stable code; Message explains it to an operator.
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// OperationID is the network operation which carried the switch; poll it
	// to learn whether the agent applied the new target.
	OperationID string `json:"operation_id,omitempty"`
	// Revision is the forward revision the switch produced.
	Revision int64 `json:"revision"`
}

// ForwardTargetView is one of the two targets with its measured state.
type ForwardTargetView struct {
	Role   string `json:"role"` // primary | backup
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Active bool   `json:"active"`
	// Reachability is measured by the agent for the current revision; the
	// standby target is probed like the active one.
	Reachability Reachability `json:"reachability"`
}

// ForwardFailoverAutomatic says what automatic switching would do now.
type ForwardFailoverAutomatic struct {
	// Code is why no automatic switch is made at the moment, or the reason
	// of the switch which is about to be made.
	Code    string `json:"code"`
	Message string `json:"message"`
	// Wanted is set when a switch is called for but held back by a limit.
	Wanted string `json:"wanted,omitempty"`
	// NotBefore is when a limit or the dwell time ends.
	NotBefore *time.Time `json:"not_before,omitempty"`
	// LastError is why the latest attempted automatic switch was refused by
	// the normal forward checks; empty after a successful one.
	LastError   string     `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
}

// ForwardFailoverLimits are the constants of internal/failover.
type ForwardFailoverLimits struct {
	MinSwitchIntervalSeconds int `json:"min_switch_interval_seconds"`
	SwitchBackDwellSeconds   int `json:"switch_back_dwell_seconds"`
	MaxSwitchesPerHour       int `json:"max_switches_per_hour"`
}

// ForwardFailoverState is everything about the failover of one forward.
type ForwardFailoverState struct {
	ForwardID int64 `json:"forward_id"`
	ServerID  int64 `json:"server_id"`
	Revision  int64 `json:"revision"`
	// Configured is false for a forward without a backup target; Message
	// then says so, and the fields below are empty.
	Configured bool   `json:"configured"`
	Message    string `json:"message,omitempty"`
	// Managed: the forward belongs to an access route, which does not
	// support failover.
	Managed bool `json:"managed,omitempty"`
	Enabled bool `json:"enabled"`
	// QuotaBlocked: the forward is enabled but blocked by its used-up traffic
	// quota. Nothing is forwarded or probed, and nothing switches by itself.
	QuotaBlocked bool `json:"quota_blocked"`
	// Active is the target in use: primary or backup.
	Active     string `json:"active,omitempty"`
	ActiveHost string `json:"active_host,omitempty"`
	ActivePort int    `json:"active_port,omitempty"`
	// ActiveSince, ActiveCause and ActiveReason describe the switch which
	// made Active the target in use; absent when it never switched.
	ActiveSince   *time.Time          `json:"active_since,omitempty"`
	ActiveCause   string              `json:"active_cause,omitempty"`
	ActiveReason  string              `json:"active_reason,omitempty"`
	ActiveMessage string              `json:"active_message,omitempty"`
	Targets       []ForwardTargetView `json:"targets"`
	LastSwitch    *ForwardSwitchEvent `json:"last_switch,omitempty"`
	// SwitchesLastHour counts automatic switches in the last hour.
	SwitchesLastHour int `json:"switches_last_hour"`
	// SuspendedByCap: SwitchesLastHour reached the cap; automatic switching
	// resumes by itself, manual switching is unaffected.
	SuspendedByCap bool `json:"suspended_by_cap"`
	// Paused: the operator paused automatic switching.
	Paused   bool       `json:"paused"`
	PausedAt *time.Time `json:"paused_at,omitempty"`
	// ManualHold: moved to the backup by hand; the automatic return to the
	// primary is off until it is moved back by hand.
	ManualHold  bool                     `json:"manual_hold"`
	AgentOnline bool                     `json:"agent_online"`
	Automatic   ForwardFailoverAutomatic `json:"automatic"`
	Limits      ForwardFailoverLimits    `json:"limits"`
	// Events are the latest switches, newest first.
	Events []ForwardSwitchEvent `json:"events"`
}

var failoverCodeText = map[string]string{
	failover.SwitchActiveUnreachable: "当前目标连续探测失败，已确认不通",
	failover.SwitchPrimaryRecovered:  "主目标已持续可达，切回主目标",
	failover.HoldNotConfigured:       "没有配置备用目标",
	failover.HoldDisabled:            "转发已停用，不做自动切换",
	failover.HoldQuotaBlocked:        "转发因本期流量配额用尽被阻断，期间不探测也不自动切换；账期重置、提高或移除配额后恢复",
	failover.HoldPaused:              "自动切换已暂停",
	failover.HoldAgentOffline:        "agent 离线，没有当前的探测结果，不做切换",
	failover.HoldHealthy:             "当前目标可用，无需切换",
	failover.HoldActiveUnmeasured:    "当前目标还没有可用的探测结果，不做切换",
	failover.HoldStandbyUnreachable:  "当前目标不通，但另一个目标也已确认不通，不切换",
	failover.HoldStandbyUnconfirmed:  "当前目标不通，另一个目标正在失败或刚恢复，尚未确认可用，暂不切换",
	failover.HoldStandbyUnmeasured:   "当前目标不通，但另一个目标无法探测，不做盲目切换",
	failover.HoldManual:              "已手动切到备用目标，不会自动切回；手动切回主目标后恢复自动切回",
	failover.HoldPrimaryUnconfirmed:  "正在使用备用目标，主目标尚未确认可达",
	failover.HoldDwell:               "主目标已恢复，等待持续可达满 5 分钟后切回",
	failover.HoldMinInterval:         "距离上次切换不足 3 分钟，暂不切换",
	failover.HoldHourlyCap:           "最近一小时自动切换已达 4 次，自动切换暂停，最早一次满一小时后恢复",
	"manual":                         "手动切换",
	"backup_removed":                 "备用目标被移除，回到主目标",
}

func failoverMessage(code string) string {
	if text, ok := failoverCodeText[code]; ok {
		return text
	}
	return code
}

type failoverStateRow struct {
	paused, manualHold bool
	pausedAt           time.Time
	lastError          string
	lastErrorAt        time.Time
}

func failoverStateOf(ctx context.Context, q querier, forwardID int64) (failoverStateRow, error) {
	var row failoverStateRow
	var paused, hold int
	var pausedAt, lastErrorAt string
	err := q.QueryRowContext(ctx, `SELECT paused,paused_at,manual_hold,last_error,last_error_at FROM forward_failover_states WHERE forward_id=?`, forwardID).
		Scan(&paused, &pausedAt, &hold, &row.lastError, &lastErrorAt)
	if isNoRows(err) {
		return row, nil
	}
	row.paused, row.manualHold = paused == 1, hold == 1
	row.pausedAt, row.lastErrorAt = parseTime(pausedAt), parseTime(lastErrorAt)
	return row, err
}

func failoverEvents(ctx context.Context, q querier, forwardID int64, limit int) ([]ForwardSwitchEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT at,from_target,to_target,cause,reason,operation_id,revision FROM forward_failover_events WHERE forward_id=? ORDER BY id DESC LIMIT ?`, forwardID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ForwardSwitchEvent{}
	for rows.Next() {
		var e ForwardSwitchEvent
		var at string
		if err = rows.Scan(&at, &e.From, &e.To, &e.Cause, &e.Reason, &e.OperationID, &e.Revision); err != nil {
			return nil, err
		}
		e.At, e.Message = parseTime(at), failoverMessage(e.Reason)
		out = append(out, e)
	}
	return out, rows.Err()
}

// failoverSnapshot is one consistent-enough read of what a decision needs.
type failoverSnapshot struct {
	forward         domain.PortForward
	state           failoverStateRow
	events          []ForwardSwitchEvent
	active, standby Reachability
	agent           probeAgent
	input           failover.Input
}

func (s *Store) failoverSnapshot(ctx context.Context, q querier, f domain.PortForward) (failoverSnapshot, error) {
	snap := failoverSnapshot{forward: f}
	var err error
	if snap.state, err = failoverStateOf(ctx, q, f.ID); err != nil {
		return snap, err
	}
	// The cap needs every automatic switch of the last hour; the bound is
	// far above what the limits allow in that time.
	if snap.events, err = failoverEvents(ctx, q, f.ID, 64); err != nil {
		return snap, err
	}
	if snap.agent, err = s.probeAgentOf(ctx, q, f.ServerID); err != nil {
		return snap, err
	}
	now := s.Now()
	blocked, err := forwardQuotaBlocked(ctx, q, f, now)
	if err != nil {
		return snap, err
	}
	meta := probeSubjectMeta{subject: probeSubject{agentproto.ProbeForward, f.ID}, serverID: f.ServerID, revision: f.Revision, enabled: f.Enabled, retired: f.Retired, network: f.Config.Network, quotaBlocked: blocked}
	row, err := probeStateOf(ctx, q, meta.subject)
	if err != nil {
		return snap, err
	}
	snap.active = effectiveReachability(meta, row, snap.agent, now)
	meta.subject.kind = agentproto.ProbeForwardStandby
	if row, err = probeStateOf(ctx, q, meta.subject); err != nil {
		return snap, err
	}
	snap.standby = effectiveReachability(meta, row, snap.agent, now)
	in := failover.Input{Now: now, Configured: f.Failover != nil, Enabled: f.Enabled && !f.Retired, QuotaBlocked: blocked, Paused: snap.state.paused, ManualHold: snap.state.manualHold,
		AgentOnline: snap.agent.online, Active: domain.ForwardTargetPrimary,
		ActiveProbe: failoverProbe(snap.active), StandbyProbe: failoverProbe(snap.standby)}
	if f.Failover != nil {
		in.Active = f.Failover.Active
	}
	for _, e := range snap.events {
		if in.LastSwitchAt.IsZero() {
			in.LastSwitchAt = e.At // newest first
		}
		if e.Cause == failover.CauseAuto {
			in.AutoSwitches = append(in.AutoSwitches, e.At)
		}
	}
	snap.input = in
	return snap, nil
}

// forwardQuotaBlocked reports whether an enabled forward is blocked by its
// traffic quota right now, judged the way the desired state judges it.
func forwardQuotaBlocked(ctx context.Context, q querier, f domain.PortForward, now time.Time) (bool, error) {
	if f.Limits.QuotaBytes <= 0 || !f.Enabled || f.Retired {
		return false, nil
	}
	var resetDay int
	if err := q.QueryRowContext(ctx, `SELECT quota_reset_day FROM servers WHERE id=?`, f.ServerID).Scan(&resetDay); err != nil && !isNoRows(err) {
		return false, err
	}
	quotas, err := ForwardQuotas(ctx, q, f.ServerID, resetDay, f.ID, now)
	if err != nil {
		return false, err
	}
	return quotas[f.ID].Exhausted, nil
}

func failoverProbe(r Reachability) failover.Probe {
	p := failover.Probe{State: r.State}
	if r.Since != nil {
		p.Since = *r.Since
	}
	return p
}

// ForwardFailoverState reads the failover state of one forward by its id.
func (s *Store) ForwardFailoverState(ctx context.Context, forwardID int64) (ForwardFailoverState, error) {
	f, err := s.GetPortForward(ctx, forwardID)
	if err != nil {
		return ForwardFailoverState{}, err
	}
	out := ForwardFailoverState{ForwardID: f.ID, ServerID: f.ServerID, Revision: f.Revision, Enabled: f.Enabled && !f.Retired, Targets: []ForwardTargetView{}, Events: []ForwardSwitchEvent{},
		Limits: ForwardFailoverLimits{MinSwitchIntervalSeconds: int(failover.MinSwitchInterval / time.Second), SwitchBackDwellSeconds: int(failover.SwitchBackDwell / time.Second), MaxSwitchesPerHour: failover.MaxSwitchesPerHour}}
	if err := s.RequireUnmanagedForward(ctx, s.db, f.ID); err != nil {
		if !errors.Is(err, ErrRouteOwned) {
			return out, err
		}
		out.Managed = true
	}
	snap, err := s.failoverSnapshot(ctx, s.db, f)
	if err != nil {
		return out, err
	}
	out.AgentOnline = snap.agent.online
	decision := failover.Decide(snap.input)
	out.Automatic = ForwardFailoverAutomatic{Code: decision.Code, Message: failoverMessage(decision.Code), Wanted: decision.Wanted, NotBefore: timePtr(decision.NotBefore)}
	if f.Failover == nil {
		out.Message = failoverMessage(failover.HoldNotConfigured)
		if out.Managed {
			out.Message = "由专线管理的转发不支持备用目标与故障切换"
			out.Automatic.Message = out.Message
		}
		return out, nil
	}
	out.Configured, out.Active = true, f.Failover.Active
	out.ActiveHost, out.ActivePort = f.ActiveTarget()
	out.Paused, out.PausedAt, out.ManualHold = snap.state.paused, timePtr(snap.state.pausedAt), snap.state.manualHold
	out.QuotaBlocked = snap.input.QuotaBlocked
	out.Automatic.LastError, out.Automatic.LastErrorAt = snap.state.lastError, timePtr(snap.state.lastErrorAt)
	out.SuspendedByCap = decision.SuspendedByCap
	for _, at := range snap.input.AutoSwitches {
		if !at.After(snap.input.Now) && snap.input.Now.Sub(at) < failover.Window {
			out.SwitchesLastHour++
		}
	}
	primary := ForwardTargetView{Role: domain.ForwardTargetPrimary, Host: f.Config.TargetHost, Port: f.Config.TargetPort, Active: out.Active == domain.ForwardTargetPrimary, Reachability: snap.standby}
	backup := ForwardTargetView{Role: domain.ForwardTargetBackup, Host: f.Failover.BackupHost, Port: f.Failover.BackupPort, Active: out.Active == domain.ForwardTargetBackup, Reachability: snap.standby}
	if primary.Active {
		primary.Reachability = snap.active
	} else {
		backup.Reachability = snap.active
	}
	out.Targets = []ForwardTargetView{primary, backup}
	if len(snap.events) > 0 {
		last := snap.events[0]
		out.LastSwitch = &last
		if last.To == out.Active {
			out.ActiveSince, out.ActiveCause, out.ActiveReason, out.ActiveMessage = timePtr(last.At), last.Cause, last.Reason, last.Message
		}
		out.Events = snap.events[:min(len(snap.events), 10)]
	}
	return out, nil
}

// forwardSwitchMeta travels with a request which changes the target in use.
// It is not part of the request hash: the hash covers what is changed, not
// why.
type forwardSwitchMeta struct {
	cause, reason string
}

// guardAutomaticSwitch repeats the limits inside the transaction which
// switches, so two evaluations of the same state cannot both pass them.
func (s *Store) guardAutomaticSwitch(ctx context.Context, q querier, f domain.PortForward) error {
	forwardID := f.ID
	// Blocked by its quota since the decision was read: nothing to switch.
	if blocked, err := forwardQuotaBlocked(ctx, q, f, s.Now()); err != nil {
		return err
	} else if blocked {
		return ErrFailoverSuppressed
	}
	state, err := failoverStateOf(ctx, q, forwardID)
	if err != nil {
		return err
	}
	if state.paused {
		return ErrFailoverSuppressed
	}
	events, err := failoverEvents(ctx, q, forwardID, 64)
	if err != nil {
		return err
	}
	now, recent := s.Now(), 0
	for i, e := range events {
		if i == 0 && now.Sub(e.At) < failover.MinSwitchInterval {
			return ErrFailoverSuppressed
		}
		if e.Cause == failover.CauseAuto && now.Sub(e.At) < failover.Window {
			recent++
		}
	}
	if recent >= failover.MaxSwitchesPerHour {
		return ErrFailoverSuppressed
	}
	return nil
}

// recordForwardSwitch stores what an update did to the target in use, in the
// transaction of the update. It returns the event when the target changed.
func (s *Store) recordForwardSwitch(ctx context.Context, q querier, before, after domain.PortForward, meta forwardSwitchMeta, operationID string) (*ForwardSwitchEvent, error) {
	from, to := domain.ForwardTargetPrimary, domain.ForwardTargetPrimary
	if before.Failover != nil {
		from = before.Failover.Active
	}
	if after.Failover != nil {
		to = after.Failover.Active
	}
	now := s.Now()
	if after.Failover == nil && before.Failover != nil {
		// Pause and hold belong to the pair of targets which is gone.
		if _, err := q.ExecContext(ctx, `DELETE FROM forward_failover_states WHERE forward_id=?`, after.ID); err != nil {
			return nil, err
		}
	}
	if from == to {
		return nil, nil
	}
	if meta.cause == "" {
		meta = forwardSwitchMeta{cause: failover.CauseConfig, reason: "backup_removed"}
	}
	event := ForwardSwitchEvent{At: now, From: from, To: to, Cause: meta.cause, Reason: meta.reason, Message: failoverMessage(meta.reason), OperationID: operationID, Revision: after.Revision}
	if _, err := q.ExecContext(ctx, `INSERT INTO forward_failover_events(forward_id,at,from_target,to_target,cause,reason,operation_id,revision) VALUES(?,?,?,?,?,?,?,?)`,
		after.ID, fmtTime(now), from, to, event.Cause, event.Reason, operationID, after.Revision); err != nil {
		return nil, err
	}
	if after.Failover == nil {
		return &event, nil
	}
	hold := event.Cause == failover.CauseManual && to == domain.ForwardTargetBackup
	_, err := q.ExecContext(ctx, `INSERT INTO forward_failover_states(forward_id,manual_hold,updated_at) VALUES(?,?,?)
 ON CONFLICT(forward_id) DO UPDATE SET manual_hold=excluded.manual_hold,last_error='',last_error_at='',updated_at=excluded.updated_at`, after.ID, b2i(hold), fmtTime(now))
	return &event, err
}

// ForwardSwitch is a switch which was accepted. Operation is the network
// operation to poll: accepted is not applied.
type ForwardSwitch struct {
	ForwardID  int64            `json:"forward_id"`
	ServerID   int64            `json:"server_id"`
	Name       string           `json:"name"`
	From       string           `json:"from"`
	To         string           `json:"to"`
	Cause      string           `json:"cause"`
	Reason     string           `json:"reason"`
	Message    string           `json:"message"`
	TargetHost string           `json:"target_host"`
	TargetPort int              `json:"target_port"`
	Operation  NetworkOperation `json:"operation"`
}

// switchForwardTarget moves a forward to target through the reviewed update
// path. The forward's own configuration is resubmitted unchanged, so every
// check of an edit applies, and the revision read here is the revision the
// update requires: a concurrent edit makes the switch fail instead of win.
func (s *Store) switchForwardTarget(ctx context.Context, f domain.PortForward, target, operationID string, meta forwardSwitchMeta, audit domain.AuditEvent) (ForwardSwitch, error) {
	out := ForwardSwitch{ForwardID: f.ID, ServerID: f.ServerID, Name: f.Name, To: target, Cause: meta.cause, Reason: meta.reason, Message: failoverMessage(meta.reason)}
	if f.Failover == nil {
		return out, ErrFailoverNotConfigured
	}
	if f.Retired {
		return out, ErrForwardRetired
	}
	if f.Failover.Active == target {
		return out, ErrFailoverAlreadyActive
	}
	out.From = f.Failover.Active
	if operationID == "" {
		var err error
		if operationID, err = newProbeRequestID(); err != nil {
			return out, err
		}
	}
	config := f.Config
	request := PortForwardRequest{ID: operationID, Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Name: f.Name, Enabled: f.Enabled, Config: &config, Activate: target, switchMeta: meta}
	view, err := s.PreviewPortForward(ctx, request)
	if err != nil {
		return out, err
	}
	if !view.Ready {
		var failed []string
		for _, c := range view.Checks {
			if !c.Ready {
				failed = append(failed, c.Message)
			}
		}
		return out, fmt.Errorf("%w：%s", ErrNetworkNotReady, strings.Join(failed, "；"))
	}
	request.ExpectedImpact = view.Impact.Token
	out.Operation, err = s.RequestReviewedPortForward(ctx, request, audit)
	if err != nil {
		return out, err
	}
	after := f
	fo := *f.Failover
	fo.Active = target
	after.Failover = &fo
	out.TargetHost, out.TargetPort = after.ActiveTarget()
	return out, nil
}

// SwitchForwardTarget is the operator's switch. operationID makes a retry
// after a lost response return the first attempt instead of switching again;
// empty generates one. A manual switch is not subject to the automatic
// limits, and moving to the backup by hand turns the automatic return off.
func (s *Store) SwitchForwardTarget(ctx context.Context, forwardID int64, target, operationID string, audit domain.AuditEvent) (ForwardSwitch, error) {
	if !failover.Valid(target) || (operationID != "" && !networkconfig.ValidIdentity(operationID)) {
		return ForwardSwitch{}, fmt.Errorf("%w: target 须为 primary 或 backup，operation_id 须为 32 位小写十六进制", ErrForwardFailover)
	}
	f, err := s.GetPortForward(ctx, forwardID)
	if err != nil {
		return ForwardSwitch{}, err
	}
	if err := s.RequireUnmanagedForward(ctx, s.db, f.ID); err != nil {
		return ForwardSwitch{}, err
	}
	if operationID != "" {
		// A retry: the switch this id made is the answer.
		var to, cause, reason string
		err := s.db.QueryRowContext(ctx, `SELECT to_target,cause,reason FROM forward_failover_events WHERE forward_id=? AND operation_id=?`, f.ID, operationID).Scan(&to, &cause, &reason)
		if err == nil {
			if to != target {
				return ForwardSwitch{}, ErrNetworkOperationConflict
			}
			op, err := s.NetworkOperation(ctx, operationID)
			if err != nil {
				return ForwardSwitch{}, err
			}
			host, port := f.ActiveTarget()
			return ForwardSwitch{ForwardID: f.ID, ServerID: f.ServerID, Name: f.Name, From: failover.Other(to), To: to, Cause: cause, Reason: reason, Message: failoverMessage(reason), TargetHost: host, TargetPort: port, Operation: op}, nil
		}
		if !isNoRows(err) {
			return ForwardSwitch{}, err
		}
	}
	return s.switchForwardTarget(ctx, f, target, operationID, forwardSwitchMeta{cause: failover.CauseManual, reason: "manual"}, audit)
}

// EvaluateForwardFailover decides for one forward from the current stored
// state and carries an automatic switch out. It is safe to call at any time
// and any number of times: the inputs are re-read on every call, and a switch
// changes them. A nil switch with a nil error means nothing was to be done.
func (s *Store) EvaluateForwardFailover(ctx context.Context, forwardID int64) (*ForwardSwitch, failover.Decision, error) {
	f, err := s.GetPortForward(ctx, forwardID)
	if err != nil {
		return nil, failover.Decision{}, err
	}
	if f.Failover == nil || f.Retired || !f.Enabled {
		return nil, failover.Decision{Code: failover.HoldNotConfigured}, nil
	}
	snap, err := s.failoverSnapshot(ctx, s.db, f)
	if err != nil {
		return nil, failover.Decision{}, err
	}
	decision := failover.Decide(snap.input)
	if !decision.Switch {
		return nil, decision, nil
	}
	done, err := s.switchForwardTarget(ctx, f, decision.To, "", forwardSwitchMeta{cause: failover.CauseAuto, reason: decision.Code}, domain.AuditEvent{Username: "system"})
	if err != nil {
		if errors.Is(err, ErrNetworkConflict) || errors.Is(err, ErrFailoverSuppressed) || errors.Is(err, ErrFailoverAlreadyActive) {
			// Someone else changed the forward first; the next evaluation
			// reads the new state.
			return nil, decision, nil
		}
		text := err.Error()
		if len(text) > 1000 {
			text = text[:1000]
		}
		now := fmtTime(s.Now())
		_, _ = s.db.ExecContext(ctx, `INSERT INTO forward_failover_states(forward_id,last_error,last_error_at,updated_at) VALUES(?,?,?,?)
 ON CONFLICT(forward_id) DO UPDATE SET last_error=excluded.last_error,last_error_at=excluded.last_error_at,updated_at=excluded.updated_at`, f.ID, text, now, now)
		return nil, decision, err
	}
	return &done, decision, nil
}

// FailoverForwards lists the forwards automatic switching looks at.
func (s *Store) FailoverForwards(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM port_forwards WHERE backup_host<>'' AND enabled=1 AND retired=0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetForwardFailoverPaused pauses or resumes automatic switching of one
// forward. Manual switching stays available while paused. It changes no
// configuration and no revision.
func (s *Store) SetForwardFailoverPaused(ctx context.Context, forwardID int64, paused bool, audit domain.AuditEvent) (ForwardFailoverState, error) {
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, forwardID))
		if err != nil {
			return err
		}
		if err := s.RequireUnmanagedForward(ctx, tx, f.ID); err != nil {
			return err
		}
		if f.Failover == nil {
			return ErrFailoverNotConfigured
		}
		state, err := failoverStateOf(ctx, tx, f.ID)
		if err != nil || state.paused == paused {
			return err
		}
		now, pausedAt := fmtTime(s.Now()), ""
		if paused {
			pausedAt = now
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO forward_failover_states(forward_id,paused,paused_at,updated_at) VALUES(?,?,?,?)
 ON CONFLICT(forward_id) DO UPDATE SET paused=excluded.paused,paused_at=excluded.paused_at,updated_at=excluded.updated_at`, f.ID, b2i(paused), pausedAt, now); err != nil {
			return err
		}
		audit.Action, audit.Target = "forward.failover_resume", fmt.Sprint(f.ID)
		if paused {
			audit.Action = "forward.failover_pause"
		}
		return s.addAudit(ctx, tx, audit)
	})
	if err != nil {
		return ForwardFailoverState{}, err
	}
	return s.ForwardFailoverState(ctx, forwardID)
}

// standbySubjectsOf lists the forwards of a server which have a standby
// target to report on.
func standbySubjectsOf(ctx context.Context, q querier, serverID int64) (map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM port_forwards WHERE server_id=? AND enabled=1 AND retired=0 AND backup_host<>''`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
