package nft

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
)

func kernelFixture() KernelForwardPlan {
	return KernelForwardPlan{Fenced: []string{"eth0"}, Forwards: []KernelForward{
		{ForwardID: 7, Network: "tcp", ListenPort: 24007, Interface: "eth0", Target: netip.MustParseAddr("203.0.113.20"), TargetPort: 22, SourceAddress: netip.MustParseAddr("192.0.2.9"), MaxTCP: 16},
		{ForwardID: 3, Network: "both", ListenPort: 24003, Aliases: map[string][]int{"tcp": {31003, 31004}, "udp": {31003}}, AliasAddress: "192.0.2.1", Interface: "eth0",
			Target: netip.MustParseAddr("203.0.113.10"), TargetPort: 443, Sources: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.7/32")},
			MaxTCP: 8, MaxUDP: 32, UDPIdleSeconds: 45},
	}}
}

func TestKernelForwardRulesGolden(t *testing.T) {
	rules, err := KernelForwardRules(kernelFixture())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "kernel_forward.golden.nft")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(rules), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rules != string(want) {
		t.Fatalf("kernel forward rules changed:\n%s", rules)
	}
	// The order of the input must not matter: an unchanged table is not replaced.
	plan := kernelFixture()
	plan.Forwards[0], plan.Forwards[1] = plan.Forwards[1], plan.Forwards[0]
	if again, err := KernelForwardRules(plan); err != nil || again != rules {
		t.Fatal("rendering depends on input order", err)
	}
}

func TestKernelForwardRulesProperties(t *testing.T) {
	rules, err := KernelForwardRules(kernelFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		// Replaced as a whole, never merged into what is there.
		"add table inet ctlvps_kforward\ndelete table inet ctlvps_kforward\nadd table inet ctlvps_kforward\n",
		// Source restriction before the mark, and again on every forwarded packet.
		`admit meta nfproto ipv4 iifname "eth0" fib daddr type local tcp dport { 24003, 31003, 31004 } ip saddr != { 198.51.100.0/24, 203.0.113.7/32 } drop`,
		`admit meta nfproto ipv4 iifname "eth0" fib daddr type local udp dport { 24003, 31003 } ip saddr != { 198.51.100.0/24, 203.0.113.7/32 } drop`,
		`guard ct mark 0x45000003 ct original ip saddr != { 198.51.100.0/24, 203.0.113.7/32 } drop`,
		// The accounting identity of the forward.
		`tcp dport 24003 ct direction original ct mark set 0x45000003`,
		// Provider NAT ports reach the same target, bound to the mapped address.
		`fib daddr type local ip daddr 192.0.2.1 tcp dport { 31003, 31004 } ct direction original ct mark set 0x45000003`,
		`translate meta nfproto ipv4 ct mark 0x45000003 tcp dport { 24003, 31003, 31004 } dnat ip to 203.0.113.10:443`,
		// Egress fences: exact target, port and interface.
		`guard ct mark 0x45000003 ct status & dnat != dnat drop`,
		`guard ct mark 0x45000003 ct reply ip saddr != 203.0.113.10 drop`,
		`guard ct mark 0x45000003 meta l4proto tcp ct reply proto-src != 443 drop`,
		`guard ct mark 0x45000003 meta l4proto udp ct reply proto-src != 443 drop`,
		`guard ct mark 0x45000003 ct direction original oifname != "eth0" drop`,
		`guard ct mark 0x45000003 ct direction reply iifname != "eth0" drop`,
		// Limits.
		`guard ct mark 0x45000003 meta l4proto tcp ct state new ct count over 8 drop`,
		`guard ct mark 0x45000003 meta l4proto udp ct state new ct count over 32 drop`,
		`add ct timeout inet ctlvps_kforward f3_udp { protocol udp; l3proto ip; policy = { unreplied: 45, replied: 45 }; }`,
		// Source address.
		`rewrite meta nfproto ipv4 ct mark 0x45000003 oifname "eth0" masquerade`,
		`rewrite meta nfproto ipv4 ct mark 0x45000007 oifname "eth0" snat ip to 192.0.2.9`,
		// The host routes nothing else from an interface the agent switched on.
		`guard iifname "eth0" ct state new ct mark & 0xff000000 != 0x45000000 drop`,
	} {
		if !strings.Contains(rules, want) {
			t.Fatalf("missing %q in:\n%s", want, rules)
		}
	}
	if strings.Contains(rules, "ip6") || strings.Contains(rules, "ipv6") {
		t.Fatal("the kernel engine is IPv4 only")
	}
	unrestricted, _ := KernelForwardRules(KernelForwardPlan{Forwards: kernelFixture().Forwards[:1]})
	if strings.Contains(unrestricted, "ip saddr != {") || strings.Contains(unrestricted, "ct original ip saddr") || strings.Contains(unrestricted, "iifname \"eth0\" ct state new") {
		t.Fatalf("unrestricted forward or absent fence rendered a source rule:\n%s", unrestricted)
	}
}

