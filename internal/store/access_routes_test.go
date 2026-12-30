package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

func accessRouteFixture(t *testing.T, s *Store) AccessRouteRequest {
	t.Helper()
	ctx := context.Background()
	ids := []int64{}
	var landing domain.Node
	for i := 0; i < 3; i++ {
		nr, diag, _ := readyNetworkFixture(t, s)
		n, _ := s.GetNode(ctx, nr.NodeID)
		diag.NetworkForwardVersion = 1
		diag.ForwardPrivateVersion = 1
		diag.ForwardUDPVersion = 1
		writeNetworkDiagnostics(t, s, *n.ServerID, diag)
		ids = append(ids, *n.ServerID)
		landing = n
	}
	// Only documentation ranges, never a local target or historical server address.
	in := AccessRouteRequest{ID: strings.Repeat("d", 32), Name: "test route", EntryServerID: ids[0], IXServerID: ids[1], LandingNodeID: landing.ID, EntryPort: 24501, IXPort: 24502, AdvertiseHost: "entry.example.test", IXHost: "203.0.113.20", LandingHost: "203.0.113.30", Network: "tcp", SourceMode: "all", SourceCIDRs: []string{}}
	return in
}
func createTestRoute(t *testing.T, s *Store, in AccessRouteRequest) AccessRoute {
	t.Helper()
	ctx := context.Background()
	v, err := s.PreviewAccessRoute(ctx, in)
	if err != nil || !v.Ready {
		t.Fatalf("preview: ready=%v err=%v checks=%+v / %+v", v.Ready, err, v.Entry.Checks, v.IX.Checks)
	}
	in = v.Candidate
	in.ExpectedImpact = v.Token
	r, err := s.CreateAccessRoute(ctx, in, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func applyRouteSource(t *testing.T, s *Store, r AccessRoute) {
	t.Helper()
	ctx := context.Background()
	n, err := s.GetNode(ctx, r.Request.LandingNodeID)
	if err != nil {
		t.Fatal(err)
	}
	sv, _ := s.GetServer(ctx, *n.ServerID)
	rec := applicationPublish(t, s, sv, []domain.Node{n}, "a")
	if err = s.RecordNodeApplications(ctx, sv.ID, rec.Revision, rec.Hash, "applied", nil, 0); err != nil {
		t.Fatal(err)
	}
}
func acknowledgeRouteServer(t *testing.T, s *Store, id int64) {
	t.Helper()
	ctx := context.Background()
	g, err := s.NetworkGeneration(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := s.LatestDesiredState(ctx, id)
	wanted := &agentproto.DesiredState{ServerID: id, NetworkGeneration: g, Hash: strings.Repeat("a", 64)}
	rec, _, err := s.PublishDesired(ctx, latest.Revision, wanted, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE agents SET applied_revision=?,applied_hash=?,apply_error='' WHERE server_id=?`, rec.Revision, rec.Hash, id); err != nil {
		t.Fatal(err)
	}
}
func advanceRoute(t *testing.T, s *Store, r AccessRoute) AccessRoute {
	t.Helper()
	if err := s.ReconcileAccessRoute(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.AccessRoute(context.Background(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAccessRouteFirstInstall(t *testing.T) {
	for _, tc := range []struct {
		name       string
		relay, raw bool
	}{
		{"direct", false, false}, {"relay", true, false},
		{"raw_direct", false, true}, {"raw_relay", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			entry, _ := emptyForwardServer(t, s, "203.0.113.11")
			in := AccessRouteRequest{ID: strings.Repeat("f", 32), Name: tc.name, EntryServerID: entry.ID,
				LandingHost: "203.0.113.30", Network: "tcp", SourceMode: "all"}
			if tc.relay {
				ix, _ := emptyForwardServer(t, s, "203.0.113.20")
				in.IXServerID = ix.ID
			}
			if tc.raw {
				in.LandingPort = 443
			} else {
				landing, _, _ := readyNetworkFixture(t, s)
				in.LandingNodeID = landing.NodeID
			}
			r := createTestRoute(t, s, in)
			if r.Request.EntryPort == 0 || (tc.relay && r.Request.IXPort == 0) || (r.SubscriptionID == nil) != tc.raw {
				t.Fatal("invalid route listener or subscription")
			}
			if !tc.raw {
				applyRouteSource(t, s, r)
			}
			if tc.relay {
				r = advanceRoute(t, s, r)
				if r.Stage != "pending_ix" {
					t.Fatal(r.Stage, r.Message)
				}
				acknowledgeRouteServer(t, s, in.IXServerID)
			}
			r = advanceRoute(t, s, r)
			if r.Stage != "pending_entry" {
				t.Fatal(r.Stage, r.Message)
			}
			acknowledgeRouteServer(t, s, in.EntryServerID)
			if r = advanceRoute(t, s, r); r.Stage != "applied" {
				t.Fatal(r.Stage, r.Message)
			}
		})
	}
}

func TestAccessRouteCreationIsAtomicReviewedAndIdempotent(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := accessRouteFixture(t, s)
	v, err := s.PreviewAccessRoute(ctx, in)
	if err != nil || !v.Ready {
		t.Fatal(v, err)
	}
	in = v.Candidate
	in.ExpectedImpact = v.Token
	if _, err = s.db.Exec(`CREATE TRIGGER fail_route_audit BEFORE INSERT ON audit_log WHEN NEW.action='route.create' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateAccessRoute(ctx, in, domain.AuditEvent{}); err == nil {
		t.Fatal("partial request survived audit failure")
	}
	for _, table := range []string{"access_routes", "port_forwards", "subscriptions"} {
		var n int
		if err = s.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
	s.db.Exec(`DROP TRIGGER fail_route_audit`)
	r, err := s.CreateAccessRoute(ctx, in, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := s.CreateAccessRoute(ctx, in, domain.AuditEvent{})
	if err != nil || repeat.ID != r.ID || repeat.EntryForwardID != r.EntryForwardID {
		t.Fatal("retry duplicated route", repeat, err)
	}
	in.Name = "changed"
	if _, err = s.CreateAccessRoute(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrNetworkOperationConflict) {
		t.Fatal("id reused", err)
	}
	for _, id := range []int64{r.EntryForwardID, r.IXForwardID} {
		f, _ := s.GetPortForward(ctx, id)
		if f.Enabled {
			t.Fatal("unreviewed early listener")
		}
		cfg := f.Config
		_, err = s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("f", 32), Action: "update", ForwardID: id, ExpectedRevision: f.Revision, Name: f.Name, Enabled: true, Config: &cfg}, domain.AuditEvent{})
		if !errors.Is(err, ErrRouteOwned) {
			t.Fatal("segment escaped route ownership", err)
		}
	}
	if err = s.DeleteNode(ctx, r.Request.LandingNodeID); !errors.Is(err, ErrAccessRouteInUse) {
		t.Fatal("active source deleted", err)
	}
	if err = s.DeleteServer(ctx, r.Request.IXServerID); !errors.Is(err, ErrAccessRouteInUse) {
		t.Fatal("active IX deleted", err)
	}
}
func TestAccessRouteRechecksPreviewAndRejectsUnsupportedSource(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := accessRouteFixture(t, s)
	v, err := s.PreviewAccessRoute(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in = v.Candidate
	in.ExpectedImpact = v.Token
	f := forwardFixture(in.EntryServerID, in.EntryPort)
	if _, err = s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("c", 32), Action: "create", ServerID: f.ServerID, Name: f.Name, Enabled: false, Config: &f.Config}, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateAccessRoute(ctx, in, domain.AuditEvent{}); !errors.Is(err, ErrNetworkImpactChanged) {
		t.Fatal("stale plan accepted", err)
	}
	in.ID = strings.Repeat("b", 32)
	in.EntryPort = 24510
	in.LandingPort++
	if _, err = s.PreviewAccessRoute(ctx, in); !errors.Is(err, ErrAccessRoute) {
		t.Fatal("unrelated target port accepted", err)
	}
}
func TestAccessRouteOrdersApplicationAndGatesStaleCredentials(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	r := createTestRoute(t, s, accessRouteFixture(t, s))
	r = advanceRoute(t, s, r)
	if r.Stage != "blocked" {
		t.Fatal(r.Stage)
	}
	if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || ok {
		t.Fatal("unapplied route visible", err)
	}
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_ix" {
		t.Fatal(r.Stage)
	}
	ef, _ := s.GetPortForward(ctx, r.EntryForwardID)
	xf, _ := s.GetPortForward(ctx, r.IXForwardID)
	if ef.Enabled || !xf.Enabled {
		t.Fatal("entry enabled before IX")
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_ix" {
		t.Fatal("publication mistaken for application", r.Stage)
	}
	acknowledgeRouteServer(t, s, r.Request.IXServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_entry" {
		t.Fatal(r.Stage)
	}
	if _, _, ok, _ := s.AccessRouteLanding(ctx, r.ID); ok {
		t.Fatal("entry receipt missing")
	}
	acknowledgeRouteServer(t, s, r.Request.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatal(r.Stage)
	}
	// Controller observations can age while the acknowledged data path keeps
	// running. Do not turn agent liveness into an automatic traffic outage.
	old := fmtTime(s.Now().Add(-3 * time.Minute))
	if _, err := s.db.Exec(`UPDATE agents SET last_seen_at=? WHERE server_id IN (?,?)`, old, r.Request.EntryServerID, r.Request.IXServerID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE network_snapshots SET received_at=? WHERE server_id IN (?,?)`, old, r.Request.EntryServerID, r.Request.IXServerID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || !ok {
		t.Fatal("management liveness withdrew acknowledged path", err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatal("management liveness closed data path", r.Stage)
	}
	now := fmtTime(s.Now())
	s.db.Exec(`UPDATE agents SET last_seen_at=?`, now)
	s.db.Exec(`UPDATE network_snapshots SET received_at=?`, now)
	_, n, ok, err := s.AccessRouteLanding(ctx, r.ID)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	n.Params = json.RawMessage(`{"cipher":"2022-blake3-aes-128-gcm","password":"rotated-test-only"}`)
	n.ServerParams = json.RawMessage(`{"method":"2022-blake3-aes-128-gcm","password":"rotated-test-only"}`)
	if err = s.UpdateNodeCredentials(ctx, &n); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err = s.AccessRouteLanding(ctx, r.ID); err != nil || ok {
		t.Fatal("stale receipt revived rotated source", err)
	}
	r = advanceRoute(t, s, r)
	ef, _ = s.GetPortForward(ctx, r.EntryForwardID)
	if ef.Enabled || r.Stage != "blocked" {
		t.Fatal("invalid source did not close entry", r.Stage)
	}
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, r.Request.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatal("cannot recover", r.Stage)
	}
}
func TestAccessRouteStopWaitsForFinalForwardCleanup(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	r := createTestRoute(t, s, accessRouteFixture(t, s))
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, r.Request.IXServerID)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, r.Request.EntryServerID)
	r = advanceRoute(t, s, r)
	if err := s.StopAccessRoute(ctx, r.ID, r.Revision, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "stopping_entry" {
		t.Fatal(r.Stage)
	}
	xf, _ := s.GetPortForward(ctx, r.IXForwardID)
	if xf.Retired {
		t.Fatal("IX cleaned before entry final receipt")
	}
	if _, _, ok, _ := s.AccessRouteLanding(ctx, r.ID); ok {
		t.Fatal("stopping route still exported")
	}
	// Simulate the final accounting transaction deleting the retired forward.
	if _, err := s.db.Exec(`DELETE FROM port_forwards WHERE id=? AND retired=1`, r.EntryForwardID); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "stopping_ix" {
		t.Fatal(r.Stage)
	}
	xf, _ = s.GetPortForward(ctx, r.IXForwardID)
	if !xf.Retired {
		t.Fatal("IX not retired")
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "stopping_ix" {
		t.Fatal("released IX without final accounting")
	}
	s.db.Exec(`DELETE FROM port_forwards WHERE id=? AND retired=1`, r.IXForwardID)
	r = advanceRoute(t, s, r)
	if r.Stage != "retired" {
		t.Fatal(r.Stage)
	}
	if _, err := s.GetNode(ctx, r.Request.LandingNodeID); err != nil {
		t.Fatal("landing node deleted", err)
	}
	if err := s.DeleteServer(ctx, r.Request.EntryServerID); err != nil {
		t.Fatal("retired route retains active dependency", err)
	}
}
func TestPrivateAccessRouteRequiresExactLocalGrants(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := accessRouteFixture(t, s)
	in.IXHost = "10.42.0.2"
	v, err := s.PreviewAccessRoute(ctx, in)
	if err != nil || !v.Ready || !v.WaitingAuthorization {
		t.Fatal("missing deferred authorization", v.Ready, v.WaitingAuthorization, err, v.Entry.Checks)
	}
	r := createTestRoute(t, s, in)
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, r.Request.IXServerID)
	r = advanceRoute(t, s, r)
	ef, _ := s.GetPortForward(ctx, r.EntryForwardID)
	if ef.Enabled {
		t.Fatal("private target opened without local grant")
	}
	a, _ := s.GetAgentByServer(ctx, in.EntryServerID)
	var diag agentproto.Diagnostics
	json.Unmarshal(a.Diagnostics, &diag)
	diag.ForwardGrants = []networkconfig.ForwardGrant{{ForwardID: r.EntryForwardID, EgressProfileID: 0, Address: in.IXHost, Port: r.Request.IXPort}}
	writeNetworkDiagnostics(t, s, in.EntryServerID, diag)
	r = advanceRoute(t, s, r)
	ef, _ = s.GetPortForward(ctx, r.EntryForwardID)
	if !ef.Enabled {
		t.Fatal("matching local grant not used", r.Stage, r.Message)
	}
	acknowledgeRouteServer(t, s, r.Request.EntryServerID)
	r = advanceRoute(t, s, r)
	if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || !ok {
		t.Fatal("authorized route not exported", err)
	}
	diag.ForwardGrants = nil
	writeNetworkDiagnostics(t, s, in.EntryServerID, diag)
	if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || ok {
		t.Fatal("revoked local grant kept subscription live", err)
	}
	r = advanceRoute(t, s, r)
	ef, _ = s.GetPortForward(ctx, r.EntryForwardID)
	if ef.Enabled {
		t.Fatal("revoked grant kept entry intent enabled")
	}
	in.ID = strings.Repeat("e", 32)
	in.EntryPort++
	in.IXPort++
	in.Network = "both"
	v, err = s.PreviewAccessRoute(ctx, in)
	if err == nil && v.Ready {
		t.Fatal("unsupported private UDP admitted")
	}
}

func TestExternalLandingRefreshCannotSilentlyRedirectRoute(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "relay", true: "direct"}[direct], func(t *testing.T) {
			s := openTest(t)
			ctx := context.Background()
			in := accessRouteFixture(t, s)
			if direct {
				in.IXServerID = 0
				in.IXPort = 0
				in.IXHost = ""
			}
			ext := domain.ExternalSubscription{Name: "fixture feed", URL: "https://feed.example.test", Enabled: true}
			if err := s.CreateExternal(ctx, &ext); err != nil {
				t.Fatal(err)
			}
			fresh := []domain.Node{{Name: "external", Protocol: "vless", Server: "landing.example.test", Port: 443, Params: json.RawMessage(`{"uuid":"11111111-1111-1111-1111-111111111111","tls":true}`)}}
			if _, _, _, err := s.ReplaceExternalNodes(ctx, ext.ID, fresh); err != nil {
				t.Fatal(err)
			}
			nodes, err := s.ListNodes(ctx, NodeFilter{ExternalSubID: &ext.ID})
			if err != nil || len(nodes) != 1 {
				t.Fatal(err, nodes)
			}
			in.LandingNodeID = nodes[0].ID
			in.LandingHost = "203.0.113.30"
			in.LandingPort = 0
			r := createTestRoute(t, s, in)
			for i := 0; i < 8; i++ {
				r = advanceRoute(t, s, r)
				acknowledgeRouteServer(t, s, r.Request.EntryServerID)
				if !direct {
					acknowledgeRouteServer(t, s, r.Request.IXServerID)
				}
			}
			if r.Stage != "applied" {
				t.Fatal(r.Stage, r.Message)
			}
			if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || !ok {
				t.Fatal("external node required a managed receipt", err)
			}
			if err := s.DeleteExternal(ctx, ext.ID); !errors.Is(err, ErrAccessRouteInUse) {
				t.Fatal("deleted a live feed", err)
			}
			changed := append([]domain.Node{}, fresh...)
			changed[0].Server = "changed.example.test"
			if _, _, _, err := s.ReplaceExternalNodes(ctx, ext.ID, changed); err != nil {
				t.Fatal(err)
			}
			if _, _, ok, err := s.AccessRouteLanding(ctx, r.ID); err != nil || ok {
				t.Fatal("upstream host change retained live export", err)
			}
			r = advanceRoute(t, s, r)
			if r.Stage != "blocked" {
				t.Fatal("did not close entry", r.Stage)
			}
			// Removing a referenced node must not roll back updates to the whole feed.
			other := domain.Node{Name: "other", Protocol: "ss", Server: "other.example.test", Port: 443, Params: json.RawMessage(`{"cipher":"aes-128-gcm","password":"fixture"}`)}
			if _, _, removed, err := s.ReplaceExternalNodes(ctx, ext.ID, []domain.Node{other}); err != nil || removed != 1 {
				t.Fatal("feed sync blocked by route FK", removed, err)
			}
			missing, err := s.GetNode(ctx, in.LandingNodeID)
			if err != nil || missing.Enabled || !missing.Revoked {
				t.Fatal("missing landing was not revoked", err)
			}
			available, err := s.ListNodes(ctx, NodeFilter{ExternalSubID: &ext.ID, OnlyEnabled: true})
			if err != nil || len(available) != 1 || available[0].Name != "other" {
				t.Fatal("unrelated feed changes lost", err)
			}
		})
	}
}

func TestRouteSourceTransportAndProtocolAreIndependent(t *testing.T) {
	for _, protocol := range []string{"vless", "vmess", "trojan", "anytls", "snell", "ss", "hysteria2", "tuic", "wireguard", "mieru"} {
		t.Run(protocol, func(t *testing.T) {
			n := domain.Node{Source: domain.NodeImported, Protocol: protocol, Server: "landing.example.test", Port: 443, Enabled: true, Params: json.RawMessage(`{"transport":"UDP"}`)}
			in := AccessRouteRequest{EntryServerID: 1, IXServerID: 2, LandingProtocol: protocol, LandingSourceHost: n.Server, LandingPort: n.Port, Network: "tcp"}
			udpOnly := protocol == "hysteria2" || protocol == "tuic" || protocol == "wireguard" || protocol == "mieru"
			if routeSourceValid(n, in) == udpOnly {
				t.Fatal("wrong wire transport admission", protocol)
			}
			in.Network = "both"
			if !routeSourceValid(n, in) {
				t.Fatal("UDP-capable route rejected", protocol)
			}
			in.LandingProtocol = "changed"
			if routeSourceValid(n, in) {
				t.Fatal("protocol changed under a live route")
			}
		})
	}
}

func directRouteFixture(t *testing.T, s *Store) AccessRouteRequest {
	in := accessRouteFixture(t, s)
	in.IXServerID, in.IXPort, in.IXHost = 0, 0, ""
	return in
}

func TestDirectAccessRouteLifecycleAndReceiptGating(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := directRouteFixture(t, s)
	r := createTestRoute(t, s, in)
	if r.IXForwardID != 0 || r.Request.IXServerID != 0 {
		t.Fatal("unexpected relay", r)
	}
	f, err := s.GetPortForward(ctx, r.EntryForwardID)
	if err != nil || f.Config.TargetHost != r.Request.LandingHost || f.Config.TargetPort != r.Request.LandingPort {
		t.Fatal("not forwarding directly to landing", f, err)
	}
	var count int
	s.db.QueryRow(`SELECT count(*) FROM port_forwards`).Scan(&count)
	if count != 1 {
		t.Fatal("extra listener", count)
	}
	views, err := s.PortForwardViews(ctx, in.EntryServerID)
	if err != nil || len(views) != 1 || views[0].RouteID != r.ID {
		t.Fatal("lost route ownership", err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "blocked" {
		t.Fatal("unapplied landing admitted", r.Stage)
	}
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_entry" {
		t.Fatal("waiting for nonexistent relay", r.Stage)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_entry" {
		t.Fatal("entry receipt bypassed", r.Stage)
	}
	if _, _, ok, e := s.AccessRouteLanding(ctx, r.ID); e != nil || ok {
		t.Fatal("export before receipt", e)
	}
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatal(r.Stage, r.Message)
	}
	if _, _, ok, e := s.AccessRouteLanding(ctx, r.ID); e != nil || !ok {
		t.Fatal("direct route not exported", e)
	}
	if err = s.RetryAccessRoute(ctx, r.ID, r.Revision, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, e := s.AccessRouteLanding(ctx, r.ID); e != nil || ok {
		t.Fatal("retry kept stale export", e)
	}
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if err = s.StopAccessRoute(ctx, r.ID, r.Revision, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "stopping_entry" {
		t.Fatal("did not wait for accounting", r.Stage)
	}
	if _, _, ok, _ := s.AccessRouteLanding(ctx, r.ID); ok {
		t.Fatal("stopped route exported")
	}
	if _, err = s.db.Exec(`DELETE FROM port_forwards WHERE id=? AND retired=1`, r.EntryForwardID); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "retired" {
		t.Fatal("nonexistent relay blocked cleanup", r.Stage)
	}
	if _, err = s.GetNode(ctx, in.LandingNodeID); err != nil {
		t.Fatal("landing removed", err)
	}
}

func TestDirectAccessRouteRejectsRelayFieldsAndSelfLanding(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := directRouteFixture(t, s)
	for _, change := range []func(*AccessRouteRequest){
		func(r *AccessRouteRequest) { r.IXHost = "203.0.113.2" },
		func(r *AccessRouteRequest) { r.IXPort = 24001 },
		func(r *AccessRouteRequest) { r.IXEgressID = 1 },
		func(r *AccessRouteRequest) { r.IXEgressRevision = 1 },
		func(r *AccessRouteRequest) { n, _ := s.GetNode(ctx, r.LandingNodeID); r.EntryServerID = *n.ServerID },
	} {
		bad := in
		change(&bad)
		if _, err := s.PreviewAccessRoute(ctx, bad); !errors.Is(err, ErrAccessRoute) {
			t.Fatal("invalid direct route accepted", err)
		}
	}
	// Multiple direct routes must use NULL, not a shared sentinel relay ID.
	for i := 0; i < 2; i++ {
		candidate := in
		candidate.ID = strings.Repeat(string(rune('a'+i)), 32)
		candidate.EntryPort += i
		createTestRoute(t, s, candidate)
	}
}

func TestAccessRouteV40UpgradePreservesRelayAndOwnership(t *testing.T) {
	s, path := historicalStore(t, 40)
	ctx := context.Background()
	// The fixture is built through current node readers, which expect the new
	// metadata column. Remove it before reopening so the actual v40 upgrade
	// still exercises migration 47 on a historical schema.
	if _, err := s.db.Exec(`ALTER TABLE nodes ADD COLUMN exit_region TEXT NOT NULL DEFAULT ''; ALTER TABLE servers ADD COLUMN public_host_ipv6 TEXT NOT NULL DEFAULT '';
 ALTER TABLE servers ADD COLUMN traffic_unit TEXT NOT NULL DEFAULT 'GiB';
 ALTER TABLE servers ADD COLUMN tx_compensation INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE servers ADD COLUMN tx_compensation_revision INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE servers ADD COLUMN resolve_strategy TEXT NOT NULL DEFAULT 'prefer_ipv4';
 ALTER TABLE nodes ADD COLUMN resolve_strategy TEXT NOT NULL DEFAULT '';
 ALTER TABLE port_forwards ADD COLUMN engine TEXT NOT NULL DEFAULT 'singbox';
 ALTER TABLE port_forwards ADD COLUMN effective_engine TEXT NOT NULL DEFAULT 'singbox';
 ALTER TABLE port_forwards ADD COLUMN engine_reason TEXT NOT NULL DEFAULT '';
 ALTER TABLE port_forwards ADD COLUMN quota_bytes INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE port_forwards ADD COLUMN quota_billing TEXT NOT NULL DEFAULT 'dual';
 ALTER TABLE port_forwards ADD COLUMN rate_up INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE port_forwards ADD COLUMN rate_down INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE port_forwards ADD COLUMN backup_host TEXT NOT NULL DEFAULT '';
 ALTER TABLE port_forwards ADD COLUMN backup_port INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE port_forwards ADD COLUMN active_target TEXT NOT NULL DEFAULT 'primary'`); err != nil {
		t.Fatal(err)
	}
	before := createTestRoute(t, s, accessRouteFixture(t, s))
	if _, err := s.db.Exec(`UPDATE access_routes SET stage='pending_ix' WHERE id=?`, before.ID); err != nil {
		t.Fatal(err)
	}
	before, _ = s.AccessRoute(ctx, before.ID)
	if _, err := s.db.Exec(`ALTER TABLE nodes DROP COLUMN exit_region; ALTER TABLE servers DROP COLUMN public_host_ipv6;
 ALTER TABLE servers DROP COLUMN traffic_unit;
 ALTER TABLE servers DROP COLUMN tx_compensation;
 ALTER TABLE servers DROP COLUMN tx_compensation_revision;
 ALTER TABLE servers DROP COLUMN resolve_strategy;
 ALTER TABLE nodes DROP COLUMN resolve_strategy;
 ALTER TABLE port_forwards DROP COLUMN engine;
 ALTER TABLE port_forwards DROP COLUMN effective_engine;
 ALTER TABLE port_forwards DROP COLUMN engine_reason;
 ALTER TABLE port_forwards DROP COLUMN quota_bytes;
 ALTER TABLE port_forwards DROP COLUMN quota_billing;
 ALTER TABLE port_forwards DROP COLUMN rate_up;
 ALTER TABLE port_forwards DROP COLUMN rate_down;
 ALTER TABLE port_forwards DROP COLUMN backup_host;
 ALTER TABLE port_forwards DROP COLUMN backup_port;
 ALTER TABLE port_forwards DROP COLUMN active_target`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	after, err := upgraded.AccessRoute(ctx, before.ID)
	if err != nil || routeHash(before) != routeHash(after) {
		t.Fatal("migration changed existing route", err)
	}
	for _, fid := range []int64{after.EntryForwardID, after.IXForwardID} {
		if err := upgraded.RequireUnmanagedForward(ctx, upgraded.db, fid); !errors.Is(err, ErrRouteOwned) {
			t.Fatal("migration lost ownership", err)
		}
	}
	var integrity string
	if err := upgraded.db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal(integrity, err)
	}
	rows, err := upgraded.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("migration broke FK")
	}
}

func TestDirectPrivateRouteWaitsForExactGrant(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := directRouteFixture(t, s)
	in.LandingHost = "10.42.0.2"
	v, err := s.PreviewAccessRoute(ctx, in)
	if err != nil || !v.Ready || !v.WaitingAuthorization {
		t.Fatal("private direct preview", err)
	}
	r := createTestRoute(t, s, in)
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	f, _ := s.GetPortForward(ctx, r.EntryForwardID)
	if f.Enabled {
		t.Fatal("private direct route opened without grant")
	}
	a, _ := s.GetAgentByServer(ctx, in.EntryServerID)
	var diag agentproto.Diagnostics
	json.Unmarshal(a.Diagnostics, &diag)
	diag.ForwardGrants = []networkconfig.ForwardGrant{{ForwardID: r.EntryForwardID, Address: in.LandingHost, Port: r.Request.LandingPort}}
	writeNetworkDiagnostics(t, s, in.EntryServerID, diag)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatal(r.Stage, r.Message)
	}
	diag.ForwardGrants = nil
	writeNetworkDiagnostics(t, s, in.EntryServerID, diag)
	if _, _, ok, e := s.AccessRouteLanding(ctx, r.ID); e != nil || ok {
		t.Fatal("grant revocation ignored", e)
	}
	r = advanceRoute(t, s, r)
	f, _ = s.GetPortForward(ctx, r.EntryForwardID)
	if f.Enabled {
		t.Fatal("grant revocation did not close entry")
	}
}

func TestRawTargetAccessRouteLifecycleAndValidation(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := accessRouteFixture(t, s)
	in.LandingNodeID = 0
	in.LandingProtocol = ""
	in.LandingSourceHost = ""

	// 缺少目标地址或端口必须被拒绝
	badHost := in
	badHost.LandingHost = ""
	badHost.LandingPort = 443
	if _, err := s.PreviewAccessRoute(ctx, badHost); !errors.Is(err, ErrAccessRoute) {
		t.Fatalf("expected ErrAccessRoute for missing host, got %v", err)
	}
	badPort := in
	badPort.LandingHost = "203.0.113.30"
	badPort.LandingPort = 0
	if _, err := s.PreviewAccessRoute(ctx, badPort); !errors.Is(err, ErrAccessRoute) {
		t.Fatalf("expected ErrAccessRoute for missing port, got %v", err)
	}

	// 正常三跳纯端口目标组网（不绑定落地节点、不生成订阅）
	in.LandingHost = "203.0.113.30"
	in.LandingPort = 443
	r := createTestRoute(t, s, in)
	if r.SubscriptionID != nil || r.Request.LandingNodeID != 0 {
		t.Fatalf("expected nil subscription and zero landing node, got sub=%v node=%d", r.SubscriptionID, r.Request.LandingNodeID)
	}
	var subCount int
	if err := s.db.QueryRow(`SELECT count(*) FROM subscriptions`).Scan(&subCount); err != nil || subCount != 0 {
		t.Fatalf("raw target route must not create subscription, count=%d err=%v", subCount, err)
	}

	// 收敛至 applied（先中转，后入口，无需落地节点）
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_ix" {
		t.Fatalf("expected pending_ix, got %s (%s)", r.Stage, r.Message)
	}
	acknowledgeRouteServer(t, s, in.IXServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "pending_entry" {
		t.Fatalf("expected pending_entry, got %s (%s)", r.Stage, r.Message)
	}
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatalf("expected applied, got %s (%s)", r.Stage, r.Message)
	}

	// 纯转发组网不导出代理节点
	if _, _, usable, err := s.AccessRouteLanding(ctx, r.ID); err != nil || usable {
		t.Fatalf("expected usable=false for raw target route, usable=%v err=%v", usable, err)
	}

	// 列表查询能正常返回且无落地节点名
	list, err := s.AccessRoutes(ctx, in.EntryServerID)
	if err != nil || len(list) != 1 || list[0].LandingNodeName != "" {
		t.Fatalf("unexpected list result: %+v err=%v", list, err)
	}

	// 停止并按顺序退役两段转发
	if err := s.StopAccessRoute(ctx, r.ID, r.Revision, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM port_forwards WHERE id=?`, r.EntryForwardID); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "stopping_ix" {
		t.Fatalf("expected stopping_ix, got %s", r.Stage)
	}
	if _, err := s.db.Exec(`DELETE FROM port_forwards WHERE id=?`, r.IXForwardID); err != nil {
		t.Fatal(err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "retired" {
		t.Fatalf("expected retired, got %s", r.Stage)
	}
}

func TestAccessRouteAllowsTunnelEgressOnLandingNode(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := directRouteFixture(t, s)

	// 给落地节点绑定一个已启用的 SOCKS5 隧道出口（模拟「前置专线 → 落地节点 → 家宽 SOCKS5」组合）
	landingNode, err := s.GetNode(ctx, in.LandingNodeID)
	if err != nil {
		t.Fatal(err)
	}
	var profileID int64
	if err := s.Tx(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `INSERT INTO egress_profiles(server_id,name,kind,enabled,current_revision,created_at,updated_at) VALUES(?,?,?,?,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, *landingNode.ServerID, "住宅SOCKS5", "socks5", 1)
		if e != nil {
			return e
		}
		profileID, _ = res.LastInsertId()
		_, e = tx.ExecContext(ctx, `INSERT INTO egress_profile_revisions(profile_id,server_id,revision,config,created_at) VALUES(?,?,1,'{"kind":"socks5","server":"203.0.113.55","port":1080}','2026-01-01T00:00:00Z')`, profileID, *landingNode.ServerID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	netJSON, _ := json.Marshal(networkconfig.Node{ListenMode: "all", AdvertiseMode: "inherit", OnUnavailable: "block", EgressProfileID: profileID, EgressRevision: 1})
	if _, err := s.db.ExecContext(ctx, `INSERT INTO node_networks(node_id,server_id,egress_profile_id,egress_revision,policy,revision,updated_at) VALUES(?,?,?,1,?,1,'2026-01-01T00:00:00Z')`, landingNode.ID, *landingNode.ServerID, profileID, string(netJSON)); err != nil {
		t.Fatal(err)
	}

	// 1. 启用状态的 SOCKS5 出口允许组网并收敛到 applied
	r := createTestRoute(t, s, in)
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatalf("expected applied for landing node with active socks5 egress, got %s (%s)", r.Stage, r.Message)
	}
	if _, _, usable, err := s.AccessRouteLanding(ctx, r.ID); err != nil || !usable {
		t.Fatalf("expected usable=true, usable=%v err=%v", usable, err)
	}

	// 2. 停用该 SOCKS5 出口后，线路应自动阻断以防流量打向失效出口
	if _, err := s.db.ExecContext(ctx, `UPDATE egress_profiles SET enabled=0 WHERE id=?`, profileID); err != nil {
		t.Fatal(err)
	}
	if _, _, usable, err := s.AccessRouteLanding(ctx, r.ID); err != nil || usable {
		t.Fatalf("expected usable=false after disabling egress, usable=%v err=%v", usable, err)
	}
	r = advanceRoute(t, s, r)
	if r.Stage != "blocked" {
		t.Fatalf("expected blocked after disabling egress, got %s", r.Stage)
	}
}

func TestUpdateAccessRouteInPlaceAndValidation(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	in := accessRouteFixture(t, s)
	r := createTestRoute(t, s, in)
	applyRouteSource(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.IXServerID)
	r = advanceRoute(t, s, r)
	r = advanceRoute(t, s, r)
	acknowledgeRouteServer(t, s, in.EntryServerID)
	r = advanceRoute(t, s, r)
	if r.Stage != "applied" {
		t.Fatalf("expected applied, got %s (%s)", r.Stage, r.Message)
	}

	// 1. 仅修改名称与接入地址：不重置生效状态，且同步更新对应订阅名
	editReq := r.Request
	editReq.Name = "香港 → 日本 → 美国新名称"
	editReq.AdvertiseHost = "entry-alt.example.test"
	editReq.ExpectedRevision = r.Revision
	prev, err := s.PreviewUpdateAccessRoute(ctx, r.ID, editReq)
	if err != nil || !prev.Ready {
		t.Fatalf("preview rename failed: ready=%v err=%v", prev.Ready, err)
	}
	commitReq := prev.Candidate
	commitReq.ExpectedRevision = r.Revision
	commitReq.ExpectedImpact = prev.Token
	updated, err := s.UpdateAccessRoute(ctx, r.ID, commitReq, domain.AuditEvent{})
	if err != nil {
		t.Fatalf("update rename failed: %v", err)
	}
	if updated.Name != editReq.Name || updated.Request.AdvertiseHost != editReq.AdvertiseHost || updated.Stage != "applied" || updated.Revision != r.Revision+1 {
		t.Fatalf("unexpected updated route: %+v", updated)
	}
	var subName string
	if err := s.db.QueryRow(`SELECT name FROM subscriptions WHERE id=?`, *updated.SubscriptionID).Scan(&subName); err != nil || subName != editReq.Name {
		t.Fatalf("subscription name not synced: %q err=%v", subName, err)
	}

	// 2. 修改入口端口与来源限制：保留原转发 ID，自动走重新收敛并最终 applied
	portReq := updated.Request
	portReq.EntryPort = 24666
	portReq.SourceMode = "cidr"
	portReq.SourceCIDRs = []string{"198.51.100.0/24"}
	portReq.ExpectedRevision = updated.Revision
	prev2, err := s.PreviewUpdateAccessRoute(ctx, updated.ID, portReq)
	if err != nil || !prev2.Ready {
		t.Fatalf("preview port update failed: ready=%v err=%v checks=%+v/%+v", prev2.Ready, err, prev2.Entry.Checks, prev2.IX.Checks)
	}
	commit2 := prev2.Candidate
	commit2.ExpectedRevision = updated.Revision
	commit2.ExpectedImpact = prev2.Token
	updated2, err := s.UpdateAccessRoute(ctx, updated.ID, commit2, domain.AuditEvent{})
	if err != nil {
		t.Fatalf("update port failed: %v", err)
	}
	if updated2.Stage != "pending_landing" || updated2.Request.EntryPort != 24666 || updated2.Request.SourceMode != "cidr" {
		t.Fatalf("unexpected port updated route: %+v", updated2)
	}
	// pending_landing -> pending_ix（重检并启用中转/推进），再确认中转和入口回执收敛回 applied
	updated2 = advanceRoute(t, s, updated2)
	acknowledgeRouteServer(t, s, in.IXServerID)
	updated2 = advanceRoute(t, s, updated2)
	acknowledgeRouteServer(t, s, in.EntryServerID)
	updated2 = advanceRoute(t, s, updated2)
	if updated2.Stage != "applied" {
		t.Fatalf("expected re-applied after port update, got %s (%s)", updated2.Stage, updated2.Message)
	}

	// 3. 拒绝更换入口/中转服务器、过期 revision、以及切换为纯转发模式
	badServer := updated2.Request
	badServer.IXServerID = 0
	if _, err := s.PreviewUpdateAccessRoute(ctx, updated2.ID, badServer); !errors.Is(err, ErrAccessRoute) {
		t.Fatalf("expected ErrAccessRoute for changing ix_server_id, got %v", err)
	}
	badMode := updated2.Request
	badMode.LandingNodeID = 0
	badMode.LandingHost = "203.0.113.99"
	badMode.LandingPort = 443
	if _, err := s.PreviewUpdateAccessRoute(ctx, updated2.ID, badMode); !errors.Is(err, ErrAccessRoute) {
		t.Fatalf("expected ErrAccessRoute for switching to raw mode, got %v", err)
	}
	staleReq := commit2
	staleReq.ExpectedRevision = 1
	if _, err := s.UpdateAccessRoute(ctx, updated2.ID, staleReq, domain.AuditEvent{}); !errors.Is(err, ErrNetworkConflict) {
		t.Fatalf("expected ErrNetworkConflict for stale revision, got %v", err)
	}
}
