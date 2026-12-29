package agent

import (
	"context"
	"ctlvps/internal/agentbudget"
	"ctlvps/internal/agentwork"
	"encoding/json"
	"errors"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/proxyguard"
	"ctlvps/internal/secureupdate"
)

// converge fetches the desired state and applies it, reporting the result.
func (a *Agent) converge(ctx context.Context, force bool) {
	a.convergeDesired(ctx, force, nil)
}

// A local refresh reuses only the exact durable accepted intent. It repeats all
// local authorization/application checks, but does not fetch or report HTTP.
func (a *Agent) convergeDesired(ctx context.Context, force bool, local *agentproto.DesiredState) {
	if a.State.ForwardPending != nil {
		return
	}
	if a.maintenanceAction() != "" {
		return
	}
	if local != nil {
		if !a.State.MeteringV1 || a.State.Retirement != nil || a.State.PendingSettlement != nil || agentwork.Pending() {
			return
		}
		if err := validateNetworkRecovery(local, a.State); err != nil {
			return
		}
	} else if pending, err := a.retirementPending(ctx); err != nil {
		a.Logger.Warn("meter retirement", "err", err)
		return
	} else if pending {
		return
	}
	a.mu.Lock()
	if a.applying {
		a.mu.Unlock()
		return
	}
	a.applying = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.applying = false
		a.mu.Unlock()
	}()

	if p, e := secureupdate.LoadPolicy(); e != nil || p.PauseConfig {
		a.Logger.Warn("本机安全策略未就绪或已暂停配置变更")
		return
	}
	ds := local
	var err error
	if ds == nil {
		ds, err = a.Client.Desired(ctx)
		if err != nil {
			a.Logger.Warn("fetch desired state", "err", err)
			return
		}
	}
	lastRevision, lastHash := a.State.desiredBoundary()
	if err := agentproto.ValidateDesired(ds, a.State.ServerID, lastRevision, lastHash); err != nil {
		a.Logger.Warn("rejected desired state", "err", err)
		// A negotiated controller can distinguish an invalid transport profile from
		// a hung apply without receiving server parameters or a false success.
		// Never acknowledge a foreign, replayed or tampered revision.
		if ds != nil && (ds.XrayVersion != 0 || ds.TLSTransportVersion != 0) && local == nil && ds.ServerID == a.State.ServerID && ds.Revision > 0 && ds.Revision >= lastRevision && (ds.Revision != lastRevision || lastHash == "" || ds.Hash == lastHash) && ds.Hash == agentproto.ContentHash(ds) {
			const msg = "Negotiated desired state rejected at execution boundary"
			if e := a.Client.Report(ctx, agentproto.ApplyReport{Revision: ds.Revision, Hash: ds.Hash, Status: "failed", Error: msg}); e != nil {
				a.Logger.Warn("desired rejection report failed", "err", e)
			}
		}
		return
	}
	// Capture the remote representation before local certificate paths/private
	// permissions are resolved. Those local decisions must be reevaluated later.
	var recovery []byte
	if ds.NetworkEgressVersion > 0 || ds.NetworkForwardVersion > 0 || ds.IPv6IngressVersion > 0 {
		recovery, err = json.Marshal(ds)
		if err != nil || len(recovery) > agentbudget.ConfigBytes {
			return
		}
	}
	policy, _ := secureupdate.LoadPolicy()
	if e := secureupdate.Allow("agent.configure"); e != nil {
		a.Logger.Warn("configuration not permitted by local policy")
		return
	}
	maxNodes := policy.MaxNodes
	if maxNodes <= 0 {
		maxNodes = agentbudget.ActiveNodes
	}
	maxNodes = min(maxNodes, agentbudget.ActiveNodes)
	maxMemory := policy.MaxMemoryMB
	if maxMemory <= 0 {
		maxMemory = 512
	}
	if len(ds.Nodes) > maxNodes || ds.Tuning.MemoryMaxMB > maxMemory || ds.Tuning.GoMemLimitMB > maxMemory {
		a.Logger.Warn("configuration exceeds local resource policy")
		return
	}
	for i := range ds.Forwards {
		ds.Forwards[i].ForwardGrants = networkconfig.ForwardGrantsFor(policy.ForwardGrants, ds.Forwards[i].ForwardID, ds.Forwards[i].Config.EgressProfileID)
	}
	for i := range ds.Nodes {
		if network := ds.Nodes[i].Network; network != nil && network.HasTransport() {
			ds.Nodes[i].TransportGrants = networkconfig.TransportGrantsFor(policy.TransportGrants, ds.Nodes[i].NodeID, network.Policy.EgressProfileID)
		}
		for _, id := range policy.PrivateNodes {
			if ds.Nodes[i].NodeID == id {
				ds.Nodes[i].AllowPrivate = true
			}
		}
		c := ds.Nodes[i].Cert
		if c != nil && c.Mode == "acme" {
			allowed := policy.ChecksumOnly && len(policy.ACMEDomains) == 0
			for _, domain := range policy.ACMEDomains {
				if domain == c.Domain {
					allowed = true
				}
			}
			if !allowed {
				a.rejectTLSCertificate(ctx, ds, ds.Nodes[i], local == nil)
				a.Logger.Warn("ACME domain not locally authorized")
				return
			}
		}
		if c != nil && c.Mode == "external" {
			p, e := secureupdate.LoadPolicy()
			if e != nil {
				a.rejectTLSCertificate(ctx, ds, ds.Nodes[i], local == nil)
				a.Logger.Warn("external certificate policy unavailable")
				return
			}
			cert, ok := p.Certificates[c.ID]
			if !ok || c.ID == "" {
				a.rejectTLSCertificate(ctx, ds, ds.Nodes[i], local == nil)
				a.Logger.Warn("external certificate not registered")
				return
			}
			c.CertPath, c.KeyPath = cert.Cert, cert.Key
		}
	}
	release, err := lockConfiguration()
	if err != nil {
		a.Logger.Warn("configuration deferred while the agent target is busy or unavailable")
		return
	}
	defer release()
	if err := a.rememberNATIntent(ds); err != nil {
		a.Logger.Warn("persist NAT application intent", "err", err)
		return
	}
	if err := a.rememberNetworkIntent(ds); err != nil {
		a.Logger.Warn("persist network application intent", "err", err)
		return
	}
	if len(recovery) > 0 {
		if err := a.saveNetworkDesired(recovery); err != nil {
			a.Logger.Warn("persist network recovery intent", "err", err)
			if stopErr := a.stopBindingCores(ds); stopErr != nil {
				a.Logger.Error("stop after network recovery persistence failure", "err", stopErr)
			}
			return
		}
	}
	a.mu.Lock()
	hasDesired := a.desired != nil
	a.mu.Unlock()
	if !force && hasDesired && ds.Revision == a.State.AppliedRevision && ds.Hash == a.State.AppliedHash && a.State.ApplyError == "" && !a.bindings.needsApply() && !a.forwardsNeedApply(ctx) && proxyguard.Ready() == nil {
		return
	}
	if a.applyFailure.matches(ds.Revision, ds.Hash) {
		a.Logger.Debug("retrying desired state", "revision", ds.Revision)
	} else {
		a.Logger.Info("applying desired state", "revision", ds.Revision, "nodes", len(ds.Nodes))
	}
	details, err := a.apply(ctx, ds)
	rep := agentproto.ApplyReport{Revision: ds.Revision, Hash: ds.Hash, Status: "applied", Details: details}
	if a.State.NodeApplicationRevision == ds.Revision && a.State.NodeApplicationHash == ds.Hash {
		rep.NodeApplications = a.State.NodeApplications
		rep.NodeApplicationSequence = a.State.NodeApplicationSequence
	}
	if err != nil {
		rep.Status, rep.Error = "failed", err.Error()
		if errors.Is(err, agentwork.ErrPending) {
			rep.Status = "pending"
		}
		a.State.ApplyError = err.Error()
		if !errors.Is(err, agentwork.ErrPending) {
			conflicts := a.detectPortConflicts(ds)
			rep.PortConflicts = conflicts
			a.mu.Lock()
			a.portConflicts = conflicts
			a.conflictRev, a.conflictHash = ds.Revision, ds.Hash
			a.mu.Unlock()
			if a.applyFailure.record(ds.Revision, ds.Hash, err.Error(), time.Now()) {
				a.Logger.Error("apply failed", "revision", ds.Revision, "code", applyFailureCode(err.Error()), "err", err)
			}
		}
	} else {
		a.applyFailure = applyFailureLog{}
		a.State.AppliedRevision, a.State.AppliedHash = ds.Revision, ds.Hash
		a.State.ApplyError = ""
		a.mu.Lock()
		a.desired = ds
		a.portConflicts = nil
		a.conflictRev, a.conflictHash = 0, ""
		a.mu.Unlock()
		a.Logger.Info("applied", "revision", ds.Revision, "details", details)
	}
	if err := a.State.Save(a.StateDir); err != nil {
		a.Logger.Error("persist application result", "err", err)
		return
	}
	if local != nil {
		return
	} // next heartbeat reports the local apply result
	if err := a.Client.Report(ctx, rep); err != nil {
		a.Logger.Warn("report failed", "err", err)
	}
}
