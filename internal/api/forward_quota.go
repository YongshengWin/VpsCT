package api

import (
	"context"
	"slices"
	"strconv"
	"strings"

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
	}
}
