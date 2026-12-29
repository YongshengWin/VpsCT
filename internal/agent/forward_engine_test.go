package agent

import (
	"context"
	"reflect"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

func engineForward(id int64, port int) agentproto.ForwardSpec {
	return agentproto.ForwardSpec{ForwardID: id, Revision: 1, Config: networkconfig.Forward{ListenMode: "all", ListenPort: port, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 8}}
}

// Routing forwards through an engine must not change what the shared process
// is given: the same forwards in desired order, and the accounting rule the
// agent has always persisted for them.
func TestSingBoxEngineKeepsSharedProcessDelivery(t *testing.T) {
	a := &Agent{}
	blocked := engineForward(3, 24003)
	blocked.Blocked = true
	retired := engineForward(2, 24002)
	retired.Blocked, retired.Retired = true, true
	ds := &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{engineForward(5, 24005), retired, blocked, engineForward(1, 24001)}}
	plan, err := a.planForwards(ds)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.stageForwards(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if got := plan.sharedForwards(ds); !reflect.DeepEqual(got, ds.Forwards) {
		t.Fatalf("shared process no longer receives the desired forwards in order: %+v", got)
	}
	if !plan.carries("singbox") || plan.carries("snell") || plan.carries("xray") || len(plan.failed) != 0 {
		t.Fatal("forwards are carried by the shared sing-box process only")
	}
	for _, f := range ds.Forwards {
		engine, err := a.forwardEngine(f)
		if err != nil || engine.Name() != forwardEngineSingBox || engine.Core() != "singbox" {
			t.Fatal("unexpected engine", engine, err)
		}
		want := agentproto.ForwardMeterRule{ForwardID: f.ForwardID, ListenPort: f.Config.ListenPort, Blocked: f.Blocked, Retired: f.Retired}
		if got := engine.Meter(f); got != want {
			t.Fatalf("accounting rule changed: %+v", got)
		}
	}
	if err := a.commitForwards(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
}
