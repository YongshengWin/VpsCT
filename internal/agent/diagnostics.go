package agent

import (
	"context"
	"runtime"
	"time"

	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/core"
	"ctlvps/internal/diag"
	"ctlvps/internal/secureupdate"
)

func (a *Agent) diagnostics(ctx context.Context) agentproto.Diagnostics {
	a.mu.Lock()
	needHost := time.Since(a.lastDiagAt) > 5*time.Minute
	skew := a.clockSkewMs
	ds := a.desired
	a.mu.Unlock()
	if needHost {
		h := diag.Collect(ctx)
		a.mu.Lock()
		a.lastDiag, a.lastDiagAt = h, time.Now()
		a.mu.Unlock()
	}
	a.mu.Lock()
	h := a.lastDiag
	a.mu.Unlock()
	d := agentproto.Diagnostics{
		ClockSkewMs: skew, BBR: h.BBR, CongestionCtl: h.CongestionCtl, IPv6Reachable: h.IPv6Reachable, IPv4Reachable: h.IPv4Reachable,
		OOMEvents: h.OOMEvents, Nftables: h.Nftables, Systemd: h.Systemd, TimeSync: h.TimeSync, Warnings: h.Warnings,
		BinarySHA256: a.selfSHA,
	}
	if runtime.GOOS == "linux" {
		d.NAT = a.natDiagnostics()
	}
	d.SecurityVersion = 1
	if a.State.MeteringV1 {
		d.MeterInventoryVersion = 1
		for _, identity := range a.State.MeterNodes {
			d.RetainedNodeMeters = append(d.RetainedNodeMeters, identity.NodeID)
		}
	}
	d.NetworkBillingError = a.billingError
	d.NetworkBindingErrors, d.NetworkGuardError = a.bindings.status()
	d.NetworkForwardErrors = a.forwardStatus()
	a.mu.Lock()
	udp := a.udpSessions
	a.mu.Unlock()
	if runtime.GOOS == "linux" {
		if udp.State == "" {
			udp.State = "starting"
		}
		d.ForwardUDP = &udp
	}
	agentcap.FillDiagnostics(&d, capabilityPlatform())
	if kernel, ok := a.engines()[forwardEngineNftables].(*kernelForwards); ok && runtime.GOOS == "linux" {
		d.ForwardKernel = kernel.Readiness(ctx)
	}
	if policy, e := secureupdate.LoadPolicy(); e == nil {
		if !policy.ChecksumOnly {
			d.Warnings = append(append([]string(nil), d.Warnings...), secureupdate.TrustWarnings(secureupdate.StateDir, time.Now())...)
		}
		d.SecurityPolicy = true
		d.SecurityPaused = policy.PauseConfig
		d.NetworkConfigureAllowed = runtime.GOOS == "linux" && !policy.PauseConfig && secureupdate.Allow("agent.configure") == nil
		if runtime.GOOS == "linux" {
			d.TransportGrants = policy.TransportGrants
			d.ForwardGrants = policy.ForwardGrants
		}
	}
	if a.maintenanceSupported() {
		d.Maintenance = 1
	}
	wanted := map[string]bool{}
	if ds != nil {
		for _, n := range ds.Nodes {
			if !n.Blocked {
				wanted[n.Core] = true
			}
		}
	}
	if ds != nil {
		for _, f := range ds.Forwards {
			if engine, err := a.forwardEngine(f); err == nil && engine.Core() != "" && !f.Blocked && !f.Retired {
				wanted[engine.Core()] = true
			}
		}
	}
	for name, drv := range a.Drivers {
		st := drv.Status(ctx)
		st.Wanted = wanted[name]
		d.Cores = append(d.Cores, st)
	}
	if sb, ok := a.Drivers["singbox"].(*core.SingBox); ok && ds != nil {
		d.Certs = sb.Certs(ds.Nodes)
		d.RecentErrors = sb.RecentErrors(5)
	}
	pending, _ := a.Tail.Pending()
	if a.PrivateTail != nil && (a.Tail.Queue == nil || a.PrivateTail.Queue != a.Tail.Queue) {
		p, _ := a.PrivateTail.Pending()
		pending += p
	}
	d.ConnlogLag = int64(pending)
	return d
}
