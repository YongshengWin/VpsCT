package nft

import (
	"encoding/json"
	"maps"
	"net/netip"
)

// Other nft sets may have composite types and arbitrary element shapes.
// Interpret only the sets referenced by the sshd rules in this snapshot.
type ingressSet struct {
	Family string          `json:"family"`
	Table  string          `json:"table"`
	Name   string          `json:"name"`
	Type   json.RawMessage `json:"type"`
	Flags  json.RawMessage `json:"flags"`
	Elem   json.RawMessage `json:"elem"`
}

// Fail2ban's sshd allports action intentionally denies banned sources access
// to node ports too. Prove the denial is scoped to a plain set of individual
// source addresses, not that the set is currently empty. The earlier input
// hook keeps enforcing those bans independently of our port allowances.
func fail2banInputCompatible(c *ingressEntry, rules []*ingressEntry, objects []ingressObject, ports map[string]map[int]bool) bool {
	if c.Family != "inet" || c.Table != "f2b-table" || c.Name != "f2b-chain" ||
		c.Type != "filter" || c.Hook != "input" || string(c.Prio) != "-1" || c.Policy != "accept" || len(rules) == 0 {
		return false
	}
	for i, r := range rules {
		// Other jails in this chain still need the usual port proof.
		if !fail2banSSHDRule(r, objects) && !chainDestinationPortsDisjoint(rules[i:i+1], ports) {
			return false
		}
	}
	return true
}

func fail2banSSHDRule(r *ingressEntry, objects []ingressObject) bool {
	if len(r.Expr) != 3 || len(r.Expr[2]) != 1 {
		return false
	}
	// nft can render IPPROTO_TCP by name or by number.
	proto := fail2banMatch(r.Expr[0], "meta", map[string]string{"key": "l4proto"})
	if proto != `"tcp"` && proto != "6" {
		return false
	}
	var reject map[string]string
	if json.Unmarshal(r.Expr[2]["reject"], &reject) != nil || len(reject) != 2 || reject["expr"] != "port-unreachable" {
		return false
	}
	var family, setName, setType string
	switch reject["type"] {
	case "icmp":
		family, setName, setType = "ip", "addr-set-sshd", `"ipv4_addr"`
	case "icmpv6":
		family, setName, setType = "ip6", "addr6-set-sshd", `"ipv6_addr"`
	default:
		return false
	}
	source := fail2banMatch(r.Expr[1], "payload", map[string]string{"protocol": family, "field": "saddr"})
	if source != `"@`+setName+`"` {
		return false
	}
	found := false
	for _, obj := range objects {
		s := obj.Set
		if s == nil || s.Family != r.Family || s.Table != r.Table || s.Name != setName {
			continue
		}
		if found || string(s.Type) != setType || len(s.Flags) != 0 {
			return false
		}
		found = true
		var members []netip.Addr
		if s.Elem != nil && (json.Unmarshal(s.Elem, &members) != nil || members == nil) {
			return false
		}
		for _, addr := range members {
			if !addr.IsValid() || addr.Zone() != "" || addr.Is4In6() || addr.Is4() != (family == "ip") {
				return false
			}
		}
	}
	return found
}

func fail2banMatch(expr map[string]json.RawMessage, kind string, fields map[string]string) string {
	var m struct {
		Op    string                       `json:"op"`
		Left  map[string]map[string]string `json:"left"`
		Right json.RawMessage              `json:"right"`
	}
	if len(expr) != 1 || json.Unmarshal(expr["match"], &m) != nil || m.Op != "==" ||
		len(m.Left) != 1 || !maps.Equal(m.Left[kind], fields) {
		return ""
	}
	return string(m.Right)
}
