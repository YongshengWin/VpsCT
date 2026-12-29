package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/conntail"
	"ctlvps/internal/core"
	"ctlvps/internal/networkconfig"
)

// What a controller of any released version observes from this agent. The
// names and values are literals on purpose: they are a wire contract.
func TestClientCapabilityHeadersKeepWireContract(t *testing.T) {
	want := map[string]map[string]string{agentproto.PathDesired: {}, agentproto.PathApplyReport: {}, agentproto.PathHeartbeat: {}, agentproto.PathConnlog: {}}
	if runtime.GOOS == "linux" {
		want[agentproto.PathDesired] = map[string]string{
			"X-Ctlvps-Ipv6-Ingress-Version":      "1",
			"X-Ctlvps-Resolve-Strategy-Version":  "1",
			"X-Ctlvps-Network-Binding-Version":   "1",
			"X-Ctlvps-Network-Wireguard-Version": "1",
			"X-Ctlvps-Mita-Version":              "1",
			"X-Ctlvps-Network-Ssh-Version":       "1",
			"X-Ctlvps-Network-Egress-Version":    "1",
			"X-Ctlvps-Network-Forward-Version":   "1",
			"X-Ctlvps-Forward-Udp-Version":       "2",
			"X-Ctlvps-Forward-Nftables-Version":  "1",
			"X-Ctlvps-Forward-Limit-Version":     "1",
			"X-Ctlvps-Forward-Failover-Version":  "1",
			"X-Ctlvps-Network-Ingress-Version":   "1",
		}
		if core.XrayPlatform() {
			want[agentproto.PathDesired]["X-Ctlvps-Xray-Version"] = "1"
		}
		if runtime.GOARCH == "amd64" {
			want[agentproto.PathDesired]["X-Ctlvps-Tls-Transport-Version"] = "1"
			want[agentproto.PathApplyReport]["X-Ctlvps-Tls-Transport-Version"] = "1"
		}
	}
	var mu sync.Mutex
	got := map[string]map[string]string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen := map[string]string{}
		for name, values := range r.Header {
			if strings.HasPrefix(name, "X-Ctlvps-") {
				seen[name] = strings.Join(values, ",")
			}
		}
		mu.Lock()
		got[r.URL.Path] = seen
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fixture", "fixture")
	c.HTTP = srv.Client()
	ctx := context.Background()
	if _, err := c.Desired(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Report(ctx, agentproto.ApplyReport{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Heartbeat(ctx, agentproto.Heartbeat{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UploadConnlog(ctx, agentproto.ConnlogBatch{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("capability headers changed:\n got %v\nwant %v", got, want)
	}
}

// Every version an agent reports in its heartbeat diagnostics, by JSON name.
func TestDiagnosticsCapabilityVersionsKeepWireContract(t *testing.T) {
	want := map[string]float64{"security_version": 1}
	if runtime.GOOS == "linux" {
		for name, version := range map[string]float64{
			"network_billing_version":       1,
			"ipv6_ingress_version":          1,
			"resolve_strategy_version":      1,
			"network_binding_version":       1,
			"listen_binding_version":        1,
			"forward_dns_version":           1,
			"forward_private_version":       1,
			"network_egress_version":        1,
			"network_proxy_inbound_version": 1,
			"mita_version":                  1,
			"network_ssh_version":           1,
			"network_wireguard_version":     1,
			"network_forward_version":       1,
			"forward_transport_version":     1,
			"forward_udp_version":           2,
			"forward_nftables_version":      1,
			"forward_limit_version":         1,
			"forward_failover_version":      1,
			"forward_probe_version":         1,
			"network_transport_version":     1,
		} {
			want[name] = version
		}
		if runtime.GOARCH == "amd64" {
			want["tls_transport_version"] = 1
		}
		if core.XrayPlatform() {
			want["xray_version"] = 1
		}
	}
	a := &Agent{StateDir: t.TempDir(), State: &State{ServerURL: "https://example.test", AgentToken: "fixture", ServerID: 1}, lastDiagAt: time.Now(), Tail: conntail.New(filepath.Join(t.TempDir(), "box.log"))}
	raw, err := json.Marshal(a.diagnostics(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for name, value := range fields {
		if strings.HasSuffix(name, "_version") {
			got[name] = value.(float64)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reported versions changed:\n got %v\nwant %v", got, want)
	}
}

// Downgrade floors the agent keeps for the updater, and the refusals it
// answers when a controller stops declaring an enabled capability.
func TestNetworkIntentFloorsKeepContract(t *testing.T) {
	network := func(spec agentproto.NodeNetworkSpec) []agentproto.NodeSpec {
		return []agentproto.NodeSpec{{NodeID: 1, Core: "singbox", Network: &spec}}
	}
	versions := func(s *State) map[string]int {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err = json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for name, value := range fields {
			if strings.HasSuffix(name, "_version") {
				out[name] = int(value.(float64))
			}
		}
		return out
	}
	for _, tc := range []struct {
		name    string
		state   State
		desired agentproto.DesiredState
		refusal string
		saved   bool
		want    map[string]int
	}{
		{name: "plain", desired: agentproto.DesiredState{}, want: map[string]int{}},
		{name: "binding floor", state: State{NetworkBindingVersion: 1}, refusal: "控制端缺少已启用的网络绑定版本，拒绝回退到旧配置语义"},
		{name: "binding node", desired: agentproto.DesiredState{Nodes: network(agentproto.NodeNetworkSpec{})}, refusal: "控制端缺少已启用的网络绑定版本，拒绝回退到旧配置语义"},
		{name: "binding forward", desired: agentproto.DesiredState{NetworkForwardVersion: 1, Forwards: []agentproto.ForwardSpec{{ForwardID: 1}}}, refusal: "控制端缺少已启用的网络绑定版本，拒绝回退到旧配置语义"},
		{name: "egress floor", state: State{NetworkEgressVersion: 1}, refusal: "控制端缺少已启用的中转出口版本，拒绝回退到直连配置语义"},
		{name: "egress node", desired: agentproto.DesiredState{NetworkBindingVersion: 1, Nodes: network(agentproto.NodeNetworkSpec{SOCKS5: &agentproto.SOCKS5Egress{}})}, refusal: "控制端缺少已启用的中转出口版本，拒绝回退到直连配置语义"},
		{name: "wireguard floor", state: State{NetworkWireGuardVersion: 1}, refusal: "控制端缺少已启用的 WireGuard 版本，拒绝回退"},
		{name: "wireguard node", desired: agentproto.DesiredState{NetworkBindingVersion: 1, NetworkEgressVersion: 1, Nodes: network(agentproto.NodeNetworkSpec{WireGuard: &agentproto.WireGuardEgress{}})}, refusal: "控制端缺少已启用的 WireGuard 版本，拒绝回退"},
		{name: "ssh floor", state: State{NetworkSSHVersion: 1}, refusal: "控制端缺少已启用的 SSH 中转版本，拒绝回退"},
		{name: "ssh node", desired: agentproto.DesiredState{NetworkBindingVersion: 1, NetworkEgressVersion: 1, Nodes: network(agentproto.NodeNetworkSpec{SSH: &agentproto.SSHEgress{}})}, refusal: "控制端缺少已启用的 SSH 中转版本，拒绝回退"},
		{name: "forward floor", state: State{NetworkForwardVersion: 1}, refusal: "控制端缺少已启用的固定转发版本，拒绝回退"},
		{name: "forward present", desired: agentproto.DesiredState{NetworkBindingVersion: 1, Forwards: []agentproto.ForwardSpec{{ForwardID: 1}}}, refusal: "控制端缺少已启用的固定转发版本，拒绝回退"},
		{name: "ingress node", desired: agentproto.DesiredState{NetworkBindingVersion: 1, Nodes: network(agentproto.NodeNetworkSpec{Policy: networkconfig.Node{Ingress: &networkconfig.IngressPolicy{}}})}, refusal: "控制端缺少已启用的入口来源策略版本，拒绝回退"},
		{name: "tls floor", state: State{TLSTransportVersion: 1}, refusal: "控制端缺少已启用的 TLS 传输能力，拒绝回退"},
		{name: "xray floor", state: State{XrayVersion: 1}, refusal: "控制端缺少已启用的 Xray 能力，拒绝回退"},
		{name: "mita floor", state: State{MitaVersion: 1}, refusal: "控制端缺少已启用的 mita 能力，拒绝回退"},
		{name: "mita node", desired: agentproto.DesiredState{Nodes: []agentproto.NodeSpec{{NodeID: 1, Core: "mieru"}}}, refusal: "控制端缺少已启用的 mita 能力，拒绝回退"},
		{name: "ipv6 floor", state: State{IPv6IngressVersion: 1}, refusal: "控制端缺少已启用的仅 IPv6 入口版本，拒绝回退"},
		{name: "udp forward without version", desired: agentproto.DesiredState{NetworkBindingVersion: 1, NetworkForwardVersion: 1, Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Config: networkconfig.Forward{Network: "udp", TargetHost: "192.0.2.1"}}}}, refusal: "UDP 固定转发缺少会话管理版本"},

		// The ingress floor is not sticky: it follows the desired nodes.
		{name: "ingress released", state: State{NetworkBindingVersion: 1, NetworkIngressVersion: 1}, desired: agentproto.DesiredState{NetworkBindingVersion: 1}, saved: true,
			want: map[string]int{"network_binding_version": 1}},
		// Neither is the resolve strategy, with or without a network binding.
		{name: "resolve set", desired: agentproto.DesiredState{ResolveStrategy: "prefer_ipv6"}, saved: true, want: map[string]int{"resolve_strategy_version": 1}},
		{name: "resolve node", desired: agentproto.DesiredState{Nodes: []agentproto.NodeSpec{{NodeID: 1, ResolveStrategy: "ipv6_only"}}}, saved: true, want: map[string]int{"resolve_strategy_version": 1}},
		{name: "resolve released", state: State{ResolveStrategyVersion: 1}, saved: true, want: map[string]int{}},
		{name: "resolve unchanged", state: State{ResolveStrategyVersion: 1}, desired: agentproto.DesiredState{ResolveStrategy: "ipv6_only"}, want: map[string]int{"resolve_strategy_version": 1}},
		{name: "resolve with binding", desired: agentproto.DesiredState{NetworkBindingVersion: 1, ResolveStrategy: "prefer_ipv6"}, saved: true,
			want: map[string]int{"network_binding_version": 1, "resolve_strategy_version": 1}},

		{name: "process capabilities", desired: agentproto.DesiredState{TLSTransportVersion: 1, XrayVersion: 1, MitaVersion: 1, Nodes: []agentproto.NodeSpec{{NodeID: 1, Core: "mieru"}}}, saved: true,
			want: map[string]int{"tls_transport_version": 1, "xray_version": 1, "mita_version": 1}},
		{name: "network capabilities", desired: agentproto.DesiredState{NetworkBindingVersion: 1, IPv6IngressVersion: 1, NetworkIngressVersion: 1, NetworkEgressVersion: 1, NetworkSSHVersion: 1, NetworkWireGuardVersion: 1, NetworkForwardVersion: 1, ForwardUDPVersion: 2,
			Nodes:    []agentproto.NodeSpec{{NodeID: 1, Core: "snell", Network: &agentproto.NodeNetworkSpec{Policy: networkconfig.Node{Ingress: &networkconfig.IngressPolicy{}}, SSH: &agentproto.SSHEgress{}, WireGuard: &agentproto.WireGuardEgress{}}}},
			Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Config: networkconfig.Forward{Network: "udp", TargetHost: "relay.example.org"}, SOCKS5: &agentproto.SOCKS5Egress{}}}}, saved: true,
			want: map[string]int{"network_binding_version": 1, "ipv6_ingress_version": 1, "network_ingress_version": 1, "network_egress_version": 1, "network_ssh_version": 1, "network_wireguard_version": 1, "network_forward_version": 1,
				"forward_udp_version": 2, "listen_binding_version": 1, "forward_transport_version": 1, "forward_dns_version": 1}},
		{name: "network floors persist", state: State{NetworkBindingVersion: 1, NetworkEgressVersion: 1, NetworkSSHVersion: 1, NetworkWireGuardVersion: 1, NetworkForwardVersion: 1, TLSTransportVersion: 1, XrayVersion: 1, MitaVersion: 1, IPv6IngressVersion: 1},
			desired: agentproto.DesiredState{NetworkBindingVersion: 1, NetworkEgressVersion: 1, NetworkSSHVersion: 1, NetworkWireGuardVersion: 1, NetworkForwardVersion: 1, TLSTransportVersion: 1, XrayVersion: 1, MitaVersion: 1, IPv6IngressVersion: 1}, saved: true,
			want: map[string]int{"network_binding_version": 1, "network_egress_version": 1, "network_ssh_version": 1, "network_wireguard_version": 1, "network_forward_version": 1, "tls_transport_version": 1, "xray_version": 1, "mita_version": 1, "ipv6_ingress_version": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.state
			st.ServerURL, st.AgentToken, st.ServerID = "https://example.test", "fixture", 1
			a := &Agent{StateDir: t.TempDir(), State: &st}
			ds := tc.desired
			ds.ServerID, ds.Revision = 1, 7
			ds.Hash = agentproto.ContentHash(&ds)
			err := a.rememberNetworkIntent(&ds)
			if tc.refusal != "" {
				if err == nil || err.Error() != tc.refusal {
					t.Fatalf("refusal changed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := versions(a.State); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("floors changed:\n got %v\nwant %v", got, tc.want)
			}
			_, statErr := os.Stat(StatePath(a.StateDir))
			if saved := statErr == nil; saved != tc.saved {
				t.Fatalf("persisted=%v, want %v", saved, tc.saved)
			}
			if tc.saved {
				loaded, err := LoadState(a.StateDir)
				if err != nil {
					t.Fatal(err)
				}
				if got := versions(loaded); !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("persisted floors changed:\n got %v\nwant %v", got, tc.want)
				}
			}
		})
	}
}
