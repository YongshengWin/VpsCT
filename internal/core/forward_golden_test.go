package core

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite golden files")

// goldenForwards is the fixture of the shared-process forward path: a node, a
// plain TCP forward, a TCP+UDP forward restricted by source, one through a
// SOCKS5 upstream, plus a blocked and a retired forward which must not listen.
func goldenForwards(t *testing.T) (*agentproto.DesiredState, []agentproto.NodeSpec, []agentproto.ForwardSpec) {
	t.Helper()
	local := func() *networkconfig.Resolved {
		return &networkconfig.Resolved{CollectorID: strings.Repeat("a", 32), BootID: "golden", Sequence: 1, ListenAddress: "::"}
	}
	id := strings.Repeat("1", 32)
	sampled := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	snapshot := &agentproto.NetworkSnapshot{Version: 1, CollectorID: strings.Repeat("a", 32), BootID: "golden", Sequence: 1, SampledAt: sampled, Status: "ok", Interfaces: []agentproto.NetworkInterface{{ID: id, Generation: strings.Repeat("b", 32), Name: "wan1", Index: 2, Kind: "ether", Up: true, Carrier: true, Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"}}}}
	resolver := networkconfig.Resolver{Transport: "tcp", Address: "192.0.2.53", Port: 53}
	upstream := networkconfig.SOCKS5{Server: "192.0.2.2", ServerPort: 1080, Authentication: "none", Family: "dual", DNS: resolver, Outer: networkconfig.Direct{InterfaceID: id, Family: "dual", DNS: resolver}, ConnectTimeoutSeconds: 10}
	plain := agentproto.ForwardSpec{ForwardID: 1, Revision: 1, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24001, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 64}, RuntimeNetwork: local()}
	both := agentproto.ForwardSpec{ForwardID: 2, Revision: 3, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24002, Network: "both", TargetHost: "203.0.113.11", TargetPort: 8443, SourceMode: "cidr", SourceCIDRs: []string{"198.51.100.0/24", "2001:db8::/48"}, MaxTCPConnections: 8, MaxUDPSessions: 16, UDPIdleSeconds: 30}, RuntimeNetwork: local()}
	socks := agentproto.ForwardSpec{ForwardID: 3, Revision: 1, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24003, Network: "tcp", TargetHost: "203.0.113.12", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2, EgressProfileID: 3, EgressRevision: 1}, SOCKS5: &agentproto.SOCKS5Egress{Config: upstream}}
	resolved, err := netinventory.ResolveForwardTransport(socks, snapshot, false, sampled)
	if err != nil {
		t.Fatal(err)
	}
	socks.RuntimeNetwork = &resolved
	blocked := agentproto.ForwardSpec{ForwardID: 4, Revision: 2, Blocked: true, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24004, Network: "tcp", TargetHost: "203.0.113.13", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}, RuntimeNetwork: local()}
	retired := agentproto.ForwardSpec{ForwardID: 5, Revision: 2, Blocked: true, Retired: true, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24005, Network: "tcp", TargetHost: "203.0.113.14", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}}
	ds := &agentproto.DesiredState{ForwardUDPVersion: networkconfig.ForwardUDPVersion, Versions: map[string]agentproto.CoreVersion{"sing-box": {Version: "1.14.1"}}}
	node := agentproto.NodeSpec{NodeID: 7, Core: "singbox", Protocol: "shadowsocks", ListenPort: 24443, Params: map[string]any{"method": "aes-128-gcm", "password": "fixture-only"}}
	return ds, []agentproto.NodeSpec{node}, []agentproto.ForwardSpec{socks, plain, retired, both, blocked}
}

// The rendered shared-process configuration is the delivery contract of the
// sing-box forward engine. The file was written before forwards gained a
// second engine; it must not change when they are routed through an engine.
func TestSingBoxForwardConfigGolden(t *testing.T) {
	ds, nodes, forwards := goldenForwards(t)
	d := &SingBox{UDPAPISecret: strings.Repeat("c", 64)}
	cfg, err := d.BuildResourceConfig(ds, nodes, forwards)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "singbox_forwards.golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("sing-box forward configuration changed:\n%s", got)
	}
}
