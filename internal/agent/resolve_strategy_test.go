package agent

import (
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// The downgrade floor read by the updater must follow the desired state in
// both directions, also on servers without any network binding.
func TestResolveStrategyRequirementIsPersistedAndReleased(t *testing.T) {
	a := &Agent{StateDir: t.TempDir(), State: &State{ServerURL: "https://example.test", AgentToken: "fixture", ServerID: 1}}
	for revision, tc := range []struct {
		server, node string
		want         int
	}{{networkconfig.PreferIPv6, "", 1}, {networkconfig.IPv6Only, "", 1}, {"", "", 0}, {"", networkconfig.IPv4Only, 1}, {"", "", 0}} {
		ds := &agentproto.DesiredState{ServerID: 1, Revision: int64(revision + 1), ResolveStrategy: tc.server, Nodes: []agentproto.NodeSpec{{NodeID: 1, ResolveStrategy: tc.node}}}
		ds.Hash = agentproto.ContentHash(ds)
		if err := a.rememberNetworkIntent(ds); err != nil {
			t.Fatal(err)
		}
		st, err := LoadState(a.StateDir)
		if err != nil || st.ResolveStrategyVersion != tc.want {
			t.Fatalf("revision %d: persisted %+v, want %d (%v)", ds.Revision, st, tc.want, err)
		}
		a.State = st
	}
}
