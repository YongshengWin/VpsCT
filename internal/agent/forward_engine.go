package agent

import (
	"context"
	"fmt"
	"sort"

	"ctlvps/internal/agentproto"
)

// forwardEngineSingBox carries forwards as direct inbounds of the shared
// sing-box process. It is the engine of every forward which names none.
const forwardEngineSingBox = "singbox"

// A forwardEngine delivers fixed port forwards on this host. Each forward is
// served by exactly one engine, named by its desired specification.
//
// Accounting is deliberately not owned by an engine: every engine charges the
// forward's own f<ID> counters and conntrack mark, so usage, the application
// receipt and the retirement of a forward read the same identity whichever
// engine carried its traffic. An engine only says where packets are counted.
//
// An apply talks to an engine twice. Stage runs before any proxy core is
// touched and makes the engine able to serve its forwards. Commit runs after
// the cores were applied and removes what the engine no longer serves. A
// forward moving between engines is staged in the new one first, stays held
// in the old one until the new one is confirmed, and is released last.
type forwardEngine interface {
	// Name is the engine identifier used in a forward specification.
	Name() string
	// Core names the proxy core which must run to carry the engine's
	// forwards, or "" when the engine needs no proxy process.
	Core() string
	// Meter is the accounting rule of one forward served by this engine.
	Meter(agentproto.ForwardSpec) agentproto.ForwardMeterRule
	// Stage prepares the engine's forwards. A forward it cannot serve is
	// reported in the result and does not fail the others.
	Stage(context.Context, forwardStage) (forwardStaged, error)
	// Commit releases the forwards which left the engine. Their counters stay:
	// the agent freezes the final reading and the receipt afterwards.
	Commit(context.Context, forwardCommit) error
	// Status reports, per forward, why the engine cannot serve it right now.
	Status() map[int64]string
	// NeedsApply asks for another convergence, for instance after the local
	// network changed under an applied forward.
	NeedsApply(context.Context) bool
}

// forwardStage is the input of one engine for one apply.
type forwardStage struct {
	Desired *agentproto.DesiredState
	// Forwards are the engine's own forwards, including blocked and retired
	// ones, in desired order.
	Forwards []agentproto.ForwardSpec
	// Hold are forwards which moved to another engine in this state and have
	// not been confirmed there. The engine keeps serving them unchanged.
	Hold []agentproto.ForwardSpec
}

// forwardStaged is what an engine prepared.
type forwardStaged struct {
	// Shared are forwards the engine hands to its proxy core. The agent fences
	// them in the guard transaction of that process and its driver renders
	// them; an engine without a core returns none.
	Shared []agentproto.ForwardSpec
	// Failed are forwards the engine could not prepare, by forward ID.
	Failed map[int64]error
}

// forwardCommit ends an apply for one engine.
type forwardCommit struct {
	Desired *agentproto.DesiredState
	// Release are forwards confirmed by another engine or retired: the engine
	// removes whatever it still holds for them.
	Release []int64
}

// singBoxForwards is the engine of the shared sing-box process. The process
// also serves proxy nodes, so its listeners are fenced, rendered and started
// together with them: the engine hands its forwards to that transaction
// instead of running one of its own.
type singBoxForwards struct{ agent *Agent }

func (singBoxForwards) Name() string { return forwardEngineSingBox }
func (singBoxForwards) Core() string { return "singbox" }

func (singBoxForwards) Meter(f agentproto.ForwardSpec) agentproto.ForwardMeterRule {
	return agentproto.ForwardMeterRule{ForwardID: f.ForwardID, ListenPort: f.Config.ListenPort, Blocked: f.Blocked, Retired: f.Retired}
}

func (singBoxForwards) Stage(_ context.Context, in forwardStage) (forwardStaged, error) {
	shared := append(append([]agentproto.ForwardSpec(nil), in.Forwards...), in.Hold...)
	sort.SliceStable(shared, func(i, j int) bool { return shared[i].ForwardID < shared[j].ForwardID })
	return forwardStaged{Shared: shared}, nil
}

// The shared process was already reloaded without the released forwards.
func (singBoxForwards) Commit(context.Context, forwardCommit) error { return nil }

func (e singBoxForwards) Status() map[int64]string {
	if e.agent == nil {
		return nil
	}
	return e.agent.bindings.forwardStatus()
}

// The guard monitor of the shared process already requests a new apply.
func (singBoxForwards) NeedsApply(context.Context) bool { return false }

