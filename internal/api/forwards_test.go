package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

func TestFirstForwardBearerLifecycle(t *testing.T) {
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	member := domain.User{Username: "member", Role: domain.RoleUser, Enabled: true}
	if err := c.api.Store.CreateUser(ctx, &member); err != nil {
		t.Fatal(err)
	}
	memberSession, _ := issueTestMemberSession(t, c, member.ID)
	memberKey, _ := issueTestAPIKey(t, c, member.ID, "read", "write")
	server := c.do("POST", "/api/v1/servers", map[string]any{"name": "empty"}, 201)
	base := fmt.Sprintf("/api/v1/servers/%.0f", server["id"])
	et := c.do("POST", base+"/enroll-token", nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	c.agent, c.cookie = en["agent_token"].(string), nil
	c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{
		TS: time.Now().UTC(), Epoch: "fixture",
		Diagnostics: agentproto.Diagnostics{
			NetworkBindingVersion: 1, NetworkForwardVersion: 1, NetworkConfigureAllowed: true,
			SecurityVersion: 1, SecurityPolicy: true, Nftables: true, Systemd: true,
			Cores: []agentproto.CoreStatus{{Name: "sing-box"}},
		},
		Metrics: agentproto.Metrics{Arch: "amd64", Network: &agentproto.NetworkSnapshot{
			Version: 1, CollectorID: strings.Repeat("b", 32), BootID: "fixture", Sequence: 1, SampledAt: time.Now().UTC(), Status: "ok",
			Interfaces: []agentproto.NetworkInterface{{
				ID: strings.Repeat("1", 32), Generation: strings.Repeat("c", 32), Name: "wan0", Index: 2, Kind: "physical", Up: true, Carrier: true,
				Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"},
			}},
		}},
	}, 200)
	cfg := networkconfig.Forward{ListenMode: "all", Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32}
	body := map[string]any{"action": "create", "name": "first", "enabled": true, "expected_revision": 0, "config": &cfg}
	path := base + "/forwards"
	keyRequest(t, c, "POST", path+"/preview", read, body, nil, 403)
	keyRequest(t, c, "POST", path+"/preview", memberSession, body, nil, 403)
	preview, _ := keyRequest(t, c, "POST", path+"/preview", write, body, nil, 200)
	port, ok := preview["resolved_listen_port"].(float64)
	if !ok || port < 1 || port > 65535 || preview["ready"] != true {
		t.Fatal("zero-node preview failed", preview["checks"])
	}
	id := strings.Repeat("a", 32)
	delete(body, "action")
	body["operation_id"] = id
	body["expected_impact"] = preview["impact"].(map[string]any)["token"]
	keyRequest(t, c, "POST", path, write, body, nil, 400)
	cfg.ListenPort = int(port)
	keyRequest(t, c, "POST", path, read, body, nil, 403)
	created, _ := keyRequest(t, c, "POST", path, write, body, nil, 202)
	replay, _ := keyRequest(t, c, "POST", path, write, body, nil, 202)
	if created["id"] != id || created["status"] != "queued" || replay["resource_id"] != created["resource_id"] {
		t.Fatal("expected one queued operation")
	}
	resource := fmt.Sprintf("/api/v1/forwards/%.0f", created["resource_id"])
	keyRequest(t, c, "GET", resource, "", nil, nil, 401)
	keyRequest(t, c, "GET", resource, memberKey, nil, nil, 401)
	keyRequest(t, c, "GET", resource, memberSession, nil, nil, 403)
	keyRequest(t, c, "GET", "/api/v1/forwards/999999", read, nil, nil, 404)
	got, _ := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	if got["server_id"] != server["id"] || got["id"] != created["resource_id"] || got["revision"] != created["resource_revision"] || got["config"].(map[string]any)["listen_port"] != port {
		t.Fatal("forward identity, owner, revision or listener changed")
	}
	cfg.ListenPort = 0
	update := map[string]any{"action": "update", "name": "first", "expected_revision": got["revision"], "enabled": true, "config": &cfg}
	keyRequest(t, c, "POST", resource+"/preview", write, update, nil, 400)

	operation := "/api/v1/network/operations/" + id
	status := func(want string) map[string]any {
		t.Helper()
		got, _ := keyRequest(t, c, "GET", operation, read, nil, nil, 200)
		if got["status"] != want || got["resource_id"] != created["resource_id"] || got["resource_revision"] != created["resource_revision"] {
			t.Fatalf("wanted %s for original forward, got %+v", want, got)
		}
		return got
	}
	publish := func() agentproto.ApplyReport {
		t.Helper()
		if err := c.api.Desired.ReconcileNetworkOperations(ctx); err != nil {
			t.Fatal(err)
		}
		waiting := status("waiting_agent")
		rec, err := c.api.Store.LatestDesiredState(ctx, int64(server["id"].(float64)))
		if err != nil || float64(rec.Revision) != waiting["desired_revision"] {
			t.Fatal("missing publication", err)
		}
		return agentproto.ApplyReport{Revision: rec.Revision, Hash: rec.Hash, Status: "applied"}
	}
	status("queued")
	first := publish()
	failed := first
	failed.Status, failed.Error = "failed", "fixture install failed"
	c.do("POST", agentproto.PathApplyReport, failed, 204)
	retry := map[string]any{"expected_retry_revision": status("apply_failed")["retry_revision"]}
	keyRequest(t, c, "POST", operation+"/retry", read, retry, nil, 403)
	keyRequest(t, c, "POST", operation+"/retry", write, retry, nil, 202)
	keyRequest(t, c, "POST", operation+"/retry", write, retry, nil, 409)
	second := publish()
	c.do("POST", agentproto.PathApplyReport, first, 204)
	status("waiting_agent")
	c.do("POST", agentproto.PathApplyReport, second, 204)
	status("waiting_agent") // The matching listener and meter receipt is still outstanding.
	receipt := agentproto.ForwardReceipt{ID: strings.Repeat("d", 32), Revision: second.Revision, Hash: second.Hash, TS: time.Now().UTC(),
		Counters: []agentproto.ForwardCounter{{ForwardID: int64(created["resource_id"].(float64)), Epoch: "fixture:forward:1"}}}
	ack := c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{ForwardReceipt: &receipt}, 200)
	if ack["forward_receipt_ack"] != receipt.ID {
		t.Fatal("missing listener receipt acknowledgment")
	}
	status("applied")
}

