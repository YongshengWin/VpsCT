package core

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
)

func defaultStrategy(t *testing.T, ds *agentproto.DesiredState, nodes []agentproto.NodeSpec) (map[string]any, any) {
	t.Helper()
	ds.Versions = map[string]agentproto.CoreVersion{"sing-box": {Version: "1.12.14"}}
	cfg, err := (&SingBox{}).BuildConfig(ds, nodes)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, cfg["route"].(map[string]any)["default_domain_resolver"].(map[string]any)["strategy"]
}

func TestSingBoxResolverFollowsServerAndNodeStrategy(t *testing.T) {
	node := func(id int64, override string) agentproto.NodeSpec {
		return agentproto.NodeSpec{NodeID: id, Core: "singbox", Protocol: "ss", ListenPort: 21000 + int(id), ResolveStrategy: override, Params: map[string]any{"password": "strategy-fixture", "method": "aes-128-gcm"}}
	}
	for _, tc := range []struct {
		server   string
		ipv4Only bool
		override string
		global   string
		own      any // explicit resolver of the node's outbound, nil when inherited
	}{
		{"", false, "", "prefer_ipv4", nil},
		{networkconfig.PreferIPv6, false, "", "prefer_ipv6", nil},
		{networkconfig.IPv6Only, false, "", "ipv6_only", nil},
		{"", true, "", "ipv4_only", nil},
		{"", false, networkconfig.IPv6Only, "prefer_ipv4", "ipv6_only"},
		{"", false, networkconfig.IPv4Only, "prefer_ipv4", "ipv4_only"},
		{networkconfig.PreferIPv6, false, networkconfig.PreferIPv4, "prefer_ipv6", "prefer_ipv4"},
		// An override equal to the server default needs no extra resolver.
		{networkconfig.PreferIPv6, false, networkconfig.PreferIPv6, "prefer_ipv6", nil},
		// The restriction always wins inside a driver, even though the
		// protocol validator refuses these combinations earlier.
		{networkconfig.PreferIPv6, true, networkconfig.IPv6Only, "ipv4_only", nil},
	} {
		cfg, global := defaultStrategy(t, &agentproto.DesiredState{IPv4Only: tc.ipv4Only, ResolveStrategy: tc.server}, []agentproto.NodeSpec{node(1, tc.override), node(2, "")})
		outbounds := cfg["outbounds"].([]any)
		var own any
		if resolver, ok := outbounds[0].(map[string]any)["domain_resolver"].(map[string]any); ok {
			own = resolver["strategy"]
		}
		_, sibling := outbounds[1].(map[string]any)["domain_resolver"]
		if global != tc.global || own != tc.own || sibling {
			t.Fatalf("server %q ipv4_only=%v override %q: global=%v own=%v sibling=%v", tc.server, tc.ipv4Only, tc.override, global, own, sibling)
		}
	}
}

