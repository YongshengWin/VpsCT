package agent

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"

	"ctlvps/internal/agentproto"
)

// Reachability probing.
//
// For every enabled forward the agent periodically opens a TCP connection to
// the forward's own target, from this server and over the same interface and
// source address the forward's direct egress is bound to, and closes it at
// once. No payload is sent and nothing but the applied configuration is ever
// dialled: a probe request from the controller names a subject, never an
// address. Paths which a plain TCP connect cannot represent (UDP-only
// forwards, tunnel and proxy egress) are reported as unsupported instead of
// being approximated.
//
// The prober owns no socket other than the short-lived probe connections and
// opens no listener. Results travel in the regular heartbeat.

// probeConfig bounds the prober. The zero value is not usable; see
// defaultProbeConfig.
type probeConfig struct {
	Interval    time.Duration // between probes of a healthy subject
	Confirm     time.Duration // retry delay for the first failures, so a real outage is confirmed quickly
	MaxInterval time.Duration // backoff ceiling for a subject which keeps failing
	Static      time.Duration // re-report interval of subjects which are not dialled
	Timeout     time.Duration // one TCP connect
	Concurrency int           // simultaneous connects
	PerTick     int           // connects started per scheduler tick
	MaxSubjects int           // subjects dialled at all; the rest report "budget"
	MaxRequests int           // outstanding on-demand requests
}

func defaultProbeConfig() probeConfig {
	return probeConfig{Interval: 60 * time.Second, Confirm: 15 * time.Second, MaxInterval: 5 * time.Minute, Static: 5 * time.Minute,
		Timeout: 5 * time.Second, Concurrency: 4, PerTick: 4, MaxSubjects: 256, MaxRequests: agentproto.MaxProbeRequests}
}

// confirmFailures is the number of failures retried after Confirm instead of
// the regular interval. It matches the controller's hysteresis threshold, so
// an outage is confirmed in about half a minute and then backs off.
const confirmFailures = 3

type probeKey struct {
	kind string
	id   int64
}

// probeTarget is what one subject resolves to in the applied configuration.
type probeTarget struct {
	key      probeKey
	revision int64
	// status and reason are set for a subject which must not be dialled.
	status, reason string
	address        string // literal IP the core itself dials
	port           int
	iface          string // SO_BINDTODEVICE, empty for the default route
	source         string // local source address, empty for the kernel's choice
}

func (t probeTarget) dialable() bool { return t.status == "" }

// identity changes whenever the probed path changes; the streak and the
// schedule of a subject do not survive it.
func (t probeTarget) identity() string {
	return t.status + "|" + t.reason + "|" + t.address + "|" + strconv.Itoa(t.port) + "|" + t.iface + "|" + t.source + "|" + strconv.FormatInt(t.revision, 10)
}

type probeEntry struct {
	target   probeTarget
	due      time.Time
	failures int
	running  bool
	request  string // on-demand request answered by the next result
}

type prober struct {
	cfg  probeConfig
	dial func(context.Context, probeTarget, time.Duration) (time.Duration, error)
	now  func() time.Time
	rand func() float64 // [0,1)

	mu      sync.Mutex
	entries map[probeKey]*probeEntry
	pending map[probeKey]agentproto.ProbeResult // latest unreported result per subject
	orphans []agentproto.ProbeResult            // answers to requests naming no probed subject
	seen    map[string]bool                     // request ids already accepted
	active  int
	enabled bool
	wake    chan struct{} // an on-demand result is ready to be reported
	wg      sync.WaitGroup
}

func newProber(cfg probeConfig) *prober {
	return &prober{cfg: cfg, dial: probeDial, now: time.Now, rand: rand.Float64,
		entries: map[probeKey]*probeEntry{}, pending: map[probeKey]agentproto.ProbeResult{}, seen: map[string]bool{}, wake: make(chan struct{}, 1)}
}

// jitter spreads d by ±10% so subjects do not align into bursts.
func (p *prober) jitter(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.9 + 0.2*p.rand()))
}

// setEnabled follows the controller's declaration. A controller which does
// not ingest probe results gets no probing at all.
func (p *prober) setEnabled(enabled bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enabled && !enabled {
		p.pending, p.orphans = map[probeKey]agentproto.ProbeResult{}, nil
	}
	p.enabled = enabled
}

