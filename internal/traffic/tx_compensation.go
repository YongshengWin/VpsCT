package traffic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"ctlvps/internal/agentproto"
)

// A queue can reset independently of its interface. Compare changes in the
// queue/NIC gap only within one continuous generation. Keep a high-water mark
// so alternating read skew cannot turn into a charge on every other poll.
type queueBaseline struct {
	agentproto.TxQueue
	Generation             string
	PeakBytes, PeakPackets int64
}

type queueSnapshot struct {
	Source     string
	Sequence   int64
	Interfaces map[string]queueBaseline
}

func queueDelta(old queueBaseline, q agentproto.TxQueue, generation string) (queueBaseline, int64, string) {
	b, p := q.Bytes-q.NICBytes, q.Packets-q.NICPackets
	next := queueBaseline{TxQueue: q, Generation: generation, PeakBytes: b, PeakPackets: p}
	if old.Generation != generation || old.Kind != q.Kind || old.Handle != q.Handle ||
		q.Bytes < old.Bytes || q.Packets < old.Packets || q.NICBytes < old.NICBytes || q.NICPackets < old.NICPackets {
		return next, 0, "baseline"
	}
	extra, packets := b-old.PeakBytes, p-old.PeakPackets
	next.PeakBytes = max(b, old.PeakBytes)
	next.PeakPackets = max(p, old.PeakPackets)
	if q.NICBytes > old.NICBytes && q.Bytes == old.Bytes {
		return next, 0, "unavailable"
	}
	if extra <= 0 || packets <= 0 {
		return next, 0, "active"
	}
	// Require evidence of additional segments. Exclude implausible header sizes
	// (including whole unrelated packets) and queues advancing without NIC TX.
	if extra/packets < 28 || extra/packets > 256 || extra > q.NICBytes-old.NICBytes {
		return next, 0, "inconsistent"
	}
	return next, extra, "active"
}

func nextQueueSnapshot(prev queueSnapshot, policy agentproto.NetworkBillingPolicy, hb agentproto.Heartbeat, revision int64) (queueSnapshot, int64, string) {
	var empty queueSnapshot
	snap, r := hb.Metrics.Network, hb.TxCompensation
	if r == nil {
		return empty, 0, "waiting"
	}
	if r.Revision != revision || snap == nil || (snap.Status != "ok" && snap.Status != "incomplete") {
		return empty, 0, "unavailable"
	}
	next := queueSnapshot{Source: snap.CollectorID + ":" + snap.BootID, Sequence: snap.Sequence, Interfaces: map[string]queueBaseline{}}
	if prev.Source != next.Source {
		prev = empty
	}
	if prev.Sequence >= next.Sequence {
		return prev, 0, "stale"
	}
	queues := map[string]agentproto.TxQueue{}
	for _, q := range r.Queues {
		queues[q.InterfaceID] = q
	}
	if policy.Mode == "legacy" && hb.Metrics.Interface == "" && snap.Status != "ok" {
		return empty, 0, "unavailable"
	}
	var total int64
	status := "active"
	for _, n := range snap.Interfaces {
		if policy.Mode == "legacy" {
			if !agentproto.LegacyNetworkIncluded(n.Name, hb.Metrics.Interface) {
				continue
			}
		} else if !slices.Contains(policy.InterfaceIDs, n.ID) {
			continue
		}
		q, ok := queues[n.ID]
		if !ok || !n.CountersValid || q.NICBytes < n.Tx {
			return empty, 0, "unavailable"
		}
		base, delta, state := queueDelta(prev.Interfaces[n.ID], q, n.Generation)
		next.Interfaces[n.ID] = base
		if state == "unavailable" {
			return empty, 0, state
		}
		if state == "inconsistent" || (state == "baseline" && status == "active") {
			status = state
		}
		if delta > math.MaxInt64-total {
			return empty, 0, "inconsistent"
		}
		total += delta
	}
	if len(next.Interfaces) == 0 || (policy.Mode == "interfaces" && len(next.Interfaces) != len(policy.InterfaceIDs)) {
		return empty, 0, "unavailable"
	}
	if status != "active" {
		return next, 0, status
	}
	return next, total, status
}

// settleTx is called inside the NIC ledger transaction only on accepted
// observations. Disabling discards the baseline but retains past daily totals.
func settleTx(ctx context.Context, tx *sql.Tx, id int64, policy agentproto.NetworkBillingPolicy, hb agentproto.Heartbeat, ts time.Time, rawTX int64, reset bool) error {
	var revision int64
	var at, status, raw string
	err := tx.QueryRowContext(ctx, `SELECT s.tx_compensation_revision,COALESCE(t.sampled_at,''),COALESCE(t.baseline,'')
  FROM servers s LEFT JOIN server_tx_state t ON t.server_id=s.id WHERE s.id=? AND s.tx_compensation=1`, id).Scan(&revision, &at, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var prev, next queueSnapshot
	var extra int64
	if reset {
		status = "baseline"
	} else {
		if last, e := time.Parse(time.RFC3339Nano, at); e == nil && !ts.After(last) {
			return nil
		}
		if raw != "" {
			if err = json.Unmarshal([]byte(raw), &prev); err != nil {
				return err
			}
		}
		next, extra, status = nextQueueSnapshot(prev, policy, hb, revision)
		if status == "stale" {
			return nil
		}
		if extra > rawTX {
			status, extra = "inconsistent", 0
		}
	}
	if extra > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO server_tx_daily(server_id,bucket,extra) VALUES (?,?,?)
   ON CONFLICT(server_id,bucket) DO UPDATE SET extra=extra+excluded.extra`, id, ts.UTC().Format("2006-01-02"), extra); err != nil {
			return err
		}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO server_tx_state(server_id,sampled_at,status,baseline) VALUES (?,?,?,?)
 ON CONFLICT(server_id) DO UPDATE SET sampled_at=excluded.sampled_at,status=excluded.status,baseline=excluded.baseline`, id, ts.UTC().Format(time.RFC3339Nano), status, string(data))
	return err
}
