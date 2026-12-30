// Package api exposes the REST/SSE API of ctlvpsd, the public subscription
// endpoints and the agent protocol.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"ctlvps/internal/assets"
	"ctlvps/internal/auth"
	"ctlvps/internal/connlog"
	"ctlvps/internal/corecatalog"
	"ctlvps/internal/desired"
	"ctlvps/internal/domain"
	"ctlvps/internal/geoip"
	"ctlvps/internal/httpx"
	"ctlvps/internal/notify"
	"ctlvps/internal/safehttp"
	"ctlvps/internal/scheduler"
	"ctlvps/internal/share"
	"ctlvps/internal/store"
	"ctlvps/internal/subscription"
	"ctlvps/internal/traffic"
)

// Config holds runtime options for the API.
type Config struct {
	SiteURL           string // external base URL for subscription links; falls back to request host
	TrustProxy        bool
	TrustedProxyCIDRs []string
	SecureCookies     bool
	SessionTTL        time.Duration
	Version           string
	StartedAt         time.Time
	DataDir           string
	AgentBinDir       string // where ctlvps-agent-linux-{arch} binaries live
	SetupToken        string // local first-run capability; never exposed by the API
}

// Deps wires the API to the services.
type Deps struct {
	Maintenance MaintenanceClient
	Store       *store.Store
	Connlog     *connlog.Store
	Geo         *geoip.Lookup
	GeoCountry  *geoip.CountryManager
	Subs        *subscription.Service
	Desired     *desired.Builder
	Shares      *share.Manager
	Traffic     *traffic.Ingestor
	Notify      *notify.Telegram
	Scheduler   *scheduler.Scheduler
	Logger      *slog.Logger
	Static      http.Handler
	Config      Config
}

// API is the HTTP surface.
type API struct {
	Deps
	batchMu            [64]sync.Mutex
	forwardQuotaMu     sync.Mutex
	forwardQuota       map[int64]forwardQuotaSeen // server → quota judgement of its published revision
	streamMu           sync.Mutex
	streams            map[int64]int
	streamTotal        int
	mux                *http.ServeMux
	Events             *EventBus
	challenges         *challengeStore // logins waiting for their second factor
	loginLimiter       *rateLimiter    // password attempts per IP
	factorLimiter      *rateLimiter    // second-factor attempts per IP
	apiGate            safehttp.Gate
	ipv6DNSGate        safehttp.Gate
	ipv6Lookup         func(context.Context, string, string) ([]netip.Addr, error)
	agentGate          safehttp.Gate
	subscriptionGate   safehttp.Gate
	agentLimiter       *rateLimiter
	passwordGate       safehttp.Gate
	csrfKey            []byte
	entryLimiter       *rateLimiter
	securityLogLimiter *rateLimiter
	cores              *corecatalog.Fetcher
	apiKeyLimiter      *rateLimiter
	apiKeyEntryLimiter *rateLimiter
	agentOperations    []agentOperation
	failover           failoverWatch
}

const (
	sessionCookie = "ctlvps_session"
	// defaultSiteName is the product name shown until an admin sets site.name.
	defaultSiteName = "VpsCT"
)

// New builds the API and registers routes.
func New(d Deps) *API {
	if d.Config.SessionTTL == 0 {
		d.Config.SessionTTL = 30 * 24 * time.Hour
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	a := &API{
		Deps:               d,
		mux:                http.NewServeMux(),
		ipv6DNSGate:        safehttp.Gate{Limit: 6},
		Events:             NewEventBus(),
		challenges:         newChallengeStore(),
		loginLimiter:       newRateLimiter(10, time.Minute),
		factorLimiter:      newRateLimiter(30, time.Minute),
		cores:              &corecatalog.Fetcher{},
		securityLogLimiter: newRateLimiter(10, time.Minute),
		passwordGate:       safehttp.Gate{Limit: 2}, csrfKey: csrfSecret(), agentLimiter: newRateLimiter(240, time.Minute), apiGate: safehttp.Gate{Limit: 8}, agentGate: safehttp.Gate{Limit: 16}, subscriptionGate: safehttp.Gate{Limit: 4},
		entryLimiter:  newRateLimiter(120, time.Minute),
		apiKeyLimiter: newRateLimiter(240, time.Minute), apiKeyEntryLimiter: newRateLimiter(240, time.Minute),
	}
	a.routes()
	a.watchFailover()
	return a
}

// Handler returns the root handler.
func (a *API) Handler() http.Handler {
	return a.security(a.withCommon(a.mux))
}

func (a *API) withCommon(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		next.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/api/agent/") && r.URL.Path != "/api/v1/events" {
			a.Logger.Debug("http", "method", r.Method, "route", r.Pattern, "took", time.Since(start))
		}
	})
}

