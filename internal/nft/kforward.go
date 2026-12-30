package nft

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"ctlvps/internal/agentbudget"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
)

// KernelForwardTable holds the forwards the kernel carries by itself. It
// belongs exclusively to the agent and is replaced as a whole.
const KernelForwardTable = "ctlvps_kforward"

// KernelForward is one fixed forward delivered by DNAT and source NAT. The
// kernel engine is deliberately narrow: IPv4 only, and clients arrive on the
// same interface the target is reached through.
type KernelForward struct {
	ForwardID  int64
	Network    string // tcp | udp | both
	ListenPort int
	// Aliases are the local ports a provider NAT delivers to ListenPort, by
	// protocol. They are translated here because the first NAT chain to pick
	// a mapping wins; the agent's own NAT table never sees these flows.
	Aliases        map[string][]int
	AliasAddress   string // local IPv4 the provider mapping is bound to, if any
	Interface      string
	Target         netip.Addr
	TargetPort     int
	Sources        []netip.Prefix // empty admits any IPv4 source
	SourceAddress  netip.Addr     // fixed source address; invalid selects masquerade
	MaxTCP, MaxUDP int
	UDPIdleSeconds int
}

// KernelForwardPlan is the whole content of the table.
type KernelForwardPlan struct {
	Forwards []KernelForward
	// Fenced are interfaces whose forwarding switch the agent turned on by
	// itself. Only the agent's own flows may start a transit from them, so
	// the host does not become a router for anything else.
	Fenced []string
}

var errKernelForward = errors.New("invalid kernel forward")

func kernelNetworks(network string) []string {
	switch network {
	case "tcp", "udp":
		return []string{network}
	case "both":
		return []string{"tcp", "udp"}
	}
	return nil
}

