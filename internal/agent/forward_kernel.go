package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/nft"
)

const forwardEngineNftables = networkconfig.ForwardEngineNftables

// kernelForwardState is what the kernel engine changed on this host and has
// to give back. It is written before the change it describes.
type kernelForwardState struct {
	// BootID scopes Interfaces: forwarding switches do not survive a reboot.
	BootID string `json:"boot_id,omitempty"`
	// Interfaces are the per-interface IPv4 forwarding switches the agent
	// turned on, with the value they had before.
	Interfaces map[string]string `json:"interfaces,omitempty"`
	// Forwards are the forwards the kernel table currently translates.
	Forwards []int64 `json:"forwards,omitempty"`
}

// kernelRules is the part of the nft manager the kernel engine drives.
type kernelRules interface {
	EnsureKernelForwards(context.Context, nft.KernelForwardPlan) error
	RemoveKernelForwards(context.Context) error
	KernelForwardsExist(context.Context) (bool, error)
	ForwardHookConflict(context.Context, []string) error
}

// kernelHost is the host state the kernel engine reads and switches.
type kernelHost interface {
	// RouteInterface names the interface the main routing decision sends an
	// IPv4 destination through.
	RouteInterface(context.Context, netip.Addr) (string, error)
	// Forwarding reads net.ipv4.conf.<name>.forwarding; "all" is the global
	// switch.
	Forwarding(name string) (string, error)
	SetForwarding(name, value string) error
}

// kernelForwards carries forwards by destination NAT in the kernel, without
// any proxy process. See nft.KernelForwardRules for the rules themselves.
type kernelForwards struct {
	rules    kernelRules
	host     kernelHost
	bootID   string
	snapshot func() *agentproto.NetworkSnapshot
	nat      func(*agentproto.DesiredState) (natconfig.Config, error)
	state    func() *State
	save     func() error

	mu      sync.Mutex
	applied string // rendered rules of the last successful replacement
	status  map[int64]string
	ready   *agentproto.ForwardKernelStatus
	readyAt time.Time
}

func newKernelForwards(a *Agent) *kernelForwards {
	return &kernelForwards{
		rules: a.NFT, host: procKernelHost{}, bootID: a.bootID,
		snapshot: func() *agentproto.NetworkSnapshot {
			if a.network == nil {
				return nil
			}
			return a.network.Collect()
		},
		nat: func(ds *agentproto.DesiredState) (natconfig.Config, error) {
			choice, err := a.selectedNAT(ds)
			if err != nil || choice == nil || choice.Config == nil {
				return natconfig.Config{Schema: 1}, err
			}
			return *choice.Config, nil
		},
		state: func() *State { return a.State },
		save:  func() error { return a.State.Save(a.StateDir) },
	}
}

func (*kernelForwards) Name() string { return forwardEngineNftables }
func (*kernelForwards) Core() string { return "" }

func (*kernelForwards) Meter(f agentproto.ForwardSpec) agentproto.ForwardMeterRule {
	return agentproto.ForwardMeterRule{ForwardID: f.ForwardID, ListenPort: f.Config.ListenPort, Blocked: f.Blocked, Retired: f.Retired, Engine: forwardEngineNftables}.WithLimit(f)
}

func (e *kernelForwards) Serving() []int64 {
	if s := e.state().KernelForward; s != nil {
		return append([]int64(nil), s.Forwards...)
	}
	return nil
}

func (e *kernelForwards) Status() map[int64]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[int64]string, len(e.status))
	for id, message := range e.status {
		out[id] = message
	}
	return out
}

// resolve turns the live forwards into table entries. A forward the host
// cannot carry is reported and leaves the others untouched.
func (e *kernelForwards) resolve(ctx context.Context, ds *agentproto.DesiredState, forwards []agentproto.ForwardSpec) ([]nft.KernelForward, map[int64]error) {
	failed := map[int64]error{}
	var out []nft.KernelForward
	var snapshot *agentproto.NetworkSnapshot
	var cfg natconfig.Config
	var natErr error
	loaded := false
	for _, f := range forwards {
		if f.Blocked || f.Retired {
			continue
		}
		if !loaded {
			snapshot, loaded = e.snapshot(), true
			cfg, natErr = e.nat(ds)
		}
		entry, err := e.resolveOne(ctx, f, snapshot, cfg, natErr)
		if err != nil {
			failed[f.ForwardID] = err
			continue
		}
		out = append(out, entry)
	}
	if len(out) > 0 {
		names := map[string]bool{}
		for _, entry := range out {
			names[entry.Interface] = true
		}
		interfaces := make([]string, 0, len(names))
		for name := range names {
			interfaces = append(interfaces, name)
		}
		sort.Strings(interfaces)
		if err := e.rules.ForwardHookConflict(ctx, interfaces); err != nil {
			for _, entry := range out {
				failed[entry.ForwardID] = err
			}
			out = nil
		}
	}
	return out, failed
}

