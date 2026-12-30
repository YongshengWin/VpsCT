package domain

import "time"

// QuotaPeriodStart returns the start of the current billing period.
// 1–28 are that calendar day; 29/30/31 mean the last day of each month.
// A reset day of zero has no period and returns the zero time.
func QuotaPeriodStart(now time.Time, resetDay int) time.Time {
	resetDay = NormalizeResetDay(resetDay)
	if resetDay <= 0 {
		return time.Time{}
	}
	now = now.UTC()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	thisMonth := clampResetDate(y, m, resetDay)
	if today.Before(thisMonth) {
		return clampResetDate(y, m-1, resetDay)
	}
	return thisMonth
}

// QuotaNextReset returns the next period boundary after now.
func QuotaNextReset(now time.Time, resetDay int) time.Time {
	start := QuotaPeriodStart(now, resetDay)
	if start.IsZero() {
		return time.Time{}
	}
	y, m, _ := start.Date()
	return clampResetDate(y, m+1, resetDay)
}

func clampResetDate(year int, month time.Month, resetDay int) time.Time {
	resetDay = NormalizeResetDay(resetDay)
	if resetDay < 1 {
		resetDay = 1
	}
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if resetDay >= 29 || resetDay > last {
		resetDay = last
	}
	return time.Date(year, month, resetDay, 0, 0, 0, 0, time.UTC)
}

// QuotaWindow is the accounting window of a server's quota and of every
// forward quota on it: the current period of the reset day, or the last 30
// UTC dates when the server has none.
func QuotaWindow(now time.Time, resetDay int) (start time.Time, periodic bool) {
	start = QuotaPeriodStart(now, resetDay)
	if !start.IsZero() {
		return start, true
	}
	return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -29), false
}

// ForwardQuota applies a forward's quota to the totals of both directions
// over one window. The mode is applied once to the window totals, as for
// servers and shares.
func ForwardQuota(billing string, quota, up, down int64, now time.Time, resetDay int) ForwardQuotaUsage {
	start, periodic := QuotaWindow(now, resetDay)
	u := ForwardQuotaUsage{PeriodStart: start, Inbound: Inbound(up, down), Outbound: Outbound(up, down), Total: Total(up, down),
		Billed: QuotaBilled(billing, up, down), Quota: quota, Billing: billing}
	if periodic {
		next := QuotaNextReset(now, resetDay)
		u.NextReset = &next
	}
	if quota > 0 {
		u.Percent = float64(u.Billed) / float64(quota) * 100
		u.Exhausted = u.Billed >= quota
	}
	return u
}
