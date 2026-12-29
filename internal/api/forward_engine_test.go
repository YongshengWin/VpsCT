package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/store"
)

func kernelHeartbeat(nftables bool, ready bool, reason string) agentproto.Heartbeat {
	d := agentproto.Diagnostics{
		NetworkBindingVersion: 1, NetworkForwardVersion: 1, NetworkConfigureAllowed: true,
		SecurityVersion: 1, SecurityPolicy: true, Nftables: true, Systemd: true,
		Cores: []agentproto.CoreStatus{{Name: "sing-box"}},
	}
	if nftables {
		d.ForwardNftablesVersion = 1
		d.ForwardKernel = &agentproto.ForwardKernelStatus{Ready: ready, Interface: "wan0", Reason: reason}
	}
	return agentproto.Heartbeat{TS: time.Now().UTC(), Epoch: "fixture", Diagnostics: d,
		Metrics: agentproto.Metrics{Arch: "amd64", Network: &agentproto.NetworkSnapshot{
			Version: 1, CollectorID: strings.Repeat("b", 32), BootID: "fixture", Sequence: 1, SampledAt: time.Now().UTC(), Status: "ok",
			Interfaces: []agentproto.NetworkInterface{{
				ID: strings.Repeat("1", 32), Generation: strings.Repeat("c", 32), Name: "wan0", Index: 2, Kind: "physical", Up: true, Carrier: true, DefaultIPv4: true,
				Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"},
			}},
		}}}
}

func desiredStatus(t *testing.T, c *client, token string, headers map[string]string) (int, agentproto.DesiredState, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", c.srv.URL+agentproto.PathDesired, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(agentproto.NetworkBindingHeader, "1")
	req.Header.Set(agentproto.NetworkForwardHeader, "1")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ds agentproto.DesiredState
	var failure map[string]any
	if resp.StatusCode == 200 {
		err = json.NewDecoder(resp.Body).Decode(&ds)
	} else {
		err = json.NewDecoder(resp.Body).Decode(&failure)
	}
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, ds, failure
}

