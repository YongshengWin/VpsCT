package nft

import (
	"encoding/json"
	"net"
	"strconv"
	"strings"
)

// nft JSON hides xt_multiport's ports. Read the compatibility frontend without
// changing it, and cross-check the two views. Native expressions use the
// destination-port proof below; opaque xt rules retain the strict jump shape.
func compatInputDisjoint(c *ingressEntry, rules []*ingressEntry, ports map[string]map[int]bool, listing string) bool {
	if c.Policy == "accept" && (c.Family == "inet" || c.Family == "ip" || c.Family == "ip6") && chainDestinationPortsDisjoint(rules, ports) {
		return true
	}
	if (c.Family != "ip" && c.Family != "ip6") || c.Table != "filter" || c.Name != "INPUT" || c.Policy != "accept" || listing == "" {
		return false
	}
	lines := strings.Split(strings.TrimSpace(listing), "\n")
	if len(lines) != len(rules)+1 || lines[0] != "-P INPUT ACCEPT" {
		return false
	}
	for i, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) != 10 || f[0] != "-A" || f[1] != "INPUT" || f[2] != "-p" || (f[3] != "tcp" && f[3] != "udp") || f[4] != "-m" || f[5] != "multiport" || f[6] != "--dports" || f[8] != "-j" {
			return false
		}
		// No protocol or port overlap means even a restrictive target cannot
		// affect these nodes. Never rely on a fail2ban chain's name or current bans.
		for _, item := range strings.Split(f[7], ",") {
			bounds := strings.Split(item, ":")
			if len(bounds) > 2 {
				return false
			}
			lo, e := strconv.Atoi(bounds[0])
			if e != nil || lo < 1 || lo > 65535 {
				return false
			}
			hi := lo
			if len(bounds) == 2 {
				hi, e = strconv.Atoi(bounds[1])
				if e != nil || hi < lo || hi > 65535 {
					return false
				}
			}
			for p := range ports[f[3]] {
				if p >= lo && p <= hi {
					return false
				}
			}
		}
		expr := rules[i].Expr
		if len(expr) != 4 {
			return false
		}
		var match struct {
			Op   string `json:"op"`
			Left struct {
				Meta struct {
					Key string `json:"key"`
				} `json:"meta"`
			} `json:"left"`
			Right string `json:"right"`
		}
		var xt struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		var jump struct {
			Target string `json:"target"`
		}
		if len(expr[0]) != 1 || json.Unmarshal(expr[0]["match"], &match) != nil || match.Op != "==" || match.Left.Meta.Key != "l4proto" || match.Right != f[3] {
			return false
		}
		if len(expr[1]) != 1 || json.Unmarshal(expr[1]["xt"], &xt) != nil || xt.Type != "match" || xt.Name != "multiport" {
			return false
		}
		if _, ok := expr[2]["counter"]; len(expr[2]) != 1 || !ok {
			return false
		}
		if len(expr[3]) != 1 || json.Unmarshal(expr[3]["jump"], &jump) != nil || jump.Target != f[9] {
			return false
		}
	}
	return true
}

// Only read-only matches and counters may precede the proven destination-port
// restriction. Source ports describe the remote client and prove nothing about
// the local listener. Unknown expressions fail closed, even after the match.
func chainDestinationPortsDisjoint(rules []*ingressEntry, ports map[string]map[int]bool) bool {
	if len(rules) == 0 {
		return false
	}
	for _, rule := range rules {
		proven, verdict := false, false
		for _, expression := range rule.Expr {
			if len(expression) != 1 || verdict {
				return false
			}
			for kind, raw := range expression {
				switch kind {
				case "match":
					var match struct {
						Op    string                     `json:"op"`
						Left  map[string]json.RawMessage `json:"left"`
						Right json.RawMessage            `json:"right"`
					}
					if json.Unmarshal(raw, &match) != nil || len(match.Left) != 1 || len(match.Right) == 0 || match.Op != "==" {
						return false
					}
					if payload, ok := match.Left["payload"]; ok {
						var p struct {
							Protocol string `json:"protocol"`
							Field    string `json:"field"`
						}
						if json.Unmarshal(payload, &p) != nil {
							return false
						}
						switch {
						case (p.Protocol == "tcp" || p.Protocol == "udp") && p.Field == "dport":
							if destinationSetDisjoint(match.Right, ports[p.Protocol]) {
								proven = true
							} else {
								return false
							}
						case (p.Protocol == "ip" || p.Protocol == "ip6") && (p.Field == "saddr" || p.Field == "daddr"):
							// Additional address predicates can only narrow the rule.
						default:
							return false
						}
					} else if meta, ok := match.Left["meta"]; ok {
						var m struct {
							Key string `json:"key"`
						}
						var proto string
						if json.Unmarshal(meta, &m) != nil || m.Key != "l4proto" || json.Unmarshal(match.Right, &proto) != nil || (proto != "tcp" && proto != "udp") {
							return false
						}
					} else {
						return false
					}
				case "counter":
				case "accept", "drop", "reject", "jump", "goto", "return":
					if !proven {
						return false
					}
					verdict = true
				default:
					return false
				}
			}
		}
		if !proven || !verdict {
			return false
		}
	}
	return true
}

