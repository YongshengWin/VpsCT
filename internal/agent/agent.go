package agent

import (
	"context"
	"crypto/rand"
	"ctlvps/internal/agentbudget"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/conntail"
	"ctlvps/internal/core"
	"ctlvps/internal/diag"
	"ctlvps/internal/maintenance"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/nft"
	"ctlvps/internal/openrc"
)

// Agent is the long-running process.
type Agent struct {
	StateDir string
	State    *State
	Client   *Client
	Logger   *slog.Logger
	Version  string

	Paths       core.Paths
	Systemd     *core.Systemd
	NFT         *nft.Manager
	Drivers     map[string]core.Driver
	Metrics     *MetricsCollector
	Tail        *conntail.Tailer
	PrivateTail *conntail.Tailer

	retirementHost         RetirementHost
	finalMeters            bool
	networkVersion         int
	txCompensationRevision int64
	billingPendingSaved    bool
	billingError           string
	network                *netinventory.Collector
	bindings               *bindingRuntime
	forwardEngines         map[string]forwardEngine // by name; see engines()
	networkCache           *networkDesiredCache     // latest accepted remote intent; guarded by stateMu
	networkRetryAt         time.Time
	HoldUpdates            bool // locally pin a canary; pauses binary synchronization and web maintenance

	stateMu       sync.Mutex // serializes the main loop and connlog state persistence
	mu            sync.Mutex
	desired       *agentproto.DesiredState
	lastDiag      diag.Host
	lastDiagAt    time.Time
	clockSkewMs   int64
	applying      bool
	udpSessions   agentproto.ForwardUDPStatus // guarded by mu
	bootID        string
	selfSHA       string
	applyFailure  applyFailureLog           // guarded by stateMu; retries still run every poll
	portConflicts []agentproto.PortConflict // guarded by mu; cleared when apply succeeds
	conflictRev   int64
	conflictHash  string
	natReady      bool                  // this process has installed verified whole or partial NAT intent
	natStatus     *agentproto.NATStatus // observed authority, guarded by mu
	natAppliedKey string                // exact selected configuration verified by this process
	natController *natconfig.Config     // latest authorized remote NAT intent, guarded by mu
	probes        *prober               // reachability probing, see probe.go
}

// New wires the agent for a state directory.
func New(stateDir string, st *State, logger *slog.Logger, version string) *Agent {
	debug.SetMemoryLimit(agentbudget.ResidentGoBytes)
	paths := core.DefaultPaths(stateDir)
	sd := core.NewSystemd()
	a := &Agent{
		StateDir: stateDir, State: st, Logger: logger, Version: version,
		Client: NewClient(st.ServerURL, st.AgentToken, version),
		Paths:  paths, Systemd: sd, NFT: nft.New(),
		Metrics: NewMetricsCollector(),
		bootID:  BootID(),
	}
	a.retirementHost = retirementHost{a}
	a.probes = newProber(defaultProbeConfig())
	a.network = netinventory.New(stateDir, a.bootID)
	a.billingPendingSaved = st.NetworkBillingPending != nil
	a.Drivers = map[string]core.Driver{
		"singbox": core.NewSingBox(paths, sd),
		"snell":   core.NewSnell(paths, sd),
		"mieru":   core.NewMita(paths, sd),
	}
	if core.XrayPlatform() {
		a.Drivers["xray"] = core.NewXray(paths, sd)
	}
	if openrc.Enabled() {
		delete(a.Drivers, "snell")
	}
	a.Tail = conntail.New(paths.LogPath())
	a.Tail.Enabled = func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.desired != nil && a.desired.Connlog.Enabled
	}
	if p := executablePath(); p != "" {
		if sum, err := fileSHA256(p); err == nil {
			a.selfSHA = sum
		}
	}
	a.Tail.Allowed = func(nodeID int64) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.desired == nil {
			return false
		}
		for _, n := range a.desired.Nodes {
			if n.NodeID == nodeID {
				return n.ConnlogEnabled
			}
		}
		return false
	}
	a.PrivateTail = conntail.New(filepath.Join(paths.LogDir, "sing-box-private.log"))
	a.PrivateTail.Enabled = a.Tail.Enabled
	a.PrivateTail.Allowed = a.Tail.Allowed
	queue := conntail.NewSharedQueue()
	a.Tail.Queue = queue
	a.PrivateTail.Queue = queue
	return a
}

// Enroll performs first-contact enrolment and writes the state file.
func Enroll(ctx context.Context, stateDir, serverURL, token, version string) (*State, error) {
	c := NewClient(serverURL, "", version)
	host, _ := os.Hostname()
	resp, err := c.Enroll(ctx, agentproto.EnrollRequest{EnrollToken: token, Version: version, Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Kernel: kernelVersion()})
	if err != nil {
		return nil, err
	}
	st := &State{ServerURL: c.BaseURL, AgentToken: resp.AgentToken, ServerID: resp.ServerID, ServerName: resp.ServerName, PollIntervalSec: resp.PollIntervalSec, EnrolledAt: time.Now().UTC(), CounterNonce: nonce()}
	if openrc.Enabled() {
		st.OpenRCVersion = 1
	}
	if err := st.Save(stateDir); err != nil {
		return nil, err
	}
	return st, nil
}

