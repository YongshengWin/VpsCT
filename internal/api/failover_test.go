package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/failover"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/reachability"
)

// A complete Bearer-only pass over failover: an agent which cannot probe the
// standby is refused in the preview, the upgraded agent's heartbeats report a
// confirmed outage and the forward switches by itself, the primary returns
// after its dwell time, and the operator pauses and switches by hand. Read
// scope, a member and a missing credential cannot write.
func TestForwardFailoverBearerFlow(t *testing.T) {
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

	// The controller's clock is moved forward by the test; the agent's
	// heartbeats carry the same time.
	offset := time.Duration(0)
	now := func() time.Time { return time.Now().UTC().Add(offset) }
	c.api.Store.Now = now
	sequence := int64(0)
	heartbeat := func(failoverVersion int, probes ...agentproto.ProbeResult) {
		t.Helper()
		sequence++
		c.do("POST", agentproto.PathHeartbeat, agentproto.Heartbeat{
			TS: now(), Epoch: "fixture",
			Diagnostics: agentproto.Diagnostics{
				NetworkBindingVersion: 1, NetworkForwardVersion: 1, NetworkConfigureAllowed: true,
				SecurityVersion: 1, SecurityPolicy: true, Nftables: true, Systemd: true,
				Cores: []agentproto.CoreStatus{{Name: "sing-box"}}, ForwardProbeVersion: 1, ForwardFailoverVersion: failoverVersion,
			},
			Metrics: agentproto.Metrics{Arch: "amd64", Network: &agentproto.NetworkSnapshot{
				Version: 1, CollectorID: strings.Repeat("b", 32), BootID: "fixture", Sequence: sequence, SampledAt: now(), Status: "ok",
				Interfaces: []agentproto.NetworkInterface{{
					ID: strings.Repeat("1", 32), Generation: strings.Repeat("c", 32), Name: "wan0", Index: 2, Kind: "physical", Up: true, Carrier: true,
					Addresses: []string{"192.0.2.1/24"}, UsableAddresses: []string{"192.0.2.1/24"},
				}},
			}},
			ForwardProbes: probes,
		}, 200)
	}
	heartbeat(0)

	cfg := networkconfig.Forward{ListenMode: "all", Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32}
	backup := map[string]any{"backup_host": "203.0.113.20", "backup_port": 8443}
	body := map[string]any{"action": "create", "name": "first", "enabled": true, "expected_revision": 0, "config": &cfg, "failover": backup}
	checkOf := func(view map[string]any, code string) map[string]any {
		for _, raw := range view["checks"].([]any) {
			if check := raw.(map[string]any); check["code"] == code {
				return check
			}
		}
		return nil
	}
	// An agent which probes but not the standby: the preview says so and the
	// forward cannot be created with a backup; without one it can.
	preview, _ := keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 200)
	if check := checkOf(preview, "failover_agent"); preview["ready"] != false || check == nil || check["ready"] != false || !strings.Contains(check["message"].(string), "升级") {
		t.Fatalf("old agent accepted failover: %+v", preview["checks"])
	}
	delete(body, "failover")
	if plain, _ := keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 200); plain["ready"] != true {
		t.Fatalf("an agent without failover cannot take an ordinary forward: %+v", plain["checks"])
	}
	// Malformed backup targets are a bad request, not a failed check.
	for _, bad := range []map[string]any{{"backup_host": "backup.example.com", "backup_port": 443}, {"backup_host": "203.0.113.20"}, {"backup_host": "203.0.113.20", "backup_port": 443, "active": "backup"}} {
		body["failover"] = bad
		keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 400)
	}
	body["failover"] = backup

	heartbeat(1)
	preview, _ = keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 200)
	if preview["ready"] != true || checkOf(preview, "failover_measurable")["ready"] != true || checkOf(preview, "failover_backup_target")["ready"] != true {
		t.Fatalf("preview: %+v", preview["checks"])
	}
	cfg.ListenPort = int(preview["resolved_listen_port"].(float64))
	preview, _ = keyRequest(t, c, "POST", base+"/forwards/preview", write, body, nil, 200)
	delete(body, "action")
	body["operation_id"] = strings.Repeat("a", 32)
	body["expected_impact"] = preview["impact"].(map[string]any)["token"]
	keyRequest(t, c, "POST", base+"/forwards", read, body, nil, 403)
	keyRequest(t, c, "POST", base+"/forwards", memberKey, body, nil, 401)
	created, _ := keyRequest(t, c, "POST", base+"/forwards", write, body, nil, 202)
	forwardID := int64(created["resource_id"].(float64))
	forwardPath := fmt.Sprintf("/api/v1/forwards/%d", forwardID)
	resource := forwardPath + "/failover"

	// Access.
	keyRequest(t, c, "GET", resource, "", nil, nil, 401)
	keyRequest(t, c, "GET", resource, memberKey, nil, nil, 401)
	keyRequest(t, c, "GET", resource, memberSession, nil, nil, 403)
	for _, path := range []string{resource + "/switch", resource + "/pause"} {
		payload := map[string]any{"target": "backup", "paused": true}
		keyRequest(t, c, "POST", path, "", payload, nil, 403)
		keyRequest(t, c, "POST", path, memberKey, payload, nil, 401)
		keyRequest(t, c, "POST", path, memberSession, payload, nil, 403)
		keyRequest(t, c, "POST", path, read, payload, nil, 403)
	}
	keyRequest(t, c, "GET", "/api/v1/forwards/999999/failover", read, nil, nil, 404)
	keyRequest(t, c, "POST", "/api/v1/forwards/999999/failover/switch", write, map[string]any{"target": "backup"}, nil, 404)
	keyRequest(t, c, "POST", "/api/v1/forwards/999999/failover/pause", write, map[string]any{"paused": true}, nil, 404)
	keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "elsewhere"}, nil, 400)
	keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "backup", "operation_id": "short"}, nil, 400)
	keyRequest(t, c, "POST", resource+"/pause", write, map[string]any{}, nil, 400)
	if refused, _ := keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "primary"}, nil, 409); refused["error"].(map[string]any)["code"] != "failover_already_active" {
		t.Fatalf("switch to the target in use: %+v", refused)
	}

	state := func() map[string]any {
		t.Helper()
		got, _ := keyRequest(t, c, "GET", resource, read, nil, nil, 200)
		return got
	}
	forward := func() map[string]any {
		t.Helper()
		got, _ := keyRequest(t, c, "GET", forwardPath, read, nil, nil, 200)
		return got
	}
	// Polling is what an API client does: the 202 of a save, and a heartbeat
	// accepted by the controller, say nothing about a switch.
	waitActive := func(want string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := state()
			if got["active"] == want {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("still on %v, want %s: %+v", got["active"], want, got["automatic"])
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	probes := func(active, standby string) []agentproto.ProbeResult {
		revision := int64(forward()["revision"].(float64))
		result := func(kind, outcome string) agentproto.ProbeResult {
			p := agentproto.ProbeResult{Kind: kind, ID: forwardID, Revision: revision, At: now()}
			if outcome == "ok" {
				p.Status, p.LatencyUS = agentproto.ProbeOK, 9000
			} else {
				p.Status, p.Reason, p.Failures = agentproto.ProbeFail, "timeout", reachability.FailureThreshold
			}
			return p
		}
		return []agentproto.ProbeResult{result("", active), result(agentproto.ProbeForwardStandby, standby)}
	}

	first := state()
	limits := first["limits"].(map[string]any)
	if first["configured"] != true || first["active"] != "primary" || first["active_host"] != "203.0.113.10" || first["agent_online"] != true || first["paused"] != false || first["suspended_by_cap"] != false ||
		first["switches_last_hour"] != float64(0) || first["last_switch"] != nil || len(first["targets"].([]any)) != 2 ||
		limits["max_switches_per_hour"] != float64(failover.MaxSwitchesPerHour) || limits["min_switch_interval_seconds"] != float64(180) || limits["switch_back_dwell_seconds"] != float64(300) {
		t.Fatalf("initial state: %+v", first)
	}
	if fo := forward()["failover"].(map[string]any); fo["backup_host"] != "203.0.113.20" || fo["backup_port"] != float64(8443) || fo["active"] != "primary" {
		t.Fatalf("forward: %+v", fo)
	}
	listed, raw := keyRequest(t, c, "GET", base+"/forwards", read, nil, nil, 200)
	if _ = listed; !strings.Contains(string(raw), `"backup_host":"203.0.113.20"`) {
		t.Fatalf("the list does not carry failover: %s", raw)
	}

	events, unsubscribe := c.api.Events.Subscribe()
	defer unsubscribe()

	// Both targets fine: nothing happens, however often it is evaluated.
	heartbeat(1, probes("ok", "ok")...)
	if err := c.api.EvaluateForwardFailovers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := state(); got["active"] != "primary" || got["automatic"].(map[string]any)["code"] != failover.HoldHealthy {
		t.Fatalf("healthy: %+v", got)
	}
	// The primary is confirmed down in a heartbeat. Nothing else is called:
	// ingestion itself gets the forward switched.
	offset += 30 * time.Second
	heartbeat(1, probes("down", "ok")...)
	switched := waitActive("backup")
	last := switched["last_switch"].(map[string]any)
	if switched["active_host"] != "203.0.113.20" || switched["active_port"] != float64(8443) || switched["active_cause"] != "auto" || switched["active_reason"] != failover.SwitchActiveUnreachable ||
		switched["switches_last_hour"] != float64(1) || last["from"] != "primary" || last["to"] != "backup" || last["cause"] != "auto" || last["message"] == "" || switched["active_since"] == nil {
		t.Fatalf("after the switch: %+v", switched)
	}
	if fo := forward(); fo["revision"] != float64(2) || fo["failover"].(map[string]any)["active"] != "backup" || fo["config"].(map[string]any)["target_host"] != "203.0.113.10" {
		t.Fatalf("forward after the switch: %+v", fo)
	}
	// The switch is an ordinary network operation: its delivery is polled
	// there, and the agent is offered the backup as the target.
	op, _ := keyRequest(t, c, "GET", "/api/v1/network/operations/"+last["operation_id"].(string), read, nil, nil, 200)
	if op["kind"] != "forward_update" || op["resource_id"] != float64(forwardID) || op["resource_revision"] != float64(2) || op["status"] == "applied" {
		t.Fatalf("operation: %+v", op)
	}
	specs, err := c.api.Store.DesiredForwards(ctx, serverID)
	if err != nil || len(specs) != 1 || specs[0].Config.TargetHost != "203.0.113.20" || specs[0].Standby == nil || specs[0].Standby.Host != "203.0.113.10" {
		t.Fatal("desired state does not follow the switch", err)
	}
	// Among the reachability events of the same heartbeats.
	for announced, timeout := false, time.After(2*time.Second); !announced; {
		select {
		case ev := <-events:
			if ev.Type != "forward.failover" {
				continue
			}
			data, _ := ev.Data.(map[string]any)
			if data["forward_id"] != forwardID || data["server_id"] != serverID || data["to"] != "backup" || data["cause"] != "auto" || data["operation_id"] != last["operation_id"] {
				t.Fatalf("event: %+v", ev)
			}
			announced = true
		case <-timeout:
			t.Fatal("no event for the automatic switch")
		}
	}
	audits, err := c.api.Store.ListAudit(ctx, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	automatic := 0
	for _, e := range audits {
		if e.Action == "forward.switch" && e.Username == "system" && strings.Contains(string(e.Detail), `"automatic":true`) {
			automatic++
		}
	}
	if automatic != 1 {
		t.Fatalf("%d audit entries for one automatic switch", automatic)
	}

	// The primary answers again. It is returned to only after the dwell,
	// which no probe transition marks: the periodic pass does.
	offset += time.Minute
	heartbeat(1, probes("ok", "ok")...)
	if err = c.api.EvaluateForwardFailovers(ctx); err != nil {
		t.Fatal(err)
	}
	waiting := state()
	if auto := waiting["automatic"].(map[string]any); waiting["active"] != "backup" || auto["code"] != failover.HoldDwell || auto["not_before"] == nil || auto["message"] == "" {
		t.Fatalf("dwell: %+v", waiting)
	}
	offset += failover.SwitchBackDwell
	heartbeat(1, probes("ok", "ok")...)
	if err = c.api.EvaluateForwardFailovers(ctx); err != nil {
		t.Fatal(err)
	}
	returned := waitActive("primary")
	if returned["active_reason"] != failover.SwitchPrimaryRecovered || returned["switches_last_hour"] != float64(2) || len(returned["events"].([]any)) != 2 {
		t.Fatalf("after the return: %+v", returned)
	}

	// Paused: a confirmed outage switches nothing; the operator still can.
	paused, _ := keyRequest(t, c, "POST", resource+"/pause", write, map[string]any{"paused": true}, nil, 200)
	if paused["paused"] != true || paused["automatic"].(map[string]any)["code"] != failover.HoldPaused {
		t.Fatalf("pause: %+v", paused)
	}
	offset += 10 * time.Minute
	heartbeat(1, probes("down", "ok")...)
	if err = c.api.EvaluateForwardFailovers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := state(); got["active"] != "primary" || got["switches_last_hour"] != float64(2) {
		t.Fatalf("switched while paused: %+v", got)
	}
	manualID := strings.Repeat("d", 32)
	manual, _ := keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "backup", "operation_id": manualID}, nil, 202)
	if manual["to"] != "backup" || manual["cause"] != "manual" || manual["operation"].(map[string]any)["id"] != manualID || manual["operation"].(map[string]any)["status"] == "applied" {
		t.Fatalf("manual switch: %+v", manual)
	}
	// A retry after a timeout returns the same switch.
	if again, _ := keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "backup", "operation_id": manualID}, nil, 202); again["operation"].(map[string]any)["id"] != manualID || forward()["revision"] != float64(4) {
		t.Fatalf("retry switched again: %+v", again)
	}
	if got := state(); got["active"] != "backup" || got["manual_hold"] != true || got["active_cause"] != "manual" || got["paused"] != true || got["switches_last_hour"] != float64(2) {
		t.Fatalf("after the manual switch: %+v", got)
	}
	if resumed, _ := keyRequest(t, c, "POST", resource+"/pause", write, map[string]any{"paused": false}, nil, 200); resumed["paused"] != false {
		t.Fatalf("resume: %+v", resumed)
	}

	// Removing the backup through the ordinary edit returns to the primary,
	// and the failover endpoints then say there is nothing to control.
	current := forward()
	edit := map[string]any{"action": "update", "name": current["name"], "enabled": true, "expected_revision": current["revision"], "config": current["config"], "failover": map[string]any{}}
	preview, _ = keyRequest(t, c, "POST", forwardPath+"/preview", write, edit, nil, 200)
	if preview["ready"] != true {
		t.Fatalf("removing the backup: %+v", preview["checks"])
	}
	delete(edit, "action")
	edit["operation_id"], edit["expected_impact"] = strings.Repeat("e", 32), preview["impact"].(map[string]any)["token"]
	keyRequest(t, c, "PUT", forwardPath, write, edit, nil, 202)
	if got := forward(); got["failover"] != nil {
		t.Fatalf("backup kept: %+v", got["failover"])
	}
	if got := state(); got["configured"] != false || got["message"] == "" {
		t.Fatalf("state without a backup: %+v", got)
	}
	if refused, _ := keyRequest(t, c, "POST", resource+"/switch", write, map[string]any{"target": "backup"}, nil, 409); refused["error"].(map[string]any)["code"] != "failover_not_configured" {
		t.Fatalf("%+v", refused)
	}
	if refused, _ := keyRequest(t, c, "POST", resource+"/pause", write, map[string]any{"paused": true}, nil, 409); refused["error"].(map[string]any)["code"] != "failover_not_configured" {
		t.Fatalf("%+v", refused)
	}
}

