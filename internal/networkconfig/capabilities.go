package networkconfig

const MitaVersion = 1
const MitaHeader = "X-Ctlvps-Mita-Version"
const BillingVersion = 1
const WireGuardVersion = 1
const WireGuardHeader = "X-Ctlvps-Network-WireGuard-Version"
const SSHVersion = 1
const SSHHeader = "X-Ctlvps-Network-SSH-Version"
const NATVersion = 2
const ForwardUDPVersion = 2
const ForwardUDPHeader = "X-Ctlvps-Forward-UDP-Version"

// ForwardNftables: fixed forwards carried by kernel NAT instead of the shared
// proxy process.
const ForwardNftablesVersion = 1
const ForwardNftablesHeader = "X-Ctlvps-Forward-Nftables-Version"

// ForwardLimit: a per-forward bandwidth ceiling enforced by the agent's
// accounting rules, for either engine.
const ForwardLimitVersion = 1
const ForwardLimitHeader = "X-Ctlvps-Forward-Limit-Version"

// ForwardFailover: a fixed forward names a standby target, which the agent
// probes next to the active one. The standby is never forwarded to.
const ForwardFailoverVersion = 1
const ForwardFailoverHeader = "X-Ctlvps-Forward-Failover-Version"

// Forward engines. ForwardEngineAuto is a request only; a stored forward and
// the wire always name the engine that carries it.
const (
	ForwardEngineAuto     = "auto"
	ForwardEngineSingBox  = "singbox"
	ForwardEngineNftables = "nftables"
)

// ExecutableCapabilities is a local, side-effect-free preflight contract for
// already verified binaries. It is separate from live host diagnostics.
type ExecutableCapabilities struct {
	OpenRCMieru         int `json:"openrc_mieru"`
	OpenRCMaintenance   int `json:"openrc_maintenance"`
	OpenRC              int `json:"openrc"`
	NAT                 int `json:"nat"`
	Mita                int `json:"mita"`
	TLSTransport        int `json:"tls_transport,omitempty"`
	Xray                int `json:"xray,omitempty"`
	Schema              int `json:"schema"`
	NetworkBinding      int `json:"network_binding"`
	IPv6Ingress         int `json:"ipv6_ingress,omitempty"`
	ResolveStrategy     int `json:"resolve_strategy,omitempty"`
	NetworkIngress      int `json:"network_ingress"`
	NetworkEgress       int `json:"network_egress"`
	NetworkSSH          int `json:"network_ssh"`
	NetworkWireGuard    int `json:"network_wireguard"`
	NetworkForward      int `json:"network_forward"`
	NetworkBilling      int `json:"network_billing"`
	ListenBinding       int `json:"listen_binding"`
	ForwardDNS          int `json:"forward_dns"`
	ForwardPrivate      int `json:"forward_private"`
	ForwardTransport    int `json:"forward_transport"`
	ForwardUDP          int `json:"forward_udp"`
	ForwardUDPIsolation int `json:"forward_udp_isolation,omitempty"`
	ForwardNftables     int `json:"forward_nftables,omitempty"`
	ForwardLimit        int `json:"forward_limit,omitempty"`
}

func CurrentCapabilities() ExecutableCapabilities {
	return ExecutableCapabilities{OpenRCMieru: 1, OpenRCMaintenance: 1, OpenRC: 1, NAT: NATVersion, Schema: 1, Mita: MitaVersion, NetworkBinding: BindingVersion, NetworkIngress: IngressVersion, IPv6Ingress: IPv6IngressVersion, ResolveStrategy: ResolveStrategyVersion, NetworkEgress: EgressVersion, NetworkSSH: SSHVersion, NetworkWireGuard: WireGuardVersion, NetworkForward: ForwardVersion, NetworkBilling: BillingVersion, ListenBinding: 1, ForwardDNS: 1, ForwardPrivate: 1, ForwardTransport: 1, ForwardUDP: 1, ForwardUDPIsolation: 1, ForwardNftables: ForwardNftablesVersion, ForwardLimit: ForwardLimitVersion}
}
