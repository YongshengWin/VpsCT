package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"ctlvps/internal/domain"
)

// ServerUsageCalibration is a provider's current-period reading together with
// the observed amount under the active quota mode when that reading was saved.
type ServerUsageCalibration struct {
	CalibratedBytes        int64
	ObservedBytes          int64
	ObservedUpBytes        int64
	ObservedDownBytes      int64
	HasDirectionalSnapshot bool
	ProviderUpBytes        int64
	ProviderDownBytes      int64
	HasProviderDirections  bool
	CalibratedAt           time.Time
}

func saveServerUsageCalibrationTx(ctx context.Context, tx *sql.Tx, serverID int64, billingMode string, calibratedBytes *int64, periodStart, now time.Time, providerDirections ...[2]int64) error {
	if calibratedBytes == nil {
		if len(providerDirections) != 0 {
			return errors.New("provider directions require a calibrated amount")
		}
		return nil
	}
	if *calibratedBytes < 0 || periodStart.IsZero() {
		return errors.New("invalid server usage calibration")
	}
	up, down, extra, err := ServerQuotaCounters(ctx, tx, serverID, periodStart, now)
	if err != nil {
		return err
	}
	down += extra
	observed := domain.ServerQuotaBilled(billingMode, up, down)
	var providerUp, providerDown any
	if len(providerDirections) > 1 {
		return errors.New("multiple provider direction snapshots")
	}
	if len(providerDirections) == 1 {
		p := providerDirections[0]
		if p[0] < 0 || p[1] < 0 || p[0] > math.MaxInt64-p[1] || domain.ServerQuotaBilled(billingMode, p[0], p[1]) != *calibratedBytes {
			return errors.New("invalid provider direction snapshot")
		}
		providerUp, providerDown = p[0], p[1]
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO server_usage_calibrations(server_id,period_start,calibrated_bytes,observed_bytes,observed_up_bytes,observed_down_bytes,provider_up_bytes,provider_down_bytes,calibrated_at)
		VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(server_id) DO UPDATE SET period_start=excluded.period_start,
		calibrated_bytes=excluded.calibrated_bytes,observed_bytes=excluded.observed_bytes,
		observed_up_bytes=excluded.observed_up_bytes,observed_down_bytes=excluded.observed_down_bytes,
		provider_up_bytes=excluded.provider_up_bytes,provider_down_bytes=excluded.provider_down_bytes,
		calibrated_at=excluded.calibrated_at`,
		serverID, periodStart.UTC().Format("2006-01-02"), *calibratedBytes, observed, up, down, providerUp, providerDown, fmtTime(now))
	return err
}

// GetServerUsageCalibration returns a calibration only for the requested
// billing period. Prior-period readings remain in storage but are never billed.
func (s *Store) GetServerUsageCalibration(ctx context.Context, serverID int64, periodStart time.Time) (ServerUsageCalibration, bool, error) {
	var c ServerUsageCalibration
	if periodStart.IsZero() {
		return c, false, nil
	}
	var calibratedAt string
	var observedUp, observedDown sql.NullInt64
	var providerUp, providerDown sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT calibrated_bytes,observed_bytes,observed_up_bytes,observed_down_bytes,provider_up_bytes,provider_down_bytes,calibrated_at
		FROM server_usage_calibrations WHERE server_id=? AND period_start=?`,
		serverID, periodStart.UTC().Format("2006-01-02")).Scan(&c.CalibratedBytes, &c.ObservedBytes, &observedUp, &observedDown, &providerUp, &providerDown, &calibratedAt)
	if isNoRows(err) {
		return c, false, nil
	}
	if providerUp.Valid && providerDown.Valid {
		c.ProviderUpBytes, c.ProviderDownBytes = providerUp.Int64, providerDown.Int64
		c.HasProviderDirections = true
	}
	if err != nil {
		return c, false, err
	}
	if observedUp.Valid && observedDown.Valid {
		c.ObservedUpBytes = observedUp.Int64
		c.ObservedDownBytes = observedDown.Int64
		c.HasDirectionalSnapshot = true
	}
	c.CalibratedAt = parseTime(calibratedAt)
	return c, true, nil
}

// ServerQuotaCounters reads both ledgers in one statement so a concurrent
// heartbeat cannot be partially included in a quota or calibration snapshot.
func ServerQuotaCounters(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64, from, to time.Time) (up, down, extra int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT COALESCE(SUM(up),0),COALESCE(SUM(down),0),
 (SELECT COALESCE(SUM(extra),0) FROM server_tx_daily WHERE server_id=?1 AND bucket BETWEEN ?2 AND ?3)
 FROM traffic_daily WHERE subject='server' AND subject_id=?1 AND bucket BETWEEN ?2 AND ?3`,
		id, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02")).Scan(&up, &down, &extra)
	if err == nil && (!domain.ValidTrafficTotals(up, down) || extra < 0 || extra > math.MaxInt64-up-down) {
		err = invalidTrafficTotals()
	}
	return
}

func (s *Store) TxCompensationState(ctx context.Context, id int64) (string, *time.Time, error) {
	var status, at string
	err := s.db.QueryRowContext(ctx, "SELECT status,sampled_at FROM server_tx_state WHERE server_id=?", id).Scan(&status, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "pending", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	t := parseTime(at)
	return status, &t, nil
}