// engines returns the registered forward engines by name.
func (a *Agent) engines() map[string]forwardEngine {
	if a.forwardEngines == nil {
		a.forwardEngines = map[string]forwardEngine{forwardEngineSingBox: singBoxForwards{agent: a}}
	}
	return a.forwardEngines
}

// forwardEngineName is the engine a specification asks for.
func forwardEngineName(agentproto.ForwardSpec) string { return forwardEngineSingBox }

func (a *Agent) forwardEngine(f agentproto.ForwardSpec) (forwardEngine, error) {
	engine := a.engines()[forwardEngineName(f)]
	if engine == nil {
		return nil, fmt.Errorf("forward %d: 本机 agent 不支持转发引擎 %q", f.ForwardID, forwardEngineName(f))
	}
	return engine, nil
}

// forwardPlan assigns every desired forward to its engine for one apply.
type forwardPlan struct {
	stages map[string]forwardStage
	// shared are the forwards carried by proxy cores, by core name.
	shared map[string][]agentproto.ForwardSpec
	// cores are the proxy cores an engine may hand forwards to.
	cores  map[string]bool
	failed map[int64]error
}

func (a *Agent) planForwards(ds *agentproto.DesiredState) (*forwardPlan, error) {
	plan := &forwardPlan{stages: map[string]forwardStage{}, shared: map[string][]agentproto.ForwardSpec{}, cores: map[string]bool{}, failed: map[int64]error{}}
	for name, engine := range a.engines() {
		plan.stages[name] = forwardStage{Desired: ds}
		if engine.Core() != "" {
			plan.cores[engine.Core()] = true
		}
	}
	for _, f := range ds.Forwards {
		engine, err := a.forwardEngine(f)
		if err != nil {
			return nil, err
		}
		stage := plan.stages[engine.Name()]
		stage.Forwards = append(stage.Forwards, f)
		plan.stages[engine.Name()] = stage
	}
	return plan, nil
}

// engineOrder stages engines without a proxy core first: a forward moving to
// one of them must be confirmed before a shared process stops carrying it.
func (a *Agent) engineOrder() []forwardEngine {
	var out []forwardEngine
	for _, engine := range a.engines() {
		out = append(out, engine)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Core() == "") != (out[j].Core() == "") {
			return out[i].Core() == ""
		}
		return out[i].Name() < out[j].Name()
	})
	return out
}

// stageForwards prepares every engine and collects the forwards which proxy
// cores have to carry.
func (a *Agent) stageForwards(ctx context.Context, plan *forwardPlan) error {
	for _, engine := range a.engineOrder() {
		staged, err := engine.Stage(ctx, plan.stages[engine.Name()])
		if err != nil {
			return fmt.Errorf("forward engine %s: %w", engine.Name(), err)
		}
		for id, failure := range staged.Failed {
			plan.failed[id] = failure
		}
		if engine.Core() != "" {
			plan.shared[engine.Core()] = append(plan.shared[engine.Core()], staged.Shared...)
		}
	}
	return nil
}

// sharedForwards lists, in desired order, the forwards proxy cores carry.
func (p *forwardPlan) sharedForwards(ds *agentproto.DesiredState) []agentproto.ForwardSpec {
	carried := map[int64]bool{}
	for _, forwards := range p.shared {
		for _, f := range forwards {
			carried[f.ForwardID] = true
		}
	}
	var out []agentproto.ForwardSpec
	for _, f := range ds.Forwards {
		if carried[f.ForwardID] {
			out = append(out, f)
		}
	}
	return out
}

// carries reports whether an engine hands its forwards to the named core.
func (p *forwardPlan) carries(core string) bool {
	return p.cores[core]
}

// commitForwards ends the apply in every engine.
func (a *Agent) commitForwards(ctx context.Context, plan *forwardPlan) error {
	for _, engine := range a.engineOrder() {
		if err := engine.Commit(ctx, forwardCommit{Desired: plan.stages[engine.Name()].Desired}); err != nil {
			return fmt.Errorf("forward engine %s: %w", engine.Name(), err)
		}
	}
	return nil
}

// forwardStatus merges what every engine reports.
func (a *Agent) forwardStatus() map[int64]string {
	var out map[int64]string
	for _, engine := range a.engineOrder() {
		for id, message := range engine.Status() {
			if out == nil {
				out = map[int64]string{}
			}
			out[id] = message
		}
	}
	return out
}
