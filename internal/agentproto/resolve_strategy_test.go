package agentproto

import (
	"encoding/json"
	"strings"
	"testing"

	"ctlvps/internal/networkconfig"
)

func TestDesiredResolveStrategyWireContract(t *testing.T) {
	state := func(strategy string, ipv4Only bool, overrides ...string) *DesiredState {
		d := &DesiredState{ServerID: 1, Revision: 1, IPv4Only: ipv4Only, ResolveStrategy: strategy, Nodes: []NodeSpec{}}
		for i, override := range overrides {
			d.Nodes = append(d.Nodes, NodeSpec{NodeID: int64(i + 1), Name: "fixture", Protocol: "ss", Core: "singbox", ListenPort: 21000 + i, ResolveStrategy: override, Params: map[string]any{"password": "wire-fixture", "method": "aes-128-gcm"}})
		}
		d.Hash = ContentHash(d)
		return d
	}
	for _, base := range []*DesiredState{state("", false), state("", true), state("", false, "")} {
		raw, _ := json.Marshal(base)
		if strings.Contains(string(raw), "resolve_strategy") || base.UsesResolveStrategy() {
			t.Fatal("default strategy changed the payload seen by existing agents")
		}
		if err := ValidateDesired(base, 1, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	base := state("", false)
	for _, good := range []*DesiredState{
		state(networkconfig.PreferIPv6, false), state(networkconfig.IPv6Only, false),
		state("", false, networkconfig.PreferIPv4), state("", false, networkconfig.IPv4Only), state(networkconfig.IPv6Only, false, networkconfig.PreferIPv6),
	} {
		if err := ValidateDesired(good, 1, 0, ""); err != nil || good.Hash == base.Hash || !good.UsesResolveStrategy() {
			t.Fatalf("strategy %q rejected or not part of the digest: %v", good.ResolveStrategy, err)
		}
	}
	// The default and the restriction are always encoded as absence, and a
	// node cannot loosen the server restriction.
	for _, bad := range []*DesiredState{
		state(networkconfig.PreferIPv6, true), state(networkconfig.IPv6Only, true), state(networkconfig.PreferIPv4, false), state(networkconfig.IPv4Only, false), state("ipv6", false),
		state("", true, networkconfig.PreferIPv6), state("", true, networkconfig.IPv4Only), state("", false, "ipv6"),
	} {
		if err := ValidateDesired(bad, 1, 0, ""); err == nil {
			t.Fatalf("accepted strategy %q with ipv4_only=%v", bad.ResolveStrategy, bad.IPv4Only)
		}
	}
}
