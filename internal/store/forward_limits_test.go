package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

func limitFixture(t *testing.T, resetDay int, now time.Time) (*Store, domain.Server, *time.Time) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "limits.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	clock := now
	s.Now = func() time.Time { return clock }
	server := domain.Server{Name: "fixture", Enabled: true, PublicHost: "192.0.2.1", CoreMode: domain.CoreModeStable, QuotaResetDay: resetDay}
	if err := s.CreateServer(context.Background(), &server); err != nil {
		t.Fatal(err)
	}
	return s, server, &clock
}

func addForwardTraffic(t *testing.T, s *Store, id int64, day time.Time, up, down int64) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO traffic_daily(bucket,subject,subject_id,up,down) VALUES(?,?,?,?,?) ON CONFLICT(bucket,subject,subject_id) DO UPDATE SET up=up+excluded.up,down=down+excluded.down`,
		day.UTC().Format("2006-01-02"), SubjectForward, id, up, down); err != nil {
		t.Fatal(err)
	}
}

func desiredForward(t *testing.T, s *Store, serverID, id int64) agentproto.ForwardSpec {
	t.Helper()
	specs, err := s.DesiredForwards(context.Background(), serverID)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		if spec.ForwardID == id {
			return spec
		}
	}
	t.Fatal("forward missing from the desired state")
	return agentproto.ForwardSpec{}
}

// A forward is blocked through its desired state when the period usage
// reaches the quota, and comes back at the period reset, when the quota is
// raised and when it is removed. The forward, its ledger and its limits stay.
func TestForwardQuotaBlocksAndResumes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	s, server, clock := limitFixture(t, 5, now)
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25001, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	limits := domain.ForwardLimits{QuotaBytes: 1000, QuotaBilling: domain.BillingMax, RateUp: 1 << 20, RateDown: 2 << 20}
	op, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("a", 32), Action: "create", ServerID: server.ID, Name: "limited", Enabled: true, Config: &cfg, Limits: &limits}, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	id := op.ResourceID
	stored, err := s.GetPortForward(ctx, id)
	if err != nil || stored.Limits != limits {
		t.Fatalf("stored limits: %+v %v", stored.Limits, err)
	}
	view := func() PortForwardView {
		t.Helper()
		v, err := s.PortForwardViewByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	spec := desiredForward(t, s, server.ID, id)
	if spec.Blocked || spec.Limit == nil || spec.Limit.UpBytesPerSecond != 1<<20 || spec.Limit.DownBytesPerSecond != 2<<20 {
		t.Fatalf("fresh forward: %+v", spec)
	}
	if v := view(); v.Blocked != "" || v.Quota == nil || v.Quota.Billed != 0 || v.Quota.Quota != 1000 || !v.Quota.PeriodStart.Equal(time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("fresh view: %+v %+v", v, v.Quota)
	}

	// The previous period does not count. Two days of this one: 600/300 and
	// 300/600. max bills max(900,900)=900, not 600+600.
	addForwardTraffic(t, s, id, time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), 5000, 5000)
	addForwardTraffic(t, s, id, time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC), 600, 300)
	addForwardTraffic(t, s, id, now, 300, 600)
	if spec = desiredForward(t, s, server.ID, id); spec.Blocked {
		t.Fatal("max was summed per day")
	}
	if v := view(); v.Blocked != "" || v.Quota.Billed != 900 || v.Quota.Inbound != 900 || v.Quota.Outbound != 900 || v.Quota.Exhausted {
		t.Fatalf("below quota: %+v", v.Quota)
	}
	addForwardTraffic(t, s, id, now, 100, 0)
	spec = desiredForward(t, s, server.ID, id)
	if !spec.Blocked || spec.Retired || spec.Limit != nil {
		t.Fatalf("at the quota the forward must be blocked, without a limit to enforce: %+v", spec)
	}
	v := view()
	if v.Blocked != ForwardBlockedQuota || !v.Quota.Exhausted || v.Quota.Billed != 1000 || !v.Enabled || v.Retired || v.Limits != limits {
		t.Fatalf("blocked view: %+v %+v", v, v.Quota)
	}
	if v.Quota.NextReset == nil || !v.Quota.NextReset.Equal(time.Date(2026, 4, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("next reset:", v.Quota.NextReset)
	}
	// Still a forward: listed, enabled, metered, port reserved.
	if rx, tx, err := s.SumTraffic(ctx, SubjectForward, id, now.AddDate(0, 0, -30), now.Add(time.Hour)); err != nil || rx != 6000 || tx != 5900 {
		t.Fatal("history changed:", rx, tx, err)
	}
	if len(v.ReservedPorts) != 1 || v.ReservedPorts[0] != 25001 {
		t.Fatal("port reservation:", v.ReservedPorts)
	}

	update := func(opID string, limits *domain.ForwardLimits) {
		t.Helper()
		current, err := s.GetPortForward(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat(opID, 32), Action: "update", ForwardID: id, ExpectedRevision: current.Revision, Name: current.Name, Enabled: true, Config: &current.Config, Limits: limits}, domain.AuditEvent{}); err != nil {
			t.Fatal(err)
		}
	}
	// Raising the quota resumes it.
	raised := limits
	raised.QuotaBytes = 5000
	update("b", &raised)
	if spec = desiredForward(t, s, server.ID, id); spec.Blocked || spec.Limit == nil {
		t.Fatalf("raised quota: %+v", spec)
	}
	if v = view(); v.Blocked != "" || v.Quota.Quota != 5000 || v.Quota.Exhausted {
		t.Fatalf("raised view: %+v", v.Quota)
	}
	// An edit which names no limits keeps them.
	update("c", nil)
	if got, _ := s.GetPortForward(ctx, id); got.Limits != raised {
		t.Fatalf("limits lost by an edit without them: %+v", got.Limits)
	}
	// Inbound-only billing at the same usage: 1000 of 1000.
	inbound := domain.ForwardLimits{QuotaBytes: 1000, QuotaBilling: domain.BillingUp}
	update("d", &inbound)
	if spec = desiredForward(t, s, server.ID, id); !spec.Blocked {
		t.Fatal("inbound-only quota not applied")
	}
	// Outbound only: 900 of 1000.
	outbound := domain.ForwardLimits{QuotaBytes: 1000, QuotaBilling: domain.BillingDown}
	update("e", &outbound)
	if spec = desiredForward(t, s, server.ID, id); spec.Blocked || spec.Limit != nil {
		t.Fatalf("outbound-only quota: %+v", spec)
	}
	// Two-way: 1900 of 1000.
	dual := domain.ForwardLimits{QuotaBytes: 1000}
	update("f", &dual)
	if spec = desiredForward(t, s, server.ID, id); !spec.Blocked {
		t.Fatal("two-way quota not applied")
	}
	if v = view(); v.Quota.Billing != domain.BillingDual || v.Quota.Billed != 1900 || v.Blocked != ForwardBlockedQuota {
		t.Fatalf("two-way view: %+v", v.Quota)
	}
	// The period reset resumes it without any edit.
	*clock = time.Date(2026, 4, 5, 0, 0, 1, 0, time.UTC)
	if spec = desiredForward(t, s, server.ID, id); spec.Blocked {
		t.Fatal("forward stayed blocked after the period reset")
	}
	if v = view(); v.Blocked != "" || v.Quota.Billed != 0 || !v.Quota.PeriodStart.Equal(time.Date(2026, 4, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("new period view: %+v", v.Quota)
	}
	// Exhaust the new period, then remove the quota.
	addForwardTraffic(t, s, id, *clock, 800, 800)
	if spec = desiredForward(t, s, server.ID, id); !spec.Blocked {
		t.Fatal("new period quota not applied")
	}
	update("1", &domain.ForwardLimits{})
	if spec = desiredForward(t, s, server.ID, id); spec.Blocked {
		t.Fatal("forward stayed blocked after its quota was removed")
	}
	if v = view(); v.Blocked != "" || v.Quota != nil {
		t.Fatalf("view without a quota: %+v", v)
	}
	// A disabled forward over its quota is simply disabled.
	update("2", &dual)
	current, _ := s.GetPortForward(ctx, id)
	if _, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("3", 32), Action: "update", ForwardID: id, ExpectedRevision: current.Revision, Name: current.Name, Enabled: false, Config: &current.Config}, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if v = view(); v.Blocked != "" || v.Enabled || !v.Quota.Exhausted {
		t.Fatalf("disabled view: %+v", v)
	}
}

// Without a reset day the quota reads the last 30 UTC dates, as the server
// quota does, and old days leave the window by themselves.
func TestForwardQuotaRollingWindow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 30, 8, 0, 0, 0, time.UTC)
	s, server, clock := limitFixture(t, 0, now)
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25002, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	op, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("a", 32), Action: "create", ServerID: server.ID, Name: "rolling", Enabled: true, Config: &cfg, Limits: &domain.ForwardLimits{QuotaBytes: 100}}, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	addForwardTraffic(t, s, op.ResourceID, time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC), 500, 500) // outside
	addForwardTraffic(t, s, op.ResourceID, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), 60, 60)    // first day inside
	if spec := desiredForward(t, s, server.ID, op.ResourceID); !spec.Blocked {
		t.Fatal("rolling window did not count its first day")
	}
	serverUp, serverDown, _, err := ServerQuotaCounters(ctx, s.db, server.ID, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), now)
	if err != nil || serverUp != 0 || serverDown != 0 {
		t.Fatal("forward usage leaked into the server quota:", serverUp, serverDown, err)
	}
	*clock = now.AddDate(0, 0, 1)
	v, err := s.PortForwardViewByID(ctx, op.ResourceID)
	if err != nil || v.Blocked != "" || v.Quota.Billed != 0 || v.Quota.NextReset != nil {
		t.Fatalf("day left the window: %+v %v", v.Quota, err)
	}
	if spec := desiredForward(t, s, server.ID, op.ResourceID); spec.Blocked {
		t.Fatal("forward stayed blocked after its usage left the window")
	}
}

func TestForwardLimitRequestValidation(t *testing.T) {
	ctx := context.Background()
	s, server, _ := limitFixture(t, 1, time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC))
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25003, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	for i, bad := range []domain.ForwardLimits{{QuotaBytes: -1}, {QuotaBilling: "sum2"}, {RateUp: 1}, {RateDown: 11 << 30}} {
		bad := bad
		if _, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat(string(rune('a'+i)), 32), Action: "create", ServerID: server.ID, Name: "bad", Enabled: true, Config: &cfg, Limits: &bad}, domain.AuditEvent{}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	plain := PortForwardRequest{ID: strings.Repeat("1", 32), Action: "create", ServerID: server.ID, Name: "plain", Enabled: true, Config: &cfg}
	withDefault := plain
	withDefault.Limits = nil
	a, err := plain.normalize()
	if err != nil {
		t.Fatal(err)
	}
	// The request hash of a forward without limits is what it was before
	// limits existed: the field is omitted.
	if b, _ := withDefault.normalize(); a != b {
		t.Fatal("request hash changed")
	}
	op, err := s.RequestPortForward(ctx, plain, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := s.GetPortForward(ctx, op.ResourceID)
	if f.Limits != (domain.ForwardLimits{QuotaBilling: domain.BillingDual}) {
		t.Fatalf("default limits: %+v", f.Limits)
	}
	if spec := desiredForward(t, s, server.ID, f.ID); spec.Limit != nil || spec.Blocked {
		t.Fatalf("unlimited forward: %+v", spec)
	}
	if _, err := s.RequestPortForward(ctx, PortForwardRequest{ID: strings.Repeat("2", 32), Action: "delete", ForwardID: f.ID, ExpectedRevision: f.Revision, Limits: &domain.ForwardLimits{}}, domain.AuditEvent{}); err == nil {
		t.Fatal("a delete request carried limits")
	}
}
