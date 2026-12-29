package agent

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/nft"
)

type fakeKernelRules struct {
	exists   bool
	plans    []nft.KernelForwardPlan
	removed  int
	conflict error
	fail     error
}

func (r *fakeKernelRules) EnsureKernelForwards(_ context.Context, plan nft.KernelForwardPlan) error {
	if r.fail != nil {
		return r.fail
	}
	if _, err := nft.KernelForwardRules(plan); err != nil {
		return err
	}
	r.plans, r.exists = append(r.plans, plan), true
	return nil
}
func (r *fakeKernelRules) RemoveKernelForwards(context.Context) error {
	r.removed++
	r.exists = false
	return nil
}
func (r *fakeKernelRules) KernelForwardsExist(context.Context) (bool, error) { return r.exists, nil }
func (r *fakeKernelRules) ForwardHookConflict(context.Context, []string) error {
	return r.conflict
}

type fakeKernelHost struct {
	route  string
	values map[string]string
	writes []string
	// saved is what the state file held when a switch was written.
	saved func() bool
	early bool
}

func (h *fakeKernelHost) RouteInterface(context.Context, netip.Addr) (string, error) {
	if h.route == "" {
		return "", errors.New("unreachable")
	}
	return h.route, nil
}
func (h *fakeKernelHost) Forwarding(name string) (string, error) {
	value, ok := h.values[name]
	if !ok {
		return "", errors.New("no such interface")
	}
	return value, nil
}
func (h *fakeKernelHost) SetForwarding(name, value string) error {
	if h.saved != nil && !h.saved() {
		h.early = true
	}
	h.values[name] = value
	h.writes = append(h.writes, name+"="+value)
	return nil
}

type kernelFixture struct {
	engine *kernelForwards
	rules  *fakeKernelRules
	host   *fakeKernelHost
	state  *State
	saves  int
	nat    natconfig.Config
}

