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
	EngineReason string    `json:"engine_reason,omitempty"`
	Enabled      bool      `json:"enabled"`
	Revision     int64     `json:"revision"`
	Retired      bool      `json:"retired"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
