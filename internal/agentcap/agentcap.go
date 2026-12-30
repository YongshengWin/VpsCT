// Package agentcap is the single registry of capabilities negotiated between
// the controller and its agents.
//
// Controller and agents are upgraded independently, so every feature an agent
// has to implement travels with a version handshake: the agent declares it in
// a request header and in its heartbeat diagnostics, the controller refuses
// to hand a desired state to an agent which would misapply it, and the agent
// keeps a local floor so the updater never installs an executable that cannot
// run or clean up what is enabled on the host.
//
// A capability is declared once, below. The typed structs which carry the
// values on the wire and on disk (agentproto.Diagnostics, the agent state
// file, networkconfig.ExecutableCapabilities) keep their own fields, and the
// registry addresses them by JSON name; the tests fail when a declaration and
// a struct disagree. The package is a leaf so that the agent client, the
// updater and the controller can all read it.
package agentcap

import (
	"net/http"
	"strconv"

	"ctlvps/internal/networkconfig"
	"ctlvps/internal/nodecombo"
)

// Platform is the part of the agent's runtime a capability may depend on.
type Platform struct {
	GOOS, GOARCH string
	// Xray reports core.XrayPlatform(): official Xray can run on this host.
	Xray bool
}

// Route is an agent request which carries capability headers.
type Route int

const (
	// RouteDesired fetches the desired state.
	RouteDesired Route = iota + 1
	// RouteApplyReport posts the apply receipt.
	RouteApplyReport
)

// Hints are the operator-facing texts of one capability. Agents and API
// clients of released versions display or match them; they are part of the
// contract and must not be reworded casually.
type Hints struct {
	// Gate is returned with 409 when the desired state needs the capability
	// and the fetching agent did not declare it.
	Gate string
	// Save is returned with 409 by an endpoint which refuses to store a
	// setting the enrolled agent is known not to implement.
	Save string
	// Downgrade is the updater's refusal of a candidate executable without
	// the capability. Empty: the updater checks it with its own rules.
	Downgrade string
	// State is the updater's refusal of an invalid persisted floor.
	State string
	// Persisted is the agent's own refusal of an invalid persisted floor.
	Persisted string
}

// Capability declares one negotiated capability.
type Capability struct {
	// Name is the stable identifier used in requirement lists.
	Name string
	// Label names the feature for operators.
	Label string
	// Version is the contract version implemented by this source tree.
	Version int
	// Since is the first tagged release whose agent implements Version.
	Since string

	// Header is the request header declaring the capability; empty for a
	// capability reported in diagnostics only.
	Header string
	// ApplyReport: the header also accompanies apply receipts.
	ApplyReport bool
	// Available narrows the Linux hosts which implement the capability.
	Available func(Platform) bool

	// Diagnostics is the JSON name of the version in heartbeat diagnostics.
	Diagnostics string
	// State is the JSON name of the floor in the agent state file.
	State string
	// Executable is the JSON name in `ctlvps-agent capabilities`.
	Executable string

	// Floor: the controller keeps a server floor which survives the last use,
	// because cleanup also needs a capable agent.
	Floor bool
	// Implies lists capabilities required whenever this one is.
	Implies []*Capability
	// Volatile: the agent's floor follows the desired state in both
	// directions, since returning to the default needs no cleanup.
	Volatile bool

	// GateCode is the error code of the 409 carrying Hints.Gate.
	GateCode string
	Hints    Hints
}

const upgradeRequired = "agent_upgrade_required"

