package agent

import (
	"context"
	"errors"
	"net/netip"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/networkguard"
)

// probeTargets maps the applied configuration to probe subjects. It reads the
// binding plan and must be called with stateMu held, like every other reader
// of the plan outside the monitor.
func (a *Agent) probeTargets() []probeTarget {
	a.mu.Lock()
	ds := a.desired
	a.mu.Unlock()
	if ds == nil {
		return nil
	}
	var plan *networkguard.Plan
	var unhealthy map[int64]string
	if a.bindings != nil {
		plan = a.bindings.plan
		unhealthy = a.bindings.forwardStatus()
	}
	return desiredProbeTargets(ds, plan, unhealthy, a.kernelServed())
}

// kernelServed names the forwards the kernel engine carries without a
// complaint. They have no binding in the plan, so the plan cannot vouch for
// them.
func (a *Agent) kernelServed() map[int64]bool {
	engine := a.engines()[networkconfig.ForwardEngineNftables]
	if engine == nil {
		return nil
	}
	failed := engine.Status()
	out := map[int64]bool{}
	for _, id := range engine.Serving() {
		if failed[id] == "" {
			out[id] = true
		}
	}
	return out
}

// desiredProbeTargets is the pure part: which subjects exist, and for each the
// literal endpoint and local binding the core itself was given.
func desiredProbeTargets(ds *agentproto.DesiredState, plan *networkguard.Plan, unhealthy map[int64]string, kernel map[int64]bool) []probeTarget {
	applied := map[agentproto.ResourceIdentity]networkguard.Binding{}
	if plan != nil {
		for _, b := range plan.Bindings {
			if !b.Pending {
				applied[b.Resource()] = b
			}
		}
	}
	var out []probeTarget
	for _, f := range ds.Forwards {
		if f.Blocked || f.Retired {
			continue
		}
		t := probeTarget{key: probeKey{agentproto.ProbeForward, f.ForwardID}, revision: f.Revision}
		b, bound := applied[agentproto.ResourceIdentity{Kind: "forward", ID: f.ForwardID}]
		switch {
		case f.Config.Network == "udp":
			// A UDP service gives no answer to an empty datagram; a TCP
			// connect to the same port would measure something else.
			t.status, t.reason = agentproto.ProbeUnsupported, "udp_only"
		case f.HasTransport():
			// The target is only reachable through the tunnel or proxy the
			// core holds; a connect from the host would take another path.
			t.status, t.reason = agentproto.ProbeUnsupported, "tunnel_egress"
		case kernel[f.ForwardID] && forwardEngineName(f) != forwardEngineSingBox:
			// The kernel forwards along the host's own route to a literal
			// address, which is the path a connect from the host takes.
			ip, err := netip.ParseAddr(f.Config.TargetHost)
			if err != nil {
				t.status, t.reason = agentproto.ProbeSkipped, "not_applied"
				break
			}
			t.address, t.port = ip.String(), f.Config.TargetPort
		case !bound || unhealthy[f.ForwardID] != "":
			t.status, t.reason = agentproto.ProbeSkipped, "not_applied"
		default:
			ip, err := f.Config.ResolvedTarget(b.Applied.ForwardTarget)
			if err != nil {
				t.status, t.reason = agentproto.ProbeSkipped, "not_applied"
				break
			}
			t.address, t.port = ip.String(), f.Config.TargetPort
			t.iface, t.source = probeLocalBinding(b.Applied.Direct, ip)
		}
		out = append(out, t)
		if f.Standby != nil {
			out = append(out, standbyProbeTarget(f, t, b))
		}
	}
	// One hop of a managed transit: the entry node's SS-2022 egress endpoint,
	// which is a TCP listener on the landing server. WireGuard and the other
	// egress kinds are not probed here; the controller reports them itself.
	for _, n := range ds.Nodes {
		if n.Blocked || n.Retired || n.Network == nil || n.Network.SS2022 == nil {
			continue
		}
		t := probeTarget{key: probeKey{agentproto.ProbeNode, n.NodeID}}
		b, bound := applied[agentproto.ResourceIdentity{Kind: "node", ID: n.NodeID}]
		endpoint := b.Applied.SOCKS5
		if !bound || endpoint == nil {
			t.status, t.reason = agentproto.ProbeSkipped, "not_applied"
		} else if ip, err := networkconfig.HostAddress(endpoint.Address); err != nil {
			t.status, t.reason = agentproto.ProbeSkipped, "not_applied"
		} else {
			t.address, t.port = ip.String(), endpoint.Port
			t.iface, t.source = probeLocalBinding(b.Applied.Direct, ip)
		}
		out = append(out, t)
	}
	return out
}

