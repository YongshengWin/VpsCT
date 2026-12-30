package desired

import (
	"fmt"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

func impactState(edit func(*agentproto.DesiredState)) *agentproto.DesiredState {
	ds := &agentproto.DesiredState{
		ServerID: 1, ServerName: "fixture", PublicHost: "fixture.example.test",
		Versions: map[string]agentproto.CoreVersion{"sing-box": {Version: "1.12.0"}, "xray": {Version: "25.1.1"}, "snell-server": {Version: "5.0.0"}, "mita": {Version: "3.20.0"}},
		Nodes: []agentproto.NodeSpec{
			{NodeID: 1, Name: "box-a", Protocol: "ss", Core: "singbox", ListenPort: 21001, Params: map[string]any{"method": "aes-128-gcm"}},
			{NodeID: 2, Name: "box-b", Protocol: "ss", Core: "singbox", ListenPort: 21002, Params: map[string]any{}},
			{NodeID: 3, Name: "box-blocked", Protocol: "ss", Core: "singbox", ListenPort: 21003, Blocked: true, Params: map[string]any{}},
			{NodeID: 4, Name: "xray", Protocol: "vless", Core: "xray", ListenPort: 21004, Params: map[string]any{"network": "xhttp"}},
			{NodeID: 5, Name: "snell", Protocol: "snell", Core: "snell", ListenPort: 21005, Params: map[string]any{}},
			{NodeID: 6, Name: "mieru", Protocol: "mieru", Core: "mita", ListenPort: 21006, Params: map[string]any{}},
		},
		Forwards: []agentproto.ForwardSpec{
			{ForwardID: 1, Revision: 1, Config: networkconfig.Forward{ListenPort: 25001, Network: "tcp"}},
			{ForwardID: 2, Revision: 1, Config: networkconfig.Forward{ListenPort: 25002, Network: "tcp"}, Engine: networkconfig.ForwardEngineNftables},
			{ForwardID: 3, Revision: 1, Config: networkconfig.Forward{ListenPort: 25003, Network: "tcp"}, Blocked: true},
		},
	}
	if edit != nil {
		edit(ds)
	}
	ds.Hash = Hash(ds)
	return ds
}

func TestCompareProcesses(t *testing.T) {
	base := impactState(nil)
	shared := map[int64]string{1: EffectRestart, 2: EffectRestart}
	cases := []struct {
		name     string
		edit     func(*agentproto.DesiredState)
		changed  bool
		singBox  bool
		nodes    map[int64]string
		forwards map[int64]string
	}{
		{name: "identical"},
		{name: "server name only", edit: func(ds *agentproto.DesiredState) { ds.ServerName = "renamed" }, changed: true},
		{name: "node name only", edit: func(ds *agentproto.DesiredState) { ds.Nodes[0].Name = "renamed" }, changed: true},
		// Every dual-stack core follows the server strategy except Snell,
		// which cannot express a preference.
		{name: "server strategy", edit: func(ds *agentproto.DesiredState) { ds.ResolveStrategy = networkconfig.PreferIPv6 }, changed: true, singBox: true,
			nodes: map[int64]string{1: EffectRestart, 2: EffectRestart, 4: EffectRestart, 6: EffectRestart}, forwards: map[int64]string{1: EffectRestart}},
		{name: "ipv4 only", edit: func(ds *agentproto.DesiredState) { ds.IPv4Only = true }, changed: true, singBox: true,
			nodes: map[int64]string{1: EffectRestart, 2: EffectRestart, 4: EffectRestart, 5: EffectRestart, 6: EffectRestart}, forwards: map[int64]string{1: EffectRestart}},
		{name: "sing-box node override", edit: func(ds *agentproto.DesiredState) { ds.Nodes[0].ResolveStrategy = networkconfig.IPv6Only }, changed: true, singBox: true,
			nodes: shared, forwards: map[int64]string{1: EffectRestart}},
		{name: "override equal to inherited", edit: func(ds *agentproto.DesiredState) { ds.Nodes[0].ResolveStrategy = networkconfig.PreferIPv4 }, changed: true},
		// A blocked sing-box node is still compiled into the shared config.
		{name: "blocked sing-box node edit", edit: func(ds *agentproto.DesiredState) { ds.Nodes[2].ListenPort = 21999 }, changed: true, singBox: true,
			nodes: shared, forwards: map[int64]string{1: EffectRestart}},
		{name: "xray node only", edit: func(ds *agentproto.DesiredState) { ds.Nodes[3].ResolveStrategy = networkconfig.PreferIPv6 }, changed: true, nodes: map[int64]string{4: EffectRestart}},
		{name: "snell node only", edit: func(ds *agentproto.DesiredState) { ds.Nodes[4].ResolveStrategy = networkconfig.IPv4Only }, changed: true, nodes: map[int64]string{5: EffectRestart}},
		{name: "snell preference renders the same", edit: func(ds *agentproto.DesiredState) { ds.Nodes[4].ResolveStrategy = networkconfig.PreferIPv4 }, changed: true},
		{name: "mieru node only", edit: func(ds *agentproto.DesiredState) { ds.Nodes[5].Params = map[string]any{"transport": "UDP"} }, changed: true, nodes: map[int64]string{6: EffectRestart}},
		{name: "kernel forward only", edit: func(ds *agentproto.DesiredState) { ds.Forwards[1].Config.TargetPort = 8443 }, changed: true, forwards: map[int64]string{2: EffectRestart}},
		// The standby target is probed, never rendered: naming, replacing or
		// dropping it restarts nothing. Moving to it changes the target.
		{name: "standby of a sing-box forward", edit: func(ds *agentproto.DesiredState) {
			ds.Forwards[0].Standby = &agentproto.ForwardStandby{Host: "203.0.113.200", Port: 8443}
		}, changed: true},
		{name: "standby of a kernel forward", edit: func(ds *agentproto.DesiredState) {
			ds.Forwards[1].Standby = &agentproto.ForwardStandby{Host: "203.0.113.200", Port: 8443}
		}, changed: true},
		{name: "switch to the standby", edit: func(ds *agentproto.DesiredState) {
			f := &ds.Forwards[0]
			f.Standby = &agentproto.ForwardStandby{Host: f.Config.TargetHost, Port: f.Config.TargetPort}
			f.Config.TargetHost, f.Config.TargetPort = "203.0.113.200", 8443
		}, changed: true, singBox: true, nodes: shared, forwards: map[int64]string{1: EffectRestart}},
		{name: "blocked forward edit", edit: func(ds *agentproto.DesiredState) { ds.Forwards[2].Config.TargetPort = 8443 }, changed: true},
		{name: "forward to kernel", edit: func(ds *agentproto.DesiredState) { ds.Forwards[0].Engine = networkconfig.ForwardEngineNftables }, changed: true, singBox: true,
			nodes: shared, forwards: map[int64]string{1: EffectEngine}},
		{name: "sing-box node blocked", edit: func(ds *agentproto.DesiredState) { ds.Nodes[1].Blocked = true }, changed: true, singBox: true,
			nodes: map[int64]string{1: EffectRestart, 2: EffectDisable}, forwards: map[int64]string{1: EffectRestart}},
		{name: "blocked node resumed", edit: func(ds *agentproto.DesiredState) { ds.Nodes[2].Blocked = false }, changed: true, singBox: true,
			nodes: map[int64]string{1: EffectRestart, 2: EffectRestart, 3: EffectResume}, forwards: map[int64]string{1: EffectRestart}},
		// A disabled server publishes no nodes and blocks every forward.
		{name: "server disabled", edit: func(ds *agentproto.DesiredState) {
			ds.Nodes = nil
			for i := range ds.Forwards {
				ds.Forwards[i].Blocked = true
			}
		}, changed: true, nodes: map[int64]string{1: EffectDisable, 2: EffectDisable, 4: EffectDisable, 5: EffectDisable, 6: EffectDisable}, forwards: map[int64]string{1: EffectDisable, 2: EffectDisable}},
	}
	for _, tc := range cases {
		got := Compare(base, impactState(tc.edit))
		if tc.nodes == nil {
			tc.nodes = map[int64]string{}
		}
		if tc.forwards == nil {
			tc.forwards = map[int64]string{}
		}
		if got.Changed != tc.changed || got.SingBox != tc.singBox || fmt.Sprint(got.Nodes) != fmt.Sprint(tc.nodes) || fmt.Sprint(got.Forwards) != fmt.Sprint(tc.forwards) {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
	// Nothing runs on a disabled server, so nothing is interrupted there.
	off := func(strategy string) *agentproto.DesiredState {
		return impactState(func(ds *agentproto.DesiredState) {
			ds.Nodes, ds.ResolveStrategy = nil, strategy
			for i := range ds.Forwards {
				ds.Forwards[i].Blocked = true
			}
		})
	}
	if got := Compare(off(""), off(networkconfig.PreferIPv6)); !got.Changed || got.SingBox || len(got.Nodes)+len(got.Forwards) != 0 {
		t.Errorf("disabled server: %+v", got)
	}
}