func newKernelFixture() *kernelFixture {
	fx := &kernelFixture{rules: &fakeKernelRules{}, host: &fakeKernelHost{route: "eth0", values: map[string]string{"all": "0", "eth0": "0", "eth1": "0"}}, state: &State{}, nat: natconfig.Config{Schema: 1}}
	saved := false
	fx.host.saved = func() bool { return saved }
	fx.engine = &kernelForwards{rules: fx.rules, host: fx.host, bootID: "boot-1",
		snapshot: func() *agentproto.NetworkSnapshot {
			return &agentproto.NetworkSnapshot{Version: 1, CollectorID: strings.Repeat("a", 32), BootID: "boot-1", Sequence: 1, SampledAt: time.Now(), Status: "ok",
				Interfaces: []agentproto.NetworkInterface{{ID: strings.Repeat("1", 32), Generation: strings.Repeat("b", 32), Name: "eth0", Index: 2, Kind: "ether", Up: true, Carrier: true, DefaultIPv4: true, Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"}}}}
		},
		nat:   func(*agentproto.DesiredState) (natconfig.Config, error) { return fx.nat, nil },
		state: func() *State { return fx.state },
		save: func() error {
			fx.saves++
			saved = fx.state.KernelForward != nil && len(fx.state.KernelForward.Interfaces) > 0
			return nil
		}}
	return fx
}

func kernelSpec(id int64, port int) agentproto.ForwardSpec {
	return agentproto.ForwardSpec{ForwardID: id, Revision: 1, Engine: "nftables", Config: networkconfig.Forward{ListenMode: "all", ListenPort: port, Network: "both", TargetHost: "203.0.113.10", TargetPort: 443,
		SourceMode: "cidr", SourceCIDRs: []string{"198.51.100.0/24", "2001:db8::/48"}, MaxTCPConnections: 8, MaxUDPSessions: 16, UDPIdleSeconds: 30}}
}

func kernelDesired(forwards ...agentproto.ForwardSpec) *agentproto.DesiredState {
	return &agentproto.DesiredState{ForwardNftablesVersion: 1, Forwards: forwards}
}

func TestKernelEngineApplyAndCleanup(t *testing.T) {
	fx := newKernelFixture()
	fx.nat = natconfig.Config{Schema: 1, LocalAddress: "192.0.2.1", Mappings: []natconfig.Mapping{{PublicPort: 24001, LocalPort: 31001, Count: 1}}}
	fx.state.ForwardNftablesVersion = 1
	ctx := context.Background()
	live := kernelSpec(1, 24001)
	ds := kernelDesired(live)
	staged, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards})
	if err != nil || len(staged.Failed) != 0 || len(staged.Shared) != 0 {
		t.Fatal(staged, err)
	}
	if len(fx.rules.plans) != 1 {
		t.Fatal("table not installed")
	}
	plan := fx.rules.plans[0]
	want := nft.KernelForward{ForwardID: 1, Network: "both", ListenPort: 24001, Interface: "eth0", Target: netip.MustParseAddr("203.0.113.10"), TargetPort: 443,
		Sources: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}, MaxTCP: 8, MaxUDP: 16, UDPIdleSeconds: 30,
		Aliases: map[string][]int{"tcp": {31001}, "udp": {31001}}, AliasAddress: "192.0.2.1"}
	if len(plan.Forwards) != 1 || !reflect.DeepEqual(plan.Forwards[0], want) {
		t.Fatalf("plan: %+v", plan.Forwards)
	}
	// Only the interface in use is switched, never the global switch, and
	// what it replaced is on disk before the write.
	if !reflect.DeepEqual(fx.host.writes, []string{"eth0=1"}) || fx.host.values["all"] != "0" || fx.host.early {
		t.Fatal("forwarding switches:", fx.host.writes, fx.host.early)
	}
	if !reflect.DeepEqual(plan.Fenced, []string{"eth0"}) {
		t.Fatal("an interface the agent switched on must be fenced:", plan.Fenced)
	}
	k := fx.state.KernelForward
	if k == nil || k.BootID != "boot-1" || k.Interfaces["eth0"] != "0" || !reflect.DeepEqual(k.Forwards, []int64{1}) || !reflect.DeepEqual(fx.engine.Serving(), []int64{1}) {
		t.Fatalf("state: %+v", k)
	}
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: ds, Forwards: ds.Forwards}); err != nil {
		t.Fatal(err)
	}
	// An unchanged apply leaves the table alone: its connection counts stay.
	if _, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards}); err != nil || len(fx.rules.plans) != 1 || fx.rules.removed != 0 {
		t.Fatal("unchanged forwards replaced the table", err, len(fx.rules.plans))
	}
	if fx.engine.NeedsApply(ctx) {
		t.Fatal("healthy engine asks for an apply")
	}
	fx.rules.exists = false
	if !fx.engine.NeedsApply(ctx) {
		t.Fatal("a flushed table goes unnoticed")
	}
	fx.rules.exists = true
	fx.host.values["eth0"] = "0"
	if !fx.engine.NeedsApply(ctx) {
		t.Fatal("a reset forwarding switch goes unnoticed")
	}
	fx.host.values["eth0"] = "1"

	// Retired: still desired until the receipt is acknowledged. The table and
	// the switch go at once, the downgrade floor only with the forward.
	retired := live
	retired.Blocked, retired.Retired = true, true
	ds = kernelDesired(retired)
	if _, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards}); err != nil || fx.rules.removed != 0 {
		t.Fatal("stage must not remove anything", err)
	}
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: ds, Forwards: ds.Forwards}); err != nil {
		t.Fatal(err)
	}
	if fx.rules.removed != 1 || fx.host.values["eth0"] != "0" || fx.state.KernelForward != nil || fx.state.ForwardNftablesVersion != 1 {
		t.Fatalf("cleanup: removed %d eth0 %s state %+v floor %d", fx.rules.removed, fx.host.values["eth0"], fx.state.KernelForward, fx.state.ForwardNftablesVersion)
	}
	ds = &agentproto.DesiredState{}
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: ds}); err != nil || fx.state.ForwardNftablesVersion != 0 {
		t.Fatal("floor kept after the last kernel forward left", err)
	}
}

func TestKernelEngineRefusals(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		edit func(*kernelFixture, *agentproto.ForwardSpec)
		want string
	}{
		"domain target":  {func(_ *kernelFixture, f *agentproto.ForwardSpec) { f.Config.TargetHost = "example.com" }, "域名"},
		"ipv6 target":    {func(_ *kernelFixture, f *agentproto.ForwardSpec) { f.Config.TargetHost = "2001:db8::1" }, "IPv4"},
		"private target": {func(_ *kernelFixture, f *agentproto.ForwardSpec) { f.Config.TargetHost = "10.0.0.8" }, "公网"},
		"ipv6 sources":   {func(_ *kernelFixture, f *agentproto.ForwardSpec) { f.Config.SourceCIDRs = []string{"2001:db8::/48"} }, "IPv4 客户端"},
		"no route":       {func(fx *kernelFixture, _ *agentproto.ForwardSpec) { fx.host.route = "" }, "forward_route_unavailable"},
		"local target":   {func(fx *kernelFixture, _ *agentproto.ForwardSpec) { fx.host.route = "lo" }, "forward_route_unavailable"},
		"foreign policy": {func(fx *kernelFixture, _ *agentproto.ForwardSpec) {
			fx.rules.conflict = errors.New("[forward_policy_unsupported] x")
		}, "forward_policy_unsupported"},
		"nat other iface": {func(fx *kernelFixture, _ *agentproto.ForwardSpec) {
			fx.nat = natconfig.Config{Schema: 1, Interface: "eth1", Mappings: []natconfig.Mapping{{PublicPort: 24001, LocalPort: 31001, Count: 1}}}
		}, "forward_route_mismatch"},
	} {
		fx := newKernelFixture()
		f := kernelSpec(1, 24001)
		tc.edit(fx, &f)
		ds := kernelDesired(f)
		staged, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards})
		if err != nil || staged.Failed[1] == nil || !strings.Contains(staged.Failed[1].Error(), tc.want) {
			t.Fatalf("%s: %v %v", name, staged.Failed, err)
		}
		// A refused forward changes nothing on the host.
		if len(fx.rules.plans) != 0 || len(fx.host.writes) != 0 || !strings.Contains(fx.engine.Status()[1], tc.want) {
			t.Fatalf("%s: host touched or status missing: %v %v", name, fx.host.writes, fx.engine.Status())
		}
	}
	// One forward the host cannot carry does not take the others down.
	fx := newKernelFixture()
	bad := kernelSpec(2, 24002)
	bad.Config.TargetHost = "example.com"
	ds := kernelDesired(kernelSpec(1, 24001), bad)
	staged, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards})
	if err != nil || len(staged.Failed) != 1 || staged.Failed[2] == nil || len(fx.rules.plans) != 1 || len(fx.rules.plans[0].Forwards) != 1 {
		t.Fatal(staged.Failed, err)
	}
}

