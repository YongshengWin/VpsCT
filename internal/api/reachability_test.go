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

// A complete Bearer-only pass over reachability: an agent which predates
// probing, then one which reports results in its heartbeat, the read and
// write scopes, a member, and an on-demand probe polled to its result.
func TestForwardReachabilityBearerFlow(t *testing.T) {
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
	server := c.do("POST", "/api/v1/servers", map[string]any{"name": "entry"}, 201)
	serverID := int64(server["id"].(float64))
	base := fmt.Sprintf("/api/v1/servers/%d", serverID)
	et := c.do("POST", base+"/enroll-token", nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	c.agent, c.cookie = en["agent_token"].(string), nil
	sequence := int64(0)
	heartbeat := func(probeVersion int, probes ...agentproto.ProbeResult) map[string]any {
		t.Helper()
		sequence++
		return c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{
			TS: time.Now().UTC(), Epoch: "fixture",
			Diagnostics: agentproto.Diagnostics{
				NetworkBindingVersion: 1, NetworkForwardVersion: 1, NetworkConfigureAllowed: true,
				SecurityVersion: 1, SecurityPolicy: true, Nftables: true, Systemd: true,
				Cores: []agentproto.CoreStatus{{Name: "sing-box"}}, ForwardProbeVersion: probeVersion,
			},
			Metrics: agentproto.Metrics{Arch: "amd64", Network: &agentproto.NetworkSnapshot{
				Version: 1, CollectorID: strings.Repeat("b", 32), BootID: "fixture", Sequence: sequence, SampledAt: time.Now().UTC(), Status: "ok",
				Interfaces: []agentproto.NetworkInterface{{
					ID: strings.Repeat("1", 32), Generation: strings.Repeat("c", 32), Name: "wan0", Index: 2, Kind: "physical", Up: true, Carrier: true,
					Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"},
				}},
			}},
			ForwardProbes: probes,
		}, 200)
	}
	// The agent is one which predates probing: it declares nothing.
	if resp := heartbeat(0); resp["forward_probe_version"] != nil || resp["forward_probe_requests"] != nil {
		t.Fatal("an old agent was offered the probe contract", resp)
	}
	cfg := networkconfig.Forward{ListenMode: "all", Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32}
	body := map[string]any{"action": "create", "name": "first", "enabled": true, "expected_revision": 0, "config": &cfg}
	preview, _ := keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 200)
	cfg.ListenPort = int(preview["resolved_listen_port"].(float64))
	delete(body, "action")
	body["operation_id"] = strings.Repeat("a", 32)
	body["expected_impact"] = preview["impact"].(map[string]any)["token"]
	// Configuration is delivered to an agent without probing all the same.
	created, _ := keyRequest(t, c, "POST", base+"/forwards", write, body, nil, 202)
	forwardID := int64(created["resource_id"].(float64))
	revision := int64(created["resource_revision"].(float64))
	resource := fmt.Sprintf("/api/v1/forwards/%d/reachability", forwardID)

	// Access: no credential, a member's key, a member's session.
	for _, path := range []string{resource, resource + "/history", base + "/reachability"} {
		keyRequest(t, c, "GET", path, "", nil, nil, 401)
		keyRequest(t, c, "GET", path, memberKey, nil, nil, 401)
		keyRequest(t, c, "GET", path, memberSession, nil, nil, 403)
	}
	keyRequest(t, c, "POST", resource+"/probe", "", nil, nil, 403) // no credential and no origin
	keyRequest(t, c, "POST", resource+"/probe", memberKey, nil, nil, 401)
	keyRequest(t, c, "POST", resource+"/probe", memberSession, nil, nil, 403)
	keyRequest(t, c, "POST", resource+"/probe", read, nil, nil, 403)
	keyRequest(t, c, "GET", "/api/v1/forwards/999999/reachability", read, nil, nil, 404)
	keyRequest(t, c, "GET", "/api/v1/forwards/999999/reachability/history", read, nil, nil, 404)
	keyRequest(t, c, "POST", "/api/v1/forwards/999999/reachability/probe", write, nil, nil, 404)
	keyRequest(t, c, "GET", "/api/v1/servers/999999/reachability", read, nil, nil, 404)
	keyRequest(t, c, "GET", "/api/v1/forward-probes/"+strings.Repeat("0", 32), read, nil, nil, 404)
	keyRequest(t, c, "GET", "/api/v1/access-routes/"+strings.Repeat("0", 32)+"/reachability", read, nil, nil, 404)
	keyRequest(t, c, "GET", "/api/v1/transits/"+strings.Repeat("0", 32)+"/reachability", read, nil, nil, 404)
	keyRequest(t, c, "GET", resource+"/history?hours=0", read, nil, nil, 400)
	keyRequest(t, c, "GET", resource+"/history?hours=49", read, nil, nil, 400)
	keyRequest(t, c, "GET", resource+"/history?hours=x", read, nil, nil, 400)

	// Old agent: unknown, with the reason, and no on-demand probe.
	got, _ := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	if got["state"] != "unknown" || got["reason"] != "agent_upgrade_required" || !strings.Contains(got["message"].(string), "需要新版 agent") || got["method"] != "tcp_connect" {
		t.Fatalf("old agent: %+v", got)
	}
	view, _ := keyRequest(t, c, "GET", base+"/reachability", read, nil, nil, 200)
	if view["agent_supported"] != false || len(view["forwards"].([]any)) != 1 {
		t.Fatalf("old agent server view: %+v", view)
	}
	if refused, _ := keyRequest(t, c, "POST", resource+"/probe", write, nil, nil, 409); refused["error"].(map[string]any)["code"] != "agent_upgrade_required" {
		t.Fatalf("probe on an old agent: %+v", refused)
	}
	// The same agent sends results it should not have: they are ignored.
	heartbeat(0, agentproto.ProbeResult{ID: forwardID, Revision: revision, Status: agentproto.ProbeOK, LatencyUS: 1000, At: time.Now().UTC()})
	if got, _ = keyRequest(t, c, "GET", resource, read, nil, nil, 200); got["reason"] != "agent_upgrade_required" {
		t.Fatalf("results from an agent which does not declare probing were used: %+v", got)
	}

	// The agent is upgraded. The contract is offered; nothing is measured yet.
	if resp := heartbeat(1); resp["forward_probe_version"] != float64(1) || resp["forward_probe_requests"] != nil {
		t.Fatalf("probe contract: %+v", resp)
	}
	if got, _ = keyRequest(t, c, "GET", resource, read, nil, nil, 200); got["state"] != "unknown" || got["reason"] != "pending" {
		t.Fatalf("upgraded but unmeasured: %+v", got)
	}
	// A heartbeat carrying one usable and several unusable results is
	// accepted, and only the usable one is stored.
	heartbeat(1,
		agentproto.ProbeResult{ID: forwardID, Revision: revision, Status: agentproto.ProbeOK, LatencyUS: 18500, At: time.Now().UTC()},
		agentproto.ProbeResult{ID: forwardID, Revision: revision, Status: agentproto.ProbeFail, Reason: "timeout", Failures: 3, At: time.Now().UTC()},
		agentproto.ProbeResult{ID: 424242, Status: agentproto.ProbeOK, LatencyUS: 1, At: time.Now().UTC()},
		agentproto.ProbeResult{ID: forwardID + 1000, Status: "bogus", At: time.Now().UTC()},
	)
	got, _ = keyRequest(t, c, "GET", resource, read, nil, nil, 200)
	if got["state"] != "reachable" || got["latency_ms"] != 18.5 || got["revision"] != float64(revision) || got["server_id"] != float64(serverID) || got["subject_id"] != float64(forwardID) {
		t.Fatalf("reachable: %+v", got)
	}
	history, _ := keyRequest(t, c, "GET", resource+"/history?hours=6", read, nil, nil, 200)
	points := history["points"].([]any)
	if history["bucket_seconds"] != float64(600) || history["hours"] != float64(6) || len(points) != 1 || points[0].(map[string]any)["ok"] != float64(1) || points[0].(map[string]any)["latency_ms"] != 18.5 {
		t.Fatalf("history: %+v", history)
	}
	view, _ = keyRequest(t, c, "GET", base+"/reachability", read, nil, nil, 200)
	first := view["forwards"].([]any)[0].(map[string]any)
	if view["agent_supported"] != true || first["state"] != "reachable" || len(first["recent"].([]any)) != 1 {
		t.Fatalf("server view: %+v", view)
	}

	// Probe now: 202 is an acknowledgement, not a measurement.
	probeID := strings.Repeat("e", 32)
	keyRequest(t, c, "POST", resource+"/probe", write, map[string]any{"operation_id": "short"}, nil, 400)
	accepted, _ := keyRequest(t, c, "POST", resource+"/probe", write, map[string]any{"operation_id": probeID}, nil, 202)
	if accepted["id"] != probeID || accepted["status"] != "queued" || accepted["result"] != nil || accepted["forward_id"] != float64(forwardID) || accepted["expires_at"] == nil {
		t.Fatalf("accepted: %+v", accepted)
	}
	// Retrying after a timeout, with or without the key, queues nothing new.
	for _, retry := range []any{map[string]any{"operation_id": probeID}, nil} {
		if again, _ := keyRequest(t, c, "POST", resource+"/probe", write, retry, nil, 202); again["id"] != probeID {
			t.Fatalf("retry queued another probe: %+v", again)
		}
	}
	poll := "/api/v1/forward-probes/" + probeID
	keyRequest(t, c, "GET", poll, "", nil, nil, 401)
	keyRequest(t, c, "GET", poll, memberSession, nil, nil, 403)
	if waiting, _ := keyRequest(t, c, "GET", poll, read, nil, nil, 200); waiting["status"] != "queued" || waiting["result"] != nil {
		t.Fatalf("queued: %+v", waiting)
	}
	// The agent collects the request in a heartbeat response, exactly once.
	resp := heartbeat(1)
	requests, _ := resp["forward_probe_requests"].([]any)
	if len(requests) != 1 || requests[0].(map[string]any)["id"] != probeID || requests[0].(map[string]any)["subject"] != float64(forwardID) {
		t.Fatalf("delivery: %+v", resp)
	}
	if resp = heartbeat(1); resp["forward_probe_requests"] != nil {
		t.Fatal("a probe request was delivered twice")
	}
	if sent, _ := keyRequest(t, c, "GET", poll, read, nil, nil, 200); sent["status"] != "sent" || sent["result"] != nil {
		t.Fatalf("sent: %+v", sent)
	}
	// It answers in a later heartbeat; this time the target refuses.
	heartbeat(1, agentproto.ProbeResult{ID: forwardID, Revision: revision, Status: agentproto.ProbeFail, Reason: "refused", Failures: 1, At: time.Now().UTC().Add(time.Second), Request: probeID})
	done, _ := keyRequest(t, c, "GET", poll, read, nil, nil, 200)
	result, _ := done["result"].(map[string]any)
	current, _ := done["reachability"].(map[string]any)
	if done["status"] != "done" || result["outcome"] != "fail" || result["reason"] != "refused" || result["latency_ms"] != nil ||
		current["state"] != "degraded" || current["consecutive_failures"] != float64(1) {
		t.Fatalf("done: %+v", done)
	}
	// Probing never changed what the agent is asked to apply.
	forward, _ := keyRequest(t, c, "GET", fmt.Sprintf("/api/v1/forwards/%d", forwardID), read, nil, nil, 200)
	if forward["revision"] != float64(revision) {
		t.Fatal("probing changed the forward")
	}
	if audits, err := c.api.Store.ListAudit(ctx, 50, 0); err == nil {
		n := 0
		for _, e := range audits {
			if e.Action == "forward.probe" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d audit entries for one on-demand probe", n)
		}
	} else {
		t.Fatal(err)
	}
}