func kernelVersion() string {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return runtime.GOOS
	}
	return string(b)
}

func nonce() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Run executes the main loop until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	if !openrc.Enabled() {
		if err := validateSystemdMeterState(a.State); err != nil {
			return err
		}
	}
	if openrc.Enabled() {
		if err := validateOpenRCState(a.State); err != nil {
			return err
		}
		if a.State.OpenRCVersion == 0 {
			a.State.OpenRCVersion = 1
			if err := a.State.Save(a.StateDir); err != nil {
				a.State.OpenRCVersion = 0
				return err
			}
		}
		refreshCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		release, err := maintenance.NewManager().WaitStartupConfigurationLock(refreshCtx)
		if err == nil {
			err = openrc.RefreshHelpers(refreshCtx)
			if err == nil {
				err = openrc.MarkAgentReady()
			}
			release()
		}
		cancel()
		if err != nil {
			return fmt.Errorf("refresh OpenRC helpers: %w", err)
		}
	}
	if err := a.loadNetworkDesired(); err != nil && !os.IsNotExist(err) {
		a.Logger.Warn("network recovery cache unavailable", "err", err)
	}
	if a.network != nil {
		defer a.network.Close()
		a.bindings = newBindingRuntime(ctx, a.network)
		defer a.bindings.stop() // monitor must stop before its collector closes
		if a.maintenanceAction() == "" {
			release, err := lockConfiguration()
			if err == nil {
				err = a.bindings.restore(ctx)
				release()
			}
			if err != nil && !os.IsNotExist(err) {
				a.Logger.Warn("restore network protection", "err", err)
			}
		}
	}
	interval := time.Duration(max(10, min(300, a.State.PollIntervalSec))) * time.Second
	if interval <= 0 {
		interval = agentproto.DefaultPollIntervalSec * time.Second
	}
	if a.State.CounterNonce == "" {
		a.State.CounterNonce = nonce()
		_ = a.State.Save(a.StateDir)
	}
	// nft table missing (fresh boot) -> counters restart from zero: new epoch
	if a.NFT.Available(ctx) && ((a.State.MeteringV1 && !a.NFT.NodesExist(ctx)) || (!a.State.MeteringV1 && !a.NFT.Exists(ctx))) {
		a.State.CounterNonce = nonce()
		_ = a.State.Save(a.StateDir)
	}
	a.stateMu.Lock()
	go a.Tail.Run(ctx)
	go a.PrivateTail.Run(ctx)
	go a.connlogLoop(ctx)
	go a.probeLoop(ctx)

	// always apply once on start so a self-update can rewrite units
	if a.maintenanceAction() != "uninstall" {
		a.converge(ctx, true)
	}
	a.stateMu.Unlock()
	udpCtx, cancelUDP := context.WithCancel(ctx)
	udpDone := make(chan struct{})
	go func() { defer close(udpDone); a.udpSessionLoop(udpCtx) }()
	defer func() { cancelUDP(); <-udpDone }()
	refreshCtx, cancelRefresh := context.WithCancel(ctx)
	refreshDone := make(chan struct{})
	go func() { defer close(refreshDone); a.networkRefreshLoop(refreshCtx) }()
	defer func() { cancelRefresh(); <-refreshDone }()
	t := time.NewTicker(interval)
	defer t.Stop()
	backoff := time.Second
	for {
		a.stateMu.Lock()
		err := a.heartbeat(ctx)
		a.stateMu.Unlock()
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				a.Logger.Error("token rejected; waiting for re-enrolment", "err", err)
			} else {
				a.Logger.Warn("heartbeat failed", "err", err)
			}
			backoff = min(backoff*2, 5*time.Minute)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			continue
		}
		backoff = time.Second
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-a.probeWake():
		}
	}
}

// epoch identifies the current counter baseline.
func (a *Agent) epoch() string { return a.bootID + ":" + a.State.CounterNonce }

// StatusSummary is printed by `ctlvps-agent status`.
func (a *Agent) StatusSummary(ctx context.Context) string {
	var b string
	b += fmt.Sprintf("server: %s (%s, id %d)\n", a.State.ServerURL, a.State.ServerName, a.State.ServerID)
	b += fmt.Sprintf("applied revision: %d  error: %q\n", a.State.AppliedRevision, a.State.ApplyError)
	for _, drv := range a.Drivers {
		st := drv.Status(ctx)
		b += fmt.Sprintf("core %-13s installed=%v version=%s active=%v restarts=%d cgroup-memory=%dMiB\n", st.Name, st.Installed, st.Version, st.Active, st.NRestarts, st.RSSBytes>>20)
	}
	counters, err := a.portCounters(ctx)
	if err != nil {
		b += "metering unavailable: " + err.Error() + "\n"
	}
	for _, c := range counters {
		b += fmt.Sprintf("port %-6d rx=%d tx=%d\n", c.Port, c.Rx, c.Tx)
	}
	return b
}