func (e *kernelForwards) resolveOne(ctx context.Context, f agentproto.ForwardSpec, snapshot *agentproto.NetworkSnapshot, cfg natconfig.Config, natErr error) (nft.KernelForward, error) {
	if err := f.KernelEligible(); err != nil {
		return nft.KernelForward{}, err
	}
	if natErr != nil {
		return nft.KernelForward{}, fmt.Errorf("NAT 端口映射配置不可用: %w", natErr)
	}
	// The same local resolution as a proxied forward: the direct profile must
	// name a present interface and a usable source address.
	resolved, err := netinventory.ResolveForward(f, snapshot, true, time.Now())
	if err != nil {
		return nft.KernelForward{}, err
	}
	target, err := netip.ParseAddr(f.Config.TargetHost)
	if err != nil {
		return nft.KernelForward{}, err
	}
	name, err := e.host.RouteInterface(ctx, target)
	if err != nil {
		return nft.KernelForward{}, fmt.Errorf("[forward_route_unavailable] 本机没有到转发目标的 IPv4 路由: %w", err)
	}
	if name == "" || name == "lo" {
		return nft.KernelForward{}, errors.New("[forward_route_unavailable] 转发目标在本机，内核转发没有可用的出口接口")
	}
	entry := nft.KernelForward{ForwardID: f.ForwardID, Network: f.Config.Network, ListenPort: f.Config.ListenPort, Interface: name,
		Target: target, TargetPort: f.Config.TargetPort, MaxTCP: f.Config.MaxTCPConnections, MaxUDP: f.Config.MaxUDPSessions, UDPIdleSeconds: f.Config.UDPIdleSeconds}
	if f.Config.SourceMode == "cidr" {
		entry.Sources = f.Config.KernelSources()
	}
	if direct := resolved.Direct; direct != nil {
		// The kernel engine adds no policy routing: the profile has to agree
		// with the route the host already has.
		if direct.Interface != nil && direct.Interface.Name != name {
			return nft.KernelForward{}, fmt.Errorf("[forward_route_mismatch] 直连出口接口 %s 不是本机到目标的路由接口 %s；内核转发不做策略路由，请改用 sing-box 引擎", direct.Interface.Name, name)
		}
		if source := direct.Config.SourceIPv4; source != nil {
			addr, err := netip.ParseAddr(source.Address)
			if err != nil || !addr.Is4() {
				return nft.KernelForward{}, errors.New("直连出口的 IPv4 源地址无效")
			}
			entry.SourceAddress = addr
		}
	}
	aliases, err := nft.NATAliases(cfg, f.Config.ListenPort, f.Config.Network)
	if err != nil {
		return nft.KernelForward{}, err
	}
	if len(aliases) > 0 {
		// A provider mapping bound to another interface never reaches the
		// one this forward is served on.
		if cfg.Interface != "" && cfg.Interface != name {
			return nft.KernelForward{}, fmt.Errorf("[forward_route_mismatch] NAT 端口映射绑定的接口 %s 不是本机到目标的路由接口 %s", cfg.Interface, name)
		}
		entry.Aliases, entry.AliasAddress = aliases, cfg.LocalAddress
	}
	return entry, nil
}

// own drops interface records of an earlier boot or of a host which meanwhile
// routes globally: those switches are no longer the agent's to give back.
func (e *kernelForwards) own() (*kernelForwardState, bool) {
	s := e.state()
	if s.KernelForward == nil {
		s.KernelForward = &kernelForwardState{}
	}
	k := s.KernelForward
	global, err := e.host.Forwarding("all")
	routed := err == nil && strings.TrimSpace(global) == "1"
	if k.BootID != e.bootID || routed {
		k.Interfaces = nil
	}
	k.BootID = e.bootID
	return k, routed
}

// enable turns on IPv4 forwarding for exactly the interfaces in use, never
// the global switch, and remembers what it replaced before it writes.
func (e *kernelForwards) enable(interfaces []string) error {
	k, routed := e.own()
	if routed {
		return nil
	}
	for _, name := range interfaces {
		value, err := e.host.Forwarding(name)
		if err != nil {
			return fmt.Errorf("[forward_sysctl_unavailable] 读取接口 %s 的转发开关失败: %w", name, err)
		}
		if strings.TrimSpace(value) == "1" {
			continue
		}
		if k.Interfaces == nil {
			k.Interfaces = map[string]string{}
		}
		if _, known := k.Interfaces[name]; !known {
			k.Interfaces[name] = strings.TrimSpace(value)
		}
		if err := e.save(); err != nil {
			return err
		}
		if err := e.host.SetForwarding(name, "1"); err != nil {
			return fmt.Errorf("[forward_sysctl_unavailable] 开启接口 %s 的转发开关失败: %w", name, err)
		}
	}
	return nil
}