func TestKernelEngineRollsBackFailedInstall(t *testing.T) {
	fx := newKernelFixture()
	fx.rules.fail = errors.New("nft: syntax")
	ds := kernelDesired(kernelSpec(1, 24001))
	if _, err := fx.engine.Stage(context.Background(), forwardStage{Desired: ds, Forwards: ds.Forwards}); err == nil {
		t.Fatal("a failed table replacement was reported as success")
	}
	if fx.host.values["eth0"] != "0" || !reflect.DeepEqual(fx.host.writes, []string{"eth0=1", "eth0=0"}) {
		t.Fatal("forwarding switch left on after a failed install:", fx.host.writes)
	}
	if k := fx.state.KernelForward; k == nil || len(k.Interfaces) != 0 || len(k.Forwards) != 0 {
		t.Fatalf("state after rollback: %+v", k)
	}
}

func TestKernelEngineLeavesForeignForwardingAlone(t *testing.T) {
	ctx := context.Background()
	ds := kernelDesired(kernelSpec(1, 24001))
	// A host that already routes: nothing to switch, nothing to fence,
	// nothing to give back.
	fx := newKernelFixture()
	fx.host.values = map[string]string{"all": "1", "eth0": "1"}
	if _, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards}); err != nil {
		t.Fatal(err)
	}
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: &agentproto.DesiredState{}}); err != nil {
		t.Fatal(err)
	}
	if len(fx.host.writes) != 0 || len(fx.rules.plans[0].Fenced) != 0 {
		t.Fatal("touched a routing host:", fx.host.writes, fx.rules.plans[0].Fenced)
	}
	// Routing turned on by somebody else after the agent switched its
	// interface: the switch is no longer the agent's to turn off.
	fx = newKernelFixture()
	if _, err := fx.engine.Stage(ctx, forwardStage{Desired: ds, Forwards: ds.Forwards}); err != nil {
		t.Fatal(err)
	}
	fx.host.values["all"] = "1"
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: &agentproto.DesiredState{}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fx.host.writes, []string{"eth0=1"}) || fx.host.values["eth0"] != "1" {
		t.Fatal("turned off forwarding another owner now relies on:", fx.host.writes)
	}
	// A record of an earlier boot is void: the reboot already reset it.
	fx = newKernelFixture()
	fx.state.KernelForward = &kernelForwardState{BootID: "boot-0", Interfaces: map[string]string{"eth1": "0"}}
	fx.host.values["eth1"] = "1"
	if err := fx.engine.Commit(ctx, forwardCommit{Desired: &agentproto.DesiredState{}}); err != nil || len(fx.host.writes) != 0 {
		t.Fatal("restored a switch recorded before a reboot", err, fx.host.writes)
	}
}

