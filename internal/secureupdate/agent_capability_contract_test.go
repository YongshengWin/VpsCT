package secureupdate

import (
	"os"
	"path/filepath"
	"testing"

	"ctlvps/internal/networkconfig"
)

// Refusals of the updater's downgrade preflight, as literals: the persisted
// state field names are written by every released agent and the wording is
// shown to operators.
func TestAgentCompatibilityRefusalsKeepContract(t *testing.T) {
	full := func() networkconfig.ExecutableCapabilities {
		c := networkconfig.CurrentCapabilities()
		c.TLSTransport, c.Xray, c.Mita = 1, 1, 1
		return c
	}
	const network = "候选 agent 不支持本机已启用的网络或计量协议，拒绝降级；原程序保持不变"
	const feature = "候选 agent 不支持已启用的监听或固定转发能力，拒绝降级"
	state := filepath.Join(t.TempDir(), "state.json")
	for _, tc := range []struct {
		name, state string
		lose        func(*networkconfig.ExecutableCapabilities)
		refusal     string
	}{
		{"tls", `{"tls_transport_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.TLSTransport = 0 }, "候选 agent 不支持本机普通 TLS 传输，拒绝降级"},
		{"xray", `{"xray_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.Xray = 0 }, "候选 agent 不支持本机 Xray 入口与计量，拒绝降级"},
		{"resolve", `{"resolve_strategy_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ResolveStrategy = 0 }, "候选 agent 不支持本机已启用的 IPv6 优先解析，拒绝降级"},
		{"resolve newer", `{"resolve_strategy_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ResolveStrategy = 2 }, "候选 agent 不支持本机已启用的 IPv6 优先解析，拒绝降级"},
		{"udp", `{"forward_udp_version":2}`, func(c *networkconfig.ExecutableCapabilities) { c.ForwardUDPIsolation = 0 }, "候选 agent 不支持本机 UDP 会话管理，拒绝降级"},
		{"openrc mieru", `{"openrc_mieru_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.OpenRCMieru = 0 }, "候选 agent 不支持本机 OpenRC mieru 计量，拒绝降级"},
		{"openrc", `{"openrc_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.OpenRC = 0 }, "候选 agent 不支持本机 OpenRC 服务管理，拒绝降级；原程序保持不变"},
		{"nat", `{"nat_version":2}`, func(c *networkconfig.ExecutableCapabilities) { c.NAT = 1 }, "候选 agent 不支持已启用的 NAT 端口适配，拒绝降级"},
		{"listen", `{"listen_binding_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ListenBinding = 0 }, "候选 agent 不支持本机已启用的指定监听地址，拒绝降级"},
		{"forward dns", `{"forward_dns_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ForwardDNS = 0 }, "候选 agent 不支持本机已启用的固定转发域名目标，拒绝降级"},
		{"forward private", `{"forward_private_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ForwardPrivate = 0 }, "候选 agent 不支持本机已启用的固定转发内网目标，拒绝降级"},
		{"forward transport", `{"forward_transport_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ForwardTransport = 0 }, "候选 agent 不支持本机已启用的固定转发业务出口，拒绝降级"},
		{"schema", `{"network_binding_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.Schema = 2 }, "候选 agent 的能力声明格式与本机不兼容，拒绝降级；原程序保持不变"},
		{"ipv6", `{"ipv6_ingress_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.IPv6Ingress = 0 }, "候选 agent 不支持本机已启用的IPv6 入口，拒绝降级；原程序保持不变"},
		{"mita", `{"mita_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.Mita = 0 }, "候选 agent 不支持本机已启用的mieru 节点，拒绝降级；原程序保持不变"},
		{"wireguard", `{"network_wireguard_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkWireGuard = 0 }, "候选 agent 不支持本机已启用的WireGuard 出口，拒绝降级；原程序保持不变"},
		{"ssh", `{"network_ssh_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkSSH = 0 }, "候选 agent 不支持本机已启用的SSH 出口，拒绝降级；原程序保持不变"},
		{"binding", `{"network_binding_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkBinding = 0 }, "候选 agent 不支持本机已启用的网络绑定，拒绝降级；原程序保持不变"},
		{"binding by revision", `{"network_desired_revision":3}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkBinding = 0 }, "候选 agent 不支持本机已启用的网络绑定，拒绝降级；原程序保持不变"},
		{"binding by ipv6", `{"ipv6_ingress_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkBinding = 0 }, "候选 agent 不支持本机已启用的网络绑定，拒绝降级；原程序保持不变"},
		{"egress", `{"network_egress_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkEgress = 0 }, "候选 agent 不支持本机已启用的业务出口，拒绝降级；原程序保持不变"},
		{"egress by ssh", `{"network_ssh_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkEgress = 0 }, "候选 agent 不支持本机已启用的业务出口，拒绝降级；原程序保持不变"},
		{"forward", `{"network_forward_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkForward = 0 }, "候选 agent 不支持本机已启用的固定转发，拒绝降级；原程序保持不变"},
		{"forward by udp", `{"forward_udp_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkForward = 0 }, "候选 agent 不支持本机已启用的固定转发，拒绝降级；原程序保持不变"},
		{"billing", `{"network_billing_policy":{}}`, func(c *networkconfig.ExecutableCapabilities) { c.NetworkBilling = 0 }, "候选 agent 不支持本机已启用的流量计量策略，拒绝降级；原程序保持不变"},
		// First refusal when several capabilities are lost at once.
		{"order tls first", `{"tls_transport_version":1,"xray_version":1,"openrc_version":1,"resolve_strategy_version":1,"nat_version":2}`, func(c *networkconfig.ExecutableCapabilities) {
			c.TLSTransport, c.Xray, c.OpenRC, c.ResolveStrategy, c.NAT = 0, 0, 0, 0, 0
		}, "候选 agent 不支持本机普通 TLS 传输，拒绝降级"},
		{"order openrc before resolve", `{"openrc_version":1,"resolve_strategy_version":1,"nat_version":2}`, func(c *networkconfig.ExecutableCapabilities) { c.OpenRC, c.ResolveStrategy, c.NAT = 0, 0, 0 }, "候选 agent 不支持本机 OpenRC 服务管理，拒绝降级；原程序保持不变"},
		{"order resolve before nat", `{"resolve_strategy_version":1,"nat_version":2,"network_binding_version":1}`, func(c *networkconfig.ExecutableCapabilities) { c.ResolveStrategy, c.NAT, c.NetworkBinding = 0, 0, 0 }, "候选 agent 不支持本机已启用的 IPv6 优先解析，拒绝降级"},
	} {
		if err := os.WriteFile(state, []byte(tc.state), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := readAgentRequirements(state)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if err = r.check(full()); err != nil {
			t.Fatalf("%s: current executable refused: %v", tc.name, err)
		}
		c := full()
		tc.lose(&c)
		if err = r.check(c); err == nil || err.Error() != tc.refusal {
			t.Fatalf("%s: refusal changed: %v", tc.name, err)
		}
	}

	// Persisted values a current agent never writes are rejected before any
	// candidate is executed.
	for _, tc := range []struct{ state, refusal string }{
		{`{"mita_version":-1}`, "agent 本地兼容状态无效"},
		{`{"network_binding_version":`, "agent 本地兼容状态无效"},
		{`{"tls_transport_version":2}`, "agent 普通 TLS 传输能力状态无效"},
		{`{"xray_version":2}`, "agent Xray 能力状态无效"},
		{`{"listen_binding_version":-1}`, "agent 网络特性状态无效"},
		{`{"nat_version":3}`, "agent NAT 特性状态无效"},
		{`{"ipv6_ingress_version":2}`, "agent 仅 IPv6 接入状态无效"},
		{`{"resolve_strategy_version":2}`, "agent 解析优先级状态无效"},
		{`{"resolve_strategy_version":-1}`, "agent 解析优先级状态无效"},
		{`{"openrc_version":2}`, "agent OpenRC 特性状态无效"},
		{`{"forward_udp_version":3}`, "agent UDP 会话管理状态无效"},
		{`{"ipv6_ingress_version":2,"resolve_strategy_version":2,"openrc_version":2}`, "agent 仅 IPv6 接入状态无效"},
		{`{"resolve_strategy_version":2,"openrc_version":2}`, "agent 解析优先级状态无效"},
	} {
		if err := os.WriteFile(state, []byte(tc.state), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readAgentRequirements(state); err == nil || err.Error() != tc.refusal {
			t.Fatalf("%s: validation changed: %v", tc.state, err)
		}
	}

	// States which need no capability declaration from the candidate at all.
	for _, plain := range []string{`{}`, `{"server_url":"fixture"}`, `{"openrc_mieru_version":1}`, `{"network_ssh_version":0}`} {
		if err := os.WriteFile(state, []byte(plain), 0600); err != nil {
			t.Fatal(err)
		}
		if err := CheckAgentCompatibility(t.Context(), filepath.Join(t.TempDir(), "absent"), state); err != nil {
			t.Fatalf("%s: candidate was inspected: %v", plain, err)
		}
	}
	for _, needed := range []string{`{"resolve_strategy_version":1}`, `{"tls_transport_version":1}`, `{"xray_version":1}`, `{"openrc_version":1}`, `{"nat_version":1}`, `{"mita_version":1}`, `{"network_binding_version":1}`, `{"network_egress_version":1}`, `{"network_forward_version":1}`, `{"forward_udp_version":1}`, `{"network_billing_pending":{}}`, `{"network_ssh_version":1}`, `{"ipv6_ingress_version":1}`} {
		if err := os.WriteFile(state, []byte(needed), 0600); err != nil {
			t.Fatal(err)
		}
		if err := CheckAgentCompatibility(t.Context(), filepath.Join(t.TempDir(), "absent"), state); err == nil || err.Error() != "候选 agent 缺少网络兼容能力声明，原程序未更换" {
			t.Fatalf("%s: candidate was not inspected: %v", needed, err)
		}
	}
}

// A host that ever ran a mieru node persists mita_version. The executable's
// own declaration, without test overrides, must satisfy it or every update
// is refused.
func TestCurrentExecutableSatisfiesMitaRequirement(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(state, []byte(`{"mita_version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := readAgentRequirements(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.check(networkconfig.CurrentCapabilities()); err != nil {
		t.Fatal("current executable refused:", err)
	}
}