// restore gives back the switches of interfaces no forward uses any more.
// One somebody else changed in the meantime is left alone.
func (e *kernelForwards) restore(keep map[string]bool) error {
	k, _ := e.own()
	var errs []error
	for name, prior := range k.Interfaces {
		if keep[name] {
			continue
		}
		if value, err := e.host.Forwarding(name); err == nil && strings.TrimSpace(value) == "1" {
			if err := e.host.SetForwarding(name, prior); err != nil {
				errs = append(errs, fmt.Errorf("恢复接口 %s 的转发开关失败: %w", name, err))
				continue
			}
		}
		delete(k.Interfaces, name)
	}
	return errors.Join(errs...)
}

func (e *kernelForwards) fenced() []string {
	k, routed := e.own()
	if routed {
		return nil
	}
	out := make([]string, 0, len(k.Interfaces))
	for name := range k.Interfaces {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// install replaces the table when its content changed or it went missing. An
// unchanged table is left alone, which keeps its connection counts.
func (e *kernelForwards) install(ctx context.Context, entries []nft.KernelForward) error {
	plan := nft.KernelForwardPlan{Forwards: entries, Fenced: e.fenced()}
	rules, err := nft.KernelForwardRules(plan)
	if err != nil {
		return err
	}
	exists, err := e.rules.KernelForwardsExist(ctx)
	if err != nil {
		return err
	}
	e.mu.Lock()
	same := exists && rules == e.applied
	e.mu.Unlock()
	if same {
		return nil
	}
	if err := e.rules.EnsureKernelForwards(ctx, plan); err != nil {
		return err
	}
	e.mu.Lock()
	e.applied = rules
	e.mu.Unlock()
	return nil
}

func (e *kernelForwards) record(entries []nft.KernelForward, failed map[int64]error) error {
	k, _ := e.own()
	k.Forwards = k.Forwards[:0]
	for _, entry := range entries {
		k.Forwards = append(k.Forwards, entry.ForwardID)
	}
	sort.Slice(k.Forwards, func(i, j int) bool { return k.Forwards[i] < k.Forwards[j] })
	status := map[int64]string{}
	for id, err := range failed {
		status[id] = boundedNATError(err)
	}
	e.mu.Lock()
	e.status = status
	e.mu.Unlock()
	return e.save()
}

func interfacesOf(entries []nft.KernelForward) (map[string]bool, []string) {
	set := map[string]bool{}
	for _, entry := range entries {
		set[entry.Interface] = true
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return set, names
}

// Stage makes the kernel carry its forwards, and keeps carrying the ones
// which are on their way to another engine. Nothing is removed here.
func (e *kernelForwards) Stage(ctx context.Context, in forwardStage) (forwardStaged, error) {
	entries, failed := e.resolve(ctx, in.Desired, in.Forwards)
	held, _ := e.resolve(ctx, in.Desired, in.Hold)
	entries = append(entries, held...)
	if len(entries) == 0 {
		// Nothing new to serve. What is installed stays until Commit.
		e.mu.Lock()
		e.status = map[int64]string{}
		for id, err := range failed {
			e.status[id] = boundedNATError(err)
		}
		e.mu.Unlock()
		return forwardStaged{Failed: failed}, nil
	}
	_, names := interfacesOf(entries)
	err := e.enable(names)
	if err == nil {
		err = e.install(ctx, entries)
	}
	if err != nil {
		// Nothing was replaced. Give back the switches unless a table from
		// an earlier apply is still installed and may need them; those stay
		// recorded and are given back when the engine is emptied.
		if len(e.Serving()) == 0 {
			err = errors.Join(err, e.restore(nil))
		}
		return forwardStaged{}, errors.Join(err, e.save())
	}
	if err := e.record(entries, failed); err != nil {
		return forwardStaged{}, err
	}
	return forwardStaged{Failed: failed}, nil
}

// Commit removes what left the engine: forwards confirmed elsewhere, blocked,
// retired or deleted. With nothing left it removes the table, gives the
// forwarding switches back and releases the agent's downgrade floor.
func (e *kernelForwards) Commit(ctx context.Context, in forwardCommit) error {
	entries, failed := e.resolve(ctx, in.Desired, in.Forwards)
	if s := e.state(); len(entries) == 0 && len(failed) == 0 && s.KernelForward == nil && s.ForwardNftablesVersion == 0 {
		// A host that never used the engine is not inspected at all.
		return nil
	}
	if len(entries) == 0 {
		if err := e.rules.RemoveKernelForwards(ctx); err != nil {
			return err
		}
		e.mu.Lock()
		e.applied = ""
		e.mu.Unlock()
		if err := e.restore(nil); err != nil {
			return errors.Join(err, e.save())
		}
		s := e.state()
		s.KernelForward = nil
		if len(failed) == 0 && !in.Desired.UsesForwardNftables() {
			s.ForwardNftablesVersion = 0
		}
		e.mu.Lock()
		e.status = map[int64]string{}
		for id, err := range failed {
			e.status[id] = boundedNATError(err)
		}
		e.mu.Unlock()
		return e.save()
	}
	keep, _ := interfacesOf(entries)
	if err := e.install(ctx, entries); err != nil {
		return err
	}
	if err := e.restore(keep); err != nil {
		return errors.Join(err, e.save())
	}
	return e.record(entries, failed)
}

// NeedsApply notices a table or a forwarding switch that went away under an
// applied forward, for instance after another tool flushed the ruleset.
func (e *kernelForwards) NeedsApply(ctx context.Context) bool {
	serving := e.Serving()
	if len(serving) == 0 {
		return false
	}
	if exists, err := e.rules.KernelForwardsExist(ctx); err == nil && !exists {
		return true
	}
	if k := e.state().KernelForward; k != nil && k.BootID == e.bootID {
		for name := range k.Interfaces {
			if value, err := e.host.Forwarding(name); err == nil && strings.TrimSpace(value) != "1" {
				return true
			}
		}
	}
	return false
}

// Readiness tells the controller whether this host can carry a forward in the
// kernel, so that automatic engine selection does not pick it in vain.
func (e *kernelForwards) Readiness(ctx context.Context) *agentproto.ForwardKernelStatus {
	e.mu.Lock()
	if e.ready != nil && time.Since(e.readyAt) < time.Minute {
		cached := *e.ready
		e.mu.Unlock()
		return &cached
	}
	e.mu.Unlock()
	status := agentproto.ForwardKernelStatus{}
	snapshot := e.snapshot()
	if snapshot != nil {
		for _, iface := range snapshot.Interfaces {
			if iface.DefaultIPv4 && iface.Up {
				status.Interface = iface.Name
				break
			}
		}
	}
	switch {
	case status.Interface == "":
		status.Reason = "本机没有 IPv4 默认路由接口"
	default:
		if err := e.rules.ForwardHookConflict(ctx, []string{status.Interface}); err != nil {
			status.Reason = boundedNATError(err)
		} else if _, err := e.host.Forwarding(status.Interface); err != nil {
			status.Reason = "[forward_sysctl_unavailable] 无法读取接口的转发开关"
		} else {
			status.Ready = true
		}
	}
	e.mu.Lock()
	e.ready, e.readyAt = &status, time.Now()
	e.mu.Unlock()
	out := status
	return &out
}

// procKernelHost is the real host.
type procKernelHost struct{}

func (procKernelHost) RouteInterface(ctx context.Context, target netip.Addr) (string, error) {
	if !target.Is4() {
		return "", errors.New("not an IPv4 address")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "ip", "-4", "-j", "route", "get", target.String()).Output()
	if err != nil {
		return "", err
	}
	var routes []struct {
		Dev  string `json:"dev"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &routes); err != nil || len(routes) != 1 {
		return "", errors.New("unexpected route lookup result")
	}
	if routes[0].Type != "" && routes[0].Type != "unicast" {
		return "", fmt.Errorf("route type %s", routes[0].Type)
	}
	return routes[0].Dev, nil
}

func forwardingPath(name string) (string, error) {
	if name != "all" && (name == "" || name == "." || name == ".." || len(name) > 15 || strings.ContainsAny(name, "/\x00 ")) {
		return "", errors.New("invalid interface name")
	}
	return filepath.Join("/proc/sys/net/ipv4/conf", name, "forwarding"), nil
}

func (procKernelHost) Forwarding(name string) (string, error) {
	path, err := forwardingPath(name)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	return strings.TrimSpace(string(raw)), err
}

func (procKernelHost) SetForwarding(name, value string) error {
	if value != "0" && value != "1" {
		return errors.New("invalid forwarding value")
	}
	path, err := forwardingPath(name)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(value+"\n"), 0o644)
}