// ---- context / auth ----

type ctxKey int

const userKey ctxKey = 1

func userFrom(ctx context.Context) *domain.User {
	u, _ := ctx.Value(userKey).(*domain.User)
	return u
}

func (a *API) currentUser(r *http.Request) (*domain.User, error) {
	if len(r.Header.Values("Authorization")) != 0 {
		key, u, err := a.apiKeyIdentity(r)
		if err == nil && r.Pattern != "" && ((!isAdmin(u) && !a.memberAIOperationAllowed(r.Context(), u, r.Pattern)) || !apiKeyAllowsOperation(key, r.Pattern)) {
			return nil, httpx.E(403, "operation_not_allowed", "API key 未获准使用此功能")
		}
		return u, err
	}
	c, err := r.Cookie(a.sessionName())
	if err != nil || c.Value == "" {
		return nil, httpx.ErrUnauthorized
	}
	sess, err := a.Store.GetSession(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.Logger.Warn("session lookup failed", "err", err)
			return nil, httpx.E(503, "auth_unavailable", "身份验证暂时不可用")
		}
		return nil, httpx.ErrUnauthorized
	}
	u, err := a.Store.GetUser(r.Context(), sess.UserID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.Logger.Warn("session user lookup failed", "err", err)
		return nil, httpx.E(503, "auth_unavailable", "身份验证暂时不可用")
	}
	if err != nil || !u.Enabled {
		return nil, httpx.ErrUnauthorized
	}
	return &u, nil
}

// handle registers an authenticated handler; admin restricts to admins.
func (a *API) handle(pattern string, policy accessPolicy, h httpx.Handler) {
	if policy != memberAccess && policy != adminAccess {
		panic("route access policy required")
	}
	a.registerAgentOperation(pattern, policy, h)
	a.mux.Handle(pattern, httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.currentUser(r)
		if err != nil {
			return err
		}
		if policy == adminAccess && u.Role != domain.RoleAdmin {
			allowed, err := a.delegatedGlobalAllowed(r.Context(), u, pattern)
			if !allowed && err == nil && pattern == "POST /api/v1/shares" {
				allowed = a.delegatedCreateAllowed(r.Context(), u, "shares.create")
			}
			if !allowed && err == nil {
				allowed, err = a.delegatedShareRouteAllowed(r, u, pattern)
			}
			if err != nil {
				return httpx.E(503, "auth_unavailable", "权限验证暂时不可用")
			}
			if !allowed {
				a.securityEvent(r, "role_denied")
				return httpx.ErrForbidden
			}
		}
		key := apiKeyFrom(r.Context())
		if key != nil {
			if sessionOnlyOperation(pattern) {
				return httpx.E(403, "session_required", "此操作需要登录面板账户")
			}
			if !hasAPIKeyScope(key, operationScope(pattern)) {
				return httpx.E(403, "insufficient_scope", "API key 权限不足")
			}
		}
		if key == nil && isWrite(r) && !a.checkCSRF(r) {
			a.securityEvent(r, "csrf_denied")
			return httpx.E(403, "invalid_csrf", "页面验证已失效，请刷新后重试")
		}
		ctx := context.WithValue(r.Context(), userKey, u)
		r = r.WithContext(ctx)
		if key != nil {
			if err := a.Store.TouchAPIKey(ctx, key.ID); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return httpx.E(401, "invalid_api_key", "API key 无效、已过期或已撤销")
				}
				return httpx.E(503, "auth_unavailable", "API key 状态验证暂时不可用")
			}
			if err := a.audit(r, "api_key.request", pattern, map[string]any{"api_key_id": key.ID, "method": r.Method, "request_id": w.Header().Get("X-Request-ID")}); err != nil && isWrite(r) {
				return httpx.E(503, "audit_unavailable", "无法持久化安全审计，未执行操作")
			}
		}
		return h(w, r)
	}))
}

// public registers an unauthenticated handler.
func (a *API) public(pattern string, h httpx.Handler) {
	a.mux.Handle(pattern, h)
}

