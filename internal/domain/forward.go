package domain

import (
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
	// Failover is set when the forward has a backup target. Config always
	// names the primary target; Failover.Active says which one is in use.
	Failover  *ForwardFailover `json:"failover,omitempty"`
	Enabled   bool             `json:"enabled"`
	Revision  int64            `json:"revision"`
	Retired   bool             `json:"retired"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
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
