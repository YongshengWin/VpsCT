package desired

import (
	"crypto/sha256"
	"encoding/json"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

// Effects use the vocabulary of store.NetworkImpact.
const (
	EffectRestart = "restart" // keeps running, its process is restarted
	EffectDisable = "disable" // stops serving
	EffectResume  = "resume"  // starts serving
	EffectEngine  = "engine"  // a forward moves between sing-box and the kernel
)

// ProcessDiff is the difference between two desired states as the processes
// on the agent see it. It is derived from the inputs each core renders its
// configuration from, so a field no core reads never reports a restart.
type ProcessDiff struct {
	// Changed reports that the states differ at all: a new revision would be
	// published even when no process is touched.
	Changed bool
	// SingBox reports that the shared sing-box process keeps running and is
	// reloaded with a different configuration.
	SingBox bool
	// Nodes and Forwards hold only what changes at run time, by identity.
	Nodes    map[int64]string
	Forwards map[int64]string
}

func digest(v any) [sha256.Size]byte {
	b, _ := json.Marshal(v)
	return sha256.Sum256(b)
}

func isSingBox(n agentproto.NodeSpec) bool { return n.Core == string(domain.CoreSingBox) }

func kernelForward(f agentproto.ForwardSpec) bool {
	return f.Engine == networkconfig.ForwardEngineNftables
}

func liveForward(f agentproto.ForwardSpec) bool { return !f.Blocked && !f.Retired }

// renderedForward is the forward as a process or the kernel rules see it.
// The target in use is already in Config. The standby target is only probed,
// so changing it restarts nothing.
func renderedForward(f agentproto.ForwardSpec) agentproto.ForwardSpec {
	f.Standby = nil
	return f
}

// renderedNode is what a core reads from one node. The display name is not
// rendered, and an override equal to what the node inherits renders the same.
func renderedNode(ds *agentproto.DesiredState, n agentproto.NodeSpec) agentproto.NodeSpec {
	n.Name = ""
	n.ResolveStrategy = networkconfig.EffectiveStrategy(ds.IPv4Only, ds.ResolveStrategy, n.ResolveStrategy)
	// Snell can only turn IPv6 off.
	if n.Core == string(domain.CoreSnell) && n.ResolveStrategy != networkconfig.IPv4Only {
		n.ResolveStrategy = ""
	}
	return n
}

func coreVersionKey(core string) string {
	switch core {
	case string(domain.CoreSnell):
		return "snell-server"
	case string(domain.CoreSingBox):
		return "sing-box"
	}
	return core
}

// singBoxInput is everything the one shared configuration is compiled from:
// the server-wide resolver default, every sing-box node (a blocked node is
// still compiled) and every forward the process carries.
func singBoxInput(ds *agentproto.DesiredState) (fingerprint [sha256.Size]byte, running bool) {
	in := struct {
		Strategy  string
		IPv4Only  bool
		Tuning    agentproto.Tuning
		Version   agentproto.CoreVersion
		WireGuard int
		UDP       int
		Nodes     []agentproto.NodeSpec
		Forwards  []agentproto.ForwardSpec
	}{
		Strategy: networkconfig.EffectiveStrategy(ds.IPv4Only, ds.ResolveStrategy, ""), IPv4Only: ds.IPv4Only,
		Tuning: ds.Tuning, Version: ds.Versions["sing-box"], WireGuard: ds.NetworkWireGuardVersion, UDP: ds.ForwardUDPVersion,
	}
	for _, n := range ds.Nodes {
		if !isSingBox(n) {
			continue
		}
		running = running || !n.Blocked
		in.Nodes = append(in.Nodes, renderedNode(ds, n))
	}
	for _, f := range ds.Forwards {
		if kernelForward(f) || !liveForward(f) {
			continue
		}
		running = true
		in.Forwards = append(in.Forwards, renderedForward(f))
	}
	return digest(in), running
}

// standaloneInput is what the own service of a Snell, Xray or mieru node is
// rendered from.
func standaloneInput(ds *agentproto.DesiredState, n agentproto.NodeSpec) [sha256.Size]byte {
	return digest(struct {
		IPv4Only bool
		Tuning   agentproto.Tuning
		Version  agentproto.CoreVersion
		Node     agentproto.NodeSpec
	}{n.Core == string(domain.CoreXray) && ds.IPv4Only, ds.Tuning, ds.Versions[coreVersionKey(n.Core)], renderedNode(ds, n)})
}

// Compare reports what moving an agent from before to after does to its
// processes. Private and public sing-box permission groups are a local
// decision of the agent, so the shared process is treated as one.
func Compare(before, after *agentproto.DesiredState) ProcessDiff {
	d := ProcessDiff{Changed: before.Hash != after.Hash, Nodes: map[int64]string{}, Forwards: map[int64]string{}}
	beforeBox, wasRunning := singBoxInput(before)
	afterBox, staysRunning := singBoxInput(after)
	d.SingBox = wasRunning && staysRunning && beforeBox != afterBox

	old := map[int64]agentproto.NodeSpec{}
	for _, n := range before.Nodes {
		old[n.NodeID] = n
	}
	seen := map[int64]bool{}
	for _, n := range after.Nodes {
		seen[n.NodeID] = true
		prev, existed := old[n.NodeID]
		was := existed && !prev.Blocked
		switch {
		case !was && !n.Blocked:
			d.Nodes[n.NodeID] = EffectResume
		case was && n.Blocked:
			d.Nodes[n.NodeID] = EffectDisable
		case !was:
		case prev.Core != n.Core:
			d.Nodes[n.NodeID] = EffectRestart
		case isSingBox(n):
			if d.SingBox {
				d.Nodes[n.NodeID] = EffectRestart
			}
		case standaloneInput(before, prev) != standaloneInput(after, n):
			d.Nodes[n.NodeID] = EffectRestart
		}
	}
	for id, n := range old {
		if !seen[id] && !n.Blocked {
			d.Nodes[id] = EffectDisable
		}
	}

	oldForwards := map[int64]agentproto.ForwardSpec{}
	for _, f := range before.Forwards {
		oldForwards[f.ForwardID] = f
	}
	seenForwards := map[int64]bool{}
	for _, f := range after.Forwards {
		seenForwards[f.ForwardID] = true
		prev, existed := oldForwards[f.ForwardID]
		was := existed && liveForward(prev)
		switch {
		case !was && liveForward(f):
			d.Forwards[f.ForwardID] = EffectResume
		case was && !liveForward(f):
			d.Forwards[f.ForwardID] = EffectDisable
		case !was:
		case kernelForward(prev) != kernelForward(f):
			d.Forwards[f.ForwardID] = EffectEngine
		case kernelForward(f):
			// The kernel carries each forward by its own rules; nothing a
			// sing-box reload does reaches it.
			if digest(renderedForward(prev)) != digest(renderedForward(f)) {
				d.Forwards[f.ForwardID] = EffectRestart
			}
		case d.SingBox:
			d.Forwards[f.ForwardID] = EffectRestart
		}
	}
	for id, f := range oldForwards {
		if !seenForwards[id] && liveForward(f) {
			d.Forwards[id] = EffectDisable
		}
	}
	return d
}
