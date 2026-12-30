package api

import (
	"net/http"

	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/desired"
	"ctlvps/internal/domain"
	"ctlvps/internal/httpx"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/store"
)

// These previews compute and store nothing, so a read-only key may call them
// although they carry the draft in a POST body.
var settingImpactPreviews = map[string]bool{
	"POST /api/v1/servers/{id}/preview":                true,
	"POST /api/v1/nodes/{id}/resolve-strategy/preview": true,
}

// SettingImpactPreview answers "what does saving this do on the agent".
// Changed is false when the agent would receive the state it already has.
type SettingImpactPreview struct {
	Changed bool                `json:"changed"`
	Impact  store.SettingImpact `json:"impact"`
}

// settingImpact builds the state the agent has now and the state it would
// get, both from the store at this moment, and lists what differs per
// process. editedNode is the node being edited, or 0 for a server edit.
func (a *API) settingImpact(r *http.Request, current, candidate domain.Server, editedNode int64, edit func(*domain.Node)) (SettingImpactPreview, error) {
	ctx := r.Context()
	out := SettingImpactPreview{Impact: store.SettingImpact{ServerID: current.ID, ServerEnabled: candidate.Enabled, Nodes: []store.NetworkImpactNode{}, Forwards: []store.NetworkImpactForward{}}}
	before, err := a.Desired.Build(ctx, current)
	if err != nil {
		return out, err
	}
	after, err := a.Desired.BuildCandidate(ctx, candidate, edit)
	if err != nil {
		return out, err
	}
	diff := desired.Compare(before, after)
	out.Changed = diff.Changed
	if len(diff.Nodes) == 0 && len(diff.Forwards) == 0 {
		return out, nil
	}
	nodes, forwards, err := a.Store.ImpactInventory(ctx, candidate)
	if err != nil {
		return out, err
	}
	cores := map[int64]string{}
	for _, list := range [][]agentproto.NodeSpec{before.Nodes, after.Nodes} {
		for _, n := range list {
			cores[n.NodeID] = n.Core
		}
	}
	v := &out.Impact
	v.RuntimeChange = true
	singBoxOnly := diff.SingBox
	for _, n := range nodes {
		effect, ok := diff.Nodes[n.NodeID]
		if !ok {
			continue
		}
		if core := cores[n.NodeID]; core != "" {
			n.Core = domain.Core(core)
		}
		n.Effect = effect
		if effect == desired.EffectRestart {
			n.RestartPossible = true
			v.RestartCount++
			if n.NodeID == editedNode {
				n.Effect = "strategy"
			} else {
				v.OtherRestartNodes++
			}
		}
		v.Nodes = append(v.Nodes, n)
	}
	kernelOnly := len(v.Nodes) == 0
	for _, f := range forwards {
		effect, ok := diff.Forwards[f.ForwardID]
		if !ok {
			continue
		}
		f.Effect = effect
		if effect == desired.EffectRestart {
			f.RestartPossible = true
			v.RestartCount++
			v.OtherRestartForwards++
		}
		if f.Engine != networkconfig.ForwardEngineNftables || effect != desired.EffectRestart {
			kernelOnly = false
		}
		v.Forwards = append(v.Forwards, f)
	}
	switch {
	case singBoxOnly:
		v.RestartScope = "server_singbox"
	case kernelOnly && len(v.Forwards) > 0:
		v.RestartScope = "kernel_forward"
	}
	return out, nil
}

// previewServerUpdate takes the body of PUT /servers/{id} and saves nothing.
func (a *API) previewServerUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	current, err := a.Store.GetServer(r.Context(), id)
	if err != nil {
		return httpx.ErrNotFound
	}
	var in serverInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if len(in.NATConfig) > 0 {
		return httpx.BadRequest("编辑端口映射请使用服务器的端口映射入口")
	}
	candidate := current
	if err := in.apply(&candidate); err != nil {
		return err
	}
	if _, _, err := in.calibration(candidate.QuotaBilling); err != nil {
		return err
	}
	if err := store.NormalizeServerCandidate(&candidate); err != nil {
		return httpx.BadRequest(err.Error())
	}
	prev := networkconfig.ServerWireStrategy(current.ResolveStrategy, current.IPv4Only)
	if wire := networkconfig.ServerWireStrategy(candidate.ResolveStrategy, candidate.IPv4Only); wire != "" && wire != prev {
		if err := a.requireAgentCapability(r.Context(), id, agentcap.ResolveStrategy); err != nil {
			return err
		}
	}
	out, err := a.settingImpact(r, current, candidate, 0, nil)
	if err != nil {
		return err
	}
	httpx.OK(w, out)
	return nil
}

// previewNodeResolveStrategy takes the body of PUT
// /nodes/{id}/resolve-strategy and saves nothing.
func (a *API) previewNodeResolveStrategy(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in nodeResolveStrategyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.ResolveStrategy != "" && !networkconfig.ValidResolveStrategy(in.ResolveStrategy) {
		return httpx.E(http.StatusBadRequest, "resolve_strategy_invalid", "resolve_strategy 须为空（继承服务器）或 prefer_ipv4、prefer_ipv6、ipv4_only、ipv6_only")
	}
	n, server, err := a.Store.CheckNodeResolveStrategy(r.Context(), id, in.ResolveStrategy)
	if err != nil {
		return nodeResolveStrategyError(err)
	}
	if in.ResolveStrategy != "" && in.ResolveStrategy != n.ResolveStrategy {
		if err := a.requireAgentCapability(r.Context(), server.ID, agentcap.ResolveStrategy); err != nil {
			return err
		}
	}
	out, err := a.settingImpact(r, server, server, id, func(node *domain.Node) {
		if node.ID == id {
			node.ResolveStrategy = in.ResolveStrategy
		}
	})
	if err != nil {
		return err
	}
	httpx.OK(w, out)
	return nil
}
