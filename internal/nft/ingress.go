package nft

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/boundedexec"
	"ctlvps/internal/networkguard"
)

const ingressComment = "ctlvps-node-ingress"

type ingressEntry struct {
	Family  string                       `json:"family"`
	Table   string                       `json:"table"`
	Name    string                       `json:"name"`
	Chain   string                       `json:"chain"`
	Type    string                       `json:"type"`
	Prio    json.RawMessage              `json:"prio"`
	Hook    string                       `json:"hook"`
	Policy  string                       `json:"policy"`
	Comment string                       `json:"comment"`
	Handle  uint64                       `json:"handle"`
	Expr    []map[string]json.RawMessage `json:"expr"`
}

type ingressObject struct {
	Chain *ingressEntry `json:"chain"`
	Rule  *ingressEntry `json:"rule"`
	Set   *ingressSet   `json:"set"`
}

var errForeignIngress = errors.New("[ingress_policy_unsupported] 无法证明其他入站防火墙规则与节点端口兼容，请检查主机防火墙并手动放行；不会修改外部规则")

// IngressRules modifies only our tagged rules in the administrator's input
// chain. A separate accept base chain cannot override an existing drop chain.
// Other firewall managers are deliberately not rewritten.
func IngressRules(snapshot []byte, nodes []agentproto.NodeSpec) (string, error) {
	return IngressResourceRules(snapshot, nodes, nil)
}

// IngressResourceRules computes the tagged allowances for active node and
// fixed forward listeners from a single nftables snapshot.
func IngressResourceRules(snapshot []byte, nodes []agentproto.NodeSpec, forwards []agentproto.ForwardSpec) (string, error) {
	return ingressResourceRules(snapshot, nodes, forwards, nil)
}

func ingressRules(snapshot []byte, nodes []agentproto.NodeSpec, compat map[string]string) (string, error) {
	return ingressResourceRules(snapshot, nodes, nil, compat)
}