func TestKernelForwardRulesRejectInvalid(t *testing.T) {
	base := func() KernelForward { return kernelFixture().Forwards[1] }
	for name, edit := range map[string]func(*KernelForward){
		"ipv6 target":      func(f *KernelForward) { f.Target = netip.MustParseAddr("2001:db8::1") },
		"no target":        func(f *KernelForward) { f.Target = netip.Addr{} },
		"interface":        func(f *KernelForward) { f.Interface = "eth0\"; drop" },
		"network":          func(f *KernelForward) { f.Network = "sctp" },
		"listen port":      func(f *KernelForward) { f.ListenPort = 0 },
		"target port":      func(f *KernelForward) { f.TargetPort = 70000 },
		"alias port":       func(f *KernelForward) { f.Aliases = map[string][]int{"tcp": {0}} },
		"alias collision":  func(f *KernelForward) { f.Aliases = map[string][]int{"tcp": {24003}} },
		"alias address":    func(f *KernelForward) { f.AliasAddress = "2001:db8::1" },
		"ipv6 source":      func(f *KernelForward) { f.Sources = []netip.Prefix{netip.MustParsePrefix("2001:db8::/32")} },
		"unmasked source":  func(f *KernelForward) { f.Sources = []netip.Prefix{netip.MustParsePrefix("198.51.100.7/24")} },
		"ipv6 snat":        func(f *KernelForward) { f.SourceAddress = netip.MustParseAddr("2001:db8::2") },
		"negative limit":   func(f *KernelForward) { f.MaxTCP = -1 },
		"forward identity": func(f *KernelForward) { f.ForwardID = 0 },
	} {
		f := base()
		edit(&f)
		if _, err := KernelForwardRules(KernelForwardPlan{Forwards: []KernelForward{f}}); err == nil {
			t.Fatal("accepted", name)
		}
	}
	twice := base()
	if _, err := KernelForwardRules(KernelForwardPlan{Forwards: []KernelForward{twice, twice}}); err == nil {
		t.Fatal("accepted a duplicate forward")
	}
	other := base()
	other.ForwardID = 4
	if _, err := KernelForwardRules(KernelForwardPlan{Forwards: []KernelForward{twice, other}}); err == nil {
		t.Fatal("accepted two forwards on one port")
	}
	if _, err := KernelForwardRules(KernelForwardPlan{Fenced: []string{"eth0", "eth0"}}); err == nil {
		t.Fatal("accepted a duplicate fence")
	}
}

func TestNATAliases(t *testing.T) {
	cfg := natconfig.Config{Schema: 1, Mappings: []natconfig.Mapping{{PublicPort: 24003, LocalPort: 31003, Count: 2}, {PublicPort: 25000, LocalPort: 25000, Count: 1}}}
	got, err := NATAliases(cfg, 24003, "both")
	if err != nil || len(got["tcp"]) != 1 || got["tcp"][0] != 31003 || len(got["udp"]) != 1 {
		t.Fatal(got, err)
	}
	if got, _ := NATAliases(cfg, 24004, "tcp"); len(got["tcp"]) != 1 || got["tcp"][0] != 31004 || len(got["udp"]) != 0 {
		t.Fatal(got)
	}
	// An identity mapping and an unmapped port need no translation.
	for _, port := range []int{25000, 26000} {
		if got, _ := NATAliases(cfg, port, "both"); len(got) != 0 {
			t.Fatal(port, got)
		}
	}
}

