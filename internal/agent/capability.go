package agent

import (
	"errors"
	"runtime"

	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/core"
)

// capabilityPlatform describes this host to the capability registry.
func capabilityPlatform() agentcap.Platform {
	return agentcap.Platform{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Xray: core.XrayPlatform()}
}

// followVolatileCapabilities moves the floor of every capability which needs
// no cleanup to what the desired state uses, and reports whether any moved.
// The sticky floors keep their own rules in rememberNetworkIntent.
func (s *State) followVolatileCapabilities(ds *agentproto.DesiredState) bool {
	changed := false
	for _, c := range agentcap.All() {
		floor := agentcap.Field(s, c.State)
		if !c.Volatile || floor == nil {
			continue
		}
		want := 0
		if ds.CapabilityVersion(c.Name) > 0 {
			want = c.Version
		}
		changed = changed || *floor != want
		*floor = want
	}
	return changed
}

func (s *State) validateVolatileCapabilities() error {
	for _, c := range agentcap.All() {
		floor := agentcap.Field(s, c.State)
		if c.Volatile && floor != nil && (*floor < 0 || *floor > c.Version) {
			return errors.New(c.Hints.Persisted)
		}
	}
	return nil
}
