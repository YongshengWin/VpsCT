package domain

import (
	"errors"
	"time"

	"ctlvps/internal/networkconfig"
)

// PortForward is independent of Node: it cannot own a share, appear in an
// all-node subscription or inherit client protocol credentials.
type PortForward struct {
	ID       int64                 `json:"id"`
	ServerID int64                 `json:"server_id"`
	Name     string                `json:"name"`
	Config   networkconfig.Forward `json:"config"`
	// Engine is the requested engine: auto, singbox or nftables.
	Engine string `json:"engine"`
	// EffectiveEngine is the engine that carries the forward: singbox or
	// nftables. auto is resolved when the forward is saved, never later.
	EffectiveEngine string `json:"effective_engine"`
	// EngineReason says why EffectiveEngine was chosen.
	EngineReason string `json:"engine_reason,omitempty"`
	// Limits are the traffic quota and the bandwidth ceiling; all zero by
	// default. They are not part of Config and its revisions: the quota is
	// judged by the controller, and changing either keeps the listener.
	Limits ForwardLimits `json:"limits"`
	// Failover is set when the forward has a backup target. Config always
	// names the primary target; Failover.Active says which one is in use.
	Failover  *ForwardFailover `json:"failover,omitempty"`
	Enabled   bool             `json:"enabled"`
	Revision  int64            `json:"revision"`
	Retired   bool             `json:"retired"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// ForwardLimits bounds one forward. Zero values mean no limit.
type ForwardLimits struct {
	// QuotaBytes is the traffic allowance of one billing period of the owning
	// server, counted from the forward's own ledger with QuotaBilling.
	QuotaBytes int64 `json:"quota_bytes"`
	// QuotaBilling is dual, up (inbound only), down (outbound only) or max,
	// the modes servers and shares use.
	QuotaBilling string `json:"quota_billing"`
	// RateUp bounds client-to-target traffic and RateDown target-to-client
	// traffic, in bytes per second.
	RateUp   int64 `json:"rate_up_bytes_per_second"`
	RateDown int64 `json:"rate_down_bytes_per_second"`
}

// Normalize validates the limits and fills the default billing mode.
func (l ForwardLimits) Normalize() (ForwardLimits, error) {
	mode, ok := NormalizeQuotaBilling(l.QuotaBilling)
	if !ok {
		return l, errors.New("转发配额计费方式须为 dual、up、down 或 max")
	}
	l.QuotaBilling = mode
	if l.QuotaBytes < 0 || l.QuotaBytes > 1<<53-1 {
		return l, errors.New("转发流量配额须为 0（不限）到 9007199254740991 字节")
	}
	return l, l.Rate().Validate()
}

// Rate is the bandwidth ceiling as the agent receives it.
func (l ForwardLimits) Rate() networkconfig.ForwardLimit {
	return networkconfig.ForwardLimit{UpBytesPerSecond: l.RateUp, DownBytesPerSecond: l.RateDown}
}

// ForwardQuotaUsage is one forward's usage in the current billing period of
// its server, judged with the quota formula servers and shares use.
type ForwardQuotaUsage struct {
	PeriodStart time.Time  `json:"period_start"`
	NextReset   *time.Time `json:"next_reset,omitempty"`
	Inbound     int64      `json:"inbound"`
	Outbound    int64      `json:"outbound"`
	Total       int64      `json:"total"`
	// Billed is the usage counted against the quota: QuotaBilled applied to
	// the period totals of both directions.
	Billed  int64   `json:"billed"`
	Quota   int64   `json:"quota"`
	Billing string  `json:"billing"`
	Percent float64 `json:"percent"`
	// Exhausted: Billed reached Quota. An enabled forward is then blocked.
	Exhausted bool `json:"exhausted"`
}

// Forward targets of a forward with failover.
const (
	ForwardTargetPrimary = "primary"
	ForwardTargetBackup  = "backup"
)

// ForwardFailover is the one optional backup target of a forward and the
// target currently in use.
type ForwardFailover struct {
	BackupHost string `json:"backup_host"`
	BackupPort int    `json:"backup_port"`
	// Active is primary or backup. It changes only through a reviewed switch,
	// automatic or manual, which gives the forward a new revision.
	Active string `json:"active"`
}

// ActiveTarget returns the target the forward delivers to right now.
func (f PortForward) ActiveTarget() (host string, port int) {
	if f.Failover != nil && f.Failover.Active == ForwardTargetBackup {
		return f.Failover.BackupHost, f.Failover.BackupPort
	}
	return f.Config.TargetHost, f.Config.TargetPort
}

// StandbyTarget returns the configured target which is not in use; ok is
// false for a forward without a backup target.
func (f PortForward) StandbyTarget() (host string, port int, ok bool) {
	switch {
	case f.Failover == nil:
		return "", 0, false
	case f.Failover.Active == ForwardTargetBackup:
		return f.Config.TargetHost, f.Config.TargetPort, true
	}
	return f.Failover.BackupHost, f.Failover.BackupPort, true
}