// A forward on the kernel engine keeps every rule of the shared process, so a
// change of engine is counted on both sides, and adds the forward hook.
func TestKernelMeterRules(t *testing.T) {
	shared := []agentproto.ForwardMeterRule{{ForwardID: 1, ListenPort: 24001}, {ForwardID: 2, ListenPort: 24002}, {ForwardID: 3, ListenPort: 24003, Blocked: true}, {ForwardID: 4, Blocked: true, Retired: true}}
	before, err := ForwardRules(shared)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(before, "hook forward") {
		t.Fatal("a host without kernel forwards got a forward hook")
	}
	kernel := append([]agentproto.ForwardMeterRule(nil), shared...)
	for i := range kernel {
		if kernel[i].ForwardID != 1 {
			kernel[i].Engine = "nftables"
		}
	}
	after, err := ForwardRules(kernel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(after, before) {
		t.Fatal("kernel accounting changed the rules of the shared process")
	}
	extra := strings.TrimPrefix(after, before)
	want := "add chain inet ctlvps_forwards forward { type filter hook forward priority -140; policy accept; }\nflush chain inet ctlvps_forwards forward\n" +
		"add rule inet ctlvps_forwards forward ct mark 0x45000002 counter name f2_rx counter name f2_tx return\n" +
		"add rule inet ctlvps_forwards forward ct mark & 0xff000000 == 0x45000000 drop\n"
	if extra != want {
		t.Fatalf("kernel accounting:\n%s", extra)
	}
}

func forwardSnapshot(objects ...string) []byte {
	return []byte(`{"nftables":[{"metainfo":{"json_schema_version":1}},` + strings.Join(objects, ",") + `]}`)
}

func TestForwardHookConflict(t *testing.T) {
	chain := func(family, table, name, policy string) string {
		return `{"chain":{"family":"` + family + `","table":"` + table + `","name":"` + name + `","handle":1,"type":"filter","hook":"forward","prio":0,"policy":"` + policy + `"}}`
	}
	regular := func(family, table, name string) string {
		return `{"chain":{"family":"` + family + `","table":"` + table + `","name":"` + name + `","handle":2}}`
	}
	rule := func(family, table, name, expr string) string {
		return `{"rule":{"family":"` + family + `","table":"` + table + `","chain":"` + name + `","handle":3,"expr":[` + expr + `]}}`
	}
	oif := func(name string) string {
		return `{"match":{"op":"==","left":{"meta":{"key":"oifname"}},"right":"` + name + `"}}`
	}
	jump := `{"counter":{"packets":0,"bytes":0}},{"jump":{"target":"ts-forward"}}`
	for _, tc := range []struct {
		name    string
		objects []string
		ok      bool
	}{
		{"no forward hook", []string{`{"table":{"family":"inet","name":"filter","handle":1}}`}, true},
		{"empty accept chain", []string{chain("inet", "filter", "forward", "accept")}, true},
		{"policy drop", []string{chain("ip", "filter", "FORWARD", "drop")}, false},
		{"accept rules only", []string{chain("inet", "filter", "forward", "accept"), rule("inet", "filter", "forward", `{"match":{"op":"in","left":{"ct":{"key":"state"}},"right":["established","related"]}},{"accept":null}`)}, true},
		{"unscoped drop", []string{chain("inet", "filter", "forward", "accept"), rule("inet", "filter", "forward", `{"match":{"op":"==","left":{"payload":{"protocol":"tcp","field":"dport"}},"right":25}},{"drop":null}`)}, false},
		{"unscoped reject", []string{chain("ip", "filter", "FORWARD", "accept"), rule("ip", "filter", "FORWARD", `{"reject":{"type":"icmp","expr":"port-unreachable"}}`)}, false},
		{"verdict map", []string{chain("inet", "fw", "forward", "accept"), rule("inet", "fw", "forward", `{"vmap":{"key":{"meta":{"key":"iifname"}},"data":"@zones"}}`)}, false},
		{"drop on another interface", []string{chain("ip", "filter", "FORWARD", "accept"), rule("ip", "filter", "FORWARD", oif("tailscale0")+`,{"drop":null}`)}, true},
		{"drop on our interface", []string{chain("ip", "filter", "FORWARD", "accept"), rule("ip", "filter", "FORWARD", oif("eth0")+`,{"drop":null}`)}, false},
		{"vpn fence in a jumped chain", []string{chain("ip", "filter", "FORWARD", "accept"), regular("ip", "filter", "ts-forward"), rule("ip", "filter", "FORWARD", jump),
			rule("ip", "filter", "ts-forward", oif("tailscale0")+`,{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.64.0.0","len":10}}}},{"drop":null}`),
			rule("ip", "filter", "ts-forward", oif("tailscale0")+`,{"accept":null}`)}, true},
		{"drop in a jumped chain", []string{chain("ip", "filter", "FORWARD", "accept"), regular("ip", "filter", "ts-forward"), rule("ip", "filter", "FORWARD", jump), rule("ip", "filter", "ts-forward", `{"drop":null}`)}, false},
		{"same chain name in another table", []string{chain("ip", "filter", "FORWARD", "accept"), rule("ip", "filter", "FORWARD", jump), rule("ip", "other", "ts-forward", `{"drop":null}`)}, true},
		{"ipv6 only", []string{chain("ip6", "filter", "FORWARD", "drop")}, true},
		{"our own tables", []string{chain("inet", "ctlvps_forwards", "forward", "accept"), rule("inet", "ctlvps_forwards", "forward", `{"drop":null}`), chain("inet", "ctlvps_kforward", "guard", "accept"), rule("inet", "ctlvps_kforward", "guard", `{"drop":null}`)}, true},
		{"input rules are not ours to judge", []string{`{"chain":{"family":"inet","table":"f2b-table","name":"f2b-chain","handle":1,"type":"filter","hook":"input","prio":-1,"policy":"accept"}}`, rule("inet", "f2b-table", "f2b-chain", `{"reject":null}`)}, true},
	} {
		err := ForwardHookConflict(forwardSnapshot(tc.objects...), []string{"eth0"})
		if (err == nil) != tc.ok {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "[forward_policy_unsupported]") {
			t.Fatalf("%s: refusal without a code: %v", tc.name, err)
		}
	}
	if err := ForwardHookConflict([]byte("not json"), nil); err == nil {
		t.Fatal("an unreadable ruleset was accepted")
	}
}
