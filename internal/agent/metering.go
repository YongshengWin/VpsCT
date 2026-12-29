package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/core"
	"ctlvps/internal/openrc"
)

// portCounters includes retired identities until their final counters are
// acknowledged. Accounting lives outside the service lifetime.
func (a *Agent) portCounters(ctx context.Context) ([]agentproto.PortCounter, error) {
	var out []agentproto.PortCounter
	if a.NFT.NodesExist(ctx) {
		counters, err := a.NFT.ReadNodes(ctx)
		if err != nil {
			return nil, err
		}
		for j := range counters {
			counters[j].Epoch = a.epoch() + ":nft-node-v1"
			for _, n := range a.State.MeterNodes {
				if n.NodeID == counters[j].NodeID {
					counters[j].Epoch = a.meterEpoch(n)
					break
				}
			}
		}
		out = append(out, counters...)
	} else if a.State.MeteringV1 {
		return nil, fmt.Errorf("node accounting table missing")
	}
	units := []string{}
	byUnit := map[string]MeterIdentity{}
	for _, n := range a.State.MeterNodes {
		if !core.IsStandalone(n.Core) || n.Core == "xray" {
			continue
		}
		u := core.SnellSlice(n.NodeID)
		if !a.Systemd.IsActive(ctx, u) {
			if a.State.MeteringV1 && a.Systemd.IsActive(ctx, core.StandaloneUnit(n.Core, n.Port)) {
				return nil, fmt.Errorf("Snell accounting slice unavailable")
			}
			continue
		}
		units = append(units, u)
		byUnit[u] = n
	}
	readings, err := a.Systemd.AccountingSnapshot(ctx, units)
	if err != nil {
		return nil, err
	}
	for _, u := range units {
		r := readings[u]
		if !r.Valid {
			return nil, fmt.Errorf("accounting unavailable for %s", u)
		}
		n := byUnit[u]
		out = append(out, agentproto.PortCounter{NodeID: n.NodeID, Port: n.Port, Source: processMeterSource(), Epoch: r.Epoch, Rx: r.Rx, Tx: r.Tx, FromZero: true})
	}
	if !a.State.MeteringV1 && a.State.LegacySettled {
		for _, n := range a.State.MeterNodes {
			if n.Core == "xray" {
				continue
			} // Xray has never had a process-accounted generation
			u := core.SingBoxUnit(n.Port)
			if core.IsStandalone(n.Core) {
				u = core.StandaloneUnit(n.Core, n.Port)
				if a.Systemd.InSlice(ctx, u, core.SnellSlice(n.NodeID)) {
					continue
				}
			}
			if !a.Systemd.IsActive(ctx, u) {
				continue
			}
			r, e := a.Systemd.AccountingSnapshot(ctx, []string{u})
			if e != nil {
				return nil, e
			}
			v := r[u]
			if !v.Valid {
				return nil, fmt.Errorf("legacy accounting unavailable")
			}
			out = append(out, agentproto.PortCounter{NodeID: n.NodeID, Port: n.Port, Source: "systemd-legacy-v1", Epoch: v.Epoch, Rx: v.Rx, Tx: v.Tx, FromZero: true})
		}
	}
	return out, nil
}

// flushSettlement retries the exact durable snapshot, never a newly sampled
// value. Baselines and usage are committed together by the controller.
func (a *Agent) flushSettlement(ctx context.Context) error {
	if a.State.PendingSettlement == nil {
		return nil
	}
	resp, err := a.Client.Heartbeat(ctx, *a.State.PendingSettlement)
	if err != nil {
		return fmt.Errorf("legacy meter settlement: %w", err)
	}
	if resp.MeteringVersion < 1 {
		return fmt.Errorf("upgrade controller before migrating node accounting")
	}
	pending := a.State.PendingSettlement
	a.State.PendingSettlement = nil
	a.State.LegacySettled = true
	if err := a.State.Save(a.StateDir); err != nil {
		a.State.PendingSettlement = pending
		return err
	}
	return nil
}