// The declarations. Gated capabilities come first, in the order the
// controller evaluates them, which decides the refusal an agent lacking
// several of them receives.
var (
	TLSTransport = &Capability{Name: "tls_transport", Label: "普通 TLS 传输", Version: nodecombo.TLSTransportVersion, Since: "0.1.9",
		Header: nodecombo.TLSTransportHeader, ApplyReport: true, Available: func(p Platform) bool { return p.GOARCH == "amd64" },
		Diagnostics: "tls_transport_version", State: "tls_transport_version", Executable: "tls_transport", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "当前配置或清理需要支持普通 TLS 传输的 agent；请先升级", Downgrade: "候选 agent 不支持本机普通 TLS 传输，拒绝降级", State: "agent 普通 TLS 传输能力状态无效"}}

	Xray = &Capability{Name: "xray", Label: "Xray 入口", Version: nodecombo.XrayVersion, Since: "0.1.9",
		Header: nodecombo.XrayHeader, Available: func(p Platform) bool { return p.Xray },
		Diagnostics: "xray_version", State: "xray_version", Executable: "xray", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "当前配置或清理需要支持 XHTTP 的 agent；请先升级", Downgrade: "候选 agent 不支持本机 Xray 入口与计量，拒绝降级", State: "agent Xray 能力状态无效"}}

	Mita = &Capability{Name: "mita", Label: "mieru", Version: networkconfig.MitaVersion, Since: "0.1.5",
		Header: networkconfig.MitaHeader, Diagnostics: "mita_version", State: "mita_version", Executable: "mita", Floor: true, GateCode: "mita_version",
		Hints: Hints{Gate: "当前配置或清理需要支持 mita 的 agent"}}

	NetworkBinding = &Capability{Name: "network_binding", Label: "网络绑定", Version: networkconfig.BindingVersion, Since: "0.1.5",
		Header: networkconfig.BindingHeader, Diagnostics: "network_binding_version", State: "network_binding_version", Executable: "network_binding", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器已启用网络绑定，需要支持该配置版本的 agent；请先升级"}}

	ResolveStrategy = &Capability{Name: "resolve_strategy", Label: "出口解析策略", Version: networkconfig.ResolveStrategyVersion, Since: "0.1.11",
		Header: networkconfig.ResolveStrategyHeader, Diagnostics: "resolve_strategy_version", State: "resolve_strategy_version", Executable: "resolve_strategy", Volatile: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器或其节点已设置出口解析策略，需要支持该设置的 agent；请先升级", Save: "该出口解析策略需要支持此设置的 agent；请先升级此服务器的 agent 后重试",
			Downgrade: "候选 agent 不支持本机已启用的 IPv6 优先解析，拒绝降级", State: "agent 解析优先级状态无效", Persisted: "unsupported persisted resolve preference version"}}

	IPv6Ingress = &Capability{Name: "ipv6_ingress", Label: "仅 IPv6 入口", Version: networkconfig.IPv6IngressVersion, Since: "0.1.8",
		Header: networkconfig.IPv6IngressHeader, Diagnostics: "ipv6_ingress_version", State: "ipv6_ingress_version", Executable: "ipv6_ingress", GateCode: upgradeRequired,
		Hints: Hints{Gate: "仅 IPv6 节点需要支持该入口策略的 agent"}}

	NetworkIngress = &Capability{Name: "network_ingress", Label: "入口来源策略", Version: networkconfig.IngressVersion, Since: "0.1.8",
		Header: networkconfig.IngressHeader, State: "network_ingress_version", Executable: "network_ingress", GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器已启用入口来源策略，需要支持该配置版本的 agent；请先升级"}}

	NetworkEgress = &Capability{Name: "network_egress", Label: "中转出口", Version: networkconfig.EgressVersion, Since: "0.1.5",
		Header: networkconfig.EgressHeader, Diagnostics: "network_egress_version", State: "network_egress_version", Executable: "network_egress", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器已启用中转出口，需要支持该配置版本的 agent；请先升级"}}

	NetworkWireGuard = &Capability{Name: "network_wireguard", Label: "WireGuard 中转", Version: networkconfig.WireGuardVersion, Since: "0.1.5",
		Header: networkconfig.WireGuardHeader, Diagnostics: "network_wireguard_version", State: "network_wireguard_version", Executable: "network_wireguard", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "WireGuard 中转或清理需要兼容的 agent"}}

	NetworkSSH = &Capability{Name: "network_ssh", Label: "SSH 中转", Version: networkconfig.SSHVersion, Since: "0.1.5",
		Header: networkconfig.SSHHeader, Diagnostics: "network_ssh_version", State: "network_ssh_version", Executable: "network_ssh", Floor: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器已启用 SSH 中转，需要支持该协议的 agent"}}

	NetworkForward = &Capability{Name: "network_forward", Label: "固定转发", Version: networkconfig.ForwardVersion, Since: "0.1.5",
		Header: networkconfig.ForwardHeader, Diagnostics: "network_forward_version", State: "network_forward_version", Executable: "network_forward", Floor: true, Implies: []*Capability{NetworkBinding}, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器存在固定转发或清理任务，需要支持该配置版本的 agent"}}

	// The executable declaration of UDP sessions is a legacy base version
	// plus an isolation flag; the updater keeps reading both itself.
	ForwardUDP = &Capability{Name: "forward_udp", Label: "UDP 固定转发", Version: networkconfig.ForwardUDPVersion, Since: "0.1.7",
		Header: networkconfig.ForwardUDPHeader, Diagnostics: "forward_udp_version", State: "forward_udp_version", GateCode: upgradeRequired,
		Hints: Hints{Gate: "UDP 固定转发需要支持会话管理的新 agent，请先升级"}}

	// Sticky on the agent: the kernel table and the forwarding switch it
	// turned on need a capable agent to be removed again. The controller
	// keeps no floor; it gates only a state which carries such a forward.
	ForwardNftables = &Capability{Name: "forward_nftables", Label: "nftables 内核转发", Version: networkconfig.ForwardNftablesVersion, Since: "0.1.11",
		Header: networkconfig.ForwardNftablesHeader, Diagnostics: "forward_nftables_version", State: "forward_nftables_version", Executable: "forward_nftables", GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器有使用 nftables 内核转发的固定转发，需要支持该引擎的 agent；请先升级，或把这些转发改回 sing-box 引擎",
			Downgrade: "候选 agent 不支持本机已启用的 nftables 内核转发，拒绝降级", State: "agent nftables 内核转发状态无效", Persisted: "unsupported persisted nftables forward version"}}

	// Volatile: the limit lives in rules the agent renders again on every
	// apply, so a state without one needs nothing from a capable agent.
	ForwardLimit = &Capability{Name: "forward_limit", Label: "固定转发限速", Version: networkconfig.ForwardLimitVersion, Since: "0.1.11",
		Header: networkconfig.ForwardLimitHeader, Diagnostics: "forward_limit_version", State: "forward_limit_version", Executable: "forward_limit", Volatile: true, GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器有设置了限速的固定转发，需要支持限速的 agent；请先升级，或先移除这些转发的限速",
			Downgrade: "候选 agent 不支持本机已启用的固定转发限速，拒绝降级", State: "agent 固定转发限速状态无效", Persisted: "unsupported persisted forward limit version"}}

	// A forward with a backup target names its standby in the desired state.
	// An agent without the capability would drop the field and then refuse
	// the whole state for its digest, so delivery is gated. Nothing persists
	// on the agent: an older agent simply stops probing the standby.
	ForwardFailover = &Capability{Name: "forward_failover", Label: "转发备用目标与故障切换", Version: networkconfig.ForwardFailoverVersion, Since: "0.1.11",
		Header: networkconfig.ForwardFailoverHeader, Diagnostics: "forward_failover_version", GateCode: upgradeRequired,
		Hints: Hints{Gate: "此服务器有配置了备用目标的固定转发，需要支持备用目标探测的 agent；请先升级，或移除这些转发的备用目标"}}

	// Reported in diagnostics only: the controller checks these before it
	// accepts a change, with rules of its own.
	ListenBinding       = &Capability{Name: "listen_binding", Label: "Snell/mieru 独立监听保护", Version: 1, Since: "0.1.5", Diagnostics: "listen_binding_version", State: "listen_binding_version", Executable: "listen_binding"}
	ForwardDNS          = &Capability{Name: "forward_dns", Label: "固定转发域名目标", Version: 1, Since: "0.1.5", Diagnostics: "forward_dns_version", State: "forward_dns_version", Executable: "forward_dns"}
	ForwardPrivate      = &Capability{Name: "forward_private", Label: "固定转发内网目标", Version: 1, Since: "0.1.5", Diagnostics: "forward_private_version", State: "forward_private_version", Executable: "forward_private"}
	ForwardTransport    = &Capability{Name: "forward_transport", Label: "固定转发中转出口", Version: 1, Since: "0.1.5", Diagnostics: "forward_transport_version", State: "forward_transport_version", Executable: "forward_transport"}
	NetworkBilling      = &Capability{Name: "network_billing", Label: "计费接口切换", Version: networkconfig.BillingVersion, Since: "0.1.5", Diagnostics: "network_billing_version", Executable: "network_billing"}
	NetworkProxyInbound = &Capability{Name: "network_proxy_inbound", Label: "代理节点绑定中转出口", Version: 1, Since: "0.1.7", Diagnostics: "network_proxy_inbound_version"}
	NetworkTransport    = &Capability{Name: "network_transport", Label: "本机中转授权", Version: 1, Since: "0.1.5", Diagnostics: "network_transport_version"}
	// Observation only: an agent without it reports nothing and is never
	// refused a desired state because of it.
	ForwardProbe = &Capability{Name: "forward_probe", Label: "转发连通性探测", Version: 1, Since: "0.1.11", Diagnostics: "forward_probe_version"}
)

