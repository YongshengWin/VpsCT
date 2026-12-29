package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/core"
	"ctlvps/internal/diag"
	"ctlvps/internal/openrc"
)

// apply converges the host. It keeps going after per-core failures so one
// broken core does not take the others down, and returns a joined error.
func (a *Agent) apply(ctx context.Context, ds *agentproto.DesiredState) (details []string, applyErr error) {
	natConverged := false
	defer func() {
		if applyErr != nil && !natConverged {
			a.natReady = false
			applyErr = errors.Join(applyErr, a.clearNAT(ctx))
			if a.State.NATVersion > 0 {
				applyErr = errors.Join(applyErr, a.invalidateNATApplications())
			}
		}
	}()
	// A failure before a negotiated Xray driver gets to reconcile must not
	// leave an old endpoint serving with its previous access rules.
	xrayHandled := false
	defer func() {
		if ds.XrayVersion == 0 || (xrayHandled && natConverged) || applyErr == nil {
			return
		}
		if driver := a.Drivers["xray"]; driver != nil {
			stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			applyErr = errors.Join(applyErr, driver.Stop(stop))
		}
	}()
	var errs []error
	note := func(format string, args ...any) { details = append(details, fmt.Sprintf(format, args...)) }
	if ds.TLSTransportVersion > 0 && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
		return nil, errors.New("TLS transport requires Linux AMD64")
	}
	if ds.XrayVersion > 0 && !core.XrayPlatform() {
		return nil, errors.New("Xray requires Linux AMD64 systemd")
	}
	if openrc.Enabled() {
		if err := validateOpenRCDesired(ds, a.State); err != nil {
			return details, err
		}
		local := *ds
		if _, err := os.Stat("/etc/alpine-release"); err == nil {
			local.Tuning = alpineProxyTuning(ds.Tuning, effectiveMemoryTotal())
			if local.Tuning != ds.Tuning {
				note("Alpine 小内存限制：代理 %d MiB，Go %d MiB", local.Tuning.MemoryMaxMB, local.Tuning.GoMemLimitMB)
			}
		}
		ds = &local
		// A fresh OpenRC installation has never had process-accounted units.
		// Persist this before identities, including when the first apply fails.
		a.State.MeteringV1 = true
	}

	// Persist meter identities before any process can start producing bytes.
	if openrc.Enabled() {
		for _, n := range ds.Nodes {
			if n.Core == "mieru" {
				a.State.OpenRCMieruVersion = 1
			}
		}
	}
	if err := a.State.rememberMeters(ds.Nodes); err != nil {
		return nil, err
	}
	if err := a.State.Save(a.StateDir); err != nil {
		return details, err
	}

	restore, err := a.prepareMetering(ctx, ds)
	if err != nil {
		return details, err
	}
	success := false
	defer func() { restore(success) }()
	finalizableCores := map[string]bool{}
	attemptedCores := map[string]bool{}
	bindingsAdmissionFailed := false
	egressAdmissionFailed := false
	preparedNodes := ds.Nodes
	defer func() {
		if err := a.finishApplications(ds, preparedNodes, finalizableCores, attemptedCores, bindingsAdmissionFailed, egressAdmissionFailed); err != nil {
			applyErr = errors.Join(applyErr, err)
			success = false
			natConverged = false
		}
		if bindingsAdmissionFailed {
			success = false
		}
	}()
	if !a.NFT.Available(ctx) {
		return details, fmt.Errorf("nftables is required for shared-process node accounting")
	}
	if !a.NFT.NodesExist(ctx) {
		a.State.CounterNonce = nonce()
		if err := a.State.Save(a.StateDir); err != nil {
			return details, err
		}
	}
	meterNodes := append([]agentproto.NodeSpec(nil), ds.Nodes...)
	current := map[int64]bool{}
	for _, n := range ds.Nodes {
		current[n.NodeID] = true
	}
	for _, n := range a.State.MeterNodes {
		if (n.Core == "singbox" || n.Core == "xray") && !current[n.NodeID] {
			meterNodes = append(meterNodes, agentproto.NodeSpec{NodeID: n.NodeID, Core: n.Core, Blocked: true, Retired: true})
		}
	}
	if err := a.NFT.EnsureNodes(ctx, meterNodes); err != nil {
		return details, fmt.Errorf("node accounting: %w", err)
	}

	// Every forward is delivered by one engine; an unknown engine is refused
	// before any meter, fence or process is changed for it.
	forwardPlan, err := a.planForwards(ds)
	if err != nil {
		return details, err
	}
	if err := a.prepareForwardMeters(ctx, ds); err != nil {
		return details, err
	}
	if err := a.Systemd.EnsureProxyBudget(ctx, ds.Tuning); err != nil {
		return details, err
	}

	groups := map[int64]string{}
	for _, n := range ds.Nodes {
		if n.Core == "singbox" {
			g, e := a.Systemd.EnsureSingBoxSlice(ctx, n.AllowPrivate)
			if e != nil {
				return details, e
			}
			groups[n.NodeID] = g
		}
		if n.Core == "xray" {
			g, e := a.Systemd.EnsureXraySlice(ctx, n.NodeID)
			if e != nil {
				return details, e
			}
			groups[n.NodeID] = g
		} else if core.IsStandalone(n.Core) {
			if _, e := a.Systemd.EnsureSnellMeter(ctx, n); e != nil {
				return details, e
			}
			g, e := a.Systemd.ControlGroup(ctx, core.SnellSlice(n.NodeID))
			if e != nil {
				return details, e
			}
			groups[n.NodeID] = g
		}
	}
	forwardGroup := ""
	if ds.NetworkForwardVersion > 0 {
		forwardGroup, err = a.Systemd.EnsureSingBoxSlice(ctx, false)
		if err != nil {
			return details, err
		}
	}
	// Engines without a proxy process prepare first. The shared process is
	// then granted egress for exactly the forwards it carries.
	if err := a.stageForwards(ctx, forwardPlan); err != nil {
		return details, err
	}
	errs = append(errs, forwardPlan.forwardFailures()...)
	if e := a.NFT.EnsureResourceEgress(ctx, ds.Nodes, groups, forwardPlan.localView(ds), forwardGroup); e != nil {
		egressAdmissionFailed = true
		for _, n := range ds.Nodes {
			attemptedCores[n.Core] = true
		}
		if len(ds.Forwards) > 0 {
			attemptedCores["singbox"] = true
		}
		return details, fmt.Errorf("proxy egress protection unavailable: %w", e)
	}
	// Quota/retirement and root egress policy have already been enforced.
	// A missing interface must not short-circuit those restrictions.
	// The shared process fences its forwards together with its nodes.
	shared := *ds
	shared.Forwards = forwardPlan.sharedForwards(ds)
	coreNodes := ds.Nodes
	var coreForwards []agentproto.ForwardSpec
	var bindingTx *bindingApply
	if a.bindings != nil {
		bindingTx, err = a.bindings.prepare(ctx, &shared, groups)
		if err != nil {
			bindingsAdmissionFailed = true
			for name := range a.bindingAffectedCores(ds) {
				attemptedCores[name] = true
			}
			return details, errors.Join(fmt.Errorf("network protection: %w", err), a.stopBindingCores(ds))
		}
		coreNodes, coreForwards = bindingTx.nodes, bindingTx.forwards
		preparedNodes = coreNodes
		errs = append(errs, bindingTx.failures...)
	} else {
		if ds.NetworkForwardVersion > 0 {
			return details, errors.New("forward binding runtime unavailable")
		}
		for _, n := range ds.Nodes {
			if n.Network != nil {
				return details, errors.New("network binding runtime unavailable")
			}
		}
	}

	// host tuning
	if ds.Tuning.EnableBBR {
		if changed, err := diag.EnableBBR(ctx); err != nil {
			note("bbr: %v", err)
		} else if changed {
			note("bbr enabled")
		}
	}
	if ds.Tuning.Chrony {
		diag.EnsureChrony(ctx)
	}

	// group nodes per core
	byCore := map[string][]agentproto.NodeSpec{}
	for _, n := range coreNodes {
		byCore[n.Core] = append(byCore[n.Core], n)
	}
	appliedCores := map[string]bool{}
	retainedCores := map[string]bool{}
	partial := map[string]map[int64]bool{}
	for name, drv := range a.Drivers {
		if name == "xray" {
			xrayHandled = true
		}
		nodes := byCore[name]
		// Only the core named by an engine carries forwards.
		var forwards []agentproto.ForwardSpec
		if forwardPlan.carries(name) {
			forwards = coreForwards
		}
		live := 0
		for _, n := range nodes {
			if !n.Blocked {
				live++
			}
		}
		live += len(forwards)
		if name == "xray" && live > 0 { // Verify both named nft counters BEFORE permitting a process to start.
			counters, e := a.NFT.ReadNodes(ctx)
			choice, natErr := a.selectedNAT(ds)
			if e == nil {
				e = verifyXrayMeters(nodes, counters)
			}
			if e == nil && (natErr != nil || choice.Configured) {
				e = errors.New("Xray does not support local or controller NAT")
			}
			if e != nil {
				attemptedCores[name] = true
				errs = append(errs, e, drv.Stop(ctx))
				continue
			}
		}
		if live > 0 {
			key := agentproto.CoreVersionKey(name)
			v, ok := ds.Versions[key]
			if !ok {
				errs = append(errs, fmt.Errorf("missing trusted core version"))
				if retained, ok := drv.(core.RetainedActivation); ok && retained.RetainedReady(ctx, ds, nodes, forwards) {
					appliedCores[name], retainedCores[name] = true, true
				} else {
					attemptedCores[name] = true
					errs = append(errs, drv.Stop(ctx))
				}
				continue
			}
			{
				if changed, err := drv.EnsureInstalled(ctx, v); err != nil {
					errs = append(errs, err)
					note("%s: install failed: %v", name, err)
					if retained, ok := drv.(core.RetainedActivation); ok && retained.RetainedReady(ctx, ds, nodes, forwards) {
						appliedCores[name], retainedCores[name] = true, true
						note("%s: verified current resources retained while installation waits", name)
					} else {
						attemptedCores[name] = true
						errs = append(errs, drv.Stop(ctx))
					}
					continue
				} else if changed {
					note("%s: installed %s", name, v.Version)
				}
			}
		}
		var changed bool
		var err error
		attemptedCores[name] = true
		if managed, ok := drv.(core.ResourceDriver); ok && forwardPlan.carries(name) {
			changed, err = managed.ApplyResources(ctx, ds, nodes, forwards)
		} else if len(forwards) > 0 {
			err = errors.New("shared core lacks forwarding driver")
		} else {
			changed, err = drv.Apply(ctx, ds, nodes)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			note("%s: apply failed: %v", name, err)
			if retained, ok := drv.(core.RetainedActivation); ok && retained.RetainedReady(ctx, ds, nodes, forwards) {
				appliedCores[name], retainedCores[name] = true, true
				delete(attemptedCores, name)
				note("%s: verified previous resources restored", name)
			} else if restorer, ok := drv.(core.PartialRestorer); ok {
				ids, e := restorer.RestoreUnchanged(ctx, ds, nodes)
				if e == nil && len(ids) > 0 {
					appliedCores[name] = true
					partial[name] = ids
					note("%s: %d unchanged endpoints revalidated", name, len(ids))
				} else {
					errs = append(errs, e, drv.Stop(ctx))
				}
			} else {
				errs = append(errs, drv.Stop(ctx))
			}
			continue
		}
		if changed {
			note("%s: %d node(s) applied", name, live)
		}
		appliedCores[name] = true
	}
	if len(partial) > 0 {
		filtered := make([]agentproto.NodeSpec, 0, len(preparedNodes))
		for _, n := range preparedNodes {
			if ids := partial[n.Core]; ids == nil || n.Blocked || ids[n.NodeID] {
				filtered = append(filtered, n)
			}
		}
		preparedNodes = filtered
	}
	bindingsSafe := true
	if bindingTx != nil {
		if err := bindingTx.finish(ctx, appliedCores); err != nil {
			bindingsAdmissionFailed = true
			bindingsSafe = false
			for name := range a.bindingAffectedCores(ds) {
				attemptedCores[name] = true
			}
			errs = append(errs, fmt.Errorf("network activation: %w", err), a.stopBindingCores(ds))
		}
	}
	if bindingsSafe {
		// A failed independent core cannot prevent successful cores from opening
		// their verified resources. Failed resources remain closed/pending.
		ingressNodes := append([]agentproto.NodeSpec(nil), coreNodes...)
		for i := range ingressNodes {
			if !appliedCores[ingressNodes[i].Core] || (partial[ingressNodes[i].Core] != nil && !partial[ingressNodes[i].Core][ingressNodes[i].NodeID]) {
				ingressNodes[i].Blocked = true
			}
		}
		ingressForwards := append([]agentproto.ForwardSpec(nil), coreForwards...)
		if !appliedCores["singbox"] {
			for i := range ingressForwards {
				ingressForwards[i].Blocked = true
			}
		}
		// A kernel forward reserves its port without a local listener.
		ingressForwards = append(ingressForwards, forwardPlan.kernelForwardsOf(ds)...)
		sort.SliceStable(ingressForwards, func(i, j int) bool { return ingressForwards[i].ForwardID < ingressForwards[j].ForwardID })
		if err := a.NFT.EnsureResourceIngress(ctx, ingressNodes, ingressForwards); err != nil {
			for name := range retainedCores {
				attemptedCores[name] = true
			}
			errs = append(errs, fmt.Errorf("节点端口开放失败: %w", err))
		} else if err := a.syncNATForDesired(ctx, ds, ingressNodes, ingressForwards); err != nil {
			for name := range retainedCores {
				attemptedCores[name] = true
			}
			errs = append(errs, err)
		} else {
			natConverged = true
			a.natReady = true
			for name, applied := range appliedCores {
				if !retainedCores[name] {
					finalizableCores[name] = applied
				}
			}
		}
	}
	if len(errs) == 0 && a.NFT.Exists(ctx) {
		if err := a.NFT.Teardown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("remove settled legacy counters: %w", err))
		}
	}
	if len(errs) == 0 {
		a.State.MeteringV1 = true
		if err := a.State.Save(a.StateDir); err != nil {
			errs = append(errs, err)
		}
	}

	// Engines release what left them only after the new delivery is confirmed
	// and before the final reading of a retired forward is frozen.
	if len(errs) == 0 {
		if err := a.commitForwards(ctx, forwardPlan); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := a.freezeForwardReceipt(ctx, ds); err != nil {
			errs = append(errs, err)
		}
	}
	success = len(errs) == 0
	return details, errors.Join(errs...)
}