// A forward changing engines is prepared on the new one, held on the old one
// until the apply is confirmed, and only then released.
func TestForwardEngineSwitchKeepsOldPathUntilConfirmed(t *testing.T) {
	ctx := context.Background()
	fx := newKernelFixture()
	a := &Agent{StateDir: t.TempDir(), State: fx.state}
	a.forwardEngines = map[string]forwardEngine{forwardEngineSingBox: singBoxForwards{agent: a}, forwardEngineNftables: fx.engine}
	apply := func(ds *agentproto.DesiredState) *forwardPlan {
		t.Helper()
		plan, err := a.planForwards(ds)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.stageForwards(ctx, plan); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	shared := kernelSpec(1, 24001)
	shared.Engine = ""
	ds := &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{shared}}
	plan := apply(ds)
	if len(plan.sharedForwards(ds)) != 1 || len(fx.rules.plans) != 0 {
		t.Fatal("a sing-box forward touched the kernel engine")
	}
	if err := a.commitForwards(ctx, plan); err != nil || a.State.ForwardEngines != nil || fx.rules.removed != 0 || fx.saves != 0 || fx.state.KernelForward != nil {
		t.Fatal("a host with one engine keeps no engine record and is not inspected", err, a.State.ForwardEngines, fx.rules.removed, fx.saves)
	}
	a.State.ForwardEngines = map[int64]string{1: forwardEngineSingBox}

	// sing-box -> nftables, and the host refuses: the shared process keeps
	// the forward, the failure is reported, nothing is recorded as moved.
	fx.rules.conflict = errors.New("[forward_policy_unsupported] x")
	ds = kernelDesired(kernelSpec(1, 24001))
	plan = apply(ds)
	if len(plan.forwardFailures()) != 1 || len(plan.sharedForwards(ds)) != 1 || len(plan.localView(ds)) != 1 || plan.localView(ds)[0].Blocked {
		t.Fatal("the old engine dropped a forward the new one could not take:", plan.forwardFailures(), plan.sharedForwards(ds))
	}

	// The host accepts: the kernel takes it, the shared process lets go.
	fx.rules.conflict = nil
	plan = apply(ds)
	if len(plan.forwardFailures()) != 0 || len(plan.sharedForwards(ds)) != 0 || len(fx.rules.plans) != 1 || !plan.localView(ds)[0].Blocked {
		t.Fatal("switch to the kernel engine:", plan.forwardFailures(), plan.sharedForwards(ds))
	}
	if got := plan.kernelForwardsOf(ds); len(got) != 1 || !got[0].Blocked {
		t.Fatal("a kernel forward must reserve its port without a listener")
	}
	if err := a.commitForwards(ctx, plan); err != nil || a.State.ForwardEngines[1] != forwardEngineNftables {
		t.Fatal(err, a.State.ForwardEngines)
	}

	// nftables -> sing-box: the kernel keeps translating while the shared
	// process starts, and lets go when the apply is confirmed.
	ds = &agentproto.DesiredState{Forwards: []agentproto.ForwardSpec{shared}}
	plan = apply(ds)
	if len(plan.sharedForwards(ds)) != 1 || fx.rules.removed != 0 || !fx.rules.exists || !reflect.DeepEqual(fx.engine.Serving(), []int64{1}) {
		t.Fatal("the kernel engine let go before the new engine was confirmed", len(plan.sharedForwards(ds)), fx.rules.removed, fx.rules.exists, fx.engine.Serving(), fx.engine.Status())
	}
	if err := a.commitForwards(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if fx.rules.removed != 1 || fx.state.KernelForward != nil || fx.host.values["eth0"] != "0" || a.State.ForwardEngines[1] != forwardEngineSingBox {
		t.Fatalf("kernel engine not released: removed %d state %+v engines %v", fx.rules.removed, fx.state.KernelForward, a.State.ForwardEngines)
	}
	for _, f := range []agentproto.ForwardSpec{shared, kernelSpec(1, 24001)} {
		engine, err := a.forwardEngine(f)
		if err != nil {
			t.Fatal(err)
		}
		if got := engine.Meter(f); got.ForwardID != 1 || got.ListenPort != 24001 || got.Engine != f.Engine {
			t.Fatalf("accounting identity changed with the engine: %+v", got)
		}
	}
}

func TestUnknownForwardEngineIsRefused(t *testing.T) {
	a := &Agent{}
	f := kernelSpec(1, 24001)
	if _, err := a.planForwards(kernelDesired(f)); err == nil {
		t.Fatal("an agent without the kernel engine accepted its forward")
	}
}

func TestKernelReadiness(t *testing.T) {
	fx := newKernelFixture()
	if got := fx.engine.Readiness(context.Background()); !got.Ready || got.Interface != "eth0" || got.Reason != "" {
		t.Fatalf("%+v", got)
	}
	fx = newKernelFixture()
	fx.rules.conflict = errors.New("[forward_policy_unsupported] docker")
	if got := fx.engine.Readiness(context.Background()); got.Ready || !strings.Contains(got.Reason, "forward_policy_unsupported") {
		t.Fatalf("%+v", got)
	}
	fx = newKernelFixture()
	fx.engine.snapshot = func() *agentproto.NetworkSnapshot { return nil }
	if got := fx.engine.Readiness(context.Background()); got.Ready || got.Reason == "" {
		t.Fatalf("%+v", got)
	}
}
