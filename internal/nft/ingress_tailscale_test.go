package nft

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// Rules captured from iptables 1.8.10 (nf_tables) / nftables 1.0.9, the
// Ubuntu 24.04 userspace that emits tailscaled's filter/INPUT jump.
const tsJump = `{"counter":{"packets":0,"bytes":0}},{"jump":{"target":"ts-input"}}`

func tsIPv4() []string {
	return []string{
		`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":"100.65.76.92"}},{"match":{"op":"==","left":{"meta":{"key":"iifname"}},"right":"lo"}},{"counter":{"packets":0,"bytes":0}},{"accept":null}`,
		`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.115.92.0","len":23}}}},{"match":{"op":"!=","left":{"meta":{"key":"iifname"}},"right":"tailscale0"}},{"counter":{"packets":0,"bytes":0}},{"return":null}`,
		`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.64.0.0","len":10}}}},{"match":{"op":"!=","left":{"meta":{"key":"iifname"}},"right":"tailscale0"}},{"counter":{"packets":0,"bytes":0}},{"drop":null}`,
		`{"match":{"op":"==","left":{"meta":{"key":"iifname"}},"right":"tailscale0"}},{"counter":{"packets":0,"bytes":0}},{"accept":null}`,
		`{"match":{"op":"==","left":{"payload":{"protocol":"udp","field":"dport"}},"right":41641}},{"counter":{"packets":0,"bytes":0}},{"accept":null}`,
	}
}

func tsIPv6() []string {
	return []string{
		`{"match":{"op":"==","left":{"meta":{"key":"iifname"}},"right":"tailscale0"}},{"counter":{"packets":0,"bytes":0}},{"accept":null}`,
		`{"match":{"op":"==","left":{"payload":{"protocol":"udp","field":"dport"}},"right":41641}},{"counter":{"packets":0,"bytes":0}},{"accept":null}`,
	}
}

func tailscaleFamily(family string, rules []string) string {
	out := `,{"chain":{"family":"` + family + `","table":"filter","name":"ts-input","handle":1}}`
	out += `,{"chain":{"family":"` + family + `","table":"filter","name":"INPUT","handle":2,"type":"filter","hook":"input","prio":0,"policy":"accept"}}`
	out += `,{"rule":{"family":"` + family + `","table":"filter","chain":"INPUT","handle":3,"expr":[` + tsJump + `]}}`
	for i, expr := range rules {
		out += `,{"rule":{"family":"` + family + `","table":"filter","chain":"ts-input","handle":` + strconv.Itoa(10+i) + `,"expr":[` + expr + `]}}`
	}
	return out
}

func TestTailscaleInputAllowsPublicNodePort(t *testing.T) {
	nodes := []agentproto.NodeSpec{
		{Protocol: "vless", ListenPort: 32827},
		{Protocol: "hysteria2", ListenPort: 41641},
		{Protocol: "socks5", ListenPort: 32828},
	}
	extra := tailscaleFamily("ip", tsIPv4()) + tailscaleFamily("ip6", tsIPv6())
	got, err := IngressRules(ingressSnapshot(extra), nodes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "tcp dport { 32827, 32828 }") || !strings.Contains(got, "udp dport { 41641 }") {
		t.Fatalf("node allow missing: %s", got)
	}
	if strings.Contains(got, "ts-input") || strings.Contains(got, "rule ip filter") || strings.Contains(got, "rule ip6 filter") {
		t.Fatalf("foreign tailscale rules rewritten: %s", got)
	}
}

func tailscaleFixedForwards() []agentproto.ForwardSpec {
	return []agentproto.ForwardSpec{
		{ForwardID: 1, Revision: 1, Config: networkconfig.Forward{
			ListenMode: "all", ListenPort: 32827, Network: "tcp", SourceMode: "all",
			TargetHost: "192.0.2.1", TargetPort: 443, MaxTCPConnections: 32,
		}},
		{ForwardID: 2, Revision: 1, Config: networkconfig.Forward{
			ListenMode: "all", ListenPort: 32828, Network: "both", SourceMode: "all",
			TargetHost: "192.0.2.2", TargetPort: 53, MaxTCPConnections: 32, MaxUDPSessions: 32, UDPIdleSeconds: 60,
		}},
	}
}

func TestTailscaleInputAllowsForwardsWithoutNodes(t *testing.T) {
	forwards := tailscaleFixedForwards()
	want, err := IngressResourceRules(ingressSnapshot(), nil, forwards)
	if err != nil {
		t.Fatal(err)
	}
	extra := tailscaleFamily("ip", tsIPv4()) + tailscaleFamily("ip6", tsIPv6())
	got, err := IngressResourceRules(ingressSnapshot(extra), nil, forwards)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Tailscale changed the ingress script: got %q, want %q", got, want)
	}
	if strings.Count(got, "\n") != 2 || !strings.Contains(got, "insert rule inet filter input tcp dport { 32827, 32828 } accept") ||
		!strings.Contains(got, "insert rule inet filter input udp dport { 32828 } accept") {
		t.Fatalf("unexpected fixed forward allowances: %s", got)
	}
}

