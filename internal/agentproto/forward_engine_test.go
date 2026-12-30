package agentproto

import (
	"encoding/json"
	"strings"
	"testing"

	"ctlvps/internal/networkconfig"
)

// The engine travels only with a forward that uses nftables. Every other
// state keeps its bytes, and therefore its hash, for agents which recompute
// it from the fields they know.
func TestForwardEngineWireContract(t *testing.T) {
	forward := func() ForwardSpec {
		return ForwardSpec{ForwardID: 1, Revision: 1, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24443, Network: "both", TargetHost: "192.0.2.2", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32, MaxUDPSessions: 16, UDPIdleSeconds: 30}}
	}
	state := func(f ForwardSpec) *DesiredState {
		d := &DesiredState{ServerID: 1, Revision: 1, NetworkBindingVersion: NetworkBindingVersion, NetworkForwardVersion: NetworkForwardVersion, Forwards: []ForwardSpec{f}}
		d.Hash = ContentHash(d)
		return d
	}
	shared := state(forward())
	wire, _ := json.Marshal(shared)
	if strings.Contains(string(wire), "engine") || strings.Contains(string(wire), "nftables") {
		t.Fatalf("a sing-box forward changed on the wire: %s", wire)
	}
	if shared.UsesForwardNftables() || shared.CapabilityVersion("forward_nftables") != 0 {
		t.Fatal("a sing-box forward requires the kernel engine")
	}

	kernel := forward()
	kernel.Engine = "nftables"
	d := state(kernel)
	if d.CapabilityVersion("forward_nftables") != 1 {
		t.Fatal("a kernel forward does not require its capability")
	}
	if err := ValidateDesired(d, 1, 0, ""); err == nil {
		t.Fatal("a kernel forward was admitted without its version")
	}
	d.ForwardNftablesVersion = 1
	d.Hash = ContentHash(d)
	// UDP in the kernel needs neither the session manager nor a sing-box
	// version: this state declares none.
	if err := ValidateDesired(d, 1, 0, ""); err != nil {
		t.Fatal("a kernel forward was rejected:", err)
	}
	if d.Hash == shared.Hash {
		t.Fatal("the engine does not participate in the hash")
	}
	for name, edit := range map[string]func(*ForwardSpec){
		"unknown engine": func(f *ForwardSpec) { f.Engine = "iptables" },
		"domain target":  func(f *ForwardSpec) { f.Config.TargetHost = "example.com" },
		"ipv6 target":    func(f *ForwardSpec) { f.Config.TargetHost = "2001:db8::1" },
		"proxied egress": func(f *ForwardSpec) {
			f.Config.EgressProfileID, f.Config.EgressRevision = 1, 1
			f.SOCKS5 = &SOCKS5Egress{}
		},
	} {
		bad := kernel
		edit(&bad)
		d := state(bad)
		d.ForwardNftablesVersion = 1
		d.Hash = ContentHash(d)
		if err := ValidateDesired(d, 1, 0, ""); err == nil {
			t.Fatal("admitted", name)
		}
	}
	// The declaration cannot be sent on its own.
	empty := state(forward())
	empty.ForwardNftablesVersion = 1
	empty.Hash = ContentHash(empty)
	if err := ValidateDesired(empty, 1, 0, ""); err == nil {
		t.Fatal("a kernel declaration without a kernel forward was admitted")
	}
	// A blocked or retired kernel forward still names its engine, so only a
	// capable agent cleans it up; its configuration is no longer judged.
	retired := kernel
	retired.Blocked, retired.Retired = true, true
	retired.Config.TargetHost = "example.com"
	d = state(retired)
	d.ForwardNftablesVersion = 1
	d.Hash = ContentHash(d)
	if err := ValidateDesired(d, 1, 0, ""); err != nil {
		t.Fatal("a retired kernel forward was rejected:", err)
	}
}
