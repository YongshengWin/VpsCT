package api

import (
	"net/http"

	"ctlvps/internal/domain"
	"ctlvps/internal/httpx"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/store"
)

type nodePortCandidateView struct {
	Port      int    `json:"port"`
	Transport string `json:"transport"`
}

type nodePortChangeInput struct {
	OperationID        string `json:"operation_id"`
	ExpectedRevision   *int64 `json:"expected_revision"`
	Port               int    `json:"port"`
	MarkOldUnavailable bool   `json:"mark_old_unavailable"`
	UnavailableNetwork string `json:"unavailable_network,omitempty"`
	UnavailableReason  string `json:"unavailable_reason,omitempty"`
}

type nodePortChangeResult struct {
	Node              NodeView               `json:"node"`
	OldPort           int                    `json:"old_port"`
	NewPort           int                    `json:"new_port"`
	MarkedUnavailable bool                   `json:"marked_unavailable"`
	Operation         store.NetworkOperation `json:"operation"`
}

func (a *API) nodePortCandidate(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	port, transport, err := a.Store.AllocateAvailableNodePort(r.Context(), id)
	if err != nil {
		return networkOperationError(err)
	}
	httpx.OK(w, nodePortCandidateView{Port: port, Transport: transport})
	return nil
}

func (a *API) changeNodePort(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in nodePortChangeInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if !networkconfig.ValidIdentity(in.OperationID) || in.ExpectedRevision == nil || *in.ExpectedRevision < 0 || *in.ExpectedRevision >= 1<<53-1 {
		return httpx.BadRequest("需要有效的操作编号和节点网络编辑版本")
	}
	outcome, err := a.Store.RequestNodePortChange(r.Context(), store.NodePortChangeRequest{
		ID:                 in.OperationID,
		NodeID:             id,
		ExpectedRevision:   *in.ExpectedRevision,
		Port:               in.Port,
		MarkOldUnavailable: in.MarkOldUnavailable,
		UnavailableNetwork: in.UnavailableNetwork,
		UnavailableReason:  in.UnavailableReason,
	}, a.auditIdentity(r))
	if err != nil {
		return networkOperationError(err)
	}
	if outcome.Node.ServerID != nil {
		if _, _, pubErr := a.Desired.Publish(r.Context(), *outcome.Node.ServerID); pubErr == nil {
			if refreshed, opErr := a.Store.NetworkOperation(r.Context(), outcome.Operation.ID); opErr == nil {
				outcome.Operation = refreshed
			}
		}
	}
	views := a.nodeViews(r, []domain.Node{outcome.Node})
	var view NodeView
	if len(views) > 0 {
		view = views[0]
	}
	httpx.JSON(w, http.StatusAccepted, nodePortChangeResult{
		Node:              view,
		OldPort:           outcome.OldPort,
		NewPort:           outcome.NewPort,
		MarkedUnavailable: outcome.MarkedUnavailable,
		Operation:         outcome.Operation,
	})
	return nil
}
