package agentproto

import "ctlvps/internal/agentcap"

// CapabilityVersion implements agentcap.Desired: the version of a registered
// capability this payload needs from the agent applying it, zero when unused.
// It reads the declared versions and, where a controller of an earlier
// version may not have declared one, the content which implies it.
func (d *DesiredState) CapabilityVersion(name string) int {
	uses := func(version int, node func(NodeNetworkSpec) bool) int {
		for _, n := range d.Nodes {
			if n.Network != nil && node(*n.Network) {
				return version
			}
		}
		return 0
	}
	switch name {
	case agentcap.TLSTransport.Name:
		return d.TLSTransportVersion
	case agentcap.Xray.Name:
		return d.XrayVersion
	case agentcap.Mita.Name:
		return d.MitaVersion
	case agentcap.NetworkBinding.Name:
		return max(d.NetworkBindingVersion, uses(NetworkBindingVersion, func(NodeNetworkSpec) bool { return true }))
	case agentcap.ResolveStrategy.Name:
		if d.UsesResolveStrategy() {
			return agentcap.ResolveStrategy.Version
		}
	case agentcap.IPv6Ingress.Name:
		return d.IPv6IngressVersion
	case agentcap.NetworkIngress.Name:
		return d.NetworkIngressVersion
	case agentcap.NetworkEgress.Name:
		return max(d.NetworkEgressVersion, uses(NetworkEgressVersion, NodeNetworkSpec.HasTransport))
	case agentcap.NetworkWireGuard.Name:
		return max(d.NetworkWireGuardVersion, uses(NetworkWireGuardVersion, func(n NodeNetworkSpec) bool { return n.WireGuard != nil }))
	case agentcap.NetworkSSH.Name:
		return max(d.NetworkSSHVersion, uses(NetworkSSHVersion, func(n NodeNetworkSpec) bool { return n.SSH != nil }))
	case agentcap.NetworkForward.Name:
		if len(d.Forwards) > 0 {
			return max(d.NetworkForwardVersion, NetworkForwardVersion)
		}
		return d.NetworkForwardVersion
	case agentcap.ForwardUDP.Name:
		// Any declared session version needs the current implementation.
		if d.ForwardUDPVersion > 0 {
			return agentcap.ForwardUDP.Version
		}
	case agentcap.ForwardNftables.Name:
		if d.ForwardNftablesVersion > 0 || d.UsesForwardNftables() {
			return agentcap.ForwardNftables.Version
		}
	case agentcap.ForwardLimit.Name:
		if d.UsesForwardLimit() {
			return agentcap.ForwardLimit.Version
		}
	case agentcap.ForwardFailover.Name:
		if d.UsesForwardFailover() {
			return agentcap.ForwardFailover.Version
		}
	}
	return 0
}

var _ agentcap.Desired = (*DesiredState)(nil)
