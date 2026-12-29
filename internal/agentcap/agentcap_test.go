package agentcap_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ctlvps/internal/agent"
	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

var (
	linuxAMD64 = agentcap.Platform{GOOS: "linux", GOARCH: "amd64", Xray: true}
	alpineAMD4 = agentcap.Platform{GOOS: "linux", GOARCH: "amd64"}
	linuxARM64 = agentcap.Platform{GOOS: "linux", GOARCH: "arm64"}
	darwin     = agentcap.Platform{GOOS: "darwin", GOARCH: "arm64"}
)

// The wire identity of every capability, repeated as literals: a released
// agent or controller already speaks these names.
func TestDeclarationsKeepWireContract(t *testing.T) {
	type identity struct {
		version                                   int
		header, diagnostics, state, executable    string
		code                                      string
		floor, volatile, applyReport, conditional bool
	}
	want := map[string]identity{
		"tls_transport":         {1, "X-Ctlvps-TLS-Transport-Version", "tls_transport_version", "tls_transport_version", "tls_transport", "agent_upgrade_required", true, false, true, true},
		"xray":                  {1, "X-Ctlvps-Xray-Version", "xray_version", "xray_version", "xray", "agent_upgrade_required", true, false, false, true},
		"mita":                  {1, "X-Ctlvps-Mita-Version", "mita_version", "mita_version", "mita", "mita_version", true, false, false, false},
		"network_binding":       {1, "X-Ctlvps-Network-Binding-Version", "network_binding_version", "network_binding_version", "network_binding", "agent_upgrade_required", true, false, false, false},
		"resolve_strategy":      {1, "X-Ctlvps-Resolve-Strategy-Version", "resolve_strategy_version", "resolve_strategy_version", "resolve_strategy", "agent_upgrade_required", false, true, false, false},
		"ipv6_ingress":          {1, "X-Ctlvps-IPv6-Ingress-Version", "ipv6_ingress_version", "ipv6_ingress_version", "ipv6_ingress", "agent_upgrade_required", false, false, false, false},
		"network_ingress":       {1, "X-Ctlvps-Network-Ingress-Version", "", "network_ingress_version", "network_ingress", "agent_upgrade_required", false, false, false, false},
		"network_egress":        {1, "X-Ctlvps-Network-Egress-Version", "network_egress_version", "network_egress_version", "network_egress", "agent_upgrade_required", true, false, false, false},
		"network_wireguard":     {1, "X-Ctlvps-Network-WireGuard-Version", "network_wireguard_version", "network_wireguard_version", "network_wireguard", "agent_upgrade_required", true, false, false, false},
		"network_ssh":           {1, "X-Ctlvps-Network-SSH-Version", "network_ssh_version", "network_ssh_version", "network_ssh", "agent_upgrade_required", true, false, false, false},
		"network_forward":       {1, "X-Ctlvps-Network-Forward-Version", "network_forward_version", "network_forward_version", "network_forward", "agent_upgrade_required", true, false, false, false},
		"forward_udp":           {2, "X-Ctlvps-Forward-UDP-Version", "forward_udp_version", "forward_udp_version", "", "agent_upgrade_required", false, false, false, false},
		"forward_nftables":      {1, "X-Ctlvps-Forward-Nftables-Version", "forward_nftables_version", "forward_nftables_version", "forward_nftables", "agent_upgrade_required", false, false, false, false},
		"forward_limit":         {1, "X-Ctlvps-Forward-Limit-Version", "forward_limit_version", "forward_limit_version", "forward_limit", "agent_upgrade_required", false, true, false, false},
		"forward_failover":      {1, "X-Ctlvps-Forward-Failover-Version", "forward_failover_version", "", "", "agent_upgrade_required", false, false, false, false},
		"listen_binding":        {1, "", "listen_binding_version", "listen_binding_version", "listen_binding", "", false, false, false, false},
		"forward_dns":           {1, "", "forward_dns_version", "forward_dns_version", "forward_dns", "", false, false, false, false},
		"forward_private":       {1, "", "forward_private_version", "forward_private_version", "forward_private", "", false, false, false, false},
		"forward_transport":     {1, "", "forward_transport_version", "forward_transport_version", "forward_transport", "", false, false, false, false},
		"forward_probe":         {1, "", "forward_probe_version", "", "", "", false, false, false, false},
		"network_billing":       {1, "", "network_billing_version", "", "network_billing", "", false, false, false, false},
		"network_proxy_inbound": {1, "", "network_proxy_inbound_version", "", "", "", false, false, false, false},
		"network_transport":     {1, "", "network_transport_version", "", "", "", false, false, false, false},
	}
	got := map[string]identity{}
	for _, c := range agentcap.All() {
		if _, dup := got[c.Name]; dup || agentcap.Lookup(c.Name) != c {
			t.Fatal("ambiguous capability name", c.Name)
		}
		got[c.Name] = identity{c.Version, c.Header, c.Diagnostics, c.State, c.Executable, c.GateCode, c.Floor, c.Volatile, c.ApplyReport, c.Available != nil}
		if c.Label == "" || c.Since == "" || (c.Header != "") != (c.Hints.Gate != "") || (c.Header != "") != (c.GateCode != "") {
			t.Fatal("incomplete declaration", c.Name)
		}
		if c.Volatile && (c.State == "" || c.Hints.Persisted == "" || c.Floor) {
			t.Fatal("volatile capability needs a state field and wording, and no controller floor", c.Name)
		}
		if c.Hints.Downgrade != "" && (c.State == "" || c.Executable == "" || c.Hints.State == "") {
			t.Fatal("updater-checked capability is incomplete", c.Name)
		}
		if c.Hints.Save != "" && c.Diagnostics == "" {
			t.Fatal("save pre-check needs a reported version", c.Name)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("declarations changed:\n got %v\nwant %v", got, want)
	}
	if agentcap.Lookup("unknown") != nil {
		t.Fatal("unknown name resolved")
	}
	var gated []string
	for _, c := range agentcap.Gated() {
		gated = append(gated, c.Name)
	}
	if strings.Join(gated, " ") != "tls_transport xray mita network_binding resolve_strategy ipv6_ingress network_ingress network_egress network_wireguard network_ssh network_forward forward_udp forward_nftables forward_limit forward_failover" {
		t.Fatal("gate order changed:", gated)
	}
	// Versions other packages spell with their own constants.
	for c, version := range map[*agentcap.Capability]int{
		agentcap.TLSTransport: agentproto.TLSTransportVersion, agentcap.Xray: agentproto.XrayVersion, agentcap.NetworkBinding: agentproto.NetworkBindingVersion,
		agentcap.NetworkIngress: agentproto.NetworkIngressVersion, agentcap.NetworkEgress: agentproto.NetworkEgressVersion, agentcap.NetworkWireGuard: agentproto.NetworkWireGuardVersion,
		agentcap.NetworkSSH: agentproto.NetworkSSHVersion, agentcap.NetworkForward: agentproto.NetworkForwardVersion, agentcap.NetworkBilling: agentproto.NetworkBillingVersion,
		agentcap.NetworkProxyInbound: agentproto.NetworkProxyInboundVersion, agentcap.ForwardProbe: agentproto.ForwardProbeVersion, agentcap.NetworkTransport: agentproto.NetworkTransportVersion,
	} {
		if c.Version != version {
			t.Fatal("version differs from its protocol constant", c.Name)
		}
	}
}

// The typed structs own the fields the registry addresses by JSON name.
func TestDeclarationsMatchTheStructsCarryingThem(t *testing.T) {
	tagged := func(record any, name string) bool {
		rt := reflect.TypeOf(record)
		for i := 0; i < rt.NumField(); i++ {
			if rt.Field(i).Tag.Get("json") == name {
				return rt.Field(i).Type.Kind() == reflect.Int
			}
		}
		return false
	}
	current := networkconfig.CurrentCapabilities()
	for _, c := range agentcap.All() {
		if c.Diagnostics != "" && (!tagged(agentproto.Diagnostics{}, c.Diagnostics+",omitempty") || agentcap.Field(&agentproto.Diagnostics{}, c.Diagnostics) == nil) {
			t.Fatal("no omitempty diagnostics field for", c.Name)
		}
		if c.State != "" && (!tagged(agent.State{}, c.State+",omitempty") || agentcap.Field(&agent.State{}, c.State) == nil) {
			t.Fatal("no omitempty agent state field for", c.Name)
		}
		if c.Executable == "" {
			continue
		}
		declared := agentcap.Field(&current, c.Executable)
		if declared == nil {
			t.Fatal("no executable capability field for", c.Name)
		}
		// Platform-dependent capabilities are added by the `capabilities`
		// command.
		if conditional := c.Available != nil; *declared != c.Version && !(conditional && *declared == 0) {
			t.Fatal("executable declares another version of", c.Name)
		}
	}
	if agentcap.Field(agentproto.Diagnostics{}, "xray_version") != nil || agentcap.Field(&agentproto.Diagnostics{}, "nat") != nil || agentcap.Field(nil, "xray_version") != nil || agentcap.Field(&agentproto.Diagnostics{}, "") != nil {
		t.Fatal("field lookup accepted a non-pointer, a non-integer or an empty name")
	}
}

func TestRequestHeadersByRouteAndPlatform(t *testing.T) {
	desired := map[string]string{
		"X-Ctlvps-Tls-Transport-Version": "1", "X-Ctlvps-Xray-Version": "1", "X-Ctlvps-Mita-Version": "1", "X-Ctlvps-Network-Binding-Version": "1",
		"X-Ctlvps-Resolve-Strategy-Version": "1", "X-Ctlvps-Ipv6-Ingress-Version": "1", "X-Ctlvps-Network-Ingress-Version": "1", "X-Ctlvps-Network-Egress-Version": "1",
		"X-Ctlvps-Network-Wireguard-Version": "1", "X-Ctlvps-Network-Ssh-Version": "1", "X-Ctlvps-Network-Forward-Version": "1", "X-Ctlvps-Forward-Udp-Version": "2",
		"X-Ctlvps-Forward-Nftables-Version": "1", "X-Ctlvps-Forward-Limit-Version": "1", "X-Ctlvps-Forward-Failover-Version": "1",
	}
	without := func(names ...string) map[string]string {
		out := map[string]string{}
		for k, v := range desired {
			out[k] = v
		}
		for _, name := range names {
			delete(out, name)
		}
		return out
	}
	for _, tc := range []struct {
		name     string
		route    agentcap.Route
		platform agentcap.Platform
		want     map[string]string
	}{
		{"desired linux/amd64", agentcap.RouteDesired, linuxAMD64, desired},
		{"desired alpine", agentcap.RouteDesired, alpineAMD4, without("X-Ctlvps-Xray-Version")},
		{"desired linux/arm64", agentcap.RouteDesired, linuxARM64, without("X-Ctlvps-Xray-Version", "X-Ctlvps-Tls-Transport-Version")},
		{"desired darwin", agentcap.RouteDesired, darwin, map[string]string{}},
		{"receipt linux/amd64", agentcap.RouteApplyReport, linuxAMD64, map[string]string{"X-Ctlvps-Tls-Transport-Version": "1"}},
		{"receipt linux/arm64", agentcap.RouteApplyReport, linuxARM64, map[string]string{}},
		{"receipt darwin", agentcap.RouteApplyReport, darwin, map[string]string{}},
		{"other route", 0, linuxAMD64, map[string]string{}},
	} {
		h := http.Header{}
		agentcap.SetRequestHeaders(h, tc.route, tc.platform)
		got := map[string]string{}
		for name, values := range h {
			got[name] = strings.Join(values, ",")
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s:\n got %v\nwant %v", tc.name, got, tc.want)
		}
	}
}

func TestDiagnosticsByPlatform(t *testing.T) {
	versions := func(p agentcap.Platform) string {
		var d agentproto.Diagnostics
		agentcap.FillDiagnostics(&d, p)
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const tail = `,"cores":null,"clock_skew_ms":0,"bbr":false,"congestion_ctl":"","ipv6_reachable":false,"ipv4_reachable":false,"oom_events":0,"nftables":false,"systemd":false,"time_sync":false,"connlog_lag":0}`
	for _, tc := range []struct {
		platform agentcap.Platform
		want     string
	}{
		{linuxAMD64, `{"network_proxy_inbound_version":1,"forward_udp_version":2,"forward_nftables_version":1,"forward_limit_version":1,"network_transport_version":1,"network_ssh_version":1,"network_wireguard_version":1,"tls_transport_version":1,"xray_version":1,"mita_version":1,"network_egress_version":1,"network_forward_version":1,"ipv6_ingress_version":1,"resolve_strategy_version":1,"network_binding_version":1,"forward_dns_version":1,"forward_private_version":1,"forward_transport_version":1,"forward_probe_version":1,"forward_failover_version":1,"listen_binding_version":1,"network_billing_version":1`},
		{alpineAMD4, `{"network_proxy_inbound_version":1,"forward_udp_version":2,"forward_nftables_version":1,"forward_limit_version":1,"network_transport_version":1,"network_ssh_version":1,"network_wireguard_version":1,"tls_transport_version":1,"mita_version":1,"network_egress_version":1,"network_forward_version":1,"ipv6_ingress_version":1,"resolve_strategy_version":1,"network_binding_version":1,"forward_dns_version":1,"forward_private_version":1,"forward_transport_version":1,"forward_probe_version":1,"forward_failover_version":1,"listen_binding_version":1,"network_billing_version":1`},
		{linuxARM64, `{"network_proxy_inbound_version":1,"forward_udp_version":2,"forward_nftables_version":1,"forward_limit_version":1,"network_transport_version":1,"network_ssh_version":1,"network_wireguard_version":1,"mita_version":1,"network_egress_version":1,"network_forward_version":1,"ipv6_ingress_version":1,"resolve_strategy_version":1,"network_binding_version":1,"forward_dns_version":1,"forward_private_version":1,"forward_transport_version":1,"forward_probe_version":1,"forward_failover_version":1,"listen_binding_version":1,"network_billing_version":1`},
		{darwin, `{`},
	} {
		got := versions(tc.platform)
		want := tc.want + tail
		if tc.want == "{" {
			want = "{" + tail[1:]
		}
		if got != want {
			t.Fatalf("%v:\n got %s\nwant %s", tc.platform, got, want)
		}
	}
	d := agentproto.Diagnostics{XrayVersion: 3}
	if agentcap.Reported(&d, agentcap.Xray) != 3 || agentcap.Reported(&d, agentcap.Mita) != 0 || agentcap.Reported(&d, agentcap.NetworkIngress) != 0 {
		t.Fatal("reported version lookup")
	}
}

func names(r agentcap.Requirements) string {
	var out []string
	for _, need := range r {
		out = append(out, need.Capability.Name+"="+agentcap.HeaderValue(need.Version))
	}
	return strings.Join(out, " ")
}

func TestRequiredFromDesiredStateAndFloors(t *testing.T) {
	network := func(spec agentproto.NodeNetworkSpec) *agentproto.DesiredState {
		return &agentproto.DesiredState{Nodes: []agentproto.NodeSpec{{Network: &spec}}}
	}
	for _, tc := range []struct {
		name   string
		ds     *agentproto.DesiredState
		floors map[string]int
		want   string
	}{
		{"empty", &agentproto.DesiredState{}, nil, ""},
		{"nothing at all", nil, nil, ""},
		{"declared", &agentproto.DesiredState{TLSTransportVersion: 1, XrayVersion: 1, MitaVersion: 1, NetworkBindingVersion: 1, IPv6IngressVersion: 1, NetworkIngressVersion: 1, NetworkEgressVersion: 1, NetworkWireGuardVersion: 1, NetworkSSHVersion: 1, NetworkForwardVersion: 1, ForwardUDPVersion: 2, ForwardNftablesVersion: 1, ResolveStrategy: "ipv6_only"}, nil,
			"tls_transport=1 xray=1 mita=1 network_binding=1 resolve_strategy=1 ipv6_ingress=1 network_ingress=1 network_egress=1 network_wireguard=1 network_ssh=1 network_forward=1 forward_udp=2 forward_nftables=1"},
		{"bound node", network(agentproto.NodeNetworkSpec{}), nil, "network_binding=1"},
		{"socks node", network(agentproto.NodeNetworkSpec{SOCKS5: &agentproto.SOCKS5Egress{}}), nil, "network_binding=1 network_egress=1"},
		{"wireguard node", network(agentproto.NodeNetworkSpec{WireGuard: &agentproto.WireGuardEgress{}}), nil, "network_binding=1 network_egress=1 network_wireguard=1"},
		{"ssh node", network(agentproto.NodeNetworkSpec{SSH: &agentproto.SSHEgress{}}), nil, "network_binding=1 network_egress=1 network_ssh=1"},
		{"unbound node", &agentproto.DesiredState{Nodes: []agentproto.NodeSpec{{Core: "mieru"}}}, nil, ""},
		{"forward", &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{{ForwardID: 1}}}, nil, "network_binding=1 network_forward=1"},
		{"forward declared", &agentproto.DesiredState{NetworkForwardVersion: 1}, nil, "network_binding=1 network_forward=1"},
		{"old udp declaration", &agentproto.DesiredState{ForwardUDPVersion: 1}, nil, "forward_udp=2"},
		{"kernel forward", &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Engine: "nftables"}}}, nil, "network_binding=1 network_forward=1 forward_nftables=1"},
		{"limited forward", &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Limit: &networkconfig.ForwardLimit{DownBytesPerSecond: 1 << 20}}}}, nil, "network_binding=1 network_forward=1 forward_limit=1"},
		{"forward with a standby", &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Standby: &agentproto.ForwardStandby{Host: "203.0.113.9", Port: 443}}}}, nil, "network_binding=1 network_forward=1 forward_failover=1"},
		{"node strategy", &agentproto.DesiredState{Nodes: []agentproto.NodeSpec{{ResolveStrategy: "prefer_ipv6"}}}, nil, "resolve_strategy=1"},
		{"floors", nil, map[string]int{"tls_transport": 1, "xray": 1, "mita": 1, "network_binding": 1, "network_egress": 1, "network_wireguard": 1, "network_ssh": 1},
			"tls_transport=1 xray=1 mita=1 network_binding=1 network_egress=1 network_wireguard=1 network_ssh=1"},
		{"forward floor implies binding", &agentproto.DesiredState{}, map[string]int{"network_forward": 1}, "network_binding=1 network_forward=1"},
		// Only capabilities declared with a controller floor honour one.
		{"no floor kept", &agentproto.DesiredState{}, map[string]int{"resolve_strategy": 1, "ipv6_ingress": 1, "network_ingress": 1, "forward_udp": 2, "forward_nftables": 1, "listen_binding": 1, "unknown": 1}, ""},
		{"negative declaration", &agentproto.DesiredState{NetworkBindingVersion: -1, IPv6IngressVersion: -1}, nil, ""},
	} {
		var d agentcap.Desired
		if tc.ds != nil {
			d = tc.ds
		}
		required := agentcap.Required(d, tc.floors)
		if got := names(required); got != tc.want {
			t.Fatalf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
		if required.Version(agentcap.NetworkTransport) != 0 || (tc.want == "") != (len(required) == 0) {
			t.Fatal(tc.name, "version lookup")
		}
	}
	// Every gated capability is known to the desired-state predicate.
	all := agentcap.Required(&agentproto.DesiredState{TLSTransportVersion: 1, XrayVersion: 1, MitaVersion: 1, NetworkBindingVersion: 1, IPv6IngressVersion: 1, NetworkIngressVersion: 1, NetworkEgressVersion: 1, NetworkWireGuardVersion: 1, NetworkSSHVersion: 1, NetworkForwardVersion: 1, ForwardUDPVersion: 2, ForwardNftablesVersion: 1, ResolveStrategy: "ipv6_only", Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Limit: &networkconfig.ForwardLimit{UpBytesPerSecond: 1 << 20}}, {ForwardID: 2, Standby: &agentproto.ForwardStandby{Host: "203.0.113.9", Port: 443}}}}, nil)
	for _, c := range agentcap.Gated() {
		if all.Version(c) != c.Version {
			t.Fatal("desired state cannot require", c.Name)
		}
	}
}

