package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/failover"
	"ctlvps/internal/httpx"
	"ctlvps/internal/store"
)

// Automatic failover of fixed forwards.
//
// The decision is made by internal/failover from what the store holds; this
// file only arranges for it to be asked. It is asked when a probe result
// changes the state of either target of a forward, and by a periodic pass
// which covers everything an event cannot: the dwell time running out, a
// limit ending, an event lost to a restart. Both ways re-read the current
// state, so neither a repeated nor a stale trigger can switch twice.

// FailoverPass is how often every forward with a backup target is looked at.
const FailoverPass = 20 * time.Second

type failoverWatch struct {
	mu      sync.Mutex
	pending map[int64]bool
	running bool
	// eval serializes evaluations: the event path and the periodic pass may
	// reach the same forward at the same moment.
	eval sync.Mutex
}

// watchFailover subscribes to reachability transitions. The observer runs on
// the goroutine ingesting a heartbeat and must not block, so it only notes
// the forward; the evaluation happens on its own goroutine.
func (a *API) watchFailover() {
	a.failover.pending = map[int64]bool{}
	if a.Store == nil {
		// Handlers which need no store are built without one in tests.
		return
	}
	a.Store.OnProbeTransition(func(_ context.Context, t store.ProbeTransition) {
		if t.SubjectKind != agentproto.ProbeForward && t.SubjectKind != agentproto.ProbeForwardStandby {
			return
		}
		w := &a.failover
		w.mu.Lock()
		w.pending[t.SubjectID] = true
		start := !w.running
		w.running = true
		w.mu.Unlock()
		if start {
			go a.drainFailover()
		}
	})
}

func (a *API) drainFailover() {
	w := &a.failover
	for {
		w.mu.Lock()
		var id int64
		for next := range w.pending {
			id = next
			break
		}
		if id == 0 {
			w.running = false
			w.mu.Unlock()
			return
		}
		delete(w.pending, id)
		w.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		a.evaluateFailover(ctx, id)
		cancel()
	}
}

func (a *API) evaluateFailover(ctx context.Context, forwardID int64) {
	a.failover.eval.Lock()
	done, decision, err := a.Store.EvaluateForwardFailover(ctx, forwardID)
	a.failover.eval.Unlock()
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			// The reason is kept with the forward and shown in its failover
			// state; the log line is for the controller's operator.
			a.Logger.Warn("automatic forward switch refused", "forward_id", forwardID, "wanted", decision.Code, "err", err)
		}
		return
	}
	if done != nil {
		a.announceSwitch(ctx, *done)
	}
}

// EvaluateForwardFailovers is the periodic pass over every forward with a
// backup target. It is registered with the scheduler and safe to call at any
// time.
func (a *API) EvaluateForwardFailovers(ctx context.Context) error {
	ids, err := a.Store.FailoverForwards(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.evaluateFailover(ctx, id)
	}
	return nil
}

var failoverTargetName = map[string]string{failover.Primary: "主目标", failover.Backup: "备用目标"}

// announceSwitch tells the panel, and for an automatic switch the operator's
// notification channel. Neither carries the target address.
func (a *API) announceSwitch(ctx context.Context, done store.ForwardSwitch) {
	a.Events.Publish("forward.failover", map[string]any{"server_id": done.ServerID, "forward_id": done.ForwardID, "from": done.From, "to": done.To,
		"cause": done.Cause, "reason": done.Reason, "operation_id": done.Operation.ID})
	if done.Cause != failover.CauseAuto {
		return
	}
	a.Logger.Info("forward switched automatically", "forward_id", done.ForwardID, "server_id", done.ServerID, "to", done.To, "reason", done.Reason)
	if a.Notify == nil {
		return
	}
	server := fmt.Sprintf("服务器 #%d", done.ServerID)
	if s, err := a.Store.GetServer(ctx, done.ServerID); err == nil {
		server = s.Name
	}
	text := fmt.Sprintf("🔀 %s 的转发「%s」已自动切换到%s：%s", server, done.Name, failoverTargetName[done.To], done.Message)
	go a.Notify.SendDedup(context.WithoutCancel(ctx), "failover:"+done.Operation.ID, time.Minute, text)
}

func failoverError(err error) error {
	switch {
	case errors.Is(err, store.ErrFailoverNotConfigured):
		return httpx.E(http.StatusConflict, "failover_not_configured", err.Error())
	case errors.Is(err, store.ErrFailoverAlreadyActive):
		return httpx.E(http.StatusConflict, "failover_already_active", err.Error())
	case errors.Is(err, store.ErrFailoverSuppressed):
		return httpx.E(http.StatusConflict, "failover_suppressed", err.Error())
	case errors.Is(err, store.ErrForwardFailover):
		return httpx.BadRequest(err.Error())
	}
	return networkOperationError(err)
}

func (a *API) forwardFailoverState(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	view, err := a.Store.ForwardFailoverState(r.Context(), id)
	if err != nil {
		return failoverError(err)
	}
	httpx.OK(w, view)
	return nil
}

// switchForwardTarget is the manual switch. The 202 says the switch was
// saved as a new forward revision; whether the agent applied it is read from
// the returned network operation.
func (a *API) switchForwardTarget(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Target      string `json:"target"`
		OperationID string `json:"operation_id"`
	}
	if err = httpx.Decode(r, &in); err != nil {
		return err
	}
	done, err := a.Store.SwitchForwardTarget(r.Context(), id, in.Target, strings.TrimSpace(in.OperationID), a.auditIdentity(r))
	if err != nil {
		return failoverError(err)
	}
	a.announceSwitch(r.Context(), done)
	httpx.JSON(w, http.StatusAccepted, done)
	return nil
}

func (a *API) pauseForwardFailover(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Paused *bool `json:"paused"`
	}
	if err = httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Paused == nil {
		return httpx.BadRequest("需要明确的 paused：true 暂停自动切换，false 恢复")
	}
	view, err := a.Store.SetForwardFailoverPaused(r.Context(), id, *in.Paused, a.auditIdentity(r))
	if err != nil {
		return failoverError(err)
	}
	httpx.OK(w, view)
	return nil
}
