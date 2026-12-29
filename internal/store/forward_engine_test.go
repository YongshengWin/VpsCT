package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

func engineState(version int, kernel *agentproto.ForwardKernelStatus) networkReadinessState {
	state := networkReadinessState{forwardKernel: kernel, inventory: &agentproto.NetworkSnapshot{Interfaces: []agentproto.NetworkInterface{
		{ID: strings.Repeat("1", 32), Name: "eth0", DefaultIPv4: true}, {ID: strings.Repeat("2", 32), Name: "eth1"}}}}
	state.view.ForwardNftablesVersion = version
	return state
}

// Exactly when auto picks the kernel, and what an explicit choice gets.
func TestChooseForwardEngine(t *testing.T) {
	ready := &agentproto.ForwardKernelStatus{Ready: true, Interface: "eth0"}
	base := networkconfig.Forward{ListenMode: "all", ListenPort: 24001, Network: "both", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 8, MaxUDPSessions: 8, UDPIdleSeconds: 30}
	onDefault := &networkconfig.Direct{InterfaceID: strings.Repeat("1", 32), Family: "dual"}
	for _, tc := range []struct {
		name      string
		edit      func(*networkconfig.Forward)
		egress    string
		direct    *networkconfig.Direct
		state     networkReadinessState
		effective string // what auto chooses
		why       string // part of the reason auto gives, and of the refusal of explicit nftables
	}{
		{"default route", nil, networkconfig.ForwardEgressDefault, nil, engineState(1, ready), "nftables", ""},
		{"direct profile on the default interface", nil, networkconfig.ForwardEgressDirect, onDefault, engineState(1, ready), "nftables", ""},
		{"direct profile without an interface", nil, networkconfig.ForwardEgressDirect, &networkconfig.Direct{Family: "ipv4"}, engineState(1, ready), "nftables", ""},
		{"tcp only", func(f *networkconfig.Forward) { f.Network, f.MaxUDPSessions, f.UDPIdleSeconds = "tcp", 0, 0 }, "", nil, engineState(1, ready), "nftables", ""},
		{"ipv4 source restriction", func(f *networkconfig.Forward) {
			f.SourceMode, f.SourceCIDRs = "cidr", []string{"198.51.100.0/24", "2001:db8::/48"}
		}, "", nil, engineState(1, ready), "nftables", ""},

		{"domain target", func(f *networkconfig.Forward) { f.TargetHost = "example.com" }, "", nil, engineState(1, ready), "singbox", "域名"},
		{"ipv6 target", func(f *networkconfig.Forward) { f.TargetHost = "2001:db8::1" }, "", nil, engineState(1, ready), "singbox", "IPv6"},
		{"private target", func(f *networkconfig.Forward) { f.TargetHost = "10.0.0.8" }, "", nil, engineState(1, ready), "singbox", "内网"},
		{"listen address", func(f *networkconfig.Forward) { f.ListenMode, f.ListenAddress = "address", "192.0.2.1" }, "", nil, engineState(1, ready), "singbox", ""},
		{"ipv6 sources only", func(f *networkconfig.Forward) { f.SourceMode, f.SourceCIDRs = "cidr", []string{"2001:db8::/48"} }, "", nil, engineState(1, ready), "singbox", "IPv4 客户端"},
		{"proxied egress", nil, networkconfig.ForwardEgressProxied, nil, engineState(1, ready), "singbox", "SOCKS5"},
		{"ipv6 direct profile", nil, networkconfig.ForwardEgressDirect, &networkconfig.Direct{Family: "ipv6"}, engineState(1, ready), "singbox", "IPv4"},
		{"direct profile on another interface", nil, networkconfig.ForwardEgressDirect, &networkconfig.Direct{InterfaceID: strings.Repeat("2", 32), Family: "dual"}, engineState(1, ready), "singbox", "策略路由"},
		{"agent without the engine", nil, "", nil, engineState(0, nil), "singbox", "升级 agent"},
		{"agent silent about the host", nil, "", nil, engineState(1, nil), "singbox", "就绪状态"},
		{"host firewall refuses", nil, "", nil, engineState(1, &agentproto.ForwardKernelStatus{Interface: "eth0", Reason: "[forward_policy_unsupported] docker"}), "singbox", "forward_policy_unsupported"},
	} {
		cfg := base
		if tc.edit != nil {
			tc.edit(&cfg)
		}
		f := domain.PortForward{ServerID: 1, Name: "f", Enabled: true, Config: cfg}
		auto := chooseForwardEngine(f, "auto", tc.egress, tc.direct, tc.state)
		if auto.Effective != tc.effective || auto.Requested != "auto" || auto.Reason == "" || auto.Unavailable != "" || !strings.Contains(auto.Reason, tc.why) {
			t.Fatalf("%s: auto %+v", tc.name, auto)
		}
		if (auto.Effective == "nftables") != (len(auto.Differences) > 0) {
			t.Fatalf("%s: differences are stated for the kernel engine only: %+v", tc.name, auto)
		}
		// An explicit choice is never replaced by another engine.
		explicit := chooseForwardEngine(f, "nftables", tc.egress, tc.direct, tc.state)
		if explicit.Effective != "nftables" || (explicit.Unavailable == "") != (tc.effective == "nftables") || !strings.Contains(explicit.Unavailable, tc.why) {
			t.Fatalf("%s: explicit nftables %+v", tc.name, explicit)
		}
		shared := chooseForwardEngine(f, "singbox", tc.egress, tc.direct, tc.state)
		if shared.Effective != "singbox" || shared.Unavailable != "" || len(shared.Differences) != 0 {
			t.Fatalf("%s: explicit sing-box %+v", tc.name, shared)
		}
	}
	moved := chooseForwardEngine(domain.PortForward{ServerID: 1, Config: base, EffectiveEngine: "singbox"}, "auto", "", nil, engineState(1, ready))
	if moved.Previous != "singbox" || moved.Effective != "nftables" {
		t.Fatalf("an engine change is not shown: %+v", moved)
	}
	same := chooseForwardEngine(domain.PortForward{ServerID: 1, Config: base, EffectiveEngine: "nftables"}, "auto", "", nil, engineState(1, ready))
	if same.Previous != "" {
		t.Fatalf("an unchanged engine is reported as a change: %+v", same)
	}
}

