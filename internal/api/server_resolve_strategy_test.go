package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

// Bearer-only coverage of the server-level resolve strategy: scopes,
// roles, validation, state verification and the old-agent recovery path.
func TestServerResolveStrategyBearer(t *testing.T) {
	c := setupAPIKeyTest(t)
	member := c.do("POST", "/api/v1/users", map[string]any{"username": "member", "password": "test-password"}, 201)
	other, _ := issueTestMemberSession(t, c, int64(member["id"].(float64)), "read", "write")
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	code := func(v map[string]any) any { return v["error"].(map[string]any)["code"] }
	create := func(name string) string {
		t.Helper()
		v, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, map[string]any{"name": name}, nil, 201)
		if v["resolve_strategy"] != "prefer_ipv4" || v["ipv4_only"] != false {
			t.Fatal("default preference")
		}
		return fmt.Sprintf("/api/v1/servers/%.0f", v["id"])
	}
	enroll := func(path string) string {
		t.Helper()
		token := c.do("POST", path+"/enroll-token", nil, 200)
		return c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)["agent_token"].(string)
	}
	revision := func(path string) float64 {
		t.Helper()
		v, _ := keyRequest(t, c, "GET", path, read, nil, nil, 200)
		return v["desired"].(map[string]any)["revision"].(float64)
	}
	current := map[string]string{networkconfig.ResolveStrategyHeader: fmt.Sprint(networkconfig.ResolveStrategyVersion)}

	// A server whose agent has not reported yet accepts the setting; the
	// desired-state fetch enforces the capability afterwards.
	path := create("prefer-a")
	fields := map[string]any{"name": "prefer-a", "resolve_strategy": "prefer_ipv6"}
	for _, key := range []string{read, other} {
		keyRequest(t, c, "PUT", path, key, fields, nil, 403)
	}
	fields["resolve_strategy"] = "ipv6"
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 400); code(v) != "resolve_strategy_invalid" {
		t.Fatal("unknown value accepted")
	}
	fields["resolve_strategy"], fields["ipv4_only"] = "prefer_ipv6", true
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 400); code(v) != "resolve_strategy_conflict" {
		t.Fatal("contradicting fields accepted")
	}
	if v, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, map[string]any{"name": "conflict", "ipv4_only": true, "resolve_strategy": "ipv6_only"}, nil, 400); code(v) != "resolve_strategy_conflict" {
		t.Fatal("contradicting create accepted")
	}
	// Either spelling of the restriction is accepted and mirrored.
	for _, body := range []map[string]any{{"name": "restricted-a", "resolve_strategy": "ipv4_only"}, {"name": "restricted-b", "ipv4_only": true}, {"name": "restricted-c", "ipv4_only": true, "resolve_strategy": "ipv4_only"}} {
		if v, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, body, nil, 201); v["resolve_strategy"] != "ipv4_only" || v["ipv4_only"] != true {
			t.Fatal("restriction not mirrored", body)
		}
	}
	delete(fields, "ipv4_only")
	c.agent = enroll(path)
	before := revision(path)
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 200); v["resolve_strategy"] != "prefer_ipv6" {
		t.Fatal("preference not saved")
	}
	if revision(path) <= before {
		t.Fatal("saving the preference did not publish a new revision")
	}
	// Idempotent retry, and an older client which omits the field.
	keyRequest(t, c, "PUT", path, write, fields, nil, 200)
	delete(fields, "resolve_strategy")
	keyRequest(t, c, "PUT", path, write, fields, nil, 200)
	published := revision(path)
	saved, _ := keyRequest(t, c, "GET", path, read, nil, nil, 200)
	if saved["resolve_strategy"] != "prefer_ipv6" || saved["ipv4_only"] != false || saved["desired"].(map[string]any)["in_sync"] != false {
		t.Fatal("stored preference changed or reported as applied before the agent confirmed")
	}

	// An agent without the capability cannot fetch (and silently misapply).
	if v, _ := keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, nil, 409); code(v) != "agent_upgrade_required" {
		t.Fatal("old agent received the preference")
	}
	state, _ := keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, current, 200)
	if state["resolve_strategy"] != "prefer_ipv6" || state["ipv4_only"] != false || state["revision"] != published {
		t.Fatal("desired state does not carry the preference")
	}
	c.do("POST", agentproto.PathApplyReport, agentproto.ApplyReport{Revision: int64(published), Hash: state["hash"].(string), Status: "applied"}, 204)
	saved, _ = keyRequest(t, c, "GET", path, read, nil, nil, 200)
	if saved["desired"].(map[string]any)["in_sync"] != true {
		t.Fatal("applied receipt not visible for verification")
	}

	// ipv6_only travels the same way.
	fields["resolve_strategy"] = "ipv6_only"
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 200); v["resolve_strategy"] != "ipv6_only" || v["ipv4_only"] != false {
		t.Fatal("ipv6_only not saved")
	}
	keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, nil, 409)
	if state, _ = keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, current, 200); state["resolve_strategy"] != "ipv6_only" {
		t.Fatal("desired state does not carry ipv6_only")
	}

	// A client which only knows the boolean still switches the restriction on
	// and off; the default and the restriction are absent on the wire, so any
	// agent can fetch them.
	delete(fields, "resolve_strategy")
	fields["ipv4_only"] = true
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 200); v["resolve_strategy"] != "ipv4_only" || v["ipv4_only"] != true {
		t.Fatal("legacy flag did not set the restriction")
	}
	if state, _ = keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, nil, 200); state["ipv4_only"] != true {
		t.Fatal("restriction not published")
	}
	if _, present := state["resolve_strategy"]; present {
		t.Fatal("restriction changed the wire payload")
	}
	fields["ipv4_only"] = false
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 200); v["resolve_strategy"] != "prefer_ipv4" || v["ipv4_only"] != false {
		t.Fatal("legacy flag did not clear the restriction")
	}
	delete(fields, "ipv4_only")
	state, _ = keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, nil, 200)
	if _, present := state["resolve_strategy"]; present {
		t.Fatal("default strategy changed the wire payload")
	}

	// A reporting agent which lacks the capability is refused up front and
	// nothing is saved; after its upgrade the same request succeeds.
	second := create("prefer-b")
	c.agent = enroll(second)
	hb := agentproto.Heartbeat{TS: time.Now().UTC(), Epoch: "boot", Diagnostics: agentproto.Diagnostics{SecurityVersion: 1}}
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	fields = map[string]any{"name": "prefer-b", "resolve_strategy": "prefer_ipv6"}
	if v, _ := keyRequest(t, c, "PUT", second, write, fields, nil, 409); code(v) != "agent_upgrade_required" {
		t.Fatal("old reporting agent accepted")
	}
	if v, _ := keyRequest(t, c, "GET", second, read, nil, nil, 200); v["resolve_strategy"] != "prefer_ipv4" {
		t.Fatal("rejected preference was saved")
	}
	hb.TS, hb.Diagnostics.ResolveStrategyVersion = hb.TS.Add(time.Second), networkconfig.ResolveStrategyVersion
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	keyRequest(t, c, "PUT", second, write, fields, nil, 200)
	if v, _ := keyRequest(t, c, "GET", path, read, nil, nil, 200); v["resolve_strategy"] != "prefer_ipv4" {
		t.Fatal("preference leaked to another server")
	}
}