func portSet(ports []int) string {
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = fmt.Sprint(p)
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func prefixSet(prefixes []netip.Prefix) string {
	parts := make([]string, len(prefixes))
	for i, p := range prefixes {
		parts[i] = p.String()
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

// NATAliases lists the provider-NAT local ports which deliver to a public
// listen port, by protocol. Identity mappings need no alias.
func NATAliases(cfg natconfig.Config, port int, network string) (map[string][]int, error) {
	pairs, err := cfg.Expand()
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, n := range kernelNetworks(network) {
		want[n] = true
	}
	out := map[string][]int{}
	for _, p := range pairs {
		if p.PublicPort == port && p.LocalPort != port && want[p.Network] {
			out[p.Network] = append(out[p.Network], p.LocalPort)
		}
	}
	for _, ports := range out {
		sort.Ints(ports)
	}
	return out, nil
}

// KernelForwardRules renders the table. Every packet of a forward carries the
// forward's own conntrack mark, so the shared accounting table charges it to
// the same counters whichever engine delivered it.
//
// The mark is set before destination NAT and checked again in the forward
// hook, where the flow is bound to the exact source set, target address,
// target port and interface. A flow that was admitted under an older rule set
// is therefore re-judged by the current one on its next packet.
func KernelForwardRules(plan KernelForwardPlan) (string, error) {
	if len(plan.Forwards) > agentbudget.ActiveForwards {
		return "", errors.New("forward budget exceeded")
	}
	forwards := append([]KernelForward(nil), plan.Forwards...)
	sort.Slice(forwards, func(i, j int) bool { return forwards[i].ForwardID < forwards[j].ForwardID })
	t := KernelForwardTable
	var head, admit, translate, guard, rewrite strings.Builder
	// add+delete+add replaces the table atomically whether or not it exists.
	fmt.Fprintf(&head, "add table inet %s\ndelete table inet %s\nadd table inet %s\n", t, t, t)
	fmt.Fprintf(&head, "add chain inet %s admit { type filter hook prerouting priority -150; policy accept; }\n", t)
	fmt.Fprintf(&head, "add chain inet %s translate { type nat hook prerouting priority -110; policy accept; }\n", t)
	fmt.Fprintf(&head, "add chain inet %s guard { type filter hook forward priority -145; policy accept; }\n", t)
	fmt.Fprintf(&head, "add chain inet %s rewrite { type nat hook postrouting priority 90; policy accept; }\n", t)
	// A forward leaves through the interface it arrived on, which makes the
	// kernel answer the client with an ICMP redirect towards the target. The
	// client cannot use it, and it must not be charged to the forward.
	fmt.Fprintf(&head, "add chain inet %s quiet { type filter hook output priority -150; policy accept; }\n", t)
	fmt.Fprintf(&head, "add rule inet %s quiet meta nfproto ipv4 icmp type redirect ct mark & 0xff000000 == 0x%08x drop\n", t, agentproto.ForwardMarkPrefix)
	fenced := append([]string(nil), plan.Fenced...)
	sort.Strings(fenced)
	for i, name := range fenced {
		if !validIfname(name) || (i > 0 && fenced[i-1] == name) {
			return "", errKernelForward
		}
		fmt.Fprintf(&guard, "add rule inet %s guard iifname %q ct state new ct mark & 0xff000000 != 0x%08x drop\n", t, name, agentproto.ForwardMarkPrefix)
	}
	ids := map[int64]bool{}
	claimed := map[string]bool{}
	for _, f := range forwards {
		mark, err := (agentproto.ResourceIdentity{Kind: "forward", ID: f.ForwardID}).Mark()
		networks := kernelNetworks(f.Network)
		if err != nil || ids[f.ForwardID] || networks == nil || !validIfname(f.Interface) ||
			f.ListenPort < 1 || f.ListenPort > 65535 || f.TargetPort < 1 || f.TargetPort > 65535 ||
			!f.Target.Is4() || f.Target.IsUnspecified() || f.MaxTCP < 0 || f.MaxUDP < 0 || f.UDPIdleSeconds < 0 ||
			(f.SourceAddress.IsValid() && !f.SourceAddress.Is4()) {
			return "", errKernelForward
		}
		ids[f.ForwardID] = true
		alias := ""
		if f.AliasAddress != "" {
			addr, err := netip.ParseAddr(f.AliasAddress)
			if err != nil || !addr.Is4() {
				return "", errKernelForward
			}
			alias = " ip daddr " + addr.String()
		}
		for _, p := range f.Sources {
			if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() {
				return "", errKernelForward
			}
		}
		for _, network := range networks {
			aliases := append([]int(nil), f.Aliases[network]...)
			sort.Ints(aliases)
			for _, port := range append([]int{f.ListenPort}, aliases...) {
				key := fmt.Sprintf("%s/%d", network, port)
				if port < 1 || port > 65535 || claimed[key] {
					return "", errKernelForward
				}
				claimed[key] = true
			}
			local := fmt.Sprintf("add rule inet %s admit meta nfproto ipv4 iifname %q fib daddr type local", t, f.Interface)
			all := append([]int{f.ListenPort}, aliases...)
			if len(f.Sources) > 0 {
				fmt.Fprintf(&admit, "%s %s dport %s ip saddr != %s drop\n", local, network, portSet(all), prefixSet(f.Sources))
			}
			fmt.Fprintf(&admit, "%s %s dport %d ct direction original ct mark set 0x%08x\n", local, network, f.ListenPort, mark)
			if len(aliases) > 0 {
				fmt.Fprintf(&admit, "%s%s %s dport %s ct direction original ct mark set 0x%08x\n", local, alias, network, portSet(aliases), mark)
			}
			fmt.Fprintf(&translate, "add rule inet %s translate meta nfproto ipv4 ct mark 0x%08x %s dport %s dnat ip to %s:%d\n", t, mark, network, portSet(all), f.Target, f.TargetPort)
		}
		own := fmt.Sprintf("add rule inet %s guard ct mark 0x%08x", t, mark)
		if len(f.Sources) > 0 {
			fmt.Fprintf(&guard, "%s ct original ip saddr != %s drop\n", own, prefixSet(f.Sources))
		}
		fmt.Fprintf(&guard, "%s ct status & dnat != dnat drop\n", own)
		fmt.Fprintf(&guard, "%s ct reply ip saddr != %s drop\n", own, f.Target)
		fmt.Fprintf(&guard, "%s ct direction original oifname != %q drop\n", own, f.Interface)
		fmt.Fprintf(&guard, "%s ct direction reply iifname != %q drop\n", own, f.Interface)
		for _, network := range networks {
			// nft before 1.0.9 knows a conntrack port only as a port of a
			// named transport protocol, so the port fence is per protocol.
			fmt.Fprintf(&guard, "%s meta l4proto %s ct reply proto-src != %d drop\n", own, network, f.TargetPort)
			limit := f.MaxTCP
			if network == "udp" {
				limit = f.MaxUDP
			}
			if limit > 0 {
				fmt.Fprintf(&guard, "%s meta l4proto %s ct state new ct count over %d drop\n", own, network, limit)
			}
			if network == "udp" && f.UDPIdleSeconds > 0 {
				fmt.Fprintf(&head, "add ct timeout inet %s f%d_udp { protocol udp; l3proto ip; policy = { unreplied: %d, replied: %d }; }\n", t, f.ForwardID, f.UDPIdleSeconds, f.UDPIdleSeconds)
				fmt.Fprintf(&guard, "add rule inet %s guard meta nfproto ipv4 ct mark 0x%08x meta l4proto udp ct direction original ct timeout set \"f%d_udp\"\n", t, mark, f.ForwardID)
			}
		}
		if f.SourceAddress.IsValid() {
			fmt.Fprintf(&rewrite, "add rule inet %s rewrite meta nfproto ipv4 ct mark 0x%08x oifname %q snat ip to %s\n", t, mark, f.Interface, f.SourceAddress)
		} else {
			fmt.Fprintf(&rewrite, "add rule inet %s rewrite meta nfproto ipv4 ct mark 0x%08x oifname %q masquerade\n", t, mark, f.Interface)
		}
	}
	return head.String() + admit.String() + translate.String() + guard.String() + rewrite.String(), nil
}

// EnsureKernelForwards replaces the table in one transaction.
func (m *Manager) EnsureKernelForwards(ctx context.Context, plan KernelForwardPlan) error {
	rules, err := KernelForwardRules(plan)
	if err != nil {
		return err
	}
	if _, err := m.run(ctx, rules, "--check", "-f", "-"); err != nil {
		return err
	}
	_, err = m.run(ctx, rules, "-f", "-")
	return err
}

// KernelForwardsExist relies on a successful table inventory: a failing nft
// must not look like an absent table.
func (m *Manager) KernelForwardsExist(ctx context.Context) (bool, error) {
	return m.tableExists(ctx, KernelForwardTable)
}

func (m *Manager) tableExists(ctx context.Context, name string) (bool, error) {
	raw, err := m.run(ctx, "", "-j", "list", "tables")
	if err != nil {
		return false, err
	}
	var doc struct {
		Nftables []struct {
			Table *struct{ Family, Name string }
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, err
	}
	for _, entry := range doc.Nftables {
		if entry.Table != nil && entry.Table.Family == "inet" && entry.Table.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// RemoveKernelForwards deletes the table. Flows it translated keep their
// conntrack entry; the accounting table drops them by their mark.
func (m *Manager) RemoveKernelForwards(ctx context.Context) error {
	exists, err := m.KernelForwardsExist(ctx)
	if err != nil || !exists {
		return err
	}
	_, err = m.run(ctx, fmt.Sprintf("delete table inet %s\n", KernelForwardTable), "-f", "-")
	return err
}

// ForwardHookConflict inspects the firewall rules of other owners.
func (m *Manager) ForwardHookConflict(ctx context.Context, interfaces []string) error {
	snapshot, err := m.run(ctx, "", "-j", "list", "ruleset")
	if err != nil {
		return err
	}
	return ForwardHookConflict(snapshot, interfaces)
}

// ForwardHookConflict proves that no rule of another owner can drop a flow
// forwarded through the given interfaces, or returns why that cannot be
// shown. Foreign rules are never rewritten and nothing is inserted into them.
//
// A foreign forward chain is accepted when its policy is accept and every
// rule that can end a packet (drop, reject, queue or a verdict map), in the
// chain and in every chain it reaches, is tied to one named interface other
// than ours. That covers an empty filter table and per-interface rules such
// as the tunnel fences of a VPN daemon; clients arriving over such an
// interface stay subject to that rule. A chain whose policy is drop — the
// forward chain Docker, ufw or firewalld install — is not accepted.
func ForwardHookConflict(snapshot []byte, interfaces []string) error {
	var doc struct {
		Nftables []ingressObject `json:"nftables"`
	}
	if err := json.Unmarshal(snapshot, &doc); err != nil {
		return err
	}
	ours := map[string]bool{}
	for _, name := range interfaces {
		ours[name] = true
	}
	rules := map[string][]*ingressEntry{}
	key := func(family, table, chain string) string { return family + "\x00" + table + "\x00" + chain }
	for _, obj := range doc.Nftables {
		if r := obj.Rule; r != nil {
			rules[key(r.Family, r.Table, r.Chain)] = append(rules[key(r.Family, r.Table, r.Chain)], r)
		}
	}
	for _, obj := range doc.Nftables {
		c := obj.Chain
		if c == nil || c.Hook != "forward" || c.Family == "netdev" || c.Family == "bridge" || c.Family == "arp" {
			continue
		}
		if c.Family == "ip6" || (c.Family == "inet" && (c.Table == ForwardTable || c.Table == KernelForwardTable)) {
			continue
		}
		where := fmt.Sprintf("%s %s %s", c.Family, c.Table, c.Name)
		if c.Policy != "accept" {
			return fmt.Errorf("[forward_policy_unsupported] 本机防火墙的转发链 %s 默认拒绝转发，内核转发无法保证连通；不会修改外部规则，请改用 sing-box 引擎或自行放行", where)
		}
		seen := map[string]bool{}
		queue := []string{c.Name}
		for len(queue) > 0 {
			name := queue[0]
			queue = queue[1:]
			if seen[name] {
				continue
			}
			seen[name] = true
			for _, rule := range rules[key(c.Family, c.Table, name)] {
				ends, scoped, next := forwardRuleEffect(rule, ours)
				if ends && !scoped {
					return fmt.Errorf("[forward_policy_unsupported] 本机防火墙的转发链 %s 含有可能丢弃转发流量的规则，无法证明与内核转发兼容；不会修改外部规则，请改用 sing-box 引擎或自行放行", where)
				}
				queue = append(queue, next...)
			}
		}
	}
	return nil
}

// forwardRuleEffect reports whether a rule can end a packet, whether it is
// tied to a single foreign interface, and the chains it continues in.
func forwardRuleEffect(rule *ingressEntry, ours map[string]bool) (ends, scoped bool, next []string) {
	for _, expression := range rule.Expr {
		for kind, raw := range expression {
			switch kind {
			case "drop", "reject", "queue", "vmap":
				ends = true
			case "jump", "goto":
				var target struct {
					Target string `json:"target"`
				}
				if json.Unmarshal(raw, &target) != nil || target.Target == "" {
					ends = true
					continue
				}
				next = append(next, target.Target)
			case "match":
				var match struct {
					Op   string `json:"op"`
					Left struct {
						Meta struct {
							Key string `json:"key"`
						} `json:"meta"`
					} `json:"left"`
					Right json.RawMessage `json:"right"`
				}
				var name string
				if json.Unmarshal(raw, &match) == nil && match.Op == "==" && (match.Left.Meta.Key == "iifname" || match.Left.Meta.Key == "oifname") &&
					json.Unmarshal(match.Right, &name) == nil && validIfname(name) && !strings.ContainsAny(name, "*") && !ours[name] {
					scoped = true
				}
			}
		}
	}
	return ends, scoped, next
}