// A reload of the shared process lists its own forwards, not those the
// kernel carries.
func TestSingBoxReloadDoesNotListKernelForwards(t *testing.T) {
	var impact NetworkImpact
	addForwardRestarts(&impact, []NetworkImpactForward{
		{ForwardID: 1, Enabled: true}, {ForwardID: 2, Enabled: true, Engine: "nftables"}, {ForwardID: 3, Retired: true}, {ForwardID: 4, Retired: true, Engine: "nftables"},
	})
	if len(impact.Forwards) != 1 || impact.Forwards[0].ForwardID != 1 || impact.RestartCount != 1 {
		t.Fatalf("%+v", impact)
	}
}

// Existing forwards and forwards created inside the controller stay on
// sing-box: the migration default and the internal default agree.
func TestForwardEngineDefaultsKeepSingBox(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	srv, _, _ := egressFixture(t, s)
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 24001, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 8}
	var created domain.PortForward
	if err := s.Tx(ctx, func(tx *sql.Tx) (err error) {
		created, err = s.createPortForward(ctx, tx, domain.PortForward{ServerID: srv.ID, Name: "internal", Enabled: true, Config: cfg})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPortForward(ctx, created.ID)
	if err != nil || got.Engine != "singbox" || got.EffectiveEngine != "singbox" || got.EngineReason == "" {
		t.Fatalf("%+v %v", got, err)
	}
	// A row written before the column existed reads as sing-box.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO port_forwards(server_id,name,config,listen_port,enabled,revision,retired,created_at,updated_at) SELECT server_id,'old',json_set(config,'$.listen_port',24002),24002,enabled,1,0,created_at,updated_at FROM port_forwards WHERE id=?`, created.ID); err != nil {
		t.Fatal(err)
	}
	specs, err := s.DesiredForwards(ctx, srv.ID)
	if err != nil || len(specs) != 2 {
		t.Fatal(specs, err)
	}
	for _, spec := range specs {
		if spec.Engine != "" {
			t.Fatalf("a sing-box forward names an engine on the wire: %+v", spec)
		}
	}
	// An edit that names no engine keeps the stored one.
	if err := s.Tx(ctx, func(tx *sql.Tx) (err error) {
		created, err = s.updatePortForward(ctx, tx, created.ID, created.Revision, "renamed", true, cfg)
		return err
	}); err != nil || created.Engine != "singbox" || created.EffectiveEngine != "singbox" || created.Revision != 2 {
		t.Fatalf("%+v %v", created, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE port_forwards SET engine='iptables' WHERE id=?`, created.ID); err == nil {
		t.Fatal("an unknown engine was stored")
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE port_forwards SET effective_engine='auto' WHERE id=?`, created.ID); err == nil {
		t.Fatal("auto was stored as an effective engine")
	}
}