func destinationSetDisjoint(raw json.RawMessage, ports map[int]bool) bool {
	if n, err := strconv.Atoi(string(raw)); err == nil {
		return n >= 1 && n <= 65535 && !ports[n]
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || len(object) != 1 {
		return false
	}
	if value, ok := object["range"]; ok {
		var bounds []int
		if json.Unmarshal(value, &bounds) != nil || len(bounds) != 2 || bounds[0] < 1 || bounds[1] > 65535 || bounds[0] > bounds[1] {
			return false
		}
		for p := range ports {
			if p >= bounds[0] && p <= bounds[1] {
				return false
			}
		}
		return true
	}
	if value, ok := object["set"]; ok {
		var members []json.RawMessage
		if json.Unmarshal(value, &members) != nil || len(members) == 0 {
			return false
		}
		for _, member := range members {
			// nft inline sets contain port numbers or ranges, not nested sets.
			var nested map[string]json.RawMessage
			if json.Unmarshal(member, &nested) == nil {
				if _, ok := nested["range"]; !ok {
					return false
				}
			}
			if !destinationSetDisjoint(member, ports) {
				return false
			}
		}
		return true
	}
	return false
}

// tailscaleInputCompatible recognizes the iptables-nft rules tailscaled
// installs on filter INPUT: policy accept and an unconditional jump to the
// regular chain ts-input, on both ip and ip6. ts-input accepts the tunnel,
// loopback and the magicsock UDP port, returns the ChromeOS CGNAT exception,
// and drops spoofed 100.64.0.0/10 that did not arrive on the tunnel. Packets
// that miss those rules return to INPUT's accept policy, so a public node
// port is not blocked. The proof is the rules themselves: a jump to any other
// chain, a base-chain ts-input, or a drop/reject that can match a source
// outside 100.64.0.0/10 still fails closed. Foreign rules are not rewritten.
func tailscaleInputCompatible(chain *ingressEntry, hookRules, chains, rules []*ingressEntry) bool {
	if chain == nil || chain.Policy != "accept" || chain.Table != "filter" || chain.Name != "INPUT" {
		return false
	}
	if chain.Family != "ip" && chain.Family != "ip6" {
		return false
	}
	if len(hookRules) == 0 {
		return false
	}
	for _, rule := range hookRules {
		if !unconditionalJump(rule, "ts-input") {
			return false
		}
	}
	var tsChain *ingressEntry
	for _, c := range chains {
		if c == nil || c.Family != chain.Family || c.Table != chain.Table || c.Name != "ts-input" {
			continue
		}
		if tsChain != nil {
			return false
		}
		tsChain = c
	}
	if tsChain == nil || tsChain.Hook != "" || tsChain.Policy != "" {
		return false
	}
	for _, rule := range rules {
		if rule != nil && rule.Family == chain.Family && rule.Table == chain.Table && rule.Chain == "ts-input" && !tailscaleInputRuleSafe(rule) {
			return false
		}
	}
	return true
}

// unconditionalJump is a counter (as emitted by iptables-nft) followed by a
// jump, or a bare jump. Any match makes the jump conditional and unproved.
func unconditionalJump(rule *ingressEntry, target string) bool {
	if rule == nil || len(rule.Expr) == 0 || len(rule.Expr) > 2 {
		return false
	}
	expr := rule.Expr[0]
	if len(rule.Expr) == 2 {
		if _, ok := rule.Expr[0]["counter"]; !ok || len(rule.Expr[0]) != 1 {
			return false
		}
		expr = rule.Expr[1]
	}
	if len(expr) != 1 {
		return false
	}
	raw, ok := expr["jump"]
	if !ok {
		return false
	}
	var jump struct {
		Target string `json:"target"`
	}
	return json.Unmarshal(raw, &jump) == nil && jump.Target == target
}

// tailscaleInputRuleSafe accepts only read-only matches, one counter and one
// terminal verdict. accept and return never drop a public client. drop and
// reject are allowed only when every source match is inside 100.64.0.0/10, so
// they cannot select a public address. Unknown expressions, jumps and
// destination-port drops without that source constraint fail closed.
func tailscaleInputRuleSafe(rule *ingressEntry) bool {
	if rule == nil || len(rule.Expr) == 0 {
		return false
	}
	var (
		sawCounter bool
		verdict    string
		sources    []net.IPNet
	)
	for _, expression := range rule.Expr {
		if len(expression) != 1 || verdict != "" {
			return false
		}
		for kind, raw := range expression {
			switch kind {
			case "match":
				source, ok := tailscaleMatch(raw)
				if !ok {
					return false
				}
				if source != nil {
					sources = append(sources, *source)
				}
			case "counter":
				if sawCounter {
					return false
				}
				sawCounter = true
			case "accept", "return", "drop", "reject":
				verdict = kind
			default:
				return false
			}
		}
	}
	if verdict == "" {
		return false
	}
	if verdict == "accept" || verdict == "return" {
		return true
	}
	if len(sources) == 0 {
		return false
	}
	for _, source := range sources {
		if !prefixWithinCGNAT(source) {
			return false
		}
	}
	return true
}

// tailscaleMatch permits the predicates iptables-nft emits for ts-input.
// A non-nil prefix is an IPv4 source constraint used by the drop proof.
func tailscaleMatch(raw json.RawMessage) (*net.IPNet, bool) {
	var match struct {
		Op    string                     `json:"op"`
		Left  map[string]json.RawMessage `json:"left"`
		Right json.RawMessage            `json:"right"`
	}
	if json.Unmarshal(raw, &match) != nil || len(match.Left) != 1 || len(match.Right) == 0 {
		return nil, false
	}
	if payload, ok := match.Left["payload"]; ok {
		var field struct {
			Protocol string `json:"protocol"`
			Field    string `json:"field"`
		}
		if json.Unmarshal(payload, &field) != nil || match.Op != "==" {
			return nil, false
		}
		switch {
		case field.Protocol == "ip" && field.Field == "saddr":
			prefix, ok := parseIPv4Prefix(match.Right)
			return prefix, ok
		case field.Protocol == "ip6" && (field.Field == "saddr" || field.Field == "daddr"):
			return nil, ipv6PrefixLiteral(match.Right)
		case field.Protocol == "ip" && field.Field == "daddr":
			_, ok := parseIPv4Prefix(match.Right)
			return nil, ok
		case (field.Protocol == "tcp" || field.Protocol == "udp") && field.Field == "dport":
			return nil, exactPort(match.Right)
		default:
			return nil, false
		}
	}
	if meta, ok := match.Left["meta"]; ok {
		var key struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(meta, &key) != nil {
			return nil, false
		}
		switch key.Key {
		case "iifname":
			if match.Op != "==" && match.Op != "!=" {
				return nil, false
			}
			var name string
			return nil, json.Unmarshal(match.Right, &name) == nil && validIfname(name)
		case "l4proto":
			var proto string
			return nil, match.Op == "==" && json.Unmarshal(match.Right, &proto) == nil && (proto == "tcp" || proto == "udp")
		default:
			return nil, false
		}
	}
	return nil, false
}

func exactPort(raw json.RawMessage) bool {
	var port int
	return json.Unmarshal(raw, &port) == nil && port >= 1 && port <= 65535
}

func parseIPv4Prefix(raw json.RawMessage) (*net.IPNet, bool) {
	var host string
	if json.Unmarshal(raw, &host) == nil {
		if strings.Contains(host, "/") {
			ip, network, err := net.ParseCIDR(host)
			if err != nil || ip.To4() == nil {
				return nil, false
			}
			return network, true
		}
		ip := net.ParseIP(host).To4()
		if ip == nil {
			return nil, false
		}
		return &net.IPNet{IP: ip, Mask: net.CIDRMask(32, 32)}, true
	}
	var prefix struct {
		Prefix struct {
			Addr string `json:"addr"`
			Len  int    `json:"len"`
		} `json:"prefix"`
	}
	if json.Unmarshal(raw, &prefix) != nil || prefix.Prefix.Addr == "" || prefix.Prefix.Len < 0 || prefix.Prefix.Len > 32 {
		return nil, false
	}
	ip := net.ParseIP(prefix.Prefix.Addr).To4()
	if ip == nil {
		return nil, false
	}
	mask := net.CIDRMask(prefix.Prefix.Len, 32)
	return &net.IPNet{IP: ip.Mask(mask), Mask: mask}, true
}

func ipv6PrefixLiteral(raw json.RawMessage) bool {
	var host string
	if json.Unmarshal(raw, &host) == nil {
		if strings.Contains(host, "/") {
			ip, _, err := net.ParseCIDR(host)
			return err == nil && ip.To4() == nil && ip.To16() != nil
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.To4() == nil
	}
	var prefix struct {
		Prefix struct {
			Addr string `json:"addr"`
			Len  int    `json:"len"`
		} `json:"prefix"`
	}
	if json.Unmarshal(raw, &prefix) != nil || prefix.Prefix.Len < 0 || prefix.Prefix.Len > 128 {
		return false
	}
	ip := net.ParseIP(prefix.Prefix.Addr)
	return ip != nil && ip.To4() == nil
}

// prefixWithinCGNAT reports whether every address of prefix is inside
// 100.64.0.0/10. A wider or shifted network is not a proof.
func prefixWithinCGNAT(prefix net.IPNet) bool {
	ones, bits := prefix.Mask.Size()
	if bits != 32 || ones < 10 || ones > 32 || len(prefix.IP) != net.IPv4len {
		return false
	}
	cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}
	first := prefix.IP.Mask(prefix.Mask)
	if !cgnat.Contains(first) {
		return false
	}
	last := make(net.IP, len(first))
	copy(last, first)
	for i := range last {
		last[i] |= ^prefix.Mask[i]
	}
	return cgnat.Contains(last)
}

func validIfname(name string) bool {
	if name == "" || len(name) > 15 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_' || r == '.' || r == '-' || r == ':':
		default:
			return false
		}
	}
	return true
}
