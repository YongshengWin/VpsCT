package domain

import (
	"testing"
	"time"
)

// A forward quota is the quota formula of servers and shares, applied once
// to the totals of the whole window.
func TestForwardQuotaUsesTheSharedFormula(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	// Two samples of one period: 100/10 then 10/100.
	up, down := int64(110), int64(110)
	for _, tc := range []struct {
		mode string
		want int64
	}{{BillingDual, 220}, {BillingUp, 110}, {BillingDown, 110}, {BillingMax, 110}, {"", 220}, {BillingSum, 220}} {
		u := ForwardQuota(tc.mode, 150, up, down, now, 5)
		if u.Billed != tc.want || u.Billed != QuotaBilled(tc.mode, up, down) || u.Billed != ServerQuotaBilled(tc.mode, up, down) || u.Billed != Billed(tc.mode, up, down) {
			t.Fatalf("%q: billed %d, servers and shares bill %d", tc.mode, u.Billed, QuotaBilled(tc.mode, up, down))
		}
		if u.Exhausted != (tc.want >= 150) || u.Inbound != up || u.Outbound != down || u.Total != up+down {
			t.Fatalf("%q: %+v", tc.mode, u)
		}
	}
	// max compares period totals; it is not the sum of per-sample maxima (200).
	if u := ForwardQuota(BillingMax, 150, up, down, now, 5); u.Exhausted {
		t.Fatal("max was applied per sample:", u)
	}
	uneven := ForwardQuota(BillingMax, 100, 30, 100, now, 5)
	if uneven.Billed != 100 || !uneven.Exhausted || uneven.Percent != 100 {
		t.Fatal("reaching the quota exactly must exhaust it:", uneven)
	}
	if u := ForwardQuota(BillingDual, 0, 1<<40, 1<<40, now, 5); u.Exhausted || u.Percent != 0 {
		t.Fatal("no quota can never be exhausted:", u)
	}
}

func TestForwardQuotaWindowFollowsTheServerResetDay(t *testing.T) {
	at := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		now         time.Time
		resetDay    int
		start, next time.Time
	}{
		{at(2026, 3, 20).Add(12 * time.Hour), 5, at(2026, 3, 5), at(2026, 4, 5)},
		{at(2026, 3, 4).Add(23 * time.Hour), 5, at(2026, 2, 5), at(2026, 3, 5)},
		{at(2026, 3, 5), 5, at(2026, 3, 5), at(2026, 4, 5)},
		// 29, 30 and 31 all mean the last day of the month.
		{at(2026, 2, 27), 31, at(2026, 1, 31), at(2026, 2, 28)},
		{at(2026, 2, 28), 29, at(2026, 2, 28), at(2026, 3, 31)},
		{at(2026, 4, 30), 30, at(2026, 4, 30), at(2026, 5, 31)},
		{at(2028, 2, 29), 31, at(2028, 2, 29), at(2028, 3, 31)},
	} {
		start, periodic := QuotaWindow(tc.now, tc.resetDay)
		u := ForwardQuota(BillingDual, 1, 0, 0, tc.now, tc.resetDay)
		if !periodic || !start.Equal(tc.start) || !u.PeriodStart.Equal(tc.start) || u.NextReset == nil || !u.NextReset.Equal(tc.next) {
			t.Fatalf("%s day %d: start %s next %v", tc.now, tc.resetDay, start, u.NextReset)
		}
		if !start.Equal(QuotaPeriodStart(tc.now, tc.resetDay)) || !tc.next.Equal(QuotaNextReset(tc.now, tc.resetDay)) {
			t.Fatal("window and period disagree")
		}
	}
	// Without a reset day: the last 30 UTC dates, as for the server quota.
	start, periodic := QuotaWindow(at(2026, 3, 30).Add(5*time.Hour), 0)
	u := ForwardQuota(BillingDual, 1, 0, 0, at(2026, 3, 30), 0)
	if periodic || !start.Equal(at(2026, 3, 1)) || u.NextReset != nil {
		t.Fatal("rolling window:", start, periodic, u.NextReset)
	}
}

func TestForwardLimitsNormalize(t *testing.T) {
	l, err := ForwardLimits{}.Normalize()
	if err != nil || l.QuotaBilling != BillingDual {
		t.Fatal(l, err)
	}
	for _, bad := range []ForwardLimits{{QuotaBilling: "both"}, {QuotaBytes: -1}, {QuotaBytes: 1 << 53}, {RateUp: 100}, {RateDown: -1}, {RateUp: 11 << 30}} {
		if _, err := bad.Normalize(); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	l, err = ForwardLimits{QuotaBytes: 1 << 30, QuotaBilling: "max", RateUp: 16 << 10, RateDown: 10 << 30}.Normalize()
	if err != nil || l.Rate().UpBytesPerSecond != 16<<10 || l.Rate().DownBytesPerSecond != 10<<30 || l.Rate().Unlimited() {
		t.Fatal(l, err)
	}
}