// setTargets reconciles the probed subjects with the applied configuration.
func (p *prober) setTargets(targets []probeTarget) {
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].key.kind != targets[j].key.kind {
			return targets[i].key.kind < targets[j].key.kind
		}
		return targets[i].key.id < targets[j].key.id
	})
	dialled := 0
	for i := range targets {
		if !targets[i].dialable() {
			continue
		}
		if dialled++; dialled > p.cfg.MaxSubjects {
			targets[i] = probeTarget{key: targets[i].key, revision: targets[i].revision, status: agentproto.ProbeUnsupported, reason: "budget"}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	wanted := map[probeKey]bool{}
	for _, t := range targets {
		if wanted[t.key] {
			continue
		}
		wanted[t.key] = true
		e := p.entries[t.key]
		if e != nil && e.target.identity() == t.identity() {
			continue
		}
		request := ""
		if e != nil {
			request = e.request
		}
		// A new or changed path is first probed within a few seconds, spread
		// so that a restart with many forwards does not dial them at once.
		p.entries[t.key] = &probeEntry{target: t, due: now.Add(2*time.Second + time.Duration(p.rand()*float64(13*time.Second))), request: request}
		delete(p.pending, t.key)
	}
	for key := range p.entries {
		if !wanted[key] {
			delete(p.entries, key)
			delete(p.pending, key)
		}
	}
}

// request schedules immediate probes. It bypasses the backoff of a failing
// subject but not the concurrency and rate bounds.
func (p *prober) request(requests []agentproto.ProbeRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled {
		return
	}
	now := p.now()
	outstanding := len(p.orphans)
	for _, e := range p.entries {
		if e.request != "" {
			outstanding++
		}
	}
	for _, r := range requests {
		if r.Validate() != nil || p.seen[r.ID] || outstanding >= p.cfg.MaxRequests {
			continue
		}
		if len(p.seen) >= 4096 {
			p.seen = map[string]bool{}
		}
		p.seen[r.ID] = true
		outstanding++
		kind := r.Kind
		if kind == "" {
			kind = agentproto.ProbeForward
		}
		e := p.entries[probeKey{kind, r.Subject}]
		if e == nil {
			p.orphans = append(p.orphans, agentproto.ProbeResult{Kind: kind, ID: r.Subject, Status: agentproto.ProbeSkipped, Reason: "unknown_subject", At: now.UTC(), Request: r.ID})
			p.signal()
			continue
		}
		if e.request == "" {
			e.request, e.due = r.ID, now
		}
	}
}

func (p *prober) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// step starts the probes which are due. It never blocks on the network.
func (p *prober) step(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled {
		return
	}
	now := p.now()
	var due []*probeEntry
	for _, e := range p.entries {
		if !e.running && !e.due.After(now) {
			due = append(due, e)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if (due[i].request != "") != (due[j].request != "") {
			return due[i].request != ""
		}
		if !due[i].due.Equal(due[j].due) {
			return due[i].due.Before(due[j].due)
		}
		return due[i].target.key.id < due[j].target.key.id
	})
	started := 0
	for _, e := range due {
		if !e.target.dialable() {
			p.record(e, now, 0, nil)
			continue
		}
		if started >= p.cfg.PerTick || p.active >= p.cfg.Concurrency {
			continue // stays due; picked up by a later tick
		}
		started++
		p.active++
		e.running = true
		target := e.target
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			latency, err := p.dial(ctx, target, p.cfg.Timeout)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.active--
			current := p.entries[target.key]
			if current == nil || current.target.identity() != target.identity() {
				return // the path changed while dialling; the result describes nothing current
			}
			current.running = false
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				err = errProbeOK
			}
			p.record(current, p.now(), latency, err)
		}()
	}
}

var errProbeOK = errors.New("ok")