func TestTailscaleInputRejectsUnprovedVariants(t *testing.T) {
	nodes := []agentproto.NodeSpec{{Protocol: "vless", ListenPort: 32827}}
	forwards := tailscaleFixedForwards()
	base := tailscaleFamily("ip", tsIPv4()) + tailscaleFamily("ip6", tsIPv6())
	if _, err := IngressRules(ingressSnapshot(base), nodes); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, extra string
	}{
		{"jump elsewhere", strings.ReplaceAll(base, `"target":"ts-input"`, `"target":"custom"`)},
		{"conditional jump", strings.Replace(base, tsJump, `{"match":{"op":"==","left":{"meta":{"key":"iifname"}},"right":"lo"}},{"jump":{"target":"ts-input"}}`, 1)},
		{"duplicate ts-input", base + `,{"chain":{"family":"ip","table":"filter","name":"ts-input","handle":99}}`},
		{"bare jump to custom", `,{"chain":{"family":"ip","table":"filter","name":"INPUT","hook":"input","policy":"accept"}},{"rule":{"family":"ip","table":"filter","chain":"INPUT","expr":[{"jump":{"target":"elsewhere"}}]}}`},
		{"policy drop", strings.Replace(base, `"name":"INPUT","handle":2,"type":"filter","hook":"input","prio":0,"policy":"accept"`, `"name":"INPUT","handle":2,"type":"filter","hook":"input","prio":0,"policy":"drop"`, 1)},
		{"extra input drop", strings.Replace(base, tsJump+`]}}`, tsJump+`]}},{"rule":{"family":"ip","table":"filter","chain":"INPUT","handle":4,"expr":[{"drop":null}]}}`, 1)},
		{"unconditional ts drop", tailscaleFamily("ip", []string{`{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"public source drop", tailscaleFamily("ip", []string{`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"0.0.0.0","len":0}}}},{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"shifted cgnat", tailscaleFamily("ip", []string{`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.128.0.0","len":10}}}},{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"wider than cgnat", tailscaleFamily("ip", []string{`{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.0.0.0","len":8}}}},{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"negated source drop", tailscaleFamily("ip", []string{`{"match":{"op":"!=","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":{"prefix":{"addr":"100.64.0.0","len":10}}}},{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"dport drop", tailscaleFamily("ip", []string{`{"match":{"op":"==","left":{"payload":{"protocol":"tcp","field":"dport"}},"right":32827}},{"drop":null}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"udp forward reject", tailscaleFamily("ip", tsIPv4()) + tailscaleFamily("ip6", []string{`{"match":{"op":"==","left":{"payload":{"protocol":"udp","field":"dport"}},"right":32828}},{"reject":null}`})},
		{"ipv4 source on ipv6", tailscaleFamily("ip6", tsIPv4())},
		{"mapped ipv6 source on ipv4", strings.Replace(base, `"addr":"100.64.0.0"`, `"addr":"::ffff:100.64.0.0"`, 1)},
		{"missing prefix length", strings.Replace(base, `"addr":"100.115.92.0","len":23`, `"addr":"100.115.92.0"`, 1)},
		{"trailing verdict", strings.Replace(base, `{"accept":null}`, `{"accept":null},{"drop":null}`, 1)},
		{"nested jump", tailscaleFamily("ip", []string{`{"jump":{"target":"ts-forward"}}`}) + tailscaleFamily("ip6", tsIPv6())},
		{"hooked ts-input", strings.Replace(base, `"name":"ts-input","handle":1`, `"name":"ts-input","handle":1,"hook":"input","policy":"drop"`, 1)},
		{"missing ts-input", `,{"chain":{"family":"ip","table":"filter","name":"INPUT","hook":"input","policy":"accept"}},{"rule":{"family":"ip","table":"filter","chain":"INPUT","expr":[` + tsJump + `]}}`},
		{"unsafe ipv6", tailscaleFamily("ip", tsIPv4()) + tailscaleFamily("ip6", []string{`{"drop":null}`})},
		{"unknown match", tailscaleFamily("ip", []string{`{"match":{"op":"==","left":{"meta":{"key":"mark"}},"right":1}},{"accept":null}`}) + tailscaleFamily("ip6", tsIPv6())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := ingressSnapshot(tc.extra)
			if got, err := IngressRules(snapshot, nodes); !errors.Is(err, errForeignIngress) || got != "" {
				t.Fatalf("expected node firewall refusal, got %q, %v", got, err)
			}
			if got, err := IngressResourceRules(snapshot, nil, forwards); !errors.Is(err, errForeignIngress) || got != "" {
				t.Fatalf("expected forward-only firewall refusal, got %q, %v", got, err)
			}
		})
	}
}

func TestPrefixWithinCGNAT(t *testing.T) {
	for _, s := range []string{"100.64.0.0/10", "100.115.92.0/23", "100.65.76.92/32", "100.127.255.255/32"} {
		if !prefixWithinCGNAT(netip.MustParsePrefix(s)) {
			t.Fatalf("%s rejected", s)
		}
	}
	for _, s := range []string{"0.0.0.0/0", "100.0.0.0/8", "100.64.0.0/9", "100.128.0.0/10", "10.0.0.0/8", "100.63.255.255/32"} {
		if prefixWithinCGNAT(netip.MustParsePrefix(s)) {
			t.Fatalf("%s accepted", s)
		}
	}
}
