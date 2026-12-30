package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/provision"
	"ctlvps/internal/store"
)

type impactFixture struct {
	t                       *testing.T
	c                       *client
	sid                     int64
	path, write, read, user string
	nodes                   map[string]int64
	forwards                map[string]int64
}

// Three sing-box nodes, one Snell and one mieru node, one forward in the
// shared sing-box process and one the kernel carries.
func newImpactFixture(t *testing.T) *impactFixture {
	t.Helper()
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	f := &impactFixture{t: t, c: c, nodes: map[string]int64{}, forwards: map[string]int64{}}
	f.write, _ = issueTestAPIKey(t, c, 1, "read", "write")
	f.read, _ = issueTestAPIKey(t, c, 1, "read")
	member := c.do("POST", "/api/v1/users", map[string]any{"username": "member", "password": "test-password"}, 201)
	f.user, _ = issueTestMemberSession(t, c, int64(member["id"].(float64)))
	server := c.do("POST", "/api/v1/servers", map[string]any{"name": "impact", "public_host": "fixture.example.test"}, 201)
	f.sid = int64(server["id"].(float64))
	f.path = fmt.Sprintf("/api/v1/servers/%d", f.sid)
	et := c.do("POST", f.path+"/enroll-token", nil, 200)
	en := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: et["token"].(string)}, 200)
	cookie := c.cookie
	c.agent, c.cookie = en["agent_token"].(string), nil
	hb := kernelHeartbeat(true, true, "")
	hb.Diagnostics.ResolveStrategyVersion, hb.Diagnostics.MitaVersion = networkconfig.ResolveStrategyVersion, 1
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	c.agent, c.cookie = "", cookie

	sv, err := c.api.Store.GetServer(ctx, f.sid)
	if err != nil {
		t.Fatal(err)
	}
	for i, spec := range []struct{ name, protocol string }{{"box-a", "ss"}, {"box-b", "vless"}, {"box-c", "ss"}, {"snell", "snell"}, {"mieru", "mieru"}} {
		n, err := provision.NewNode(sv, "", provision.Options{Protocol: spec.protocol, Port: 21001 + i})
		if err != nil {
			t.Fatal(spec.name, err)
		}
		n.Name = spec.name
		if err := c.api.Store.CreateNode(ctx, &n); err != nil {
			t.Fatal(err)
		}
		f.nodes[spec.name] = n.ID
	}
	cfg := networkconfig.Forward{ListenMode: "all", Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 2}
	for i, engine := range []string{"singbox", "nftables"} {
		cfg.ListenPort = 25401 + i
		op, err := c.api.Store.RequestPortForward(ctx, store.PortForwardRequest{ID: strings.Repeat(fmt.Sprint(i+1), 32), Action: "create", ServerID: f.sid, Name: "fwd-" + engine, Enabled: true, Config: &cfg, Engine: engine}, domain.AuditEvent{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.api.Store.GetPortForward(ctx, op.ResourceID)
		if err != nil || got.EffectiveEngine != engine {
			t.Fatalf("forward engine %s: %+v %v", engine, got, err)
		}
		f.forwards[engine] = op.ResourceID
	}
	if _, _, err := c.api.Desired.Publish(ctx, f.sid); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *impactFixture) serverBody(extra map[string]any) map[string]any {
	body := map[string]any{"name": "impact", "public_host": "fixture.example.test"}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

type impactResult struct {
	changed  bool
	impact   map[string]any
	nodes    map[int64]string
	forwards map[int64]string
}

func (f *impactFixture) preview(path string, body map[string]any) impactResult {
	f.t.Helper()
	v, _ := keyRequest(f.t, f.c, "POST", path, f.read, body, nil, 200)
	out := impactResult{changed: v["changed"].(bool), impact: v["impact"].(map[string]any), nodes: map[int64]string{}, forwards: map[int64]string{}}
	for _, item := range out.impact["nodes"].([]any) {
		n := item.(map[string]any)
		if n["name"] == "" {
			f.t.Fatal("impact node without a name")
		}
		out.nodes[int64(n["node_id"].(float64))] = n["effect"].(string)
	}
	for _, item := range out.impact["forwards"].([]any) {
		fw := item.(map[string]any)
		if fw["name"] == "" {
			f.t.Fatal("impact forward without a name")
		}
		out.forwards[int64(fw["forward_id"].(float64))] = fw["effect"].(string)
	}
	return out
}

func (f *impactFixture) revision() float64 {
	f.t.Helper()
	v, _ := keyRequest(f.t, f.c, "GET", f.path, f.read, nil, nil, 200)
	return v["desired"].(map[string]any)["revision"].(float64)
}

func TestServerSettingImpactPreview(t *testing.T) {
	f := newImpactFixture(t)
	before := f.revision()
	draft := f.serverBody(map[string]any{"resolve_strategy": "prefer_ipv6"})

	// Bearer only: a member is refused, a read-only key may preview but not save.
	keyRequest(t, f.c, "POST", f.path+"/preview", f.user, draft, nil, 403)
	keyRequest(t, f.c, "PUT", f.path, f.read, draft, nil, 403)
	keyRequest(t, f.c, "POST", f.path+"/preview", f.write, draft, nil, 200)
	keyRequest(t, f.c, "POST", "/api/v1/servers/999999/preview", f.read, draft, nil, 404)
	if v, _ := keyRequest(t, f.c, "POST", f.path+"/preview", f.read, f.serverBody(map[string]any{"resolve_strategy": "ipv6"}), nil, 400); v["error"].(map[string]any)["code"] != "resolve_strategy_invalid" {
		t.Fatal("preview accepted a value the save refuses")
	}

	// (a) The server strategy feeds the shared sing-box process and the mieru
	// service. Snell cannot express a preference and the kernel forward is
	// not part of any process.
	got := f.preview(f.path+"/preview", draft)
	if !got.changed || got.impact["runtime_change"] != true || got.impact["restart_scope"] != "server_singbox" {
		t.Fatalf("strategy change: %+v", got.impact)
	}
	want := map[int64]string{f.nodes["box-a"]: "restart", f.nodes["box-b"]: "restart", f.nodes["box-c"]: "restart", f.nodes["mieru"]: "restart"}
	if fmt.Sprint(got.nodes) != fmt.Sprint(want) {
		t.Fatalf("nodes = %v, want %v", got.nodes, want)
	}
	if len(got.forwards) != 1 || got.forwards[f.forwards["singbox"]] != "restart" {
		t.Fatalf("forwards = %v", got.forwards)
	}
	if got.impact["restart_count"] != float64(5) || got.impact["other_restart_nodes"] != float64(4) || got.impact["other_restart_forwards"] != float64(1) {
		t.Fatalf("counts: %+v", got.impact)
	}
	if f.revision() != before {
		t.Fatal("preview published a revision")
	}
	if v, _ := keyRequest(t, f.c, "GET", f.path, f.read, nil, nil, 200); v["resolve_strategy"] != "prefer_ipv4" {
		t.Fatal("preview saved the draft")
	}

	// (d) Resubmitting what is stored, or changing what no agent reads.
	for _, body := range []map[string]any{f.serverBody(nil), f.serverBody(map[string]any{"notes": "renewal in March", "quota_bytes": 1 << 30, "region": "jp"})} {
		if got := f.preview(f.path+"/preview", body); got.changed || got.impact["runtime_change"] != false || len(got.nodes)+len(got.forwards) != 0 || got.impact["restart_scope"] != "" || got.impact["restart_count"] != float64(0) {
			t.Fatalf("no-op edit reported an impact: %+v", got.impact)
		}
	}
	// A rename reaches the agent as a new revision and restarts nothing.
	renamed := f.serverBody(nil)
	renamed["name"] = "impact-renamed"
	if got := f.preview(f.path+"/preview", renamed); !got.changed || got.impact["runtime_change"] != false || len(got.nodes)+len(got.forwards) != 0 {
		t.Fatalf("rename: changed=%v %+v", got.changed, got.impact)
	}

	// Disabling stops everything, the kernel forward included; nothing is
	// reported as a restart.
	got = f.preview(f.path+"/preview", f.serverBody(map[string]any{"enabled": false}))
	if len(got.nodes) != 5 || len(got.forwards) != 2 || got.impact["restart_count"] != float64(0) || got.impact["restart_scope"] != "" || got.impact["server_enabled"] != false {
		t.Fatalf("disable: %+v", got.impact)
	}
	for id, effect := range got.nodes {
		if effect != "disable" {
			t.Fatalf("node %d effect %s", id, effect)
		}
	}

	// Saving without a preview keeps working, and the saved state is a no-op
	// to preview again.
	keyRequest(t, f.c, "PUT", f.path, f.write, draft, nil, 200)
	if f.revision() <= before {
		t.Fatal("save did not publish")
	}
	if got := f.preview(f.path+"/preview", draft); got.changed || len(got.nodes) != 0 {
		t.Fatalf("saved draft still reports an impact: %+v", got.impact)
	}

	// (e) A disabled server runs nothing, so a strategy change interrupts
	// nothing although the agent receives a new revision.
	disabled := f.serverBody(map[string]any{"resolve_strategy": "prefer_ipv6", "enabled": false})
	keyRequest(t, f.c, "PUT", f.path, f.write, disabled, nil, 200)
	disabled["resolve_strategy"] = "ipv6_only"
	if got := f.preview(f.path+"/preview", disabled); !got.changed || got.impact["runtime_change"] != false || len(got.nodes)+len(got.forwards) != 0 || got.impact["server_enabled"] != false {
		t.Fatalf("disabled server: changed=%v %+v", got.changed, got.impact)
	}
	// Enabling it again resumes; that interrupts nobody.
	disabled["enabled"] = true
	got = f.preview(f.path+"/preview", disabled)
	if len(got.nodes) != 5 || len(got.forwards) != 2 || got.impact["restart_count"] != float64(0) || got.nodes[f.nodes["snell"]] != "resume" {
		t.Fatalf("enable: %+v", got.impact)
	}
}

func TestNodeResolveStrategyImpactPreview(t *testing.T) {
	f := newImpactFixture(t)
	before := f.revision()
	path := func(name string) string {
		return fmt.Sprintf("/api/v1/nodes/%d/resolve-strategy/preview", f.nodes[name])
	}
	draft := map[string]any{"resolve_strategy": "prefer_ipv6"}
	keyRequest(t, f.c, "POST", path("box-a"), f.user, draft, nil, 403)
	keyRequest(t, f.c, "POST", path("box-a"), f.write, draft, nil, 200)
	keyRequest(t, f.c, "POST", "/api/v1/nodes/999999/resolve-strategy/preview", f.read, draft, nil, 404)
	if v, _ := keyRequest(t, f.c, "POST", path("snell"), f.read, draft, nil, 400); v["error"].(map[string]any)["code"] != "resolve_strategy_unsupported" {
		t.Fatal("preview accepted an override the save refuses")
	}

	// (b) One sing-box node's override reloads the process it shares.
	got := f.preview(path("box-a"), draft)
	want := map[int64]string{f.nodes["box-a"]: "strategy", f.nodes["box-b"]: "restart", f.nodes["box-c"]: "restart"}
	if !got.changed || got.impact["restart_scope"] != "server_singbox" || fmt.Sprint(got.nodes) != fmt.Sprint(want) {
		t.Fatalf("sing-box override: %v %+v", got.nodes, got.impact)
	}
	if len(got.forwards) != 1 || got.forwards[f.forwards["singbox"]] != "restart" {
		t.Fatalf("forwards = %v", got.forwards)
	}
	if got.impact["restart_count"] != float64(4) || got.impact["other_restart_nodes"] != float64(2) || got.impact["other_restart_forwards"] != float64(1) {
		t.Fatalf("counts: %+v", got.impact)
	}

	// (c) A node with its own service restarts alone.
	got = f.preview(path("mieru"), draft)
	if !got.changed || got.impact["restart_scope"] != "" || len(got.forwards) != 0 || fmt.Sprint(got.nodes) != fmt.Sprint(map[int64]string{f.nodes["mieru"]: "strategy"}) {
		t.Fatalf("mieru override: %v %+v", got.nodes, got.impact)
	}
	if got.impact["restart_count"] != float64(1) || got.impact["other_restart_nodes"] != float64(0) || got.impact["other_restart_forwards"] != float64(0) {
		t.Fatalf("counts: %+v", got.impact)
	}
	got = f.preview(path("snell"), map[string]any{"resolve_strategy": "ipv4_only"})
	if fmt.Sprint(got.nodes) != fmt.Sprint(map[int64]string{f.nodes["snell"]: "strategy"}) || len(got.forwards) != 0 || got.impact["other_restart_nodes"] != float64(0) {
		t.Fatalf("snell override: %v %+v", got.nodes, got.impact)
	}

	// (d) Inheriting what is inherited changes nothing; an override equal to
	// the inherited value is a new revision that renders the same.
	if got := f.preview(path("box-a"), map[string]any{"resolve_strategy": ""}); got.changed || got.impact["runtime_change"] != false || len(got.nodes) != 0 {
		t.Fatalf("no-op override: %+v", got.impact)
	}
	for _, name := range []string{"box-a", "snell", "mieru"} {
		if got := f.preview(path(name), map[string]any{"resolve_strategy": "prefer_ipv4"}); !got.changed || got.impact["runtime_change"] != false || len(got.nodes)+len(got.forwards) != 0 {
			t.Fatalf("%s explicit default: changed=%v %+v", name, got.changed, got.impact)
		}
	}
	if f.revision() != before {
		t.Fatal("preview published a revision")
	}

	// Saving without a preview keeps working.
	keyRequest(t, f.c, "PUT", fmt.Sprintf("/api/v1/nodes/%d/resolve-strategy", f.nodes["box-a"]), f.write, draft, nil, 200)
	if got := f.preview(path("box-a"), draft); got.changed || len(got.nodes) != 0 {
		t.Fatalf("saved override still reports an impact: %+v", got.impact)
	}

	// (e) Nothing runs on a disabled server.
	keyRequest(t, f.c, "PUT", f.path, f.write, f.serverBody(map[string]any{"enabled": false}), nil, 200)
	if got := f.preview(path("box-b"), draft); got.impact["runtime_change"] != false || len(got.nodes)+len(got.forwards) != 0 || got.impact["server_enabled"] != false {
		t.Fatalf("disabled server: %+v", got.impact)
	}
	// The restriction refuses an override in the preview as it does on save.
	keyRequest(t, f.c, "PUT", f.path, f.write, f.serverBody(map[string]any{"resolve_strategy": "ipv4_only"}), nil, 200)
	if v, _ := keyRequest(t, f.c, "POST", path("box-b"), f.read, draft, nil, 409); v["error"].(map[string]any)["code"] != "resolve_strategy_restricted" {
		t.Fatal("restricted server accepted an override preview")
	}
}
