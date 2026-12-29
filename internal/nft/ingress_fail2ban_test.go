package nft

import (
	"errors"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// Debian 12, nftables 1.0.6, sshd with nftables[type=allports].
const (
	f2bChain = `,{"chain":{"family":"inet","table":"f2b-table","name":"f2b-chain","type":"filter","hook":"input","prio":-1,"policy":"accept"}}`
	f2bSet4  = `,{"set":{"family":"inet","table":"f2b-table","name":"addr-set-sshd","type":"ipv4_addr","handle":2}}`
	f2bSet6  = `,{"set":{"family":"inet","table":"f2b-table","name":"addr6-set-sshd","type":"ipv6_addr","handle":3,"elem":["2001:db8::1"]}}`
	f2bTCP   = `{"match":{"op":"==","left":{"meta":{"key":"l4proto"}},"right":"tcp"}}`
	f2bSrc4  = `{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":"@addr-set-sshd"}}`
	f2bSrc6  = `{"match":{"op":"==","left":{"payload":{"protocol":"ip6","field":"saddr"}},"right":"@addr6-set-sshd"}}`
	f2bDeny4 = `{"reject":{"type":"icmp","expr":"port-unreachable"}}`
	f2bDeny6 = `{"reject":{"type":"icmpv6","expr":"port-unreachable"}}`
)

func f2bRule(expr ...string) string {
	return `,{"rule":{"family":"inet","table":"f2b-table","chain":"f2b-chain","expr":[` + strings.Join(expr, ",") + `]}}`
}

func TestFail2banSSHDAllPorts(t *testing.T) {
	v4 := f2bRule(f2bTCP, f2bSrc4, f2bDeny4)
	v6 := f2bRule(strings.Replace(f2bTCP, `"tcp"`, "6", 1), f2bSrc6, f2bDeny6)
	banned := strings.Replace(f2bSet4, `"handle":2`, `"elem":["192.0.2.1","198.51.100.2"]`, 1)
	nodes := []agentproto.NodeSpec{{Protocol: "vless", ListenPort: 23456}}
	forwards := []agentproto.ForwardSpec{{ForwardID: 1, Revision: 1, Config: networkconfig.Forward{
		ListenMode: "all", ListenPort: 23457, Network: "tcp", SourceMode: "all",
		TargetHost: "192.0.2.5", TargetPort: 443, MaxTCPConnections: 32,
	}}}
	for _, tc := range []struct{ name, extra string }{
		{"empty", f2bSet4 + v4},
		{"banned", banned + v4},
		{"ipv6", f2bSet6 + v6},
		{"dual stack", banned + f2bSet6 + v4 + v6},
		{"numeric TCP", f2bSet4 + strings.Replace(v4, `"tcp"`, "6", 1)},
		{"disjoint port in same chain", f2bSet4 + v4 + f2bRule(`{"match":{"op":"==","left":{"payload":{"protocol":"tcp","field":"dport"}},"right":22}}`, f2bSrc4, f2bDeny4)},
		{"unrelated composite set", f2bSet4 + v4 + `,{"set":{"family":"inet","table":"other","name":"addresses","type":["ipv4_addr","inet_service"]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := ingressSnapshot(f2bChain, tc.extra)
			for _, resources := range []struct {
				nodes    []agentproto.NodeSpec
				forwards []agentproto.ForwardSpec
			}{{nodes, nil}, {nil, forwards}} {
				want, err := IngressResourceRules(ingressSnapshot(), resources.nodes, resources.forwards)
				if err != nil || want == "" {
					t.Fatalf("bad fixture: %q %v", want, err)
				}
				got, err := IngressResourceRules(snapshot, resources.nodes, resources.forwards)
				if err != nil || got != want {
					t.Fatalf("expected only VpsCT rules %q, got %q %v", want, got, err)
				}
			}
		})
	}
}

func TestFail2banSSHDRejectsUnprovedRules(t *testing.T) {
	v4 := f2bRule(f2bTCP, f2bSrc4, f2bDeny4)
	base := f2bChain + f2bSet4 + v4
	nodes := []agentproto.NodeSpec{{Protocol: "vless", ListenPort: 23456}}
	for _, tc := range []struct{ name, extra string }{
		{"default drop", strings.Replace(base, `"accept"`, `"drop"`, 1)},
		{"wrong priority", strings.Replace(base, `"prio":-1`, `"prio":10`, 1)},
		{"wrong chain type", strings.Replace(base, `"filter"`, `"nat"`, 1)},
		{"wrong table", strings.ReplaceAll(base, "f2b-table", "custom")},
		{"wrong chain", strings.ReplaceAll(base, "f2b-chain", "custom")},
		{"different jail", strings.ReplaceAll(base, "addr-set-sshd", "addr-set-custom")},
		{"missing set", f2bChain + v4},
		{"duplicate set", base + f2bSet4},
		{"wrong set family", f2bChain + strings.Replace(f2bSet4, `"inet"`, `"ip"`, 1) + v4},
		{"wrong set table", f2bChain + strings.Replace(f2bSet4, "f2b-table", "custom", 1) + v4},
		{"wrong set type", strings.Replace(base, "ipv4_addr", "ipv6_addr", 1)},
		{"interval", strings.Replace(base, `"handle":2`, `"flags":["interval"]`, 1)},
		{"prefix", strings.Replace(base, `"handle":2`, `"elem":[{"prefix":{"addr":"0.0.0.0","len":0}}]`, 1)},
		{"range", strings.Replace(base, `"handle":2`, `"elem":[{"range":["192.0.2.1","192.0.2.99"]}]`, 1)},
		{"wrong address family", strings.Replace(base, `"handle":2`, `"elem":["2001:db8::1"]`, 1)},
		{"negated source", strings.Replace(base, f2bSrc4, strings.Replace(f2bSrc4, "==", "!=", 1), 1)},
		{"destination address", strings.Replace(base, "saddr", "daddr", 1)},
		{"literal address", strings.Replace(base, "@addr-set-sshd", "192.0.2.1", 1)},
		{"wrong protocol", strings.Replace(base, `"tcp"`, `"udp"`, 1)},
		{"negated TCP", strings.Replace(base, "==", "!=", 1)},
		{"wrong reject family", strings.Replace(base, f2bDeny4, f2bDeny6, 1)},
		{"missing IPv6 set", base + f2bRule(f2bTCP, f2bSrc6, f2bDeny6)},
		{"invalid IPv6 member", base + strings.Replace(f2bSet6, "2001:db8::1", "::ffff:192.0.2.1", 1) + f2bRule(f2bTCP, f2bSrc6, f2bDeny6)},
		{"no protocol", f2bChain + f2bSet4 + f2bRule(f2bSrc4, f2bDeny4)},
		{"no source", f2bChain + f2bSet4 + f2bRule(f2bTCP, f2bDeny4)},
		{"jump", strings.Replace(base, f2bDeny4, `{"jump":{"target":"custom"}}`, 1)},
		{"extra action", strings.Replace(base, f2bDeny4, `{"mangle":{}},`+f2bDeny4, 1)},
		{"mixed expression", strings.Replace(base, `{"match":`, `{"drop":null,"match":`, 1)},
		{"extra drop", base + f2bRule(`{"drop":null}`)},
		{"second input chain", base + `,{"chain":{"family":"inet","table":"other","name":"input","hook":"input","policy":"drop"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := IngressRules(ingressSnapshot(tc.extra), nodes)
			if !errors.Is(err, errForeignIngress) || got != "" {
				t.Fatalf("unsafe input accepted: %q %v", got, err)
			}
		})
	}
}