func TestLackingBySourceOfAgentDescription(t *testing.T) {
	required := agentcap.Required(&agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Limit: &networkconfig.ForwardLimit{UpBytesPerSecond: 1 << 20}}, {ForwardID: 2, Standby: &agentproto.ForwardStandby{Host: "203.0.113.9", Port: 443}}}, XrayVersion: 1, NetworkBindingVersion: 1, NetworkIngressVersion: 1, ResolveStrategy: "prefer_ipv6", ForwardUDPVersion: 2, ForwardNftablesVersion: 1, NetworkForwardVersion: 1}, nil)
	lacking := func(agent agentcap.Supported) string {
		var out []string
		for _, lack := range required.Lacking(agent) {
			c := agentcap.Lookup(lack.Name)
			if c == nil || lack.Label != c.Label || lack.Hint != c.Hints.Gate || lack.Code != c.GateCode || lack.Since != c.Since || lack.Required != required.Version(c) || lack.Supported == lack.Required {
				t.Fatalf("inconsistent lack %+v", lack)
			}
			out = append(out, lack.Name)
		}
		return strings.Join(out, " ")
	}

	h := http.Header{}
	if got := lacking(agentcap.SupportedByHeaders(h)); got != "xray network_binding resolve_strategy network_ingress network_forward forward_udp forward_nftables forward_limit forward_failover" {
		t.Fatal("undeclared agent:", got)
	}
	agentcap.SetRequestHeaders(h, agentcap.RouteDesired, linuxAMD64)
	if got := lacking(agentcap.SupportedByHeaders(h)); got != "" {
		t.Fatal("current agent:", got)
	}
	// Only the canonical value of exactly the required version is accepted.
	for _, value := range []string{"0", "1", "3", "02", "+2", "2.0", "two", "-2"} {
		h.Set("X-Ctlvps-Forward-UDP-Version", value)
		if got := lacking(agentcap.SupportedByHeaders(h)); got != "forward_udp" {
			t.Fatalf("header %q: %s", value, got)
		}
	}
	if _, known := agentcap.SupportedByHeaders(h)(agentcap.ListenBinding); known {
		t.Fatal("a header-less capability was read from headers")
	}

	// Diagnostics never report the ingress policy version, so it stays unknown.
	var d agentproto.Diagnostics
	if got := lacking(agentcap.SupportedByDiagnostics(&d)); got != "xray network_binding resolve_strategy network_forward forward_udp forward_nftables forward_limit forward_failover" {
		t.Fatal("silent agent:", got)
	}
	agentcap.FillDiagnostics(&d, alpineAMD4)
	if got := lacking(agentcap.SupportedByDiagnostics(&d)); got != "xray" {
		t.Fatal("alpine agent:", got)
	}

	for version, want := range map[string]string{
		"v0.1.4":      "xray network_binding resolve_strategy network_ingress network_forward forward_udp forward_nftables forward_limit forward_failover",
		"0.1.5":       "xray resolve_strategy network_ingress forward_udp forward_nftables forward_limit forward_failover",
		"0.1.7":       "xray resolve_strategy network_ingress forward_nftables forward_limit forward_failover",
		"v0.1.8":      "xray resolve_strategy forward_nftables forward_limit forward_failover",
		"0.1.9-rc.1":  "xray resolve_strategy forward_nftables forward_limit forward_failover",
		"0.1.9":       "resolve_strategy forward_nftables forward_limit forward_failover",
		"v0.1.10":     "resolve_strategy forward_nftables forward_limit forward_failover",
		"0.1.10-pre":  "resolve_strategy forward_nftables forward_limit forward_failover",
		"0.1.11-pre":  "resolve_strategy forward_nftables forward_limit forward_failover",
		"0.1.11":      "",
		"v0.2.0+meta": "",
		"1.0.0":       "",
	} {
		agent, ok := agentcap.SupportedByRelease(version)
		if !ok {
			t.Fatal("unordered release", version)
		}
		if got := lacking(agent); got != want {
			t.Fatalf("release %s:\n got %s\nwant %s", version, got, want)
		}
	}
	for _, version := range []string{"", "dev", "test", "0.1", "0.1.x", "0.01.1", "v0.1.2.3"} {
		if _, ok := agentcap.SupportedByRelease(version); ok {
			t.Fatal("ordered an unknown build", version)
		}
	}
}
