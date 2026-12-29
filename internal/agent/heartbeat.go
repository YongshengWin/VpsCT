package agent

import (
	"context"
	"ctlvps/internal/agentwork"
	"errors"
	"os"
	"strings"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/diag"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/secureupdate"
)

func (a *Agent) heartbeat(ctx context.Context) error {
	a.refreshLocalNAT(ctx)
	if err := a.flushForwardReceipt(ctx); err != nil {
		return err
	}
	billingErr := a.flushNetworkBilling(ctx)
	retirementErr := a.flushRetirement(ctx)
	if err := a.flushSettlement(ctx); err != nil {
		return err
	}
	hb := agentproto.Heartbeat{Version: a.Version, BinarySHA256: a.selfSHA, Epoch: a.epoch(), TS: time.Now().UTC(), Metrics: a.Metrics.Collect()}
	if a.networkVersion >= agentproto.NetworkVersion && a.network != nil {
		a.billingPreferences()
		hb.Metrics.Network = a.network.Collect()
		if a.txCompensationRevision > 0 && a.State.NetworkBillingPending == nil {
			hb.TxCompensation = &agentproto.TxQueueReport{Revision: a.txCompensationRevision, Queues: netinventory.TxQueues(hb.Metrics.Network)}
		}
	}
	hb.PublicIPv4, hb.PublicIPv6 = diag.PublicIPs()
	var meterErr error
	hb.Ports, meterErr = a.portCounters(ctx)
	if p := a.State.Retirement; p != nil {
		pending := map[int64]bool{}
		for _, n := range p.Nodes {
			pending[n.NodeID] = true
		}
		kept := hb.Ports[:0]
		for _, c := range hb.Ports {
			if !pending[c.NodeID] {
				kept = append(kept, c)
			}
		}
		hb.Ports = kept
	}
	if meterErr != nil {
		hb.Ports = nil
	}
	if a.State.NetworkForwardVersion > 0 {
		var err error
		hb.ForwardCounters, err = a.forwardCounters(ctx)
		if err != nil {
			meterErr = errors.Join(meterErr, err)
		}
	}
	a.mu.Lock()
	hb.AppliedRevision, hb.AppliedHash, hb.ApplyError = a.State.AppliedRevision, a.State.AppliedHash, a.State.ApplyError
	hb.NodeApplicationRevision, hb.NodeApplicationHash = a.State.NodeApplicationRevision, a.State.NodeApplicationHash
	hb.NodeApplications = append([]agentproto.NodeApplication(nil), a.State.NodeApplications...)
	hb.NodeApplicationSequence = a.State.NodeApplicationSequence
	if len(a.portConflicts) > 0 && a.State.ApplyError != "" {
		hb.PortConflicts = append([]agentproto.PortConflict(nil), a.portConflicts...)
		if hb.AppliedRevision < a.conflictRev {
			hb.AppliedRevision, hb.AppliedHash = a.conflictRev, a.conflictHash
		}
	}
	if agentwork.Pending() {
		hb.ApplyStatus = "pending"
	} else if hb.ApplyError != "" {
		hb.ApplyStatus = "failed"
	} else if hb.AppliedRevision > 0 {
		hb.ApplyStatus = "applied"
	} else {
		hb.ApplyStatus = "pending"
	}
	a.mu.Unlock()
	hb.Diagnostics = a.diagnostics(ctx)
	a.addNetworkBillingReport(&hb)
	if billingErr != nil {
		hb.Diagnostics.NetworkBillingError = billingErr.Error()
	}
	if len(hb.Diagnostics.NetworkBillingError) > 512 {
		hb.Diagnostics.NetworkBillingError = "计费来源切换尚未完成，请查看 agent 日志"
	}
	if retirementErr != nil {
		hb.Diagnostics.MeteringError = "final meter settlement pending"
	}
	if meterErr != nil {
		a.State.ApplyError = "node metering unavailable"
		hb.ApplyError, hb.ApplyStatus = a.State.ApplyError, "failed"
		hb.Diagnostics.MeteringError = meterErr.Error()
	}

	a.probeHeartbeat(&hb)
	sent := time.Now()
	resp, err := a.Client.Heartbeat(ctx, hb)
	if err != nil {
		// Re-negotiate after failure, including a controller rollback which
		// rejects the previously advertised optional extension.
		a.networkVersion = 0
		return err
	}
	a.probeResponse(hb.ForwardProbes, resp)
	a.finalMeters = resp.FinalMeterVersion >= 1
	a.networkVersion = resp.NetworkVersion
	a.txCompensationRevision = resp.TxCompensationRevision
	if !resp.ServerTime.IsZero() {
		rtt := time.Since(sent)
		a.mu.Lock()
		a.clockSkewMs = resp.ServerTime.Add(rtt / 2).Sub(time.Now()).Milliseconds()
		a.mu.Unlock()
	}
	resp.PollIntervalSec = max(10, min(300, resp.PollIntervalSec))
	if resp.PollIntervalSec > 0 && resp.PollIntervalSec != a.State.PollIntervalSec {
		a.State.PollIntervalSec = resp.PollIntervalSec
		_ = a.State.Save(a.StateDir)
	}
	if err := a.receiveNetworkBilling(ctx, resp); err != nil {
		a.billingError = err.Error()
		a.Logger.Warn("network billing switch pending", "err", err)
	} else {
		a.billingError = ""
	}
	if retirementErr != nil {
		a.Logger.Warn("final settlement pending", "err", retirementErr)
		return nil
	}
	if resp.Maintenance != nil {
		if agentwork.Pending() {
			return nil
		}
		return a.maintain(ctx, *resp.Maintenance)
	}
	if a.maintenanceAction() != "" {
		return nil
	}
	if !a.HoldUpdates && resp.AgentUpdate != nil && resp.AgentUpdate.SHA256 != "" && !strings.EqualFold(resp.AgentUpdate.SHA256, a.selfSHA) {
		a.Logger.Info("self-update available", "sha", resp.AgentUpdate.SHA256[:min(12, len(resp.AgentUpdate.SHA256))])
		if err := applySelfUpdate(ctx, a.State.ServerURL, *resp.AgentUpdate, a.StateDir); err != nil {
			if !errors.Is(err, agentwork.ErrPending) {
				a.Logger.Error("self-update failed", "err", err)
			}
		} else {
			a.Logger.Info("self-update installed; exiting for systemd restart")
			os.Exit(0)
		}
	}
	if pending, err := a.retirementPending(ctx); err != nil {
		return err
	} else if pending {
		return nil
	}
	a.mu.Lock()
	needInitialApply := a.desired == nil
	currentDesired := a.desired
	a.mu.Unlock()
	if policy, err := secureupdate.LoadPolicy(); currentDesired != nil && a.State.ApplyError == "" && resp.DesiredRevision == a.State.AppliedRevision && resp.DesiredHash == a.State.AppliedHash && err == nil && !policy.PauseConfig && secureupdate.Allow("agent.configure") == nil {
		if release, err := lockConfiguration(); err == nil {
			if err := a.NFT.EnsureResourceIngress(ctx, currentDesired.Nodes, localForwards(currentDesired.Forwards)); err != nil {
				a.State.ApplyError = "节点端口开放失败: " + err.Error()
			}
			release()
		}
	}
	if needInitialApply || resp.DesiredRevision != a.State.AppliedRevision || resp.DesiredHash != a.State.AppliedHash || a.State.ApplyError != "" || a.bindings.needsApply() || a.forwardsNeedApply(ctx) {
		a.converge(ctx, false)
	}
	return nil
}