func TestStrategyOnlyAppliesToUnrestrictedDualPaths(t *testing.T) {
	id := strings.Repeat("1", 32)
	owner := networkconfig.Interface{ID: id, Name: "wan1", Index: 2}
	resolver := networkconfig.Resolver{Transport: "udp", Address: "192.0.2.53", Port: 53}
	compile := func(family string) DirectCompilation {
		t.Helper()
		dns := resolver
		if family == "ipv6" {
			dns.Address = "2001:db8::53"
		}
		c, err := CompileDirect(7, networkconfig.ResolvedDirect{Config: networkconfig.Direct{InterfaceID: id, Family: family, DNS: dns}, Interface: &owner, Owners: []networkconfig.Interface{owner}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	strategies := func(c DirectCompilation) [3]any {
		return [3]any{c.ResolveRule["strategy"], c.Dial["domain_resolver"].(map[string]any)["strategy"], c.Outbound["domain_resolver"].(map[string]any)["strategy"]}
	}
	dual := compile("dual")
	applyDualStrategy(networkconfig.PreferIPv4, dual.ResolveRule, dual.Dial, dual.Outbound)
	applyDualStrategy("unknown", dual.ResolveRule, dual.Dial, dual.Outbound)
	if strategies(dual) != [3]any{"prefer_ipv4", "prefer_ipv4", "prefer_ipv4"} {
		t.Fatal("default changed", strategies(dual))
	}
	for _, strategy := range []string{networkconfig.PreferIPv6, networkconfig.IPv4Only, networkconfig.IPv6Only} {
		dual = compile("dual")
		applyDualStrategy(strategy, dual.ResolveRule, dual.Dial, dual.Outbound, nil)
		// Resolution only: a dual path gains no family reject rule.
		if strategies(dual) != [3]any{strategy, strategy, strategy} || dual.FamilyReject != nil {
			t.Fatalf("dual business path did not follow %s: %v", strategy, strategies(dual))
		}
		for family, want := range map[string]string{"ipv4": "ipv4_only", "ipv6": "ipv6_only"} {
			explicit := compile(family)
			applyDualStrategy(strategy, explicit.ResolveRule, explicit.Dial, explicit.Outbound)
			if strategies(explicit) != [3]any{want, want, want} || explicit.FamilyReject == nil {
				t.Fatalf("explicit %s egress changed by %s: %v", family, strategy, strategies(explicit))
			}
		}
	}
}

func TestStrategyLeavesTunnelBootstrapUntouched(t *testing.T) {
	id := strings.Repeat("1", 32)
	snapshot := &agentproto.NetworkSnapshot{Version: 1, CollectorID: strings.Repeat("a", 32), BootID: "fixture", Sequence: 1, SampledAt: time.Now(), Status: "ok", Interfaces: []agentproto.NetworkInterface{{ID: id, Generation: strings.Repeat("b", 32), Name: "wan1", Index: 5, Kind: "ether", Up: true, Carrier: true, Addresses: []string{"192.0.2.10/24", "2001:db8::10/64"}, UsableAddresses: []string{"192.0.2.10/24", "2001:db8::10/64"}}}}
	resolver := networkconfig.Resolver{Transport: "tcp", Address: "192.0.2.53", Port: 53}
	cfg := networkconfig.SOCKS5{Server: "192.0.2.2", ServerPort: 1080, Authentication: "none", Family: "dual", DNS: resolver, Outer: networkconfig.Direct{InterfaceID: id, Family: "dual", DNS: resolver}, ConnectTimeoutSeconds: 10}
	policy := networkconfig.Node{ListenMode: "all", AdvertiseMode: "inherit", OnUnavailable: "block", EgressProfileID: 1, EgressRevision: 1}
	r, err := netinventory.ResolveSOCKS5(policy, cfg, snapshot, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	n := agentproto.NodeSpec{NodeID: 1, Core: "singbox", Protocol: "ss", ListenPort: 21001, Network: &agentproto.NodeNetworkSpec{Policy: policy, SOCKS5: &agentproto.SOCKS5Egress{Config: cfg}}, RuntimeNetwork: &r}
	for _, tc := range []struct{ server, override, want string }{
		{networkconfig.PreferIPv6, "", "prefer_ipv6"},
		{networkconfig.IPv6Only, "", "ipv6_only"},
		{"", networkconfig.IPv6Only, "ipv6_only"},
		{networkconfig.IPv6Only, networkconfig.PreferIPv4, "prefer_ipv4"},
	} {
		n.ResolveStrategy = tc.override
		compiled, _ := defaultStrategy(t, &agentproto.DesiredState{ResolveStrategy: tc.server}, []agentproto.NodeSpec{n})
		var business any
		for _, raw := range compiled["route"].(map[string]any)["rules"].([]any) {
			if rule := raw.(map[string]any); rule["action"] == "resolve" {
				business = rule["strategy"]
			}
		}
		outer := compiled["outbounds"].([]any)[0].(map[string]any)["domain_resolver"].(map[string]any)
		if business != tc.want || outer["strategy"] != "prefer_ipv4" || outer["server"] != "node-1-bootstrap" {
			t.Fatalf("server %q override %q: business=%v outer=%v", tc.server, tc.override, business, outer)
		}
	}
}

func TestStandaloneCoresFollowServerAndNodeStrategy(t *testing.T) {
	ds, n := xrayFixture(t)
	mieru := agentproto.NodeSpec{NodeID: 2, ListenPort: 21002, Params: map[string]any{"transport": "TCP", "username": "fixture", "password": "strategy-fixture"}}
	snell := agentproto.NodeSpec{NodeID: 3, ListenPort: 21003, Params: map[string]any{"psk": "strategy-fixture"}}
	for _, tc := range []struct {
		server           string
		ipv4Only         bool
		override         string
		xray, mita, ipv6 string
	}{
		{"", false, "", "UseIPv4v6", "PREFER_IPv4", "true"},
		{networkconfig.PreferIPv6, false, "", "UseIPv6v4", "PREFER_IPv6", "true"},
		{networkconfig.IPv6Only, false, "", "ForceIPv6", "ONLY_IPv6", "true"},
		{"", false, networkconfig.IPv4Only, "ForceIPv4", "ONLY_IPv4", "false"},
		{networkconfig.IPv6Only, false, networkconfig.PreferIPv4, "UseIPv4v6", "PREFER_IPv4", "true"},
		{networkconfig.PreferIPv6, true, networkconfig.IPv6Only, "ForceIPv4", "ONLY_IPv4", "false"},
	} {
		ds.IPv4Only, ds.ResolveStrategy = tc.ipv4Only, tc.server
		n.ResolveStrategy, mieru.ResolveStrategy, snell.ResolveStrategy = tc.override, tc.override, tc.override
		raw, err := XrayConfig(ds, n)
		// Only the server restriction narrows the listener.
		listen := `"listen":"::"`
		if tc.ipv4Only {
			listen = `"listen":"0.0.0.0"`
		}
		// Official Xray 25.12.8 picks a random family for plain UseIP.
		if bytes.Contains(raw, []byte(`"domainStrategy":"UseIP"`)) {
			t.Fatal("xray preference must name an address family order")
		}
		if err != nil || !bytes.Contains(raw, []byte(`"domainStrategy":"`+tc.xray+`"`)) || !bytes.Contains(raw, []byte(listen)) {
			t.Fatalf("xray server %q override %q: %v", tc.server, tc.override, err)
		}
		if got := MitaConfig(mieru, nodeStrategy(ds, mieru)); !strings.Contains(got, `"dualStack":"`+tc.mita+`"`) {
			t.Fatalf("mieru server %q override %q: want %s", tc.server, tc.override, tc.mita)
		}
		if got := Config(snell, nodeStrategy(ds, snell) == networkconfig.IPv4Only); !strings.Contains(got, "ipv6 = "+tc.ipv6+"\n") {
			t.Fatalf("snell server %q override %q: want ipv6=%s", tc.server, tc.override, tc.ipv6)
		}
	}
}

func TestRetainedFingerprintTracksStrategyWithoutChangingDefaults(t *testing.T) {
	nodes := []agentproto.NodeSpec{{NodeID: 1, Core: "singbox", Protocol: "ss", ListenPort: 21000, Params: map[string]any{"password": "retained-fixture", "method": "aes-128-gcm"}}}
	// Recorded by an agent which predates the field.
	const legacy = "state without strategy"
	base := coreRetainedFingerprint(&agentproto.DesiredState{}, nodes, nil)
	if base == "" || base != coreRetainedFingerprint(&agentproto.DesiredState{ResolveStrategy: ""}, nodes, nil) {
		t.Fatal(legacy)
	}
	if base == coreRetainedFingerprint(&agentproto.DesiredState{ResolveStrategy: networkconfig.PreferIPv6}, nodes, nil) {
		t.Fatal("a retained core would keep the old resolver order")
	}
	override := append([]agentproto.NodeSpec(nil), nodes...)
	override[0].ResolveStrategy = networkconfig.IPv6Only
	if base == coreRetainedFingerprint(&agentproto.DesiredState{}, override, nil) {
		t.Fatal("a retained core would ignore a node override")
	}
}
