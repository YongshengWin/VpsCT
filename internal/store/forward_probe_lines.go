package store

import (
	"context"
	"fmt"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/reachability"
)

// Line reachability. A line is reachable only when every hop was measured
// reachable. A hop which is down decides the line; a hop which cannot be
// measured keeps the line from being called reachable but is not a failure.

var lineStateText = map[string]string{
	reachability.Reachable:   "各段探测均可达",
	reachability.Degraded:    "有一段探测不稳定",
	reachability.Unreachable: "有一段探测不通",
	reachability.Unknown:     "有一段还没有可用的探测结果",
	reachability.Unsupported: "有一段无法探测，整条线路不能判定为可达",
}

func composeLine(kind, id string, hops []LineHop) LineReachability {
	out := LineReachability{Kind: kind, ID: id, Hops: hops}
	states := make([]string, len(hops))
	total, all := 0.0, len(hops) > 0
	for i, hop := range hops {
		states[i] = hop.State
		if hop.State == reachability.Reachable && hop.LatencyMS != nil {
			total += *hop.LatencyMS
		} else {
			all = false
		}
	}
	state, deciding := reachability.Compose(states)
	out.State, out.Message = state, lineStateText[state]
	if deciding >= 0 {
		hop := hops[deciding]
		index := deciding
		out.DecidingHop, out.Reason = &index, hop.Reason
		out.Message = fmt.Sprintf("%s：第 %d 段（%s）%s", lineStateText[state], deciding+1, hop.Label, hop.Message)
	} else if all {
		out.LatencyMS = &total
	}
	return out
}

func lineUnavailable(kind, id, reason, message string, hops []LineHop) LineReachability {
	return LineReachability{Kind: kind, ID: id, State: reachability.Unknown, Reason: reason, Message: message, Hops: hops}
}

func (s *Store) forwardHop(ctx context.Context, index int, label string, forwardID int64) (LineHop, error) {
	r, err := s.ForwardReachability(ctx, forwardID)
	if err == ErrNotFound {
		// The line still names a forward which has been cleaned up.
		return LineHop{Index: index, Label: label, ForwardID: forwardID, Reachability: Reachability{SubjectKind: agentproto.ProbeForward, SubjectID: forwardID,
			State: reachability.Unknown, Reason: ProbeReasonRetired, Message: probeReasonText[ProbeReasonRetired], Method: "tcp_connect"}}, nil
	}
	return LineHop{Index: index, Label: label, ForwardID: forwardID, Reachability: r}, err
}

func (s *Store) accessRouteLine(ctx context.Context, r AccessRoute) (LineReachability, error) {
	entryLabel := "入口 → 落地"
	if r.IXForwardID > 0 {
		entryLabel = "入口 → 中转"
	}
	entry, err := s.forwardHop(ctx, 0, entryLabel, r.EntryForwardID)
	if err != nil {
		return LineReachability{}, err
	}
	hops := []LineHop{entry}
	if r.IXForwardID > 0 {
		ix, err := s.forwardHop(ctx, 1, "中转 → 落地", r.IXForwardID)
		if err != nil {
			return LineReachability{}, err
		}
		hops = append(hops, ix)
	}
	if r.Stage != "applied" {
		return lineUnavailable("access_route", r.ID, ProbeReasonNotApplied, "线路尚未完成应用或已停止（阶段 "+r.Stage+"），各段状态仅供参考", hops), nil
	}
	return composeLine("access_route", r.ID, hops), nil
}

// AccessRouteReachability composes the forwards of a two- or three-server
// line and names the hop which fails.
func (s *Store) AccessRouteReachability(ctx context.Context, id string) (LineReachability, error) {
	r, err := s.AccessRoute(ctx, id)
	if err != nil {
		return LineReachability{}, err
	}
	return s.accessRouteLine(ctx, r)
}

func (s *Store) transitLine(ctx context.Context, t ManagedTransit) (LineReachability, error) {
	hop := LineHop{Index: 0, Label: "入口 → 落地", NodeID: t.EntryNodeID}
	meta := probeSubjectMeta{subject: probeSubject{agentproto.ProbeNode, t.EntryNodeID}, serverID: t.EntryServerID, enabled: true, retired: t.Stage == "retired"}
	if t.Protocol == "wireguard" && !meta.retired {
		hop.Reachability = Reachability{SubjectKind: agentproto.ProbeNode, SubjectID: t.EntryNodeID, ServerID: t.EntryServerID, State: reachability.Unsupported,
			Reason: ProbeReasonWireGuard, Message: probeReasonText[ProbeReasonWireGuard], Method: "tcp_connect"}
	} else {
		r, err := s.reachabilityOf(ctx, s.db, meta)
		if err != nil {
			return LineReachability{}, err
		}
		hop.Reachability = r
	}
	hops := []LineHop{hop}
	if t.Stage != "applied" {
		return lineUnavailable("transit", t.ID, ProbeReasonNotApplied, "中转尚未完成应用或已退役（阶段 "+t.Stage+"）", hops), nil
	}
	return composeLine("transit", t.ID, hops), nil
}

