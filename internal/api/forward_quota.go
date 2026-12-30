package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ctlvps/internal/domain"
	"ctlvps/internal/store"
)

// forwardQuotaSeen is the quota judgement a published revision was built on.
type forwardQuotaSeen struct {
	revision  int64
	exhausted string
}

// checkForwardQuotas republishes a server's desired state when the set of
// forwards whose quota is used up changed: a forward reaching its quota is
// blocked, and one whose period was reset, or whose usage left the rolling
// window, comes back. The desired state itself judges the quotas when it is
// built; this only decides when building it again is worth it.
//
// What is remembered is the judgement together with the revision it was
// published in, so a revision published by anything else is judged again.
// It lives in memory: after a restart the first heartbeat of a server with a
// forward quota publishes once, which stores no new revision when nothing
// changed.
func (a *API) checkForwardQuotas(ctx context.Context, s domain.Server) {
	current, err := a.Store.GetServer(ctx, s.ID)
	if err != nil {
		return
	}
	quotas, err := store.ForwardQuotas(ctx, a.Store.DB(), current.ID, current.QuotaResetDay, 0, a.Store.Now())
	if err != nil {
		a.Logger.Warn("forward quota evaluation", "server_id", s.ID, "err", err)
		return
	}
	var exhausted []string
	for id, usage := range quotas {
		if usage.Exhausted {
			exhausted = append(exhausted, strconv.FormatInt(id, 10))
		}
	}
	slices.Sort(exhausted)
	signature := strings.Join(exhausted, ",")
	var revision int64
	if latest, err := a.Store.LatestDesiredState(ctx, s.ID); err == nil {
		revision = latest.Revision
	}
	a.forwardQuotaMu.Lock()
	previous, seen := a.forwardQuota[s.ID]
	a.forwardQuotaMu.Unlock()
	if (seen && previous == forwardQuotaSeen{revision, signature}) || (!seen && len(quotas) == 0) {
		return
	}
	rec, _, err := a.Desired.Publish(ctx, s.ID)
	if err != nil {
		a.Logger.Warn("forward quota publication", "server_id", s.ID, "err", err)
		return
	}
	a.forwardQuotaMu.Lock()
	if a.forwardQuota == nil {
		a.forwardQuota = map[int64]forwardQuotaSeen{}
	}
	a.forwardQuota[s.ID] = forwardQuotaSeen{rec.Revision, signature}
	a.forwardQuotaMu.Unlock()
	if seen && previous.exhausted != signature {
		a.Events.Publish("forward.quota", map[string]any{"server_id": s.ID})
		a.notifyForwardQuota(ctx, current, quotas, newlyExhausted(previous.exhausted, exhausted))
	}
}

// newlyExhausted returns the forwards in now which the previous judgement,
// a comma-separated list of ids, did not name.
func newlyExhausted(previous string, now []string) []int64 {
	var out []int64
	for _, id := range now {
		if slices.Contains(strings.Split(previous, ","), id) {
			continue
		}
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// notifyForwardQuota tells the operator which forwards were just blocked by
// their quota. Only a transition this process observed is reported: the
// judgement before a restart is unknown, so the first one after it is silent
// rather than repeating old alerts. The key carries the period, so a forward
// is reported once per period however often it is judged.
func (a *API) notifyForwardQuota(ctx context.Context, s domain.Server, quotas map[int64]domain.ForwardQuotaUsage, blocked []int64) {
	if a.Notify == nil {
		return
	}
	for _, id := range blocked {
		f, err := a.Store.GetPortForward(ctx, id)
		if err != nil {
			continue
		}
		u := quotas[id]
		text := fmt.Sprintf("⛔ %s 的转发「%s」本期流量配额已用尽 (%s / %s)，已阻断", s.Name, f.Name, humanBytes(u.Billed, s.TrafficUnit), humanBytes(u.Quota, s.TrafficUnit))
		if u.NextReset != nil {
			text += "；" + u.NextReset.Format("01-02") + " 重置后自动恢复"
		} else {
			text += "；调高或取消配额后恢复"
		}
		key := fmt.Sprintf("forward-quota:%d:%d", id, u.PeriodStart.Unix())
		go a.Notify.SendDedup(context.WithoutCancel(ctx), key, 24*time.Hour, text)
	}
}