// record stores a result and schedules the next probe. Called with mu held.
// err is nil for a subject which was not dialled.
func (p *prober) record(e *probeEntry, now time.Time, latency time.Duration, err error) {
	t := e.target
	result := agentproto.ProbeResult{Kind: t.key.kind, ID: t.key.id, Revision: t.revision, At: now.UTC(), Request: e.request}
	if result.Kind == agentproto.ProbeForward {
		result.Kind = ""
	}
	switch {
	case err == nil:
		result.Status, result.Reason = t.status, t.reason
		e.failures = 0
		e.due = now.Add(p.jitter(p.cfg.Static))
	case err == errProbeOK:
		result.Status = agentproto.ProbeOK
		result.LatencyUS = max(1, latency.Microseconds())
		e.failures = 0
		e.due = now.Add(p.jitter(p.cfg.Interval))
	default:
		e.failures = min(e.failures+1, 1<<20)
		result.Status, result.Reason, result.Failures = agentproto.ProbeFail, probeFailureReason(err), e.failures
		e.due = now.Add(p.jitter(p.failureDelay(e.failures)))
	}
	if e.request != "" {
		p.signal()
	}
	e.request = ""
	p.pending[t.key] = result
}

// failureDelay retries the first failures quickly, then backs off
// exponentially from the regular interval to MaxInterval.
func (p *prober) failureDelay(failures int) time.Duration {
	if failures < confirmFailures {
		return p.cfg.Confirm
	}
	delay := p.cfg.Interval
	for i := confirmFailures; i < failures && delay < p.cfg.MaxInterval; i++ {
		delay *= 2
	}
	return min(delay, p.cfg.MaxInterval)
}

// collect returns the unreported results, bounded to one heartbeat.
func (p *prober) collect() []agentproto.ProbeResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled {
		return nil
	}
	out := make([]agentproto.ProbeResult, 0, len(p.pending)+len(p.orphans))
	reported := map[probeKey]bool{}
	for key, result := range p.pending {
		out = append(out, result)
		reported[key] = true
	}
	for _, result := range p.orphans {
		if key := (probeKey{result.Kind, result.ID}); !reported[key] {
			out = append(out, result)
			reported[key] = true
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Request != "") != (out[j].Request != "") {
			return out[i].Request != ""
		}
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > agentproto.MaxProbeResults {
		out = out[:agentproto.MaxProbeResults]
	}
	return out
}

// ack drops what an accepted heartbeat carried, unless a newer result has
// replaced it meanwhile.
func (p *prober) ack(sent []agentproto.ProbeResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, result := range sent {
		key := probeKey{result.Subject(), result.ID}
		if current, ok := p.pending[key]; ok && current.At.Equal(result.At) && current.Request == result.Request {
			delete(p.pending, key)
		}
		kept := p.orphans[:0]
		for _, orphan := range p.orphans {
			if orphan.Request != result.Request || result.Request == "" {
				kept = append(kept, orphan)
			}
		}
		p.orphans = kept
	}
}

// run drives the schedule until ctx ends and waits for running connects.
func (p *prober) run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer p.wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			p.step(ctx)
		}
	}
}

func probeFailureReason(err error) string {
	var bind *probeBindError
	switch {
	case errors.As(err, &bind):
		return "bind"
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET):
		return "refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.ENETDOWN), errors.Is(err, syscall.EHOSTDOWN):
		return "unreachable"
	case errors.Is(err, syscall.EADDRNOTAVAIL), errors.Is(err, syscall.ENODEV), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return "bind"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, syscall.ETIMEDOUT):
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "error"
}

// probeBindError marks a failure to use the forward's own interface or
// source address, which is a local fault rather than an answer from the
// target.
type probeBindError struct{ err error }

func (e *probeBindError) Error() string { return "probe bind: " + e.err.Error() }
func (e *probeBindError) Unwrap() error { return e.err }

// probeDial measures one TCP handshake to the target and closes the
// connection without sending anything.
func probeDial(ctx context.Context, t probeTarget, timeout time.Duration) (time.Duration, error) {
	ip := net.ParseIP(t.address)
	if ip == nil || t.port < 1 || t.port > 65535 {
		return 0, errors.New("probe target is not a literal endpoint")
	}
	dialer := net.Dialer{Timeout: timeout, KeepAlive: -1}
	if t.source != "" {
		source := net.ParseIP(t.source)
		if source == nil || (source.To4() == nil) != (ip.To4() == nil) {
			return 0, &probeBindError{errors.New("source address family does not match the target")}
		}
		dialer.LocalAddr = &net.TCPAddr{IP: source}
	}
	if t.iface != "" {
		control, err := probeBindDevice(t.iface)
		if err != nil {
			return 0, &probeBindError{err}
		}
		dialer.Control = control
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(t.port)))
	elapsed := time.Since(started)
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	return elapsed, nil
}