// An nftables forward from first request to cleanup, with an API key only:
// create, poll until applied, switch preview, delete, poll until cleaned up.
func TestNftablesForwardBearerLifecycle(t *testing.T) {
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	member := domain.User{Username: "member", Role: domain.RoleUser, Enabled: true}
	if err := c.api.Store.CreateUser(ctx, &member); err != nil {
		t.Fatal(err)
	}
	memberSession, _ := issueTestMemberSession(t, c, member.ID)
	server := c.do("POST", "/api/v1/servers", map[string]any{"name": "kernel"}, 201)
	sid := int64(server["id"].(float64))
	base := fmt.Sprintf("/api/v1/servers/%d", sid)
	et := c.do("POST", base+"/enroll-token", nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	agent := en["agent_token"].(string)
	c.agent, c.cookie = agent, nil
	c.do("POST", agentproto.PathHeartbeat, kernelHeartbeat(true, true, ""), 200)

	// UDP too: the agent declares no UDP session manager and the kernel
	// engine needs none.
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25201, Network: "both", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "cidr", SourceCIDRs: []string{"198.51.100.0/24"}, MaxTCPConnections: 32, MaxUDPSessions: 16, UDPIdleSeconds: 30}
	body := map[string]any{"action": "create", "name": "kernel", "enabled": true, "expected_revision": 0, "config": &cfg}
	path := base + "/forwards"
	keyRequest(t, c, "POST", path+"/preview", read, body, nil, 403)
	keyRequest(t, c, "POST", path+"/preview", memberSession, body, nil, 403)
	preview, _ := keyRequest(t, c, "POST", path+"/preview", write, body, nil, 200)
	engine, _ := preview["engine"].(map[string]any)
	impact, _ := preview["impact"].(map[string]any)
	if preview["ready"] != true || engine["requested"] != "auto" || engine["effective"] != "nftables" || engine["reason"] == "" || engine["differences"] == nil {
		t.Fatalf("auto did not choose the kernel engine: ready=%v engine=%v checks=%v", preview["ready"], engine, preview["checks"])
	}
	// Nothing of the shared sing-box process is restarted.
	if impact["restart_scope"] != "kernel_forward" || len(impact["nodes"].([]any)) != 0 || impact["restart_count"] != float64(0) {
		t.Fatalf("a kernel forward claims a sing-box reload: %v", impact)
	}
	// An explicit engine that cannot work is refused in the preview, with the reason.
	domainTarget := cfg
	domainTarget.TargetHost = "example.com"
	refused, _ := keyRequest(t, c, "POST", path+"/preview", write, map[string]any{"action": "create", "name": "kernel", "enabled": true, "expected_revision": 0, "config": &domainTarget, "engine": "nftables"}, nil, 200)
	reason := ""
	for _, check := range refused["checks"].([]any) {
		if item := check.(map[string]any); item["code"] == "forward_engine" && item["ready"] == false {
			reason = item["message"].(string)
		}
	}
	if refused["ready"] != false || !strings.Contains(reason, "域名") {
		t.Fatalf("explicit nftables with a domain target was not refused with a reason: %v", refused["checks"])
	}
	fallback, _ := keyRequest(t, c, "POST", path+"/preview", write, map[string]any{"action": "create", "name": "kernel", "enabled": true, "expected_revision": 0, "config": &domainTarget}, nil, 200)
	if chosen := fallback["engine"].(map[string]any); chosen["effective"] != "singbox" || !strings.Contains(chosen["reason"].(string), "域名") {
		t.Fatalf("auto must fall back to sing-box and say why: %v", chosen)
	}
	keyRequest(t, c, "POST", path+"/preview", write, map[string]any{"action": "create", "name": "kernel", "enabled": true, "expected_revision": 0, "config": &cfg, "engine": "iptables"}, nil, 400)

	id := strings.Repeat("a", 32)
	delete(body, "action")
	body["operation_id"], body["expected_impact"] = id, impact["token"]
	keyRequest(t, c, "POST", path, read, body, nil, 403)
	keyRequest(t, c, "POST", path, memberSession, body, nil, 403)
	created, _ := keyRequest(t, c, "POST", path, write, body, nil, 202)
	if created["status"] != "queued" {
		t.Fatal("expected a queued operation", created)
	}
	forwardID := int64(created["resource_id"].(float64))
	resource := fmt.Sprintf("/api/v1/forwards/%d", forwardID)
	keyRequest(t, c, "GET", resource, memberSession, nil, nil, 403)
	got, _ := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	if got["engine"] != "auto" || got["effective_engine"] != "nftables" || got["engine_reason"] == "" {
		t.Fatalf("stored engine: %v", got)
	}
	list, raw := keyRequest(t, c, "GET", path, read, nil, nil, 200)
	_ = list
	if !strings.Contains(string(raw), `"effective_engine":"nftables"`) {
		t.Fatalf("list does not show the engine: %s", raw)
	}

	status := func(operation, want string) map[string]any {
		t.Helper()
		got, _ := keyRequest(t, c, "GET", "/api/v1/network/operations/"+operation, read, nil, nil, 200)
		if got["status"] != want {
			t.Fatalf("operation %s: wanted %s, got %+v", operation, want, got)
		}
		return got
	}
	publish := func(operation string) agentproto.DesiredState {
		t.Helper()
		if err := c.api.Desired.ReconcileNetworkOperations(ctx); err != nil {
			t.Fatal(err)
		}
		status(operation, "waiting_agent")
		// An agent without the engine is refused; nothing is applied halfway.
		code, _, failure := desiredStatus(t, c, agent, nil)
		if code != 409 || !strings.Contains(fmt.Sprint(failure), "agent_upgrade_required") {
			t.Fatalf("an agent without the kernel engine received the state: %d %v", code, failure)
		}
		code, ds, _ := desiredStatus(t, c, agent, map[string]string{networkconfig.ForwardNftablesHeader: "1"})
		if code != 200 || len(ds.Forwards) != 1 || ds.Forwards[0].Engine != "nftables" || ds.ForwardNftablesVersion != 1 || ds.ForwardUDPVersion != 0 {
			t.Fatalf("capable agent: %d %+v", code, ds)
		}
		return ds
	}
	apply := func(operation string, ds agentproto.DesiredState, receipt string) {
		t.Helper()
		c.do("POST", agentproto.PathApplyReport, agentproto.ApplyReport{Revision: ds.Revision, Hash: ds.Hash, Status: "applied"}, 204)
		status(operation, "waiting_agent") // The meter receipt is still outstanding.
		r := agentproto.ForwardReceipt{ID: strings.Repeat(receipt, 32), Revision: ds.Revision, Hash: ds.Hash, TS: time.Now().UTC(),
			Counters: []agentproto.ForwardCounter{{ForwardID: forwardID, Epoch: "fixture:forward:1"}}}
		if ack := c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{ForwardReceipt: &r}, 200); ack["forward_receipt_ack"] != r.ID {
			t.Fatal("missing receipt acknowledgment")
		}
		status(operation, "applied")
	}
	ds := publish(id)
	if ds.Forwards[0].Blocked || ds.Forwards[0].Retired {
		t.Fatal("live forward published as blocked")
	}
	apply(id, ds, "d")

	// Switching engines is a reviewed update: the forward is listed with the
	// engine effect and the shared process is reloaded, since it takes over.
	c.do("POST", agentproto.PathHeartbeat, kernelHeartbeat(true, true, ""), 200)
	toShared, _ := keyRequest(t, c, "POST", resource+"/preview", write, map[string]any{"action": "update", "name": "kernel", "enabled": true, "expected_revision": got["revision"], "config": &cfg, "engine": "singbox"}, nil, 200)
	switched := toShared["impact"].(map[string]any)
	effect := ""
	for _, item := range switched["forwards"].([]any) {
		if f := item.(map[string]any); f["forward_id"] == float64(forwardID) {
			effect = f["effect"].(string)
		}
	}
	if chosen := toShared["engine"].(map[string]any); chosen["effective"] != "singbox" || chosen["previous"] != "nftables" || switched["restart_scope"] != "server_singbox" || effect != "engine" {
		t.Fatalf("engine switch preview: %v %v", toShared["engine"], switched)
	}

	// Delete: the retired forward still names its engine until the final
	// meter receipt, so only a capable agent cleans it up.
	removal := map[string]any{"action": "delete", "expected_revision": got["revision"]}
	keyRequest(t, c, "POST", resource+"/preview", read, removal, nil, 403)
	gone, _ := keyRequest(t, c, "POST", resource+"/preview", write, removal, nil, 200)
	if gone["ready"] != true || gone["impact"].(map[string]any)["restart_scope"] != "kernel_forward" {
		t.Fatalf("delete preview: %v", gone)
	}
	removeID := strings.Repeat("b", 32)
	delete(removal, "action")
	removal["operation_id"], removal["expected_impact"] = removeID, gone["impact"].(map[string]any)["token"]
	keyRequest(t, c, "DELETE", resource, read, removal, nil, 403)
	keyRequest(t, c, "DELETE", resource, memberSession, removal, nil, 403)
	keyRequest(t, c, "DELETE", resource, write, removal, nil, 202)
	ds = publish(removeID)
	if !ds.Forwards[0].Retired || !ds.Forwards[0].Blocked {
		t.Fatal("deleted forward not published as retired")
	}
	apply(removeID, ds, "e")
	keyRequest(t, c, "GET", resource, read, nil, nil, 404)
	// With the last kernel forward gone the state needs no engine any more.
	if _, _, err := c.api.Desired.Publish(ctx, sid); err != nil {
		t.Fatal(err)
	}
	rec, err := c.api.Store.LatestDesiredState(ctx, sid)
	if err != nil || strings.Contains(string(rec.Payload), "nftables") {
		t.Fatalf("the capability outlived its last forward: %v %s", err, rec.Payload)
	}
}