func TestAgentForwardRouteContracts(t *testing.T) {
	c := setupAPIKeyTest(t)
	read, _ := issueTestAPIKey(t, c, 1, "read")
	doc, _ := keyRequest(t, c, "GET", "/api/v1/agent/openapi.json", read, nil, nil, 200)
	paths := doc["paths"].(map[string]any)
	for _, tc := range []struct {
		path, method, response string
		minPort                float64
	}{
		{"/api/v1/servers/{id}/forwards/preview", "post", "200", 0},
		{"/api/v1/servers/{id}/forwards", "post", "202", 1},
		{"/api/v1/forwards/{id}/preview", "post", "200", 1},
		{"/api/v1/forwards/{id}", "put", "202", 1},
		{"/api/v1/forwards/{id}", "get", "200", 1},
	} {
		op := paths[tc.path].(map[string]any)[tc.method].(map[string]any)
		schema := func(body any) map[string]any {
			return body.(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		}
		fields := agentSchemaProperties(schema(op["responses"].(map[string]any)[tc.response]))
		if tc.method == "get" {
			if op["x-required-role"] != "admin" || op["x-required-scope"] != "read" || fields["server_id"] == nil || fields["revision"] == nil {
				t.Fatal("missing admin read contract")
			}
		} else {
			if tc.minPort == 0 && fields["resolved_listen_port"] == nil {
				t.Fatal("missing resolved port")
			}
			fields = agentSchemaProperties(schema(op["requestBody"]))
		}
		cfg := agentSchemaProperties(fields["config"].(map[string]any))
		if cfg["listen_port"].(map[string]any)["minimum"] != tc.minPort || cfg["source_cidrs"].(map[string]any)["maxItems"] != float64(64) || cfg["source_mode"].(map[string]any)["enum"] == nil {
			t.Fatal("incorrect port or source constraints", tc.path)
		}
		for _, kind := range []string{"direct", "socks5", "ssh", "wireguard", "ss2022", "node"} {
			if !strings.Contains(cfg["egress_profile_id"].(map[string]any)["description"].(string), kind) {
				t.Fatal("missing forward egress", tc.path, kind)
			}
		}
	}
}
