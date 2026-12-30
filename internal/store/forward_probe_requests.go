package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// On-demand probes. A request is stored, handed to the agent in its next
// heartbeat response and completed by the result the agent reports. The agent
// decides nothing about the target: the request names a forward it already
// probes.

type probeRequestResult struct {
	Outcome   string    `json:"outcome"` // ok | fail | unsupported | skipped
	Reason    string    `json:"reason,omitempty"`
	LatencyUS int64     `json:"latency_us,omitempty"`
	Failures  int       `json:"failures,omitempty"`
	At        time.Time `json:"at"`
}

// ProbeRequestOutcome is what one on-demand probe measured.
type ProbeRequestOutcome struct {
	// Outcome is ok, fail, unsupported or skipped.
	Outcome   string    `json:"outcome"`
	Reason    string    `json:"reason,omitempty"`
	Message   string    `json:"message"`
	LatencyMS *float64  `json:"latency_ms,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// ProbeRequest is an on-demand probe, pollable by ID.
type ProbeRequest struct {
	ID        string `json:"id"`
	ForwardID int64  `json:"forward_id"`
	ServerID  int64  `json:"server_id"`
	// Status: queued (waiting for the agent's next heartbeat), sent (handed
	// to the agent), done (Result is set) or expired (the agent did not
	// answer before ExpiresAt; nothing was measured).
	Status     string     `json:"status"`
	Message    string     `json:"message"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	SentAt     *time.Time `json:"sent_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// Result is the single probe this request triggered. The forward's
	// derived state, with hysteresis, is Reachability.
	Result       *ProbeRequestOutcome `json:"result,omitempty"`
	Reachability *Reachability        `json:"reachability,omitempty"`
}

const probeRequestCols = `id,subject_kind,subject_id,server_id,status,created_at,sent_at,finished_at,result`

var probeRequestText = map[string]string{
	"queued":  "已排队，等待 agent 下一次心跳领取",
	"sent":    "已下发给 agent，等待探测结果",
	"done":    "探测完成",
	"expired": "agent 未在期限内返回结果，本次没有测得任何数据",
}

func (s *Store) scanProbeRequest(sc interface{ Scan(...any) error }) (ProbeRequest, string, error) {
	var r ProbeRequest
	var kind, created, sent, finished, raw string
	err := sc.Scan(&r.ID, &kind, &r.ForwardID, &r.ServerID, &r.Status, &created, &sent, &finished, &raw)
	if isNoRows(err) {
		return r, kind, ErrNotFound
	}
	if err != nil {
		return r, kind, err
	}
	r.CreatedAt = parseTime(created)
	r.ExpiresAt = r.CreatedAt.Add(ProbeRequestTTL)
	r.SentAt, r.FinishedAt = timePtr(parseTime(sent)), timePtr(parseTime(finished))
	if (r.Status == "queued" || r.Status == "sent") && s.Now().After(r.ExpiresAt) {
		r.Status = "expired" // presented at once; PendingProbeRequests persists it
	}
	r.Message = probeRequestText[r.Status]
	if raw != "" {
		var result probeRequestResult
		if err = json.Unmarshal([]byte(raw), &result); err != nil {
			return r, kind, err
		}
		outcome := ProbeRequestOutcome{Outcome: result.Outcome, Reason: result.Reason, CheckedAt: result.At}
		switch result.Outcome {
		case agentproto.ProbeOK:
			outcome.LatencyMS = usToMS(result.LatencyUS)
			outcome.Message = "TCP 握手成功"
		case agentproto.ProbeFail:
			outcome.Message = "TCP 握手失败：" + probeFailureText[result.Reason]
		default:
			outcome.Message = probeReasonText[result.Reason]
		}
		r.Result = &outcome
	}
	return r, kind, nil
}

func newProbeRequestID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// RequestForwardProbe queues one immediate probe of a forward. id is the
// caller's idempotency key (32 lowercase hex digits) or empty to have one
// generated. While a request for the forward is still waiting, that request
// is returned instead of queueing another one, so repeating the call cannot
// multiply probes. created reports whether a new request was stored.
func (s *Store) RequestForwardProbe(ctx context.Context, forwardID int64, id string) (ProbeRequest, bool, error) {
	if id != "" && !networkconfig.ValidIdentity(id) {
		return ProbeRequest{}, false, fmt.Errorf("%w：operation_id 须为 32 位小写十六进制", ErrProbeUnavailable)
	}
	var out ProbeRequest
	created := false
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		created = false
		meta, err := forwardProbeMeta(ctx, tx, forwardID, s.Now())
		if err != nil {
			return err
		}
		if id != "" {
			existing, kind, err := s.scanProbeRequest(tx.QueryRowContext(ctx, `SELECT `+probeRequestCols+` FROM forward_probe_requests WHERE id=?`, id))
			if err == nil {
				if kind != agentproto.ProbeForward || existing.ForwardID != forwardID {
					return ErrProbeRequestConflict
				}
				out = existing
				return nil
			}
			if err != ErrNotFound {
				return err
			}
		}
		if meta.retired || !meta.enabled {
			return fmt.Errorf("%w：转发已停用或正在清理", ErrProbeUnavailable)
		}
		if meta.quotaBlocked {
			return fmt.Errorf("%w：转发因流量配额用尽被阻断，agent 不探测", ErrProbeUnavailable)
		}
		agent, err := s.probeAgentOf(ctx, tx, meta.serverID)
		if err != nil {
			return err
		}
		if !agent.supported {
			return ErrProbeAgentUpgrade
		}
		now := s.Now()
		cutoff := fmtTime(now.Add(-ProbeRequestTTL))
		waiting, _, err := s.scanProbeRequest(tx.QueryRowContext(ctx, `SELECT `+probeRequestCols+` FROM forward_probe_requests WHERE subject_kind='forward' AND subject_id=? AND status IN ('queued','sent') AND created_at>=? ORDER BY created_at DESC LIMIT 1`, forwardID, cutoff))
		if err == nil {
			out = waiting
			return nil
		}
		if err != ErrNotFound {
			return err
		}
		var active int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM forward_probe_requests WHERE server_id=? AND status IN ('queued','sent') AND created_at>=?`, meta.serverID, cutoff).Scan(&active); err != nil {
			return err
		}
		if active >= agentproto.MaxProbeRequests {
			return ErrProbeBusy
		}
		if id == "" {
			if id, err = newProbeRequestID(); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO forward_probe_requests(id,subject_kind,subject_id,server_id,status,created_at) VALUES(?,'forward',?,?,'queued',?)`, id, forwardID, meta.serverID, fmtTime(now)); err != nil {
			return err
		}
		created = true
		out, _, err = s.scanProbeRequest(tx.QueryRowContext(ctx, `SELECT `+probeRequestCols+` FROM forward_probe_requests WHERE id=?`, id))
		return err
	})
	if err != nil {
		return ProbeRequest{}, false, err
	}
	return out, created, nil
}

// ForwardProbeRequest returns an on-demand probe by ID together with the
// forward's current reachability.
func (s *Store) ForwardProbeRequest(ctx context.Context, id string) (ProbeRequest, error) {
	if !networkconfig.ValidIdentity(id) {
		return ProbeRequest{}, ErrNotFound
	}
	r, kind, err := s.scanProbeRequest(s.db.QueryRowContext(ctx, `SELECT `+probeRequestCols+` FROM forward_probe_requests WHERE id=?`, id))
	if err != nil {
		return r, err
	}
	if kind == agentproto.ProbeForward {
		if current, err := s.ForwardReachability(ctx, r.ForwardID); err == nil {
			r.Reachability = &current
		} else if err != ErrNotFound {
			return r, err
		}
	}
	return r, nil
}

// PendingProbeRequests hands the queued requests of a server to its agent and
// marks them sent. A request is delivered once; an agent which restarts before
// answering lets it expire.
func (s *Store) PendingProbeRequests(ctx context.Context, serverID int64) ([]agentproto.ProbeRequest, error) {
	var out []agentproto.ProbeRequest
	now := s.Now()
	// The common heartbeat has nothing queued and must not write.
	var waiting int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM forward_probe_requests WHERE server_id=? AND status IN ('queued','sent')`, serverID).Scan(&waiting); err != nil || waiting == 0 {
		return nil, err
	}
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		out = nil
		if _, err := tx.ExecContext(ctx, `UPDATE forward_probe_requests SET status='expired',finished_at=? WHERE server_id=? AND status IN ('queued','sent') AND created_at<?`, fmtTime(now), serverID, fmtTime(now.Add(-ProbeRequestTTL))); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,subject_kind,subject_id FROM forward_probe_requests WHERE server_id=? AND status='queued' ORDER BY created_at,id LIMIT ?`, serverID, agentproto.MaxProbeRequests)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r agentproto.ProbeRequest
			if err = rows.Scan(&r.ID, &r.Kind, &r.Subject); err != nil {
				rows.Close()
				return err
			}
			if r.Kind == agentproto.ProbeForward {
				r.Kind = ""
			}
			out = append(out, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, r := range out {
			if _, err = tx.ExecContext(ctx, `UPDATE forward_probe_requests SET status='sent',sent_at=? WHERE id=? AND status='queued'`, fmtTime(now), r.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