// A server that does not use the engine keeps its published bytes, and an
// agent that never heard of the engine keeps receiving them.
func TestSingBoxForwardStateUnchangedByEngineField(t *testing.T) {
	c := newTestAPI(t)
	ctx := context.Background()
	c.do("POST", "/api/v1/auth/setup", map[string]any{"setup_token": testSetupToken, "username": "admin", "password": "password123"}, 200)
	srv := c.do("POST", "/api/v1/servers", map[string]any{"name": "shared"}, 201)
	sid := int64(srv["id"].(float64))
	et := c.do("POST", fmt.Sprintf("/api/v1/servers/%d/enroll-token", sid), nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	token := en["agent_token"].(string)
	cfg := networkconfig.Forward{ListenMode: "all", ListenPort: 25301, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	// auto on an agent that does not report the engine, and an explicit choice.
	for i, engine := range []string{"", "singbox"} {
		cfg.ListenPort = 25301 + i
		op, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat(fmt.Sprint(i+1), 32), Action: "create", ServerID: sid, Name: "shared", Enabled: true, Config: &cfg, Engine: engine}, domain.AuditEvent{})
		if err != nil {
			t.Fatal(err)
		}
		f, err := c.api.Store.GetPortForward(ctx, op.ResourceID)
		if err != nil || f.EffectiveEngine != "singbox" || (engine == "" && (f.Engine != "auto" || !strings.Contains(f.EngineReason, "agent"))) {
			t.Fatalf("forward %d: %+v %v", i, f, err)
		}
	}
	// An explicit kernel engine on that agent is refused, not downgraded.
	cfg.ListenPort = 25309
	if _, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat("9", 32), Action: "create", ServerID: sid, Name: "kernel", Enabled: true, Config: &cfg, Engine: "nftables"}, domain.AuditEvent{}); err == nil || !strings.Contains(err.Error(), "agent") {
		t.Fatal("explicit nftables was accepted for an agent without the engine:", err)
	}
	if _, _, err := c.api.Desired.Publish(ctx, sid); err != nil {
		t.Fatal(err)
	}
	rec, err := c.api.Store.LatestDesiredState(ctx, sid)
	if err != nil || strings.Contains(string(rec.Payload), "engine") || strings.Contains(string(rec.Payload), "nftables") {
		t.Fatalf("a sing-box-only state changed on the wire: %v %s", err, rec.Payload)
	}
	code, ds, _ := desiredStatus(t, c, token, nil)
	if code != 200 || len(ds.Forwards) != 2 || ds.Forwards[0].Engine != "" || ds.ForwardNftablesVersion != 0 || ds.Hash != agentproto.ContentHash(&ds) {
		t.Fatalf("an agent without the engine lost its state: %d %+v", code, ds)
	}
}