func TestLineReachabilityAPI(t *testing.T) {
	c, in, tokens := accessRouteAPIFixture(t)
	ctx := context.Background()
	read, _ := issueTestAPIKey(t, c, 1, "read")
	member := domain.User{Username: "member", Role: domain.RoleUser, Enabled: true}
	if err := c.api.Store.CreateUser(ctx, &member); err != nil {
		t.Fatal(err)
	}
	memberSession, _ := issueTestMemberSession(t, c, member.ID)
	_ = tokens
	preview := c.do("POST", "/api/v1/access-routes/preview", in, 200)
	if preview["ready"] != true {
		t.Fatalf("preview: %+v", preview)
	}
	body := preview["candidate"].(map[string]any)
	body["expected_impact"] = preview["token"]
	route := c.do("POST", "/api/v1/access-routes", body, 202)
	path := "/api/v1/access-routes/" + route["id"].(string) + "/reachability"
	keyRequest(t, c, "GET", path, "", nil, nil, 401)
	keyRequest(t, c, "GET", path, memberSession, nil, nil, 403)
	line, _ := keyRequest(t, c, "GET", path, read, nil, nil, 200)
	hops, _ := line["hops"].([]any)
	if line["kind"] != "access_route" || line["id"] != route["id"] || line["state"] != "unknown" || line["reason"] != "not_applied" || len(hops) == 0 {
		t.Fatalf("line: %+v", line)
	}
	for i, raw := range hops {
		hop := raw.(map[string]any)
		if hop["index"] != float64(i) || hop["label"] == "" || hop["forward_id"] == nil || hop["state"] != "unknown" || hop["message"] == "" {
			t.Fatalf("hop %d: %+v", i, hop)
		}
	}
	entry := fmt.Sprintf("/api/v1/servers/%d/reachability", in.EntryServerID)
	view, _ := keyRequest(t, c, "GET", entry, read, nil, nil, 200)
	if routes := view["routes"].([]any); len(routes) != 1 || routes[0].(map[string]any)["id"] != route["id"] {
		t.Fatalf("entry server view: %+v", view)
	}
}
