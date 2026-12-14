package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/networkconfig"
)

// This server has never had a node, a listener or a network requirement.
func emptyForwardServer(t *testing.T, s *Store, host string) (domain.Server, agentproto.Diagnostics) {
	t.Helper()
	ctx := context.Background()
	server := domain.Server{Name: host, PublicHost: host, Enabled: true}
	if err := s.CreateServer(ctx, &server); err != nil {
		t.Fatal(err)
	}
	diag := agentproto.Diagnostics{
		SecurityVersion: 1, SecurityPolicy: true, NetworkConfigureAllowed: true, Nftables: true, Systemd: true,
		NetworkBindingVersion: 1, NetworkForwardVersion: 1, ForwardUDPVersion: networkconfig.ForwardUDPVersion, NetworkEgressVersion: 1, ForwardTransportVersion: 1,
		Cores: []agentproto.CoreStatus{{Name: "sing-box"}},
	}
	writeNetworkDiagnostics(t, s, server.ID, diag)
	snapshot := networkFixture()
	nic := &snapshot.Interfaces[0]
	nic.Up, nic.Carrier = true, true
	nic.Addresses = []string{"192.0.2.1/24"}
	nic.UsableAddresses = nic.Addresses
	if err := s.IngestNetwork(ctx, server.ID, snapshot); err != nil {
		t.Fatal(err)
	}
	return server, diag
}

func firstForwardRequest(id int64) PortForwardRequest {
	f := forwardFixture(id, 0)
	f.Config.TargetHost = "203.0.113.10"
	return PortForwardRequest{Action: "create", ID: strings.Repeat("a", 32), ServerID: id, Name: f.Name, Config: &f.Config, Enabled: true}
}