// prepareMetering stops legacy services before reading their retained final
// counters. Failure restores their availability; a durable report survives a
// lost acknowledgment and prevents double billing on retry.
func (a *Agent) prepareMetering(ctx context.Context, ds *agentproto.DesiredState) (func(bool), error) {
	if err := a.flushSettlement(ctx); err != nil {
		return nil, err
	}
	if a.State.MeteringV1 {
		return func(bool) {}, nil
	}
	identities := map[string]agentproto.NodeSpec{}
	for _, n := range ds.Nodes {
		u := core.SingBoxUnit(n.ListenPort)
		if core.IsStandalone(n.Core) {
			u = core.StandaloneUnit(n.Core, n.ListenPort)
		}
		identities[u] = n
	}
	for _, n := range a.State.MeterNodes {
		u := core.SingBoxUnit(n.Port)
		if core.IsStandalone(n.Core) {
			u = core.StandaloneUnit(n.Core, n.Port)
		}
		if _, ok := identities[u]; !ok {
			identities[u] = agentproto.NodeSpec{NodeID: n.NodeID, ListenPort: n.Port, Core: n.Core}
		}
	}
	for _, pattern := range []string{"ctlvps-singbox@*.service", "ctlvps-snell@*.service", "ctlvps-mita@*.service"} {
		for _, u := range a.Systemd.ListUnits(ctx, pattern) {
			if _, ok := identities[u]; !ok && a.Systemd.IsActive(ctx, u) {
				return nil, fmt.Errorf("cannot settle unknown legacy service %s; reconcile its node identity first", u)
			}
		}
	}
	active := []string{}
	guardedMigration := false
	for u := range identities {
		guardedMigration = guardedMigration || identities[u].Network != nil
		if n := identities[u]; n.Core == "xray" || (core.IsStandalone(n.Core) && a.Systemd.InSlice(ctx, u, core.SnellSlice(n.NodeID))) {
			continue
		}
		if a.Systemd.IsActive(ctx, u) {
			active = append(active, u)
		}
	}
	restore := func(success bool) {
		// Legacy processes do not carry the new node marks. Once a network
		// policy is requested, restarting them can bypass the binding fence,
		// including after a settlement or nft failure. Keep them stopped.
		if success || guardedMigration {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// No legacy process may run under the new sing-box counters: its
		// process counters already include the same client packets.
		if !a.Systemd.IsActive(c, "ctlvps-singbox.service") && a.NFT.NodesExist(c) {
			if err := a.NFT.EnsureNodes(c, nil); err != nil {
				a.Logger.Error("restore accounting rules", "err", err)
				return
			}
		}
		for _, u := range active {
			if strings.HasPrefix(u, "ctlvps-singbox@") && a.Systemd.IsActive(c, "ctlvps-singbox.service") {
				continue
			}
			_ = a.Systemd.StartUnits(c, []string{u})
		}
	}
	if err := a.Systemd.StopUnits(ctx, active); err != nil {
		restore(false)
		return nil, err
	}
	readings, err := a.Systemd.AccountingSnapshot(ctx, active)
	if err != nil {
		restore(false)
		return nil, err
	}
	hb := agentproto.Heartbeat{Version: a.Version, Epoch: a.epoch(), TS: time.Now().UTC(), Metrics: a.Metrics.Collect()}
	for _, u := range active {
		n, r := identities[u], readings[u]
		if !r.Valid {
			restore(false)
			return nil, fmt.Errorf("legacy accounting unavailable for %s", u)
		}
		if !a.State.LegacySettled {
			hb.Ports = append(hb.Ports, agentproto.PortCounter{Port: n.ListenPort, Rx: r.Rx, Tx: r.Tx})
		}
		hb.Ports = append(hb.Ports, agentproto.PortCounter{NodeID: n.NodeID, Port: n.ListenPort, Source: "systemd-legacy-v1", Epoch: r.Epoch, Rx: r.Rx, Tx: r.Tx, FromZero: a.State.LegacySettled})
	}
	a.State.PendingSettlement = &hb
	if err = a.State.Save(a.StateDir); err != nil {
		restore(false)
		return nil, err
	}
	if err = a.flushSettlement(ctx); err != nil {
		restore(false)
		return nil, err
	}
	return restore, nil
}

func processMeterSource() string {
	if openrc.Enabled() {
		return "openrc-cgroup-v1"
	}
	return "systemd-v1"
}

// Xray is process-isolated but uses the nft counters for its client-facing TCP
// port only, never systemd IPAccounting (which also counts origin traffic).
func verifyXrayMeters(nodes []agentproto.NodeSpec, counters []agentproto.PortCounter) error {
	have := map[int64]bool{}
	for _, c := range counters {
		if c.Source == "nft-node-v1" {
			have[c.NodeID] = true
		}
	}
	for _, n := range nodes {
		if !n.Blocked && !have[n.NodeID] {
			return errors.New("Xray node ingress meter unavailable")
		}
	}
	return nil
}
