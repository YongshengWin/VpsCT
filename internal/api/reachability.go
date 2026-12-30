package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/httpx"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/store"
)

// Reachability is measured by the agents and reported in their heartbeats.
// These handlers only read what was stored, except for the on-demand probe,
// which queues a request the agent picks up with its next heartbeat. The
// controller itself never connects to a forward target.

// ingestForwardProbes stores the probe section of a heartbeat. It never fails
// the heartbeat: an agent which predates probing sends nothing, and a result
// this controller cannot use is dropped.
func (a *API) ingestForwardProbes(ctx context.Context, serverID int64, hb agentproto.Heartbeat) {
	if hb.Diagnostics.ForwardProbeVersion < agentproto.ForwardProbeVersion || len(hb.ForwardProbes) == 0 {
		return
	}
	results, rejected := agentproto.AcceptProbeResults(hb.ForwardProbes)
	if rejected > 0 {
		a.Logger.Warn("probe results rejected", "server_id", serverID, "count", rejected)
	}
	ingested, err := a.Store.IngestForwardProbes(ctx, serverID, results)
	if err != nil {
		a.Logger.Warn("probe results not stored", "server_id", serverID, "err", err)
		return
	}
	for _, t := range ingested.Transitions {
		a.Events.Publish("forward.reachability", map[string]any{"server_id": t.ServerID, "subject_kind": t.SubjectKind, "subject_id": t.SubjectID, "from": t.From, "to": t.To})
	}
}

// answerForwardProbes declares the contract to an agent which implements it
// and hands over the queued on-demand probes.
func (a *API) answerForwardProbes(ctx context.Context, serverID int64, hb agentproto.Heartbeat, resp *agentproto.HeartbeatResponse) {
	if hb.Diagnostics.ForwardProbeVersion < agentproto.ForwardProbeVersion {
		return
	}
	resp.ForwardProbeVersion = agentproto.ForwardProbeVersion
	requests, err := a.Store.PendingProbeRequests(ctx, serverID)
	if err != nil {
		a.Logger.Warn("probe requests unavailable", "server_id", serverID, "err", err)
		return
	}
	resp.ForwardProbeRequests = requests
}

func probeError(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return httpx.ErrNotFound
	case errors.Is(err, store.ErrProbeAgentUpgrade):
		return httpx.E(http.StatusConflict, "agent_upgrade_required", err.Error())
	case errors.Is(err, store.ErrProbeBusy):
		return httpx.E(http.StatusTooManyRequests, "probe_busy", err.Error())
	case errors.Is(err, store.ErrProbeRequestConflict):
		return httpx.E(http.StatusConflict, "probe_request_conflict", err.Error())
	case errors.Is(err, store.ErrProbeUnavailable):
		return httpx.E(http.StatusConflict, "probe_unavailable", err.Error())
	}
	return err
}

func (a *API) serverReachability(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	if _, err = a.Store.GetServer(r.Context(), id); err != nil {
		return networkOperationError(err)
	}
	view, err := a.Store.ServerReachability(r.Context(), id)
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, view)
	return nil
}

func (a *API) forwardReachability(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	view, err := a.Store.ForwardReachability(r.Context(), id)
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, view)
	return nil
}

func (a *API) forwardReachabilityHistory(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	hours := 24
	if raw := r.URL.Query().Get("hours"); raw != "" {
		hours, err = strconv.Atoi(raw)
		if err != nil || hours < 1 || hours > int(store.ProbeHistoryRetention.Hours()) {
			return httpx.BadRequest("hours 须为 1–48 的整数")
		}
	}
	view, err := a.Store.ForwardProbeHistory(r.Context(), id, hours)
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, view)
	return nil
}

// requestForwardProbe queues one immediate probe. The 202 only says the
// request was stored; the measurement is read from getForwardProbe.
func (a *API) requestForwardProbe(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		OperationID string `json:"operation_id"`
	}
	if r.ContentLength != 0 {
		if err = httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	in.OperationID = strings.TrimSpace(in.OperationID)
	if in.OperationID != "" && !networkconfig.ValidIdentity(in.OperationID) {
		return httpx.BadRequest("operation_id 须为 32 位小写十六进制")
	}
	request, created, err := a.Store.RequestForwardProbe(r.Context(), id, in.OperationID)
	if err != nil {
		return probeError(err)
	}
	if created {
		a.audit(r, "forward.probe", strconv.FormatInt(id, 10), map[string]any{"probe_id": request.ID})
	}
	httpx.JSON(w, http.StatusAccepted, request)
	return nil
}

func (a *API) getForwardProbe(w http.ResponseWriter, r *http.Request) error {
	request, err := a.Store.ForwardProbeRequest(r.Context(), r.PathValue("probe"))
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, request)
	return nil
}

func (a *API) accessRouteReachability(w http.ResponseWriter, r *http.Request) error {
	view, err := a.Store.AccessRouteReachability(r.Context(), r.PathValue("op"))
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, view)
	return nil
}

func (a *API) transitReachability(w http.ResponseWriter, r *http.Request) error {
	view, err := a.Store.ManagedTransitReachability(r.Context(), r.PathValue("op"))
	if err != nil {
		return probeError(err)
	}
	httpx.OK(w, view)
	return nil
}
