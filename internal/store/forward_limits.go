package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

// ForwardBlockedQuota is the value of PortForwardView.Blocked for a forward
// stopped because its traffic quota is used up.
const ForwardBlockedQuota = "quota"

// setForwardLimits stores the quota and the bandwidth ceiling of a forward.
// It runs in the transaction which created or revised the forward, so the
// network generation already moved and the limits are published with it.
func setForwardLimits(ctx context.Context, tx *sql.Tx, f *domain.PortForward, limits domain.ForwardLimits) error {
	limits, err := limits.Normalize()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE port_forwards SET quota_bytes=?,quota_billing=?,rate_up=?,rate_down=? WHERE id=?`,
		limits.QuotaBytes, limits.QuotaBilling, limits.RateUp, limits.RateDown, f.ID); err != nil {
		return err
	}
	f.Limits = limits
	return nil
}

// ForwardQuotaCounter is the raw period usage of a forward which has a quota.
type ForwardQuotaCounter struct {
	ForwardID  int64
	QuotaBytes int64
	Billing    string
	Up, Down   int64
}

// ForwardQuotaCounters sums the forward ledger of every live forward with a
// quota on one server, over the same daily buckets ServerQuotaCounters reads
// for the server's own quota. forwardID narrows it to one forward; zero
// reads them all.
func ForwardQuotaCounters(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, serverID, forwardID int64, from, to time.Time) ([]ForwardQuotaCounter, error) {
	rows, err := q.QueryContext(ctx, `SELECT f.id,f.quota_bytes,f.quota_billing,
 COALESCE((SELECT SUM(up) FROM traffic_daily WHERE subject='forward' AND subject_id=f.id AND bucket BETWEEN ?1 AND ?2),0),
 COALESCE((SELECT SUM(down) FROM traffic_daily WHERE subject='forward' AND subject_id=f.id AND bucket BETWEEN ?1 AND ?2),0)
 FROM port_forwards f WHERE f.server_id=?3 AND f.quota_bytes>0 AND f.retired=0 AND (?4=0 OR f.id=?4) ORDER BY f.id`,
		from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"), serverID, forwardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ForwardQuotaCounter
	for rows.Next() {
		var c ForwardQuotaCounter
		if err := rows.Scan(&c.ForwardID, &c.QuotaBytes, &c.Billing, &c.Up, &c.Down); err != nil {
			return nil, err
		}
		if !domain.ValidTrafficTotals(c.Up, c.Down) {
			return nil, invalidTrafficTotals()
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ForwardQuotas judges every live forward of a server which has a quota. The
// quota follows the reset day of the server and reads the forward's own
// ledger. forwardID narrows the result to one forward; zero judges them all.
func ForwardQuotas(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, serverID int64, resetDay int, forwardID int64, now time.Time) (map[int64]domain.ForwardQuotaUsage, error) {
	start, _ := domain.QuotaWindow(now, resetDay)
	counters, err := ForwardQuotaCounters(ctx, q, serverID, forwardID, start, now)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]domain.ForwardQuotaUsage, len(counters))
	for _, c := range counters {
		out[c.ForwardID] = domain.ForwardQuota(c.Billing, c.QuotaBytes, c.Up, c.Down, now, resetDay)
	}
	return out, nil
}

// PortForwardViewByID is the list row of one forward.
func (s *Store) PortForwardViewByID(ctx context.Context, id int64) (PortForwardView, error) {
	f, err := s.GetPortForward(ctx, id)
	if err != nil {
		return PortForwardView{}, err
	}
	views, err := s.PortForwardViews(ctx, f.ServerID)
	if err != nil {
		return PortForwardView{}, err
	}
	for _, v := range views {
		if v.ID == id {
			return v, nil
		}
	}
	return PortForwardView{}, ErrNotFound
}

// ForwardLimitsPreview states what the limits of a reviewed forward will do.
type ForwardLimitsPreview struct {
	// Limits is what will be stored; Previous what is stored now, when it
	// differs.
	Limits   domain.ForwardLimits  `json:"limits"`
	Previous *domain.ForwardLimits `json:"previous,omitempty"`
	// Quota is this period's usage judged with the reviewed quota.
	Quota *domain.ForwardQuotaUsage `json:"quota,omitempty"`
	// BlocksNow: the usage already reached the reviewed quota, so an enabled
	// forward is blocked as soon as the change is applied.
	BlocksNow bool `json:"blocks_now"`
	// ResumesNow: the forward is blocked by its stored quota and the reviewed
	// one lifts that.
	ResumesNow bool `json:"resumes_now"`
	// Consequences are the behaviours of the limits, stated before saving.
	Consequences []string `json:"consequences"`
}

// ForwardQuotaConsequences and ForwardRateConsequences are what an operator
// has to know before limiting a forward. Every line describes the rules and
// the accounting as implemented; none promises a rate.
var ForwardQuotaConsequences = []string{
	"配额统计该转发自身的流量账本，账期跟随所属服务器的重置日；服务器未设重置日时按最近 30 个 UTC 日期滚动统计",
	"计费方式与服务器、分享相同：先汇总整个账期的入站与出站，再按所选方式计算一次",
	"转发的每个字节会被本机接收一次、发出一次，入站与出站通常接近；双向计费约为单方向的两倍",
	"用量达到配额后转发被阻断：不再接受新连接，已建立的连接被切断；转发本身、监听端口预留、计量身份与历史流量都保留",
	"账期重置、提高配额或移除配额后自动恢复，无需手动启用",
	"用量随 agent 心跳结算，阻断在随后的配置应用后生效，这段时间内的流量仍会通过并计入，实际用量可能略超配额",
}

var forwardQuotaSingBoxConsequence = "该转发由 sing-box 承载：阻断与恢复通过重载本机 sing-box 生效，重载时同一进程上其他节点与转发的现有连接可能中断"

var ForwardRateConsequences = []string{
	"限速是上限而非保证：超过速率的数据包由 agent 的 nftables 规则直接丢弃，不排队、不整形，也不为该转发预留带宽",
	"上行（客户端到目标）与下行（目标到客户端）各有一个令牌桶，由该转发的所有连接共享；不是每连接限速",
	"按 IP 数据包长度计数，包含 IP 与传输层头部，以及反向数据的 ACK",
	"TCP 靠丢包后自行降速，实际速率会低于上限并有波动；UDP 发送方不会降速，超出部分被丢弃",
	"令牌桶深度为一秒流量且不少于 256 KiB：空闲后允许一次不超过该深度的突发，短时间窗口内的平均速率会高于上限",
	"被丢弃的数据包不计入该转发的流量，但仍会计入服务器网卡的入站流量",
	"每次应用配置都会重建规则并重置令牌桶",
}

// previewForwardLimits adds the limits of a reviewed forward to its preview.
func (s *Store) previewForwardLimits(ctx context.Context, q querier, v *NetworkReadiness, f domain.PortForward, in PortForwardRequest, engine string, resetDay int) error {
	limits, err := in.requestedLimits(f.Limits).Normalize()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrForwardRequest, err)
	}
	stored := f.Limits
	if stored.QuotaBilling == "" {
		stored.QuotaBilling = domain.BillingDual
	}
	if limits == (domain.ForwardLimits{QuotaBilling: domain.BillingDual}) && stored == limits {
		return nil
	}
	preview := ForwardLimitsPreview{Limits: limits, Consequences: []string{}}
	if f.ID != 0 && stored != limits {
		preview.Previous = &stored
	}
	now := s.Now()
	blocked := false
	if f.ID != 0 && stored.QuotaBytes > 0 {
		usage, err := ForwardQuotas(ctx, q, f.ServerID, resetDay, f.ID, now)
		if err != nil {
			return err
		}
		blocked = usage[f.ID].Exhausted
	}
	if limits.QuotaBytes > 0 {
		var up, down int64
		if f.ID != 0 {
			start, _ := domain.QuotaWindow(now, resetDay)
			if err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(up),0),COALESCE(SUM(down),0) FROM traffic_daily WHERE subject='forward' AND subject_id=? AND bucket BETWEEN ? AND ?`,
				f.ID, start.UTC().Format("2006-01-02"), now.UTC().Format("2006-01-02")).Scan(&up, &down); err != nil {
				return err
			}
			if !domain.ValidTrafficTotals(up, down) {
				return invalidTrafficTotals()
			}
		}
		usage := domain.ForwardQuota(limits.QuotaBilling, limits.QuotaBytes, up, down, now, resetDay)
		preview.Quota = &usage
		preview.BlocksNow = usage.Exhausted && in.Enabled
		preview.Consequences = append(preview.Consequences, ForwardQuotaConsequences...)
		if engine != networkconfig.ForwardEngineNftables {
			preview.Consequences = append(preview.Consequences, forwardQuotaSingBoxConsequence)
		}
	}
	preview.ResumesNow = blocked && in.Enabled && !preview.BlocksNow
	if !limits.Rate().Unlimited() {
		preview.Consequences = append(preview.Consequences, ForwardRateConsequences...)
		if in.Enabled {
			v.check("forward_limit_agent", v.ForwardLimitVersion == networkconfig.ForwardLimitVersion, "该转发设置了限速，需要支持固定转发限速的 agent；请先升级 agent，或把限速设为 0 后再保存")
		}
	}
	v.Limits = &preview
	return nil
}