func TestFirstForwardRequiresUnambiguousUninstalledCore(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	server, diag := emptyForwardServer(t, s, "203.0.113.11")
	in := firstForwardRequest(server.ID)
	if v, err := s.NetworkCapabilities(ctx, server.ID); err != nil || v.Ready {
		t.Fatal("normal capabilities must remain strict", err)
	}
	v, err := s.PreviewPortForward(ctx, in)
	if err != nil || !v.Ready || v.ResolvedListenPort == 0 || in.Config.ListenPort != 0 || len(v.Impact.Nodes) != 0 {
		t.Fatal(v, err)
	}
	found := false
	for _, c := range v.Checks {
		if c.Code == "installed_core" {
			found = c.Ready && strings.Contains(c.Message, "首次自动安装锁定版本 "+v.PinnedCoreVersion)
		}
	}
	if !found {
		t.Fatal("preview must disclose first installation")
	}
	in.ExpectedImpact = v.Impact.Token
	if _, err = s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrForwardRequest) || !strings.Contains(err.Error(), "resolved_listen_port") {
		t.Fatal("commit must require the resolved port", err)
	}
	in.Config.ListenPort = v.ResolvedListenPort + 1
	if _, err = s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrNetworkImpactChanged) {
		t.Fatal("impact not bound to port", err)
	}
	in.Config.ListenPort = v.ResolvedListenPort
	empty := diag.Cores[0]
	installed := agentproto.CoreStatus{Name: empty.Name, Installed: true, Version: v.PinnedCoreVersion}
	for name, cores := range map[string][]agentproto.CoreStatus{
		"missing":                nil,
		"old":                    {{Name: empty.Name, Installed: true, Version: "1.13.21"}},
		"unknown_version":        {{Name: empty.Name, Installed: true}},
		"residual_version":       {{Name: empty.Name, Version: v.PinnedCoreVersion}},
		"duplicate_empty":        {empty, empty},
		"contradictory":          {empty, installed},
		"contradictory_reversed": {installed, empty},
	} {
		t.Run(name, func(t *testing.T) {
			bad := diag
			bad.Cores = cores
			writeNetworkDiagnostics(t, s, server.ID, bad)
			if got, err := s.PreviewPortForward(ctx, in); err != nil || got.Ready {
				t.Fatal("admitted an unsafe installation", err)
			}
			if _, err := s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrNetworkNotReady) {
				t.Fatal("commit did not recheck core state", err)
			}
		})
	}
	diag.SecurityPaused = true
	writeNetworkDiagnostics(t, s, server.ID, diag)
	if got, err := s.PreviewPortForward(ctx, in); err != nil || got.Ready {
		t.Fatal("first install bypassed local policy", err)
	}
	diag.SecurityPaused = false
	writeNetworkDiagnostics(t, s, server.ID, diag)
	if err := s.SetSettings(ctx, map[string]string{domain.SettingSingBoxVersion: "1.11.0"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PreviewPortForward(ctx, in); err != nil || got.Ready {
		t.Fatal("first install bypassed unsupported pin", err)
	}
}

func TestFirstForwardAllocatesNATPortForRequestedTransports(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	server, diag := emptyForwardServer(t, s, "203.0.113.11")
	server.IsNAT = true
	if err := s.UpdateServer(ctx, &server); err != nil {
		t.Fatal(err)
	}
	in := firstForwardRequest(server.ID)
	if _, err := s.PreviewPortForward(ctx, in); !errors.Is(err, ErrNATMappingRequired) {
		t.Fatal("unconfirmed NAT mapping", err)
	}
	config := &natconfig.Config{Schema: 1, Mappings: []natconfig.Mapping{
		{PublicPort: 30000, LocalPort: 10000, Network: "tcp", Count: 2},
		{PublicPort: 30002, LocalPort: 30000, Network: "udp", Count: 1},
		{PublicPort: 30003, LocalPort: 10003, Network: "udp", Count: 2},
		{PublicPort: 30005, LocalPort: 10005, Network: "both", Count: 2},
	}}
	diag.NAT = &agentproto.NATStatus{Version: 2, Source: "local", Configured: true, Status: "applied", Config: config}
	writeNetworkDiagnostics(t, s, server.ID, diag)
	for port, transport := range map[int]string{30001: "udp", 30002: "udp", 30005: "tcp"} {
		if _, err := s.SaveUnavailablePort(ctx, UnavailablePort{ServerID: server.ID, Port: port, Transport: transport}, domain.AuditEvent{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		network string
		port    int
		id      string
	}{
		{"tcp", 30001, "a"}, {"udp", 30003, "b"}, {"udp", 30004, "c"}, {"both", 30006, "d"},
	} {
		in = firstForwardRequest(server.ID)
		in.ID, in.Config.Network = strings.Repeat(tc.id, 32), tc.network
		if tc.network != "tcp" {
			in.Config.MaxUDPSessions, in.Config.UDPIdleSeconds = 16, 30
		}
		if tc.network == "udp" {
			in.Config.MaxTCPConnections = 0
		}
		v, err := s.PreviewPortForward(ctx, in)
		if err != nil || !v.Ready || v.ResolvedListenPort != tc.port {
			t.Fatalf("%s port=%d err=%v checks=%+v", tc.network, v.ResolvedListenPort, err, v.Checks)
		}
		in.Config.ListenPort, in.ExpectedImpact = v.ResolvedListenPort, v.Impact.Token
		op, err := s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{})
		if err != nil || op.Status != "queued" {
			t.Fatal(op, err)
		}
	}
	in.Config.ListenPort = 0
	if _, err := s.PreviewPortForward(ctx, in); !errors.Is(err, ErrListenPortConflict) {
		t.Fatal("exhausted NAT pool must not fall back to an unmapped port", err)
	}
}

func TestFirstForwardTransportEgress(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"ss2022", "node"} {
		t.Run(kind, func(t *testing.T) {
			s := openTest(t)
			server, diag := emptyForwardServer(t, s, "203.0.113.11")
			dns := networkconfig.Resolver{Transport: "udp", Address: "203.0.113.53", Port: 53}
			outer := networkconfig.Direct{Family: "ipv4", DNS: dns}
			eg := EgressProfileRequest{Action: "create", ID: strings.Repeat("b", 32), ServerID: server.ID, Name: kind, Kind: kind, Enabled: true, Credentials: &networkconfig.SOCKS5Credentials{}}
			if kind == "ss2022" {
				eg.Config, _ = json.Marshal(networkconfig.SS2022{Server: "198.51.100.2", ServerPort: 8388, Method: "2022-blake3-aes-128-gcm", Family: "ipv4", DNS: dns, Outer: outer, ConnectTimeoutSeconds: 10})
				eg.Credentials.Password = base64.StdEncoding.EncodeToString(make([]byte, 16))
			} else {
				dns.Transport = "tcp"
				eg.Config, _ = json.Marshal(networkconfig.ProxyNode{NodeID: 1, Protocol: "http", Server: "198.51.100.2", ServerPort: 8080, Family: "ipv4", DNS: dns, Outer: outer, ConnectTimeoutSeconds: 10})
				eg.Credentials.OutboundJSON = `{"type":"http"}`
			}
			profile, err := s.RequestEgressProfile(ctx, eg, domain.AuditEvent{})
			if err != nil {
				t.Fatal(err)
			}
			in := firstForwardRequest(server.ID)
			in.Config.EgressProfileID, in.Config.EgressRevision = profile.ResourceID, profile.ResourceRevision
			v, err := s.PreviewPortForward(ctx, in)
			if err != nil || !v.Ready {
				t.Fatal(v.Checks, err)
			}
			in.Config.ListenPort, in.ExpectedImpact = v.ResolvedListenPort, v.Impact.Token
			op, err := s.RequestReviewedPortForward(ctx, in, domain.AuditEvent{})
			if err != nil {
				t.Fatal(err)
			}
			specs, err := s.DesiredForwards(ctx, server.ID)
			if err != nil || len(specs) != 1 || specs[0].Blocked || specs[0].ForwardID != op.ResourceID || specs[0].ValidateTargetSelection() != nil ||
				(kind == "node" && specs[0].ProxyNode == nil) || (kind == "ss2022" && specs[0].SS2022 == nil) {
				t.Fatal("missing or invalid desired transport", err)
			}
			if version, err := s.NetworkEgressVersion(ctx, server.ID); err != nil || version != 1 {
				t.Fatal("missing persistent egress requirement", version, err)
			}
			eg.Action, eg.ProfileID, eg.ServerID, eg.ExpectedRevision, eg.Credentials = "update", profile.ResourceID, 0, 1, nil
			eg.ID, eg.Enabled = strings.Repeat("c", 32), false
			if _, err = s.RequestEgressProfile(ctx, eg, domain.AuditEvent{}); err != nil {
				t.Fatal(err)
			}
			eg.ID, eg.Enabled, eg.ExpectedRevision = strings.Repeat("d", 32), true, 2
			stale := diag
			stale.Cores = []agentproto.CoreStatus{{Name: "sing-box", Installed: true, Version: "1.13.21"}}
			writeNetworkDiagnostics(t, s, server.ID, stale)
			if _, err = s.RequestEgressProfile(ctx, eg, domain.AuditEvent{}); !errors.Is(err, ErrNetworkNotReady) {
				t.Fatal("enabled transport over stale core", err)
			}
			writeNetworkDiagnostics(t, s, server.ID, diag)
			if _, err = s.RequestEgressProfile(ctx, eg, domain.AuditEvent{}); err != nil {
				t.Fatal("failed to enable a forward-only egress", err)
			}
		})
	}
}