// standbyProbeTarget is the second subject of a forward with failover: the
// target it is not using. It leaves by the same interface and source address
// as the active target, and is dialled only when the active one is, so a
// path which cannot be measured is not measured for the standby either.
//
// The standby is a literal address from the applied configuration. A private
// one needs the same host-local grant a private forward target needs; the
// controller cannot make the agent connect into a private network by naming
// it as a backup.
func standbyProbeTarget(f agentproto.ForwardSpec, active probeTarget, b networkguard.Binding) probeTarget {
	t := probeTarget{key: probeKey{agentproto.ProbeForwardStandby, f.ForwardID}, revision: f.Revision}
	if !active.dialable() {
		t.status, t.reason = active.status, active.reason
		return t
	}
	config := f.StandbyConfig()
	ip, err := config.LiteralTarget()
	if err != nil {
		ip, err = networkconfig.HostAddress(config.TargetHost)
		if err == nil && !networkconfig.NeedsTransportGrant(ip) {
			err = errors.New("standby target is not allowed")
		}
		if err == nil {
			_, err = (networkconfig.ResolvedForwardTarget{ResolvedSOCKS5: networkconfig.ResolvedSOCKS5{Address: ip.String(), Port: config.TargetPort}}).
				WithGrants(f.ForwardID, config.EgressProfileID, f.ForwardGrants)
		}
	}
	if err != nil {
		t.status, t.reason = agentproto.ProbeUnsupported, "standby_target"
		return t
	}
	t.address, t.port = ip.String(), config.TargetPort
	t.iface, t.source = probeLocalBinding(b.Applied.Direct, ip)
	return t
}

// probeLocalBinding mirrors the core's bind_interface and inet4/6_bind_address
// for the family of the target.
func probeLocalBinding(direct *networkconfig.ResolvedDirect, target netip.Addr) (iface, source string) {
	if direct == nil {
		return "", ""
	}
	if direct.Interface != nil {
		iface = direct.Interface.Name
	}
	pinned := direct.Config.SourceIPv4
	if target.Is6() {
		pinned = direct.Config.SourceIPv6
	}
	if pinned != nil {
		if ip, err := networkconfig.HostAddress(pinned.Address); err == nil {
			source = ip.String()
		}
	}
	return iface, source
}

// probeHeartbeat attaches the unreported results. Called with stateMu held,
// which is what serializes it with publication of the binding plan.
func (a *Agent) probeHeartbeat(hb *agentproto.Heartbeat) {
	if a.probes == nil {
		return
	}
	a.probes.setTargets(a.probeTargets())
	hb.ForwardProbes = a.probes.collect()
}

// probeResponse acknowledges what the heartbeat carried and accepts the
// controller's on-demand requests. A controller which does not declare the
// contract turns probing off.
func (a *Agent) probeResponse(sent []agentproto.ProbeResult, resp agentproto.HeartbeatResponse) {
	if a.probes == nil {
		return
	}
	a.probes.ack(sent)
	a.probes.setEnabled(resp.ForwardProbeVersion == agentproto.ForwardProbeVersion)
	if len(resp.ForwardProbeRequests) > 0 {
		requests := resp.ForwardProbeRequests
		if len(requests) > agentproto.MaxProbeRequests {
			requests = requests[:agentproto.MaxProbeRequests]
		}
		a.probes.request(requests)
	}
}

// probeLoop runs the prober for the lifetime of the agent.
func (a *Agent) probeLoop(ctx context.Context) {
	if a.probes != nil {
		a.probes.run(ctx)
	}
}

// probeWake fires when an on-demand result should be reported without
// waiting for the next poll. A nil channel never fires.
func (a *Agent) probeWake() <-chan struct{} {
	if a.probes == nil {
		return nil
	}
	return a.probes.wake
}