func ingressResourceRules(snapshot []byte, nodes []agentproto.NodeSpec, forwards []agentproto.ForwardSpec, compat map[string]string) (string, error) {
	var doc struct {
		Nftables []ingressObject `json:"nftables"`
	}
	if err := json.Unmarshal(snapshot, &doc); err != nil {
		return "", err
	}
	ports := map[string]map[int]bool{"tcp": {}, "udp": {}}
	for _, n := range nodes {
		if n.Blocked || n.Retired {
			continue
		}
		if n.ListenPort < 1 || n.ListenPort > 65535 {
			return "", fmt.Errorf("节点监听端口无效")
		}
		if n.Core == "xray" && n.Protocol != "vless" {
			return "", fmt.Errorf("Xray requires a VLESS TCP ingress")
		}
		switch n.Protocol {
		case "mieru":
			transport, _ := n.Params["transport"].(string)
			if transport != "TCP" && transport != "UDP" {
				return "", fmt.Errorf("mieru 传输无效")
			}
			ports[strings.ToLower(transport)][n.ListenPort] = true
		case "hysteria2", "tuic", "wireguard":
			ports["udp"][n.ListenPort] = true
		case "ss", "shadowsocks":
			networks, err := natNodeNetworks(n)
			if err != nil {
				return "", err
			}
			for _, network := range networks {
				ports[network][n.ListenPort] = true
			}
		case "vless", "vmess", "trojan", "anytls", "snell", "socks5":
			ports["tcp"][n.ListenPort] = true
		default:
			return "", fmt.Errorf("无法确定节点协议 %q 的入站端口", n.Protocol)
		}
	}
	for _, f := range forwards {
		if f.Blocked || f.Retired {
			continue
		}
		if err := f.Config.Validate(); err != nil {
			return "", err
		}
		if f.Config.Network == "tcp" || f.Config.Network == "both" {
			ports["tcp"][f.Config.ListenPort] = true
		}
		if f.Config.Network == "udp" || f.Config.Network == "both" {
			ports["udp"][f.Config.ListenPort] = true
		}
	}
	var owned []*ingressEntry
	target := false
	foreignSeen, ownedAfterForeign := false, false
	for _, e := range doc.Nftables {
		if c := e.Chain; c != nil && c.Hook == "input" {
			if c.Family == "inet" && c.Table == "filter" && c.Name == "input" {
				target = true
				continue
			}
			if c.Table == "ctlvps" || c.Table == NodeTable || c.Table == ForwardTable || c.Table == networkguard.AdmissionTable || c.Table == "ctlvps_egress" {
				continue
			}
			// Our binding guard intentionally drops traffic before this ingress
			// allowance. It is managed separately and must never be rewritten
			// or mistaken for an unsupported third-party firewall manager.
			if c.Family == "inet" && c.Table == networkguard.Table {
				continue
			}
			// Empty permissive compatibility chains are harmless. Never claim to
			// override another manager's policy or its jumps/rejects.
			constrained := c.Policy != "accept"
			var chainRules []*ingressEntry
			for _, r := range doc.Nftables {
				if r.Rule != nil && r.Rule.Family == c.Family && r.Rule.Table == c.Table && r.Rule.Chain == c.Name {
					constrained = true
					chainRules = append(chainRules, r.Rule)
				}
			}
			// Tailscale's iptables-nft INPUT hook is policy accept plus a jump to
			// ts-input. That chain is proved separately; an arbitrary jump or
			// an unknown constrained chain still fails closed.
			if constrained && len(ports["tcp"])+len(ports["udp"]) > 0 &&
				!tailscaleInputCompatible(c, chainRules, doc.Nftables) &&
				!fail2banInputCompatible(c, chainRules, doc.Nftables, ports) &&
				!compatInputDisjoint(c, chainRules, ports, compat[c.Family]) {
				return "", errForeignIngress
			}
		}
		if r := e.Rule; r != nil && r.Family == "inet" && r.Table == "filter" && r.Chain == "input" {
			if strings.HasPrefix(r.Comment, ingressComment+":") {
				owned = append(owned, r)
				ownedAfterForeign = ownedAfterForeign || foreignSeen
			} else {
				foreignSeen = true
			}
		}
	}
	if !target {
		return "", nil
	} // No restrictive native input chain to open.
	var commands []string
	for _, proto := range []string{"tcp", "udp"} {
		var ps []int
		for p := range ports[proto] {
			ps = append(ps, p)
		}
		sort.Ints(ps)
		var values []string
		for _, p := range ps {
			values = append(values, strconv.Itoa(p))
		}
		if len(values) > 0 {
			commands = append(commands, fmt.Sprintf("insert rule inet filter input %s dport { %s } accept comment %q\n", proto, strings.Join(values, ", "), fmt.Sprintf("%s:%s:%x", ingressComment, proto, sha256.Sum256([]byte(strings.Join(values, ","))))))
		}
	}
	// Avoid rewriting rules every heartbeat when both port sets are unchanged.
	matching := len(owned) == len(commands) && !ownedAfterForeign
	seen := map[string]bool{}
	for _, r := range owned {
		found := false
		for _, cmd := range commands {
			if strings.Contains(cmd, strconv.Quote(r.Comment)) {
				found = true
			}
		}
		if !found || seen[r.Comment] {
			matching = false
		}
		seen[r.Comment] = true
	}
	if matching {
		return "", nil
	}
	var out strings.Builder
	for _, r := range owned {
		fmt.Fprintf(&out, "delete rule inet filter input handle %d\n", r.Handle)
	}
	for _, cmd := range commands {
		out.WriteString(cmd)
	}
	return out.String(), nil
}

func (m *Manager) EnsureIngress(ctx context.Context, nodes []agentproto.NodeSpec) error {
	return m.EnsureResourceIngress(ctx, nodes, nil)
}
func (m *Manager) EnsureResourceIngress(ctx context.Context, nodes []agentproto.NodeSpec, forwards []agentproto.ForwardSpec) error {
	snapshot, err := m.run(ctx, "", "-j", "list", "ruleset")
	if err != nil {
		return err
	}
	script, err := IngressResourceRules(snapshot, nodes, forwards)
	if errors.Is(err, errForeignIngress) {
		compat := map[string]string{}
		for family, bin := range map[string]string{"ip": "iptables", "ip6": "ip6tables"} {
			version, _, e := boundedexec.Run(ctx, "", 4096, bin, "--version")
			if e != nil || !strings.Contains(string(version), "(nf_tables)") {
				continue // A legacy backend is a different firewall, not corroborating evidence.
			}
			out, _, e := boundedexec.Run(ctx, "", 1<<20, bin, "-S", "INPUT")
			if e == nil {
				compat[family] = string(out)
			}
		}
		script, err = ingressResourceRules(snapshot, nodes, forwards, compat)
	}
	if err != nil || script == "" {
		return err
	}
	if _, err = m.run(ctx, script, "--check", "-f", "-"); err != nil {
		return err
	}
	_, err = m.run(ctx, script, "-f", "-")
	return err
}