// ManagedTransitReachability reports the entry-to-landing hop of a managed
// transit: measured for SS-2022, unsupported for WireGuard.
func (s *Store) ManagedTransitReachability(ctx context.Context, id string) (LineReachability, error) {
	t, err := s.ManagedTransit(ctx, id)
	if err != nil {
		return LineReachability{}, err
	}
	return s.transitLine(ctx, t)
}

// ServerReachability returns, in one read, the reachability of every forward
// of a server with a short series for a sparkline, and the line state of
// every access route and managed transit the server takes part in.
func (s *Store) ServerReachability(ctx context.Context, serverID int64) (ServerReachability, error) {
	out := ServerReachability{ServerID: serverID, Forwards: []Reachability{}, Routes: []LineReachability{}, Transits: []LineReachability{}}
	agent, err := s.probeAgentOf(ctx, s.db, serverID)
	if err != nil {
		return out, err
	}
	out.AgentSupported = agent.supported
	states := map[probeSubject]*probeRow{}
	rows, err := s.db.QueryContext(ctx, `SELECT `+probeStateCols+` FROM forward_probe_states WHERE server_id=?`, serverID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		key, row, err := scanProbeRow(rows)
		if err != nil {
			rows.Close()
			return out, err
		}
		states[key] = &row
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	recent := map[int64][]ProbePoint{}
	since := s.Now().Add(-probeSparkline).Truncate(ProbeBucket).Unix()
	rows, err = s.db.QueryContext(ctx, `SELECT h.subject_id,h.bucket,h.ok,h.fail,h.latency_sum_us,h.latency_min_us,h.latency_max_us FROM forward_probe_history h
 JOIN port_forwards f ON f.id=h.subject_id WHERE h.subject_kind='forward' AND f.server_id=? AND h.bucket>=? ORDER BY h.subject_id,h.bucket`, serverID, since)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id, bucket, ok, fail, sum, lo, hi int64
		if err = rows.Scan(&id, &bucket, &ok, &fail, &sum, &lo, &hi); err != nil {
			rows.Close()
			return out, err
		}
		recent[id] = append(recent[id], probePoint(bucket, ok, fail, sum, lo, hi))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT id,revision,enabled,retired,COALESCE(json_extract(config,'$.network'),'') FROM port_forwards WHERE server_id=? ORDER BY id`, serverID)
	if err != nil {
		return out, err
	}
	now := s.Now()
	blocked, err := quotaBlockedForwards(ctx, s.db, serverID, 0, now)
	if err != nil {
		rows.Close()
		return out, err
	}
	for rows.Next() {
		meta := probeSubjectMeta{serverID: serverID}
		var enabled, retired int
		if err = rows.Scan(&meta.subject.id, &meta.revision, &enabled, &retired, &meta.network); err != nil {
			rows.Close()
			return out, err
		}
		meta.subject.kind, meta.enabled, meta.retired = agentproto.ProbeForward, enabled == 1, retired == 1
		meta.quotaBlocked = meta.enabled && !meta.retired && blocked[meta.subject.id]
		r := effectiveReachability(meta, states[meta.subject], agent, now)
		r.Recent = recent[meta.subject.id]
		out.Forwards = append(out.Forwards, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	routes, err := s.AccessRoutes(ctx, serverID)
	if err != nil {
		return out, err
	}
	for _, r := range routes {
		line, err := s.accessRouteLine(ctx, r)
		if err != nil {
			return out, err
		}
		out.Routes = append(out.Routes, line)
	}
	var transits []ManagedTransit
	trows, err := s.db.QueryContext(ctx, `SELECT `+transitCols+` FROM managed_transits WHERE entry_server_id=? OR landing_server_id=? ORDER BY created_at DESC LIMIT 256`, serverID, serverID)
	if err != nil {
		return out, err
	}
	for trows.Next() {
		t, err := scanTransit(trows)
		if err != nil {
			trows.Close()
			return out, err
		}
		transits = append(transits, t)
	}
	err = trows.Err()
	trows.Close()
	if err != nil {
		return out, err
	}
	for _, t := range transits {
		line, err := s.transitLine(ctx, t)
		if err != nil {
			return out, err
		}
		out.Transits = append(out.Transits, line)
	}
	return out, nil
}