// Bearer-only coverage of the per-node override: scopes, roles, validation,
// publication, the server restriction and the old-agent recovery path.
func TestNodeResolveStrategyBearer(t *testing.T) {
	c := setupAPIKeyTest(t)
	member := c.do("POST", "/api/v1/users", map[string]any{"username": "member", "password": "test-password"}, 201)
	other, _ := issueTestMemberSession(t, c, int64(member["id"].(float64)), "read", "write")
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	code := func(v map[string]any) any { return v["error"].(map[string]any)["code"] }
	ctx := context.Background()
	sv, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, map[string]any{"name": "override", "public_host": "203.0.113.20"}, nil, 201)
	serverID := int64(sv["id"].(float64))
	serverPath := fmt.Sprintf("/api/v1/servers/%d", serverID)
	add := func(n domain.Node) string {
		t.Helper()
		n.Server, n.Enabled = "203.0.113.20", true
		if err := c.api.Store.CreateNode(ctx, &n); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/v1/nodes/%d", n.ID)
	}
	ss := json.RawMessage(`{"method":"aes-128-gcm","password":"override-fixture"}`)
	node := add(domain.Node{Name: "deployed", Protocol: "ss", Source: domain.NodeDeployed, ServerID: &serverID, Core: domain.CoreSingBox, Port: 21001, ListenPort: 21001, Params: ss, ServerParams: ss})
	snell := add(domain.Node{Name: "snell", Protocol: "snell", Source: domain.NodeDeployed, ServerID: &serverID, Core: domain.CoreSnell, Port: 21002, ListenPort: 21002, Params: json.RawMessage(`{"psk":"override-fixture","version":5}`), ServerParams: json.RawMessage(`{"psk":"override-fixture","version":5}`)})
	manual := add(domain.Node{Name: "manual", Protocol: "ss", Source: domain.NodeManual, Port: 443})
	set := func(path, key, strategy string, status int) map[string]any {
		t.Helper()
		v, _ := keyRequest(t, c, "PUT", path+"/resolve-strategy", key, map[string]any{"resolve_strategy": strategy}, nil, status)
		return v
	}
	revision := func() float64 {
		t.Helper()
		v, _ := keyRequest(t, c, "GET", serverPath, read, nil, nil, 200)
		return v["desired"].(map[string]any)["revision"].(float64)
	}
	wire := func(headers map[string]string) (map[string]any, any) {
		t.Helper()
		state, _ := keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, headers, 200)
		for _, raw := range state["nodes"].([]any) {
			if n := raw.(map[string]any); n["name"] == "deployed" {
				return state, n["resolve_strategy"]
			}
		}
		t.Fatal("node not published")
		return nil, nil
	}
	current := map[string]string{networkconfig.ResolveStrategyHeader: fmt.Sprint(networkconfig.ResolveStrategyVersion)}
	token := c.do("POST", serverPath+"/enroll-token", nil, 200)
	c.agent = c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)["agent_token"].(string)

	if v, _ := keyRequest(t, c, "GET", node, read, nil, nil, 200); v["effective_resolve_strategy"] != "prefer_ipv4" || v["resolve_strategy"] != nil {
		t.Fatal("a new node must inherit the server default")
	}
	for _, key := range []string{read, other} {
		set(node, key, "ipv6_only", 403)
	}
	if code(set(node, write, "ipv6", 400)) != "resolve_strategy_invalid" {
		t.Fatal("unknown value accepted")
	}
	if code(set(manual, write, "ipv6_only", 400)) != "resolve_strategy_unsupported" || code(set(snell, write, "prefer_ipv6", 400)) != "resolve_strategy_unsupported" {
		t.Fatal("override accepted where no core can apply it")
	}
	set(node+"0000", write, "", 404)

	before := revision()
	if v := set(node, write, "ipv6_only", 200); v["resolve_strategy"] != "ipv6_only" || v["effective_resolve_strategy"] != "ipv6_only" {
		t.Fatal("override not saved")
	}
	published := revision()
	if published <= before {
		t.Fatal("saving the override did not publish a new revision")
	}
	// Idempotent retry publishes nothing new.
	set(node, write, "ipv6_only", 200)
	if revision() != published {
		t.Fatal("idempotent retry published a new revision")
	}
	// An agent without the capability cannot fetch (and silently ignore it).
	if v, _ := keyRequest(t, c, "GET", agentproto.PathDesired, c.agent, nil, nil, 409); code(v) != "agent_upgrade_required" {
		t.Fatal("old agent received a node override")
	}
	state, got := wire(current)
	if got != "ipv6_only" || state["revision"] != published {
		t.Fatal("desired state does not carry the override")
	}
	if _, present := state["resolve_strategy"]; present {
		t.Fatal("a node override changed the server field")
	}
	if v, _ := keyRequest(t, c, "GET", serverPath, read, nil, nil, 200); v["desired"].(map[string]any)["in_sync"] != false {
		t.Fatal("reported as applied before the agent confirmed")
	}
	c.do("POST", agentproto.PathApplyReport, agentproto.ApplyReport{Revision: int64(published), Hash: state["hash"].(string), Status: "applied"}, 204)
	if v, _ := keyRequest(t, c, "GET", serverPath, read, nil, nil, 200); v["desired"].(map[string]any)["in_sync"] != true {
		t.Fatal("applied receipt not visible for verification")
	}
	// Snell can only turn IPv6 off; the view never claims more.
	if v := set(snell, write, "ipv4_only", 200); v["effective_resolve_strategy"] != "ipv4_only" {
		t.Fatal("snell restriction not reported")
	}
	if v := set(snell, write, "", 200); v["effective_resolve_strategy"] != nil {
		t.Fatal("snell reported a strategy it cannot follow")
	}

	// The server restriction overrides every node, refuses new overrides and
	// keeps the stored one for when it is lifted.
	keyRequest(t, c, "PUT", serverPath, write, map[string]any{"name": "override", "public_host": "203.0.113.20", "resolve_strategy": "ipv4_only"}, nil, 200)
	if v, _ := keyRequest(t, c, "GET", node, read, nil, nil, 200); v["resolve_strategy"] != "ipv6_only" || v["effective_resolve_strategy"] != "ipv4_only" {
		t.Fatal("restriction did not override the node")
	}
	if _, got = wire(nil); got != nil {
		t.Fatal("a dormant override was published to a restricted server")
	}
	if code(set(node, write, "prefer_ipv6", 409)) != "resolve_strategy_restricted" {
		t.Fatal("override accepted under the restriction")
	}
	keyRequest(t, c, "PUT", serverPath, write, map[string]any{"name": "override", "public_host": "203.0.113.20", "resolve_strategy": "prefer_ipv6"}, nil, 200)
	if state, got = wire(current); got != "ipv6_only" || state["resolve_strategy"] != "prefer_ipv6" {
		t.Fatal("lifting the restriction lost the override")
	}
	// Clearing inherits the server again.
	if v := set(node, write, "", 200); v["resolve_strategy"] != nil || v["effective_resolve_strategy"] != "prefer_ipv6" {
		t.Fatal("override not cleared")
	}

	// A reporting agent which lacks the capability is refused up front and
	// nothing is saved; after its upgrade the same request succeeds.
	keyRequest(t, c, "PUT", serverPath, write, map[string]any{"name": "override", "public_host": "203.0.113.20", "resolve_strategy": "prefer_ipv4"}, nil, 200)
	hb := agentproto.Heartbeat{TS: time.Now().UTC(), Epoch: "boot", Diagnostics: agentproto.Diagnostics{SecurityVersion: 1}}
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	if code(set(node, write, "prefer_ipv6", 409)) != "agent_upgrade_required" {
		t.Fatal("old reporting agent accepted")
	}
	if stored, err := c.api.Store.GetNode(ctx, mustNodeID(t, node)); err != nil || stored.ResolveStrategy != "" {
		t.Fatal("rejected override was saved", err)
	}
	hb.TS, hb.Diagnostics.ResolveStrategyVersion = hb.TS.Add(time.Second), networkconfig.ResolveStrategyVersion
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	set(node, write, "prefer_ipv6", 200)
}

func mustNodeID(t *testing.T, path string) int64 {
	t.Helper()
	var id int64
	if _, err := fmt.Sscanf(path, "/api/v1/nodes/%d", &id); err != nil {
		t.Fatal(err)
	}
	return id
}
