package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/notify"
	"ctlvps/internal/store"
)

func limitHeartbeat(limit bool) agentproto.Heartbeat {
	hb := kernelHeartbeat(false, false, "")
	if limit {
		hb.Diagnostics.ForwardLimitVersion = 1
	}
	return hb
}

func previewCheck(preview map[string]any, code string) (ready, found bool, message string) {
	for _, check := range preview["checks"].([]any) {
		if item := check.(map[string]any); item["code"] == code {
			return item["ready"] == true, true, item["message"].(string)
		}
	}
	return false, false, ""
}

// A limited forward with an API key only: set the quota and the bandwidth
// ceiling, poll until applied, read usage and the blocked state by forward
// ID, exhaust the quota, raise it, and let a period reset resume it.
func TestForwardLimitBearerLifecycle(t *testing.T) {
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	member := domain.User{Username: "member", Role: domain.RoleUser, Enabled: true}
	if err := c.api.Store.CreateUser(ctx, &member); err != nil {
		t.Fatal(err)
	}
	memberSession, _ := issueTestMemberSession(t, c, member.ID)
	server := c.do("POST", "/api/v1/servers", map[string]any{"name": "limited", "quota_reset_day": 1}, 201)
	sid := int64(server["id"].(float64))
	base := fmt.Sprintf("/api/v1/servers/%d", sid)
	et := c.do("POST", base+"/enroll-token", nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	agent := en["agent_token"].(string)
	c.agent, c.cookie = agent, nil
	c.do("POST", agentproto.PathHeartbeat, limitHeartbeat(false), 200)

	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25401, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 8}
	limits := map[string]any{"quota_bytes": 1000, "quota_billing": "max", "rate_up_bytes_per_second": 1 << 20, "rate_down_bytes_per_second": 4 << 20}
	body := map[string]any{"action": "create", "name": "limited", "enabled": true, "expected_revision": 0, "config": &cfg, "engine": "singbox", "limits": limits}
	path := base + "/forwards"
	keyRequest(t, c, "POST", path+"/preview", read, body, nil, 403)
	keyRequest(t, c, "POST", path+"/preview", memberSession, body, nil, 403)

	// An agent without the capability: the bandwidth ceiling is refused in
	// the preview with the reason; a quota alone needs nothing from it.
	old, _ := keyRequest(t, c, "POST", path+"/preview", write, body, nil, 200)
	if ready, found, message := previewCheck(old, "forward_limit_agent"); old["ready"] != false || !found || ready || !strings.Contains(message, "升级 agent") {
		t.Fatalf("a limit on an old agent was not refused with a reason: %v", old["checks"])
	}
	quotaOnly := map[string]any{"action": "create", "name": "limited", "enabled": true, "expected_revision": 0, "config": &cfg, "engine": "singbox", "limits": map[string]any{"quota_bytes": 1000}}
	plain, _ := keyRequest(t, c, "POST", path+"/preview", write, quotaOnly, nil, 200)
	if _, found, _ := previewCheck(plain, "forward_limit_agent"); plain["ready"] != true || found {
		t.Fatalf("a quota alone must not need an agent capability: %v", plain["checks"])
	}
	for _, bad := range []map[string]any{{"quota_bytes": -1}, {"quota_billing": "twice"}, {"rate_up_bytes_per_second": 100}, {"rate_down_bytes_per_second": 11 << 30}, {"unknown": 1}} {
		keyRequest(t, c, "POST", path+"/preview", write, map[string]any{"action": "create", "name": "limited", "enabled": true, "expected_revision": 0, "config": &cfg, "limits": bad}, nil, 400)
	}

	c.do("POST", agentproto.PathHeartbeat, limitHeartbeat(true), 200)
	preview, _ := keyRequest(t, c, "POST", path+"/preview", write, body, nil, 200)
	shown, _ := preview["limits"].(map[string]any)
	if ready, found, _ := previewCheck(preview, "forward_limit_agent"); preview["ready"] != true || !found || !ready || shown == nil {
		t.Fatalf("limited forward preview: ready=%v checks=%v limits=%v", preview["ready"], preview["checks"], shown)
	}
	stored, _ := shown["limits"].(map[string]any)
	usage, _ := shown["quota"].(map[string]any)
	consequences, _ := shown["consequences"].([]any)
	if stored["quota_bytes"] != float64(1000) || stored["quota_billing"] != "max" || stored["rate_down_bytes_per_second"] != float64(4<<20) ||
		usage["quota"] != float64(1000) || usage["billed"] != float64(0) || usage["next_reset"] == nil || shown["blocks_now"] != false || len(consequences) < 8 {
		t.Fatalf("preview does not state the limits: %v", shown)
	}
	said := fmt.Sprint(consequences)
	for _, word := range []string{"丢弃", "不是每连接限速", "阻断", "自动恢复", "sing-box"} {
		if !strings.Contains(said, word) {
			t.Fatalf("preview consequences miss %q: %v", word, consequences)
		}
	}

	id := strings.Repeat("a", 32)
	delete(body, "action")
	body["operation_id"], body["expected_impact"] = id, preview["impact"].(map[string]any)["token"]
	keyRequest(t, c, "POST", path, read, body, nil, 403)
	keyRequest(t, c, "POST", path, memberSession, body, nil, 403)
	created, _ := keyRequest(t, c, "POST", path, write, body, nil, 202)
	forwardID := int64(created["resource_id"].(float64))
	resource := fmt.Sprintf("/api/v1/forwards/%d", forwardID)

	status := func(operation, want string) {
		t.Helper()
		got, _ := keyRequest(t, c, "GET", "/api/v1/network/operations/"+operation, read, nil, nil, 200)
		if got["status"] != want {
			t.Fatalf("operation %s: wanted %s, got %+v", operation, want, got)
		}
	}
	capable := map[string]string{networkconfig.ForwardLimitHeader: "1"}
	settle := func(operation, receipt string, counter agentproto.ForwardCounter) agentproto.DesiredState {
		t.Helper()
		if err := c.api.Desired.ReconcileNetworkOperations(ctx); err != nil {
			t.Fatal(err)
		}
		status(operation, "waiting_agent")
		code, ds, failure := desiredStatus(t, c, agent, capable)
		if code != 200 || len(ds.Forwards) != 1 {
			t.Fatalf("capable agent: %d %v %+v", code, failure, ds)
		}
		c.do("POST", agentproto.PathApplyReport, agentproto.ApplyReport{Revision: ds.Revision, Hash: ds.Hash, Status: "applied"}, 204)
		r := agentproto.ForwardReceipt{ID: strings.Repeat(receipt, 32), Revision: ds.Revision, Hash: ds.Hash, TS: time.Now().UTC(), Counters: []agentproto.ForwardCounter{counter}}
		if ack := c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{ForwardReceipt: &r}, 200); ack["forward_receipt_ack"] != r.ID {
			t.Fatal("missing receipt acknowledgment")
		}
		status(operation, "applied")
		return ds
	}
	counter := agentproto.ForwardCounter{ForwardID: forwardID, Epoch: "fixture:forward:1"}
	if err := c.api.Desired.ReconcileNetworkOperations(ctx); err != nil {
		t.Fatal(err)
	}
	// An agent which does not implement the limit is refused the state; it
	// would otherwise forward without the ceiling.
	code, _, failure := desiredStatus(t, c, agent, nil)
	if code != 409 || !strings.Contains(fmt.Sprint(failure), "agent_upgrade_required") || !strings.Contains(fmt.Sprint(failure), "限速") {
		t.Fatalf("an agent without the limit received the state: %d %v", code, failure)
	}
	ds := settle(id, "d", counter)
	if f := ds.Forwards[0]; f.Blocked || f.Limit == nil || f.Limit.UpBytesPerSecond != 1<<20 || f.Limit.DownBytesPerSecond != 4<<20 || ds.Hash != agentproto.ContentHash(&ds) {
		t.Fatalf("published limit: %+v", f)
	}

	// Usage and the blocked state are read by forward ID.
	keyRequest(t, c, "GET", resource, memberSession, nil, nil, 403)
	got, _ := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	quota, _ := got["quota"].(map[string]any)
	if l := got["limits"].(map[string]any); l["quota_bytes"] != float64(1000) || l["rate_up_bytes_per_second"] != float64(1<<20) || got["blocked"] != nil || quota["billed"] != float64(0) || quota["exhausted"] != false {
		t.Fatalf("forward by id: %v", got)
	}

	// Traffic below the quota changes nothing; reaching it blocks the forward
	// through a new desired state, without deleting or disabling it.
	report := func(rx, tx int64) {
		t.Helper()
		hb := limitHeartbeat(true)
		counter.Rx, counter.Tx = rx, tx
		hb.ForwardCounters = []agentproto.ForwardCounter{counter}
		c.do("POST", agentproto.PathHeartbeat, hb, 200)
	}
	latest := func() agentproto.ForwardSpec {
		t.Helper()
		code, ds, failure := desiredStatus(t, c, agent, capable)
		if code != 200 || len(ds.Forwards) != 1 {
			t.Fatalf("desired state: %d %v", code, failure)
		}
		return ds.Forwards[0]
	}
	alerts := make(chan string, 8)
	c.api.Notify = notify.New(func(context.Context) (string, string) { return "fixture-token", "fixture-chat" }, nil)
	c.api.Notify.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		alerts <- body.Text
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
	})}
	report(600, 900)
	if f := latest(); f.Blocked || f.Limit == nil {
		t.Fatalf("blocked below the quota: %+v", f)
	}
	report(700, 1000)
	if f := latest(); !f.Blocked || f.Retired || f.Limit != nil {
		t.Fatalf("not blocked at the quota: %+v", f)
	}
	// Reaching the quota is announced once, by name, and not again while the
	// forward stays blocked.
	select {
	case text := <-alerts:
		if !strings.Contains(text, "limited") || !strings.Contains(text, "配额已用尽") {
			t.Fatalf("quota alert: %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no alert when the forward reached its quota")
	}
	report(700, 1000)
	select {
	case text := <-alerts:
		t.Fatalf("repeated alert for an unchanged block: %q", text)
	case <-time.After(200 * time.Millisecond):
	}
	// A blocked forward enforces no limit, so it gates no agent.
	if code, _, _ := desiredStatus(t, c, agent, nil); code != 200 {
		t.Fatal("a state whose only limited forward is blocked still demanded the capability:", code)
	}
	got, raw := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	quota = got["quota"].(map[string]any)
	if got["blocked"] != "quota" || got["enabled"] != true || got["retired"] != false || quota["billed"] != float64(1000) || quota["inbound"] != float64(700) || quota["outbound"] != float64(1000) || quota["exhausted"] != true || quota["billing"] != "max" {
		t.Fatalf("blocked forward by id: %s", raw)
	}
	_, raw = keyRequest(t, c, "GET", path, read, nil, nil, 200)
	if !strings.Contains(string(raw), `"blocked":"quota"`) {
		t.Fatalf("list does not show the block: %s", raw)
	}

	// Raising the quota: the preview says it resumes, a read key cannot do
	// it, and after the reviewed update the forward is published unblocked.
	raise := map[string]any{"action": "update", "name": "limited", "enabled": true, "expected_revision": got["revision"], "config": &cfg,
		"limits": map[string]any{"quota_bytes": 5000, "quota_billing": "max", "rate_up_bytes_per_second": 1 << 20, "rate_down_bytes_per_second": 4 << 20}}
	keyRequest(t, c, "POST", resource+"/preview", read, raise, nil, 403)
	raised, _ := keyRequest(t, c, "POST", resource+"/preview", write, raise, nil, 200)
	shown = raised["limits"].(map[string]any)
	if raised["ready"] != true || shown["resumes_now"] != true || shown["blocks_now"] != false || shown["previous"].(map[string]any)["quota_bytes"] != float64(1000) || shown["quota"].(map[string]any)["billed"] != float64(1000) {
		t.Fatalf("raise preview: %v", shown)
	}
	// Lowering it instead would block at once, and the preview says so.
	lower := map[string]any{"action": "update", "name": "limited", "enabled": true, "expected_revision": got["revision"], "config": &cfg, "limits": map[string]any{"quota_bytes": 500, "quota_billing": "up"}}
	lowered, _ := keyRequest(t, c, "POST", resource+"/preview", write, lower, nil, 200)
	if l := lowered["limits"].(map[string]any); l["blocks_now"] != true || l["resumes_now"] != false {
		t.Fatalf("lower preview: %v", l)
	}
	raiseID := strings.Repeat("b", 32)
	delete(raise, "action")
	raise["operation_id"], raise["expected_impact"] = raiseID, raised["impact"].(map[string]any)["token"]
	keyRequest(t, c, "PUT", resource, read, raise, nil, 403)
	keyRequest(t, c, "PUT", resource, memberSession, raise, nil, 403)
	keyRequest(t, c, "PUT", resource, write, raise, nil, 202)
	ds = settle(raiseID, "e", counter)
	if f := ds.Forwards[0]; f.Blocked || f.Limit == nil {
		t.Fatalf("raised quota did not resume the forward: %+v", f)
	}
	got, _ = keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	if got["blocked"] != nil || got["quota"].(map[string]any)["quota"] != float64(5000) {
		t.Fatalf("after the raise: %v", got)
	}

	// Exhaust it again, then cross the period boundary: the next heartbeat
	// resumes the forward with no request at all.
	report(4000, 6000)
	if f := latest(); !f.Blocked {
		t.Fatalf("not blocked at the raised quota: %+v", f)
	}
	next := c.api.Store.Now().UTC().AddDate(0, 1, 0)
	boundary := time.Date(next.Year(), next.Month(), 1, 0, 0, 30, 0, time.UTC)
	c.api.Store.Now = func() time.Time { return boundary }
	c.api.Traffic.Now, c.api.Desired.Now = c.api.Store.Now, c.api.Store.Now
	hb := limitHeartbeat(true)
	hb.TS = boundary
	hb.Metrics.Network.SampledAt = boundary
	hb.ForwardCounters = []agentproto.ForwardCounter{counter}
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	if f := latest(); f.Blocked || f.Limit == nil {
		t.Fatalf("the period reset did not resume the forward: %+v", f)
	}
	view, err := c.api.Store.PortForwardViewByID(ctx, forwardID)
	if err != nil || view.Blocked != "" || view.Quota == nil || view.Quota.Billed != 0 || !view.Quota.PeriodStart.Equal(time.Date(boundary.Year(), boundary.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("new period: %+v %v", view.Quota, err)
	}
	// History is untouched by blocking and resuming.
	if rx, tx, err := c.api.Store.SumTraffic(ctx, store.SubjectForward, forwardID, boundary.AddDate(0, -2, 0), boundary.Add(time.Hour)); err != nil || rx != 4000 || tx != 6000 {
		t.Fatal("forward ledger:", rx, tx, err)
	}
}

// A forward without limits keeps its published bytes, and an agent that
// never heard of limits keeps receiving them.
func TestForwardStateUnchangedWithoutLimits(t *testing.T) {
	c := newTestAPI(t)
	ctx := context.Background()
	c.do("POST", "/api/v1/auth/setup", map[string]any{"setup_token": testSetupToken, "username": "admin", "password": "password123"}, 200)
	srv := c.do("POST", "/api/v1/servers", map[string]any{"name": "plain"}, 201)
	sid := int64(srv["id"].(float64))
	et := c.do("POST", fmt.Sprintf("/api/v1/servers/%d/enroll-token", sid), nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	token := en["agent_token"].(string)
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25501, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	plain, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat("1", 32), Action: "create", ServerID: sid, Name: "plain", Enabled: true, Config: &cfg, Engine: "singbox"}, domain.AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	// A quota is judged by the controller alone: nothing of it is sent.
	cfg.ListenPort = 25502
	if _, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat("2", 32), Action: "create", ServerID: sid, Name: "quota", Enabled: true, Config: &cfg, Engine: "singbox", Limits: &domain.ForwardLimits{QuotaBytes: 1 << 30}}, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.api.Desired.Publish(ctx, sid); err != nil {
		t.Fatal(err)
	}
	rec, err := c.api.Store.LatestDesiredState(ctx, sid)
	if err != nil || strings.Contains(string(rec.Payload), `"limit":`) || strings.Contains(string(rec.Payload), "quota") || strings.Contains(string(rec.Payload), "bytes_per_second") {
		t.Fatalf("a state without a bandwidth ceiling changed on the wire: %v %s", err, rec.Payload)
	}
	code, ds, _ := desiredStatus(t, c, token, nil)
	if code != 200 || len(ds.Forwards) != 2 || ds.Forwards[0].Limit != nil || ds.Forwards[1].Limit != nil || ds.Hash != agentproto.ContentHash(&ds) {
		t.Fatalf("an agent without the limit lost its state: %d %+v", code, ds)
	}
	before := ds.Hash
	// The same forward with a ceiling is a different state, and gated.
	f, _ := c.api.Store.GetPortForward(ctx, plain.ResourceID)
	if _, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat("3", 32), Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Name: f.Name, Enabled: true, Config: &f.Config, Limits: &domain.ForwardLimits{RateDown: 1 << 20}}, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.api.Desired.Publish(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if code, _, failure := desiredStatus(t, c, token, nil); code != 409 || !strings.Contains(fmt.Sprint(failure), "agent_upgrade_required") {
		t.Fatalf("old agent with a limited forward: %d %v", code, failure)
	}
	code, ds, _ = desiredStatus(t, c, token, map[string]string{networkconfig.ForwardLimitHeader: "1"})
	if code != 200 || ds.Hash == before || ds.Forwards[0].Limit == nil || ds.Forwards[0].Limit.UpBytesPerSecond != 0 || ds.Forwards[0].Limit.DownBytesPerSecond != 1<<20 {
		t.Fatalf("capable agent: %d %+v", code, ds.Forwards)
	}
	// Removing the ceiling returns to the ungated state.
	f, _ = c.api.Store.GetPortForward(ctx, plain.ResourceID)
	if _, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat("4", 32), Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Name: f.Name, Enabled: true, Config: &f.Config, Limits: &domain.ForwardLimits{}}, domain.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.api.Desired.Publish(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if code, ds, _ = desiredStatus(t, c, token, nil); code != 200 || ds.Forwards[0].Limit != nil {
		t.Fatalf("after removing the limit: %d %+v", code, ds.Forwards)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