func (a *API) audit(r *http.Request, action, target string, detail any) error {
	e := a.auditIdentity(r)
	e.Action, e.Target = action, target
	if detail != nil {
		if b, err := json.Marshal(detail); err == nil {
			e.Detail = b
		}
	}
	if err := a.Store.AddAudit(r.Context(), e); err != nil {
		a.Logger.Warn("audit write failed", "err", err)
		return err
	}
	return nil
}

// auditIdentity also supports operations which persist the mutation and audit
// in their own transaction instead of a separate best-effort write.
func (a *API) auditIdentity(r *http.Request) domain.AuditEvent {
	u := userFrom(r.Context())
	e := domain.AuditEvent{IP: httpx.ClientIP(r, a.Config.TrustProxy)}
	if u != nil {
		id := u.ID
		e.UserID = &id
		e.Username = u.Username
	}
	return e
}

func isAdmin(u *domain.User) bool { return u != nil && u.Role == domain.RoleAdmin }

func (a *API) ctx() context.Context { return context.Background() }

// baseURL returns the public base URL for links.
func (a *API) baseURL(r *http.Request) string {
	if a.Config.SiteURL != "" {
		return strings.TrimRight(a.Config.SiteURL, "/")
	}
	if v := a.Store.GetSetting(r.Context(), domain.SettingSiteURL, ""); v != "" {
		return strings.TrimRight(v, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// ---- SSE event bus ----

// Event is a server-sent event.
type Event struct {
	Type string    `json:"type"`
	Data any       `json:"data"`
	TS   time.Time `json:"ts"`
}

// EventBus fans events out to SSE subscribers.
type EventBus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

// NewEventBus builds a bus.
func NewEventBus() *EventBus { return &EventBus{subs: map[chan Event]struct{}{}} }

// Publish sends to all subscribers (non-blocking).
func (b *EventBus) Publish(typ string, data any) {
	ev := Event{Type: typ, Data: data, TS: time.Now().UTC()}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe registers a channel; call the returned func to leave.
func (b *EventBus) Subscribe() (chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

// ---- routes ----

func (a *API) routes() {
	m := a.mux
	// auth
	a.public("GET /api/v1/auth/setup", a.setupStatus)
	a.public("POST /api/v1/auth/setup", a.setup)
	a.public("POST /api/v1/auth/login", a.login)
	a.public("POST /api/v1/auth/login/2fa", a.login2FA)
	a.public("POST /api/v1/auth/logout", a.logout)
	a.handle("GET /api/v1/auth/me", memberAccess, a.me)
	a.handle("POST /api/v1/auth/password", memberAccess, a.changePassword)
	a.handle("PUT /api/v1/auth/avatar", memberAccess, a.setMyAvatar)
	a.handle("PUT /api/v1/auth/profile", memberAccess, a.setMyProfile)
	a.handle("POST /api/v1/auth/2fa/setup", memberAccess, a.twoFASetup)
	a.handle("POST /api/v1/auth/2fa/enable", memberAccess, a.twoFAEnable)
	a.handle("POST /api/v1/auth/2fa/disable", memberAccess, a.twoFADisable)
	a.handle("POST /api/v1/auth/2fa/recovery", memberAccess, a.twoFARecovery)

	a.handle("GET /api/v1/auth/csrf", memberAccess, a.csrf)

	// Developer credentials and agent discovery use the same product API.
	a.handle("GET /api/v1/api-keys", adminAccess, a.listAPIKeys)
	a.handle("POST /api/v1/api-keys", adminAccess, a.createAPIKey)
	a.handle("DELETE /api/v1/api-keys/{id}", adminAccess, a.revokeAPIKey)
	a.handle("PUT /api/v1/api-keys/{id}/operations", adminAccess, a.updateAPIKeyOperations)
	a.handle("GET /api/v1/agent/capabilities", adminAccess, a.agentCapabilities)
	a.handle("GET /api/v1/agent/openapi.json", adminAccess, a.agentOpenAPI)
	a.handle("GET /api/v1/agent/skill", adminAccess, a.agentSkill)
	a.handle("GET /api/v1/agent/skill.zip", adminAccess, a.agentSkillBundle)
	a.handle("GET /api/v1/agent/client.py", adminAccess, a.agentClient)
	a.handle("GET /api/v1/agent/reference", adminAccess, a.agentReference)
	// The installer contains only the embedded public Skill, never user data.
	a.public("GET /agent/skill/install.py", a.agentSkillInstaller)

	// users
	a.handle("GET /api/v1/users", adminAccess, a.listUsers)
	a.handle("POST /api/v1/users", adminAccess, a.createUser)
	a.handle("PUT /api/v1/users/{id}", adminAccess, a.updateUser)
	a.handle("DELETE /api/v1/users/{id}", adminAccess, a.deleteUser)
	a.handle("GET /api/v1/users/{id}/avatar", memberAccess, a.userAvatar)
	a.handle("POST /api/v1/users/{id}/2fa/reset", adminAccess, a.twoFAReset)
	a.handle("GET /api/v1/me/permissions", memberAccess, a.myPermissions)
	a.handle("GET /api/v1/users/{id}/permissions", memberAccess, a.userPermissions)
	a.handle("POST /api/v1/users/{id}/permissions", memberAccess, a.replacePermissionGrants)
	a.handle("PUT /api/v1/users/{id}/permissions/{permission}", memberAccess, a.savePermissionGrant)
	a.handle("DELETE /api/v1/permissions/{id}", memberAccess, a.revokePermissionGrant)
	a.handle("GET /api/v1/system/owner", adminAccess, a.controllerOwner)
	a.handle("POST /api/v1/system/owner", adminAccess, a.transferControllerOwner)

	// servers
	a.handle("GET /api/v1/servers", adminAccess, a.listServers)
	a.handle("POST /api/v1/servers", adminAccess, a.createServer)
	a.handle("GET /api/v1/servers/{id}", adminAccess, a.getServer)
	a.handle("PUT /api/v1/servers/{id}", adminAccess, a.updateServer)
	a.handle("POST /api/v1/servers/{id}/preview", adminAccess, a.previewServerUpdate)
	a.handle("GET /api/v1/servers/{id}/unavailable-ports", adminAccess, a.listUnavailablePorts)
	a.handle("GET /api/v1/servers/{id}/unavailable-ports/{port}", adminAccess, a.getUnavailablePort)
	a.handle("PUT /api/v1/servers/{id}/unavailable-ports/{port}", adminAccess, a.saveUnavailablePort)
	a.handle("DELETE /api/v1/servers/{id}/unavailable-ports/{port}", adminAccess, a.deleteUnavailablePort)
	a.handle("GET /api/v1/servers/{id}/nat", adminAccess, a.serverNAT)
	a.handle("PUT /api/v1/servers/{id}/nat", adminAccess, a.saveServerNAT)
	a.handle("DELETE /api/v1/servers/{id}", adminAccess, a.deleteServer)
	a.handle("POST /api/v1/servers/{id}/enroll-token", adminAccess, a.enrollToken)
	a.handle("POST /api/v1/servers/{id}/reset-token", adminAccess, a.resetAgentToken)
	a.handle("GET /api/v1/servers/{id}/traffic", adminAccess, a.serverTraffic)
	a.handle("GET /api/v1/access-routes", adminAccess, a.listAccessRoutes)
	a.handle("GET /api/v1/access-routes/{op}", adminAccess, a.getAccessRoute)
	a.handle("GET /api/v1/servers/{id}/access-routes", adminAccess, a.listAccessRoutes)
	a.handle("POST /api/v1/access-routes/preview", adminAccess, a.previewAccessRoute)
	a.handle("POST /api/v1/access-routes", adminAccess, a.createAccessRoute)
	a.handle("POST /api/v1/access-routes/{op}/preview", adminAccess, a.previewUpdateAccessRoute)
	a.handle("PUT /api/v1/access-routes/{op}", adminAccess, a.updateAccessRoute)
	a.handle("POST /api/v1/access-routes/{op}/retry", adminAccess, a.retryAccessRoute)
	a.handle("DELETE /api/v1/access-routes/{op}", adminAccess, a.stopAccessRoute)
	a.handle("GET /api/v1/access-routes/{op}/node", adminAccess, a.accessRouteNode)
	a.handle("GET /api/v1/servers/{id}/transits", adminAccess, a.listManagedTransits)
	a.handle("POST /api/v1/transits/preview", adminAccess, a.previewManagedTransit)
	a.handle("POST /api/v1/transits", adminAccess, a.createManagedTransit)
	a.handle("POST /api/v1/transits/{op}/retry", adminAccess, a.retryManagedTransit)
	a.handle("POST /api/v1/transits/{op}/retire-preview", adminAccess, a.previewTransitRetirement)
	a.handle("POST /api/v1/transits/{op}/visibility", adminAccess, a.setManagedTransitVisibility)
	a.handle("DELETE /api/v1/transits/{op}", adminAccess, a.retireManagedTransit)
	a.handle("GET /api/v1/transits/{op}/traffic", adminAccess, a.transitTraffic)
	a.handle("GET /api/v1/servers/{id}/network", adminAccess, a.serverNetwork)
	a.handle("GET /api/v1/servers/{id}/network/capabilities", adminAccess, a.serverNetworkCapabilities)
	a.handle("GET /api/v1/servers/{id}/egress-profiles", adminAccess, a.listEgressProfiles)
	a.handle("GET /api/v1/servers/{id}/forwards", adminAccess, a.listPortForwards)
	a.handle("POST /api/v1/servers/{id}/forwards", adminAccess, a.savePortForward("create"))
	a.handle("POST /api/v1/servers/{id}/forwards/preview", adminAccess, a.previewPortForward(true))
	a.handle("GET /api/v1/forwards/{id}", adminAccess, a.getPortForward)
	a.handle("POST /api/v1/forwards/{id}/preview", adminAccess, a.previewPortForward(false))
	a.handle("PUT /api/v1/forwards/{id}", adminAccess, a.savePortForward("update"))
	a.handle("DELETE /api/v1/forwards/{id}", adminAccess, a.savePortForward("delete"))
	// Reachability is measured by the agents; "applied" is a different fact.
	a.handle("GET /api/v1/forwards/{id}/failover", adminAccess, a.forwardFailoverState)
	a.handle("POST /api/v1/forwards/{id}/failover/switch", adminAccess, a.switchForwardTarget)
	a.handle("POST /api/v1/forwards/{id}/failover/pause", adminAccess, a.pauseForwardFailover)
	a.handle("GET /api/v1/servers/{id}/reachability", adminAccess, a.serverReachability)
	a.handle("GET /api/v1/forwards/{id}/reachability", adminAccess, a.forwardReachability)
	a.handle("GET /api/v1/forwards/{id}/reachability/history", adminAccess, a.forwardReachabilityHistory)
	a.handle("POST /api/v1/forwards/{id}/reachability/probe", adminAccess, a.requestForwardProbe)
	a.handle("GET /api/v1/forward-probes/{probe}", adminAccess, a.getForwardProbe)
	a.handle("GET /api/v1/access-routes/{op}/reachability", adminAccess, a.accessRouteReachability)
	a.handle("GET /api/v1/transits/{op}/reachability", adminAccess, a.transitReachability)
	a.handle("POST /api/v1/servers/{id}/egress-profiles", adminAccess, a.createEgressProfile)
	a.handle("POST /api/v1/servers/{id}/egress-profiles/preview", adminAccess, a.previewEgressCreate)
	a.handle("GET /api/v1/egress-profiles/{id}", adminAccess, a.getEgressProfile)
	a.handle("POST /api/v1/egress-profiles/{id}/preview", adminAccess, a.previewEgressProfile)
	a.handle("PUT /api/v1/egress-profiles/{id}", adminAccess, a.updateEgressProfile)
	a.handle("DELETE /api/v1/egress-profiles/{id}", adminAccess, a.deleteEgressProfile)
	a.handle("GET /api/v1/egress-profiles/{id}/revisions/{revision}", adminAccess, a.getEgressRevision)
	a.handle("GET /api/v1/servers/{id}/network/billing", adminAccess, a.serverNetworkBilling)
	a.handle("PUT /api/v1/servers/{id}/network/billing", adminAccess, a.updateNetworkBilling)
	a.handle("GET /api/v1/servers/{id}/network/operations", adminAccess, a.serverNetworkOperations)
	a.handle("GET /api/v1/network/operations/{op}", adminAccess, a.getNetworkOperation)
	a.handle("POST /api/v1/network/operations/{op}/retry", adminAccess, a.retryNetworkOperation)
	a.handle("GET /api/v1/servers/{id}/interfaces", adminAccess, a.interfaceHistory)
	a.handle("PUT /api/v1/servers/{id}/interfaces/{iid}/archive", adminAccess, a.archiveInterface)
	a.handle("GET /api/v1/servers/{id}/interfaces/{iid}/traffic", adminAccess, a.interfaceTraffic)
	a.handle("GET /api/v1/servers/{id}/samples", adminAccess, a.serverSamples)
	a.handle("GET /api/v1/servers/{id}/desired", adminAccess, a.serverDesired)
	a.handle("POST /api/v1/servers/{id}/republish", adminAccess, a.serverRepublish)
	a.handle("POST /api/v1/servers/{id}/update-agent", adminAccess, a.updateAgent)
	a.handle("GET /api/v1/servers/{id}/maintenance", adminAccess, a.serverMaintenance)
	a.handle("POST /api/v1/servers/{id}/maintenance", adminAccess, a.startAgentMaintenance)
	a.handle("GET /api/v1/system/maintenance", adminAccess, a.controllerMaintenance)
	a.handle("GET /api/v1/system/maintenance/latest", adminAccess, a.latestController)
	a.handle("POST /api/v1/system/maintenance", adminAccess, a.startControllerMaintenance)
	a.public("POST /api/maintenance/v1/jobs/{job}/claim", a.claimMaintenance)
	a.public("POST /api/maintenance/v1/jobs/{job}/report", a.reportMaintenance)
	a.handle("POST /api/v1/agents/update", adminAccess, a.updateAllAgents)
	a.handle("POST /api/v1/servers/{id}/nodes", adminAccess, a.deployNode)
	a.handle("POST /api/v1/servers/{id}/nodes/preview", adminAccess, a.previewIPv6Node)
	a.handle("GET /api/v1/servers/{id}/ipv6-endpoint/check", adminAccess, a.getServerIPv6Endpoint)
	a.handle("POST /api/v1/servers/{id}/ipv6-endpoint/check", adminAccess, a.checkServerIPv6Endpoint)

	// nodes
	a.handle("GET /api/v1/nodes", adminAccess, a.listNodes)
	a.handle("POST /api/v1/nodes", adminAccess, a.createNode)
	a.handle("POST /api/v1/nodes/parse", adminAccess, a.parseNodes)
	a.handle("POST /api/v1/nodes/import", adminAccess, a.importNodes)
	a.handle("POST /api/v1/nodes/reorder", adminAccess, a.reorderNodes)
	a.handle("POST /api/v1/nodes/bulk-delete", adminAccess, a.bulkDeleteNodes)
	a.handle("POST /api/v1/nodes/bulk-regenerate", adminAccess, a.bulkRegenerateNodes)
	a.handle("POST /api/v1/nodes/chain", adminAccess, a.setNodeChain)
	a.handle("GET /api/v1/nodes/{id}", adminAccess, a.getNode)
	a.handle("GET /api/v1/nodes/{id}/port-candidate", adminAccess, a.nodePortCandidate)
	a.handle("POST /api/v1/nodes/{id}/port", adminAccess, a.changeNodePort)
	a.handle("POST /api/v1/nodes/{id}/network/preview", adminAccess, a.previewNodeNetwork)
	a.handle("PUT /api/v1/nodes/{id}/network", adminAccess, a.updateNodeNetwork)
	a.handle("PUT /api/v1/nodes/{id}", adminAccess, a.updateNode)
	a.handle("PUT /api/v1/nodes/{id}/exit-region", adminAccess, a.setNodeExitRegion)
	a.handle("PUT /api/v1/nodes/{id}/resolve-strategy", adminAccess, a.setNodeResolveStrategy)
	a.handle("POST /api/v1/nodes/{id}/resolve-strategy/preview", adminAccess, a.previewNodeResolveStrategy)
	a.handle("DELETE /api/v1/nodes/{id}", adminAccess, a.deleteNode)
	a.handle("GET /api/v1/nodes/{id}/uri", adminAccess, a.nodeURI)
	a.handle("GET /api/v1/nodes/{id}/traffic", adminAccess, a.nodeTraffic)
	a.handle("POST /api/v1/nodes/{id}/regenerate", adminAccess, a.regenerateNode)

	// external subscriptions
	a.handle("GET /api/v1/externals", adminAccess, a.listExternals)
	a.handle("POST /api/v1/externals", adminAccess, a.createExternal)
	a.handle("PUT /api/v1/externals/{id}", adminAccess, a.updateExternal)
	a.handle("DELETE /api/v1/externals/{id}", adminAccess, a.deleteExternal)
	a.handle("POST /api/v1/externals/{id}/sync", adminAccess, a.syncExternal)
	a.handle("POST /api/v1/externals/{id}/import-body", adminAccess, a.importExternalBody)
	a.handle("GET /api/v1/externals/{id}/traffic", adminAccess, a.externalTraffic)

	// subscriptions
	a.handle("GET /api/v1/subscriptions", memberAccess, a.listSubscriptions)
	a.handle("POST /api/v1/subscriptions", adminAccess, a.createSubscription)
	a.handle("POST /api/v1/subscriptions/preview", adminAccess, a.previewSubscription)
	a.handle("POST /api/v1/subscriptions/validate-groups", adminAccess, a.validateGroups)
	a.handle("GET /api/v1/subscriptions/{id}", memberAccess, a.getSubscription)
	a.handle("PUT /api/v1/subscriptions/{id}", adminAccess, a.updateSubscription)
	a.handle("DELETE /api/v1/subscriptions/{id}", adminAccess, a.deleteSubscription)
	a.handle("POST /api/v1/subscriptions/{id}/rotate-token", adminAccess, a.rotateSubscriptionToken)
	a.handle("GET /api/v1/subscriptions/{id}/render", memberAccess, a.renderSubscription)
	a.handle("GET /api/v1/subscriptions/{id}/access-log", adminAccess, a.subscriptionAccessLog)

	// templates & presets
	a.handle("GET /api/v1/templates", memberAccess, a.listTemplates)
	a.handle("GET /api/v1/templates/{id}/versions", memberAccess, a.listTemplateVersions)
	a.handle("POST /api/v1/templates", adminAccess, a.createTemplate)
	a.handle("PUT /api/v1/templates/{id}", adminAccess, a.updateTemplate)
	a.handle("DELETE /api/v1/templates/{id}", adminAccess, a.deleteTemplate)
	a.handle("GET /api/v1/me/templates", memberAccess, a.listPersonalTemplates)
	a.handle("POST /api/v1/me/templates", memberAccess, a.createPersonalTemplate)
	a.handle("GET /api/v1/me/templates/{id}", memberAccess, a.getPersonalTemplate)
	a.handle("GET /api/v1/me/templates/{id}/versions", memberAccess, a.listPersonalTemplateVersions)
	a.handle("PUT /api/v1/me/templates/{id}", memberAccess, a.updatePersonalTemplate)
	a.handle("DELETE /api/v1/me/templates/{id}", memberAccess, a.deletePersonalTemplate)
	a.handle("GET /api/v1/shares/{id}/personal-templates", memberAccess, a.listSharePersonalTemplates)
	a.handle("POST /api/v1/shares/{id}/personal-templates/preview", memberAccess, a.previewSharePersonalTemplate)
	a.handle("POST /api/v1/shares/{id}/personal-templates/preview-draft", memberAccess, a.previewShareTemplateDraft)
	a.handle("POST /api/v1/shares/{id}/template-preview-draft", adminAccess, a.previewAdminShareTemplateDraft)
	a.handle("PUT /api/v1/shares/{id}/personal-templates/{format}", memberAccess, a.setSharePersonalTemplate)
	a.handle("DELETE /api/v1/shares/{id}/personal-templates/{format}", memberAccess, a.clearSharePersonalTemplate)
	a.handle("GET /api/v1/presets", memberAccess, a.listPresets)
	a.handle("POST /api/v1/presets", adminAccess, a.createPreset)
	a.handle("PUT /api/v1/presets/{id}", adminAccess, a.updatePreset)
	a.handle("DELETE /api/v1/presets/{id}", adminAccess, a.deletePreset)

	// shares
	a.handle("GET /api/v1/shares", memberAccess, a.listShares)
	a.handle("POST /api/v1/shares", adminAccess, a.createShare)
	a.handle("GET /api/v1/shares/{id}", memberAccess, a.getShare)
	a.handle("GET /api/v1/share-pages/{public_id}", memberAccess, a.getShareByPublicID)
	a.handle("PUT /api/v1/shares/{id}", adminAccess, a.updateShare)
	a.handle("PUT /api/v1/shares/{id}/connlog", adminAccess, a.setShareConnlog)
	a.handle("DELETE /api/v1/shares/{id}", adminAccess, a.deleteShare)
	a.handle("POST /api/v1/shares/{id}/pause", adminAccess, a.shareAction("pause"))
	a.handle("POST /api/v1/shares/{id}/resume", adminAccess, a.shareAction("resume"))
	a.handle("POST /api/v1/shares/{id}/reset", adminAccess, a.shareAction("reset"))
	a.handle("POST /api/v1/shares/{id}/revoke", adminAccess, a.shareAction("revoke"))
	a.handle("POST /api/v1/shares/{id}/reissue", adminAccess, a.shareAction("reissue"))
	a.handle("GET /api/v1/shares/{id}/events", memberAccess, a.shareEvents)
	a.handle("GET /api/v1/shares/{id}/traffic", memberAccess, a.shareTraffic)

	// connection logs
	a.handle("GET /api/v1/connlog", adminAccess, a.queryConnlog)
	a.handle("GET /api/v1/connlog/top", adminAccess, a.topDomains)
	a.handle("GET /api/v1/connlog/summary", adminAccess, a.connlogSummary)
	a.handle("GET /api/v1/connlog/export", adminAccess, a.exportConnlog)
	a.handle("GET /api/v1/connlog/stats", adminAccess, a.connlogStats)
	a.handle("DELETE /api/v1/connlog/shares/{id}", adminAccess, a.deleteShareConnlog)

	// dashboard / settings / system
	a.handle("GET /api/v1/dashboard", memberAccess, a.dashboard)
	a.handle("GET /api/v1/traffic/overview", adminAccess, a.trafficOverview)
	a.handle("GET /api/v1/settings", adminAccess, a.getSettings)
	a.handle("GET /api/v1/geoip/countries", adminAccess, a.geoipCountries)
	a.handle("POST /api/v1/geoip/refresh", adminAccess, a.refreshGeoIP)
	a.handle("POST /api/v1/geoip/lookup/refresh", adminAccess, a.refreshGeoLookup)
	a.handle("GET /api/v1/settings/core-versions", adminAccess, a.coreVersions)
	a.handle("GET /api/v1/settings/core-upgrade", adminAccess, a.coreUpgradeStatus)
	a.handle("PUT /api/v1/settings", adminAccess, a.putSettings)
	a.handle("POST /api/v1/settings/telegram/test", adminAccess, a.testTelegram)
	a.handle("GET /api/v1/audit", adminAccess, a.listAudit)
	a.handle("GET /api/v1/bans", adminAccess, a.listBans)
	a.handle("POST /api/v1/bans", adminAccess, a.createBan)
	a.handle("PUT /api/v1/bans/{id}", adminAccess, a.updateBan)
	a.handle("DELETE /api/v1/bans/{id}", adminAccess, a.deleteBan)
	a.handle("GET /api/v1/access-log", adminAccess, a.accessLog)
	a.handle("GET /api/v1/system/status", adminAccess, a.systemStatus)
	a.handle("GET /api/v1/events", memberAccess, a.events)
	a.handle("GET /api/v1/meta", memberAccess, a.meta)

	// agent protocol
	a.public("POST /api/agent/v1/enroll", a.agentEnroll)
	a.agentRoute("POST /api/agent/v1/heartbeat", a.agentHeartbeat)
	a.agentRoute("GET /api/agent/v1/desired", a.agentDesired)
	a.agentRoute("POST /api/agent/v1/apply-report", a.agentApplyReport)
	a.agentRoute("POST /api/agent/v1/connlog", a.agentConnlog)

	// public subscription endpoints
	a.public("GET /s/{token}", a.publicSubscription)
	a.public("GET /s/{token}/{format}", a.publicSubscription)
	a.public("GET /r/{code}", a.publicShort)
	a.public("GET /healthz", func(w http.ResponseWriter, r *http.Request) error {
		if r.URL.Query().Get("ready") == "1" {
			return a.controllerReadiness(w, r)
		}
		httpx.OK(w, map[string]any{"ok": true})
		return nil
	})
	a.public("GET /install-agent.sh", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		_, _ = w.Write(assets.InstallAgent)
		return nil
	})
	a.public("GET /dl/agent/{platform}", a.downloadAgent)

	// 404 for unknown API paths, SPA for everything else
	m.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, httpx.ErrNotFound)
	}))
	if a.Static != nil {
		m.Handle("/", a.Static)
	}
}
