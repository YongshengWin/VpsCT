package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/desired"
	"ctlvps/internal/httpx"
	"ctlvps/internal/store"
)

// agentCapabilityFloors reads the server floors which outlive the last use of
// a capability, keyed by capability name.
func (a *API) agentCapabilityFloors(ctx context.Context, serverID int64) (map[string]int, error) {
	floors := map[string]int{}
	for _, floor := range []struct {
		capability *agentcap.Capability
		read       func(context.Context, int64) (int, error)
	}{
		{agentcap.NetworkBinding, a.Store.NetworkBindingVersion},
		{agentcap.TLSTransport, a.Store.TLSTransportVersion},
		{agentcap.Xray, a.Store.XrayVersion},
		{agentcap.NetworkEgress, a.Store.NetworkEgressVersion},
		{agentcap.NetworkWireGuard, a.Store.NetworkWireGuardVersion},
		{agentcap.Mita, a.Store.MitaVersion},
		{agentcap.NetworkSSH, a.Store.NetworkSSHVersion},
		{agentcap.NetworkForward, a.Store.NetworkForwardVersion},
	} {
		version, err := floor.read(ctx, serverID)
		if err != nil {
			return nil, err
		}
		floors[floor.capability.Name] = version
	}
	return floors, nil
}

// agentRequirements lists the capabilities an agent needs before it may
// receive the given desired state of a server.
func (a *API) agentRequirements(ctx context.Context, serverID int64, ds *agentproto.DesiredState) (agentcap.Requirements, error) {
	floors, err := a.agentCapabilityFloors(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if ds == nil {
		return agentcap.Required(nil, floors), nil
	}
	return agentcap.Required(ds, floors), nil
}

// agentCapabilityGaps answers which capabilities the server's latest desired
// state and floors currently require, and which of them the described agent
// lacks. Describe the agent with agentcap.SupportedByDiagnostics (what it
// reported), agentcap.SupportedByHeaders (what a request declared) or
// agentcap.SupportedByRelease (an upgrade or downgrade target). It only
// reads: a server without a published state is judged by its floors.
func (a *API) agentCapabilityGaps(ctx context.Context, serverID int64, agent agentcap.Supported) (agentcap.Requirements, []agentcap.Lack, error) {
	var ds *agentproto.DesiredState
	rec, err := a.Store.LatestDesiredState(ctx, serverID)
	switch {
	case err == nil:
		if ds, err = desired.Load(rec); err != nil {
			return nil, nil, err
		}
	case !errors.Is(err, store.ErrNotFound):
		return nil, nil, err
	}
	required, err := a.agentRequirements(ctx, serverID, ds)
	if err != nil {
		return nil, nil, err
	}
	return required, required.Lacking(agent), nil
}

// requireAgentCapability refuses a setting early when the enrolled agent is
// known not to implement the capability it needs. An agent which never
// reported is accepted: the desired-state fetch enforces the same contract
// later.
func (a *API) requireAgentCapability(ctx context.Context, serverID int64, c *agentcap.Capability) error {
	ag, err := a.Store.GetAgentByServer(ctx, serverID)
	if err != nil || len(ag.Diagnostics) == 0 || string(ag.Diagnostics) == "null" || string(ag.Diagnostics) == "{}" {
		return nil
	}
	var d agentproto.Diagnostics
	if json.Unmarshal(ag.Diagnostics, &d) != nil || agentcap.Reported(&d, c) == c.Version {
		return nil
	}
	return httpx.E(http.StatusConflict, c.GateCode, c.Hints.Save)
}