// What an API client is told about failover: the request field on both
// forward routes, the state it polls, and the 202 of a manual switch.
func TestForwardFailoverContracts(t *testing.T) {
	c := setupAPIKeyTest(t)
	key, _ := issueTestAPIKey(t, c, 1, "read")
	doc, _ := keyRequest(t, c, "GET", "/api/v1/agent/openapi.json", key, nil, nil, 200)
	paths := doc["paths"].(map[string]any)
	operation := func(path, method string) map[string]any {
		t.Helper()
		item, _ := paths[path].(map[string]any)
		op, _ := item[method].(map[string]any)
		if op == nil {
			t.Fatalf("%s %s is not in the contract", method, path)
		}
		return op
	}
	response := func(path, method, status string) map[string]any {
		t.Helper()
		got, _ := operation(path, method)["responses"].(map[string]any)[status].(map[string]any)
		if got == nil {
			t.Fatalf("%s %s has no %s response", method, path, status)
		}
		return got["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	}
	request := func(path, method string) map[string]any {
		t.Helper()
		body := operation(path, method)["requestBody"].(map[string]any)
		return body["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	}
	for _, route := range []struct{ path, method string }{
		{"/api/v1/servers/{id}/forwards/preview", "post"}, {"/api/v1/servers/{id}/forwards", "post"}, {"/api/v1/forwards/{id}/preview", "post"}, {"/api/v1/forwards/{id}", "put"},
	} {
		field, _ := request(route.path, route.method)["failover"].(map[string]any)
		properties, _ := field["properties"].(map[string]any)
		if properties["backup_host"] == nil || properties["backup_port"] == nil || properties["active"] != nil || field["additionalProperties"] != false || field["description"] == "" {
			t.Fatalf("%s %s: %+v", route.method, route.path, field)
		}
	}
	if request("/api/v1/forwards/{id}", "delete")["failover"] != nil {
		t.Fatal("a delete describes a backup target")
	}
	state := response("/api/v1/forwards/{id}/failover", "get", "200")
	for _, field := range []string{"configured", "active", "active_since", "active_reason", "targets", "last_switch", "switches_last_hour", "suspended_by_cap", "paused", "manual_hold", "automatic", "limits", "agent_online"} {
		if state[field] == nil {
			t.Fatal("failover state does not describe", field)
		}
	}
	if paused := response("/api/v1/forwards/{id}/failover/pause", "post", "200"); paused["paused"] == nil {
		t.Fatal("pause does not return the state")
	}
	if switched := response("/api/v1/forwards/{id}/failover/switch", "post", "202"); switched["operation"] == nil || switched["to"] == nil || switched["cause"] == nil {
		t.Fatalf("switch: %+v", switched)
	}
	if in := request("/api/v1/forwards/{id}/failover/switch", "post"); in["target"] == nil || in["operation_id"] == nil {
		t.Fatalf("switch request: %+v", in)
	}
	if got := operation("/api/v1/forwards/{id}/failover/switch", "post"); got["x-required-role"] != "admin" || got["x-required-scope"] != "write" {
		t.Fatalf("switch access: %v %v", got["x-required-role"], got["x-required-scope"])
	}
	if got := operation("/api/v1/forwards/{id}/failover", "get"); got["x-required-role"] != "admin" || got["x-required-scope"] != "read" {
		t.Fatalf("state access: %v %v", got["x-required-role"], got["x-required-scope"])
	}
	out, _ := keyRequest(t, c, "GET", "/api/v1/agent/capabilities", key, nil, nil, 200)
	found := false
	for _, raw := range out["workflows"].([]any) {
		flow := raw.(map[string]any)
		if flow["id"] != "forward_failover" {
			continue
		}
		found = true
		text := flow["completion"].(string) + flow["recovery"].(string)
		for _, constant := range []string{
			fmt.Sprintf("%d 分钟", int(failover.SwitchBackDwell.Minutes())), fmt.Sprintf("间隔 %d 分钟", int(failover.MinSwitchInterval.Minutes())),
			fmt.Sprintf("最多自动切换 %d 次", failover.MaxSwitchesPerHour), fmt.Sprintf("连续 %d 次", reachability.FailureThreshold),
		} {
			if !strings.Contains(text, constant) {
				t.Fatalf("the workflow does not state %q", constant)
			}
		}
	}
	if !found {
		t.Fatal("no failover workflow")
	}
}

// A desired state naming a standby is only handed to an agent which declares
// it understands one: an older agent would reject the content hash. Without
// a standby the same agent is served as before.
func TestForwardFailoverDesiredStateGate(t *testing.T) {
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	prepare := func(name string, standby *agentproto.ForwardStandby) (string, []byte) {
		t.Helper()
		srv := c.do("POST", "/api/v1/servers", map[string]any{"name": name}, 201)
		id := int64(srv["id"].(float64))
		token := c.do("POST", fmt.Sprintf("/api/v1/servers/%d/enroll-token", id), nil, 200)
		agent := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)["agent_token"].(string)
		ds := &agentproto.DesiredState{ServerID: id, NetworkBindingVersion: 1, NetworkForwardVersion: 1, Forwards: []agentproto.ForwardSpec{{ForwardID: 1, Revision: 1, Standby: standby,
			Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24443, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32}}}}
		ds.Hash = agentproto.ContentHash(ds)
		payload, err := json.Marshal(ds)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.api.Store.CreateDesiredState(ctx, id, payload, ds.Hash); err != nil {
			t.Fatal(err)
		}
		return agent, payload
	}
	older := map[string]string{"X-Ctlvps-Network-Binding-Version": "1", "X-Ctlvps-Network-Forward-Version": "1"}
	current := map[string]string{"X-Ctlvps-Network-Binding-Version": "1", "X-Ctlvps-Network-Forward-Version": "1", "X-Ctlvps-Forward-Failover-Version": "1"}

	agent, payload := prepare("with-standby", &agentproto.ForwardStandby{Host: "203.0.113.20", Port: 8443})
	for _, headers := range []map[string]string{older, {"X-Ctlvps-Network-Binding-Version": "1", "X-Ctlvps-Network-Forward-Version": "1", "X-Ctlvps-Forward-Failover-Version": "2"}} {
		refused, _ := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, headers, 409)
		if e, _ := refused["error"].(map[string]any); e["code"] != "agent_upgrade_required" || !strings.Contains(e["message"].(string), "备用目标") {
			t.Fatalf("refusal: %+v", refused)
		}
	}
	if _, raw := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, current, 200); !bytes.Equal(raw, payload) {
		t.Fatal("a capable agent did not receive the stored state")
	}
	// Another server of the same controller, without a standby: the older
	// agent there is not affected.
	agent, payload = prepare("without-standby", nil)
	if _, raw := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, older, 200); !bytes.Equal(raw, payload) || bytes.Contains(raw, []byte("standby")) {
		t.Fatal("an agent without the capability lost an unrelated state")
	}
}
