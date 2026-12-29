package store

import (
	"context"
	"errors"
	"testing"

	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

func TestServerResolveStrategyStorageAndGeneration(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	v := &domain.Server{Name: "strategy", PublicHost: "203.0.113.10", Enabled: true}
	if err := s.CreateServer(ctx, v); err != nil || v.ResolveStrategy != networkconfig.PreferIPv4 {
		t.Fatal("default strategy", err)
	}
	generation := func() int64 {
		t.Helper()
		g, err := s.NetworkGeneration(ctx, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	for _, strategy := range []string{networkconfig.PreferIPv6, networkconfig.IPv6Only, networkconfig.PreferIPv4} {
		before := generation()
		v.ResolveStrategy = strategy
		if err := s.UpdateServer(ctx, v); err != nil {
			t.Fatal(err)
		}
		saved, err := s.GetServer(ctx, v.ID)
		if err != nil || saved.ResolveStrategy != strategy || saved.IPv4Only || generation() <= before {
			t.Fatalf("%s not stored or did not invalidate the published state: %v", strategy, err)
		}
		// Saving the same value again is not a network change.
		before = generation()
		if err := s.UpdateServer(ctx, v); err != nil || generation() != before {
			t.Fatal("idempotent save bumped the generation", err)
		}
	}
	// The legacy flag and the strategy always agree, whichever a caller sets.
	v.ResolveStrategy = networkconfig.IPv6Only
	v.IPv4Only = true
	if err := s.UpdateServer(ctx, v); err != nil || v.ResolveStrategy != networkconfig.IPv4Only {
		t.Fatal("flag did not win", err)
	}
	if saved, _ := s.GetServer(ctx, v.ID); saved.ResolveStrategy != networkconfig.IPv4Only || !saved.IPv4Only {
		t.Fatal("restriction not mirrored")
	}
	v.IPv4Only = false
	if err := s.UpdateServer(ctx, v); err != nil || v.ResolveStrategy != networkconfig.PreferIPv4 {
		t.Fatal("clearing the flag kept a restriction", err)
	}
	v.ResolveStrategy = "ipv6"
	if err := s.UpdateServer(ctx, v); !errors.Is(err, ErrResolveStrategy) {
		t.Fatal("unknown strategy stored", err)
	}
	if _, err := s.db.Exec(`UPDATE servers SET resolve_strategy='ipv6' WHERE id=?`, v.ID); err == nil {
		t.Fatal("schema accepted an unknown strategy")
	}
	if saved, _ := s.GetServer(ctx, v.ID); saved.ResolveStrategy != networkconfig.PreferIPv4 || saved.IPv4Only {
		t.Fatal("rejected updates changed the row")
	}
}

func TestNodeResolveStrategyOverride(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	v := &domain.Server{Name: "override", PublicHost: "203.0.113.12", Enabled: true}
	if err := s.CreateServer(ctx, v); err != nil {
		t.Fatal(err)
	}
	add := func(n domain.Node) int64 {
		t.Helper()
		n.Server, n.Enabled = v.PublicHost, true
		if err := s.CreateNode(ctx, &n); err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	deployed := add(domain.Node{Name: "deployed", Protocol: "ss", Source: domain.NodeDeployed, ServerID: &v.ID, Core: domain.CoreSingBox, Port: 21001, ListenPort: 21001})
	snell := add(domain.Node{Name: "snell", Protocol: "snell", Source: domain.NodeDeployed, ServerID: &v.ID, Core: domain.CoreSnell, Port: 21002, ListenPort: 21002})
	manual := add(domain.Node{Name: "manual", Protocol: "ss", Source: domain.NodeManual, Port: 443})
	generation := func() int64 {
		t.Helper()
		g, err := s.NetworkGeneration(ctx, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	for _, strategy := range []string{networkconfig.IPv6Only, networkconfig.PreferIPv6, networkconfig.IPv4Only, networkconfig.PreferIPv4, ""} {
		before := generation()
		n, err := s.SetNodeResolveStrategy(ctx, deployed, strategy)
		if err != nil || n.ResolveStrategy != strategy || generation() <= before {
			t.Fatalf("override %q: %v", strategy, err)
		}
		if stored, _ := s.GetNode(ctx, deployed); stored.ResolveStrategy != strategy {
			t.Fatalf("override %q not stored", strategy)
		}
	}
	before := generation()
	if _, err := s.SetNodeResolveStrategy(ctx, deployed, ""); err != nil || generation() != before {
		t.Fatal("idempotent save bumped the generation", err)
	}
	if _, err := s.SetNodeResolveStrategy(ctx, deployed, "ipv6"); !errors.Is(err, ErrResolveStrategy) {
		t.Fatal("unknown override stored", err)
	}
	if _, err := s.SetNodeResolveStrategy(ctx, manual, networkconfig.PreferIPv6); !errors.Is(err, ErrResolveStrategyUnsupported) {
		t.Fatal("override on a node without a managed core", err)
	}
	if _, err := s.SetNodeResolveStrategy(ctx, 1<<40, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// Snell can only turn IPv6 off.
	for strategy, ok := range map[string]bool{networkconfig.IPv4Only: true, networkconfig.PreferIPv4: true, networkconfig.PreferIPv6: false, networkconfig.IPv6Only: false} {
		if _, err := s.SetNodeResolveStrategy(ctx, snell, strategy); ok != (err == nil) || !ok && !errors.Is(err, ErrResolveStrategyUnsupported) {
			t.Fatalf("snell %s: %v", strategy, err)
		}
	}
	// A restricted server refuses new overrides; clearing stays possible and
	// an existing one is kept for when the restriction is lifted.
	if _, err := s.SetNodeResolveStrategy(ctx, deployed, networkconfig.IPv6Only); err != nil {
		t.Fatal(err)
	}
	v.IPv4Only = true
	if err := s.UpdateServer(ctx, v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNodeResolveStrategy(ctx, deployed, networkconfig.PreferIPv6); !errors.Is(err, ErrResolveStrategyRestricted) {
		t.Fatal("override accepted under the IPv4 restriction", err)
	}
	if stored, _ := s.GetNode(ctx, deployed); stored.ResolveStrategy != networkconfig.IPv6Only {
		t.Fatal("restriction dropped the stored override")
	}
	if _, err := s.SetNodeResolveStrategy(ctx, deployed, ""); err != nil {
		t.Fatal("cannot clear under the restriction", err)
	}
}

func TestResolveStrategyMigrationMirrorsExistingServers(t *testing.T) {
	s, path := historicalStore(t, 55) // the schema before v56 added the strategy
	if _, err := s.db.Exec(`INSERT INTO servers(name,public_host,quota_billing,core_mode,cert_mode,enabled,created_at,updated_at,ipv4_only) VALUES('legacy','203.0.113.11','dual','stable','self_signed',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',1),('dual','203.0.113.13','dual','stable','self_signed',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',0)`); err != nil {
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
	ctx := context.Background()
	servers, err := upgraded.ListServers(ctx)
	if err != nil || len(servers) != 2 {
		t.Fatal(err)
	}
	if servers[0].Name != "legacy" {
		servers[0], servers[1] = servers[1], servers[0]
	}
	if servers[0].ResolveStrategy != networkconfig.IPv4Only || !servers[0].IPv4Only || servers[1].ResolveStrategy != networkconfig.PreferIPv4 || servers[1].IPv4Only {
		t.Fatal("upgrade changed the behaviour of an existing server")
	}
	before, _ := upgraded.NetworkGeneration(ctx, servers[0].ID)
	if _, err := upgraded.db.Exec(`UPDATE servers SET ipv4_only=0 WHERE id=?`, servers[0].ID); err != nil {
		t.Fatal(err)
	}
	if after, _ := upgraded.NetworkGeneration(ctx, servers[0].ID); after <= before {
		t.Fatal("recreated trigger lost an earlier desired-state input")
	}
}