var registry = []*Capability{
	TLSTransport, Xray, Mita, NetworkBinding, ResolveStrategy, IPv6Ingress, NetworkIngress, NetworkEgress, NetworkWireGuard, NetworkSSH, NetworkForward, ForwardUDP, ForwardNftables, ForwardLimit, ForwardFailover,
	ListenBinding, ForwardDNS, ForwardPrivate, ForwardTransport, NetworkBilling, NetworkProxyInbound, NetworkTransport, ForwardProbe,
}

// All returns every capability in registry order.
func All() []*Capability { return append([]*Capability(nil), registry...) }

// Gated returns the capabilities enforced on desired-state delivery, in the
// order the controller evaluates them.
func Gated() []*Capability {
	var out []*Capability
	for _, c := range registry {
		if c.Header != "" {
			out = append(out, c)
		}
	}
	return out
}

// Lookup returns the capability with the given name, or nil.
func Lookup(name string) *Capability {
	for _, c := range registry {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// On reports whether an agent built from this tree implements the capability
// on the given platform. Every capability needs Linux.
func (c *Capability) On(p Platform) bool {
	return p.GOOS == "linux" && (c.Available == nil || c.Available(p))
}

// HeaderValue is the header value an implementing agent sends for version.
func HeaderValue(version int) string { return strconv.Itoa(version) }

// SetRequestHeaders declares on an agent request every capability the
// platform implements and the route carries.
func SetRequestHeaders(h http.Header, route Route, p Platform) {
	for _, c := range registry {
		if c.Header == "" || !c.On(p) || route != RouteDesired && !(route == RouteApplyReport && c.ApplyReport) {
			continue
		}
		h.Set(c.Header, HeaderValue(c.Version))
	}
}

// FillDiagnostics sets in a *agentproto.Diagnostics the version of every
// capability the platform implements.
func FillDiagnostics(diagnostics any, p Platform) {
	for _, c := range registry {
		if c.Diagnostics == "" || !c.On(p) {
			continue
		}
		*mustField(diagnostics, c.Diagnostics) = c.Version
	}
}
