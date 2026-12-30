package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentcap"
	"ctlvps/internal/agentproto"
	"ctlvps/internal/store"
)

// Wire contract of the desired-state capability gates, spelled out as
// literals on purpose: header names, expected values, status, error code and
// message are observed by agents of every released version and must not move
// when the gates are reorganised.
type capabilityGateCase struct {
	name, header, value, code, message string
	// Each entry alone makes the capability required.
	payloads []func(*agentproto.DesiredState)
	floors   []string
}

func capabilityGateCases() []capabilityGateCase {
	network := func(spec agentproto.NodeNetworkSpec) func(*agentproto.DesiredState) {
		return func(ds *agentproto.DesiredState) {
			ds.Nodes = []agentproto.NodeSpec{{NodeID: 1, Network: &spec}}
		}
	}
	networkFloor := func(column string) string {
		return `INSERT INTO server_network_requirements(server_id,binding_version,` + column + `) VALUES(?,1,1) ON CONFLICT(server_id) DO UPDATE SET ` + column + `=1`
	}
	// In the order the controller evaluates them.
	return []capabilityGateCase{
		{name: "tls_transport", header: "X-Ctlvps-TLS-Transport-Version", value: "1", code: "agent_upgrade_required", message: "当前配置或清理需要支持普通 TLS 传输的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){func(ds *agentproto.DesiredState) { ds.TLSTransportVersion = 1 }},
			floors:   []string{`INSERT INTO server_tls_transport_requirements VALUES(?,1)`}},
		{name: "xray", header: "X-Ctlvps-Xray-Version", value: "1", code: "agent_upgrade_required", message: "当前配置或清理需要支持 XHTTP 的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){func(ds *agentproto.DesiredState) { ds.XrayVersion = 1 }},
			floors:   []string{`INSERT INTO server_xray_requirements VALUES(?,1)`}},
		{name: "mita", header: "X-Ctlvps-Mita-Version", value: "1", code: "mita_version", message: "当前配置或清理需要支持 mita 的 agent",
			payloads: []func(*agentproto.DesiredState){func(ds *agentproto.DesiredState) { ds.MitaVersion = 1 }},
			floors:   []string{`INSERT INTO server_mita_requirements VALUES(?,1)`}},
		{name: "network_binding", header: "X-Ctlvps-Network-Binding-Version", value: "1", code: "agent_upgrade_required", message: "此服务器已启用网络绑定，需要支持该配置版本的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.NetworkBindingVersion = 1 },
				network(agentproto.NodeNetworkSpec{}),
				func(ds *agentproto.DesiredState) { ds.Forwards = []agentproto.ForwardSpec{{ForwardID: 1}} },
				func(ds *agentproto.DesiredState) { ds.NetworkForwardVersion = 1 },
			},
			floors: []string{`INSERT INTO server_network_requirements(server_id,binding_version) VALUES(?,1) ON CONFLICT(server_id) DO NOTHING`, networkFloor("forward_version")}},
		{name: "resolve_strategy", header: "X-Ctlvps-Resolve-Strategy-Version", value: "1", code: "agent_upgrade_required", message: "此服务器或其节点已设置出口解析策略，需要支持该设置的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.ResolveStrategy = "prefer_ipv6" },
				func(ds *agentproto.DesiredState) {
					ds.Nodes = []agentproto.NodeSpec{{NodeID: 1, ResolveStrategy: "ipv6_only"}}
				},
			}},
		{name: "ipv6_ingress", header: "X-Ctlvps-IPv6-Ingress-Version", value: "1", code: "agent_upgrade_required", message: "仅 IPv6 节点需要支持该入口策略的 agent",
			payloads: []func(*agentproto.DesiredState){func(ds *agentproto.DesiredState) { ds.IPv6IngressVersion = 1 }}},
		{name: "network_ingress", header: "X-Ctlvps-Network-Ingress-Version", value: "1", code: "agent_upgrade_required", message: "此服务器已启用入口来源策略，需要支持该配置版本的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){func(ds *agentproto.DesiredState) { ds.NetworkIngressVersion = 1 }}},
		{name: "network_egress", header: "X-Ctlvps-Network-Egress-Version", value: "1", code: "agent_upgrade_required", message: "此服务器已启用中转出口，需要支持该配置版本的 agent；请先升级",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.NetworkEgressVersion = 1 },
				network(agentproto.NodeNetworkSpec{SOCKS5: &agentproto.SOCKS5Egress{}}),
				network(agentproto.NodeNetworkSpec{SS2022: &agentproto.SS2022Egress{}}),
				network(agentproto.NodeNetworkSpec{ProxyNode: &agentproto.ProxyNodeEgress{}}),
				network(agentproto.NodeNetworkSpec{WireGuard: &agentproto.WireGuardEgress{}}),
				network(agentproto.NodeNetworkSpec{SSH: &agentproto.SSHEgress{}}),
			},
			floors: []string{networkFloor("egress_version")}},
		{name: "network_wireguard", header: "X-Ctlvps-Network-WireGuard-Version", value: "1", code: "agent_upgrade_required", message: "WireGuard 中转或清理需要兼容的 agent",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.NetworkWireGuardVersion = 1 },
				network(agentproto.NodeNetworkSpec{WireGuard: &agentproto.WireGuardEgress{}}),
			},
			floors: []string{networkFloor("wireguard_version")}},
		{name: "network_ssh", header: "X-Ctlvps-Network-SSH-Version", value: "1", code: "agent_upgrade_required", message: "此服务器已启用 SSH 中转，需要支持该协议的 agent",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.NetworkSSHVersion = 1 },
				network(agentproto.NodeNetworkSpec{SSH: &agentproto.SSHEgress{}}),
			},
			floors: []string{networkFloor("ssh_version")}},
		{name: "network_forward", header: "X-Ctlvps-Network-Forward-Version", value: "1", code: "agent_upgrade_required", message: "此服务器存在固定转发或清理任务，需要支持该配置版本的 agent",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.NetworkForwardVersion = 1 },
				func(ds *agentproto.DesiredState) { ds.Forwards = []agentproto.ForwardSpec{{ForwardID: 1}} },
			},
			floors: []string{networkFloor("forward_version")}},
		// Any declared UDP session version requires the current one.
		{name: "forward_udp", header: "X-Ctlvps-Forward-UDP-Version", value: "2", code: "agent_upgrade_required", message: "UDP 固定转发需要支持会话管理的新 agent，请先升级",
			payloads: []func(*agentproto.DesiredState){
				func(ds *agentproto.DesiredState) { ds.ForwardUDPVersion = 1 },
				func(ds *agentproto.DesiredState) { ds.ForwardUDPVersion = 2 },
			}},
	}
}

func TestAgentDesiredCapabilityGatesKeepWireContract(t *testing.T) {
	c := setupAPIKeyTest(t)
	// One loopback client issues every probe.
	c.api.agentLimiter = newRateLimiter(1<<20, time.Minute)
	ctx := context.Background()
	cases := capabilityGateCases()
	current := map[string]string{}
	for _, tc := range cases {
		current[tc.header] = tc.value
	}
	if len(current) != 12 {
		t.Fatal("duplicate gate header")
	}
	serial := 0
	// A fresh enrolled server whose newest revision is exactly the given state.
	prepare := func(mutate func(*agentproto.DesiredState), floor string) (string, []byte) {
		t.Helper()
		serial++
		srv := c.do("POST", "/api/v1/servers", map[string]any{"name": fmt.Sprintf("gate-%d", serial)}, 201)
		id := int64(srv["id"].(float64))
		token := c.do("POST", fmt.Sprintf("/api/v1/servers/%d/enroll-token", id), nil, 200)
		agent := c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)["agent_token"].(string)
		if floor != "" {
			if _, err := c.api.Store.DB().Exec(floor, id); err != nil {
				t.Fatal(err)
			}
		}
		ds := &agentproto.DesiredState{ServerID: id}
		if mutate != nil {
			mutate(ds)
		}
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
	refused := func(label, agent string, headers map[string]string, code, message string) {
		t.Helper()
		v, _ := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, headers, 409)
		e, _ := v["error"].(map[string]any)
		if e["code"] != code || e["message"] != message {
			t.Fatalf("%s: refusal changed: %v", label, v)
		}
	}
	without := func(header string) map[string]string {
		out := map[string]string{}
		for k, v := range current {
			if k != header {
				out[k] = v
			}
		}
		return out
	}

	// A state which needs nothing is served to an agent declaring nothing.
	agent, payload := prepare(nil, "")
	if _, raw := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, nil, 200); !bytes.Equal(raw, payload) {
		t.Fatal("plain desired state is not served verbatim")
	}

	for _, tc := range cases {
		check := func(label string, mutate func(*agentproto.DesiredState), floor string) {
			t.Helper()
			agent, payload := prepare(mutate, floor)
			refused(label+" missing", agent, without(tc.header), tc.code, tc.message)
			for _, wrong := range []string{"0", "9", "01", " 1", tc.value + "0"} {
				headers := without(tc.header)
				headers[tc.header] = wrong
				if wrong == " 1" && tc.value == "1" {
					// net/http trims surrounding whitespace before the handler compares.
					continue
				}
				refused(label+" "+wrong, agent, headers, tc.code, tc.message)
			}
			if _, raw := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, current, 200); !bytes.Equal(raw, payload) {
				t.Fatalf("%s: current agent did not receive the stored payload verbatim", label)
			}
		}
		for i, mutate := range tc.payloads {
			check(fmt.Sprintf("%s payload %d", tc.name, i), mutate, "")
		}
		for i, floor := range tc.floors {
			check(fmt.Sprintf("%s floor %d", tc.name, i), nil, floor)
		}
	}

	// Evaluation order: with everything required, each added header reveals
	// the next refusal.
	agent, payload = prepare(func(ds *agentproto.DesiredState) {
		for _, tc := range cases {
			tc.payloads[0](ds)
		}
	}, "")
	headers := map[string]string{}
	for _, tc := range cases {
		refused("order "+tc.name, agent, headers, tc.code, tc.message)
		headers[tc.header] = tc.value
	}
	if _, raw := keyRequest(t, c, "GET", agentproto.PathDesired, agent, nil, headers, 200); !bytes.Equal(raw, payload) {
		t.Fatal("fully capable agent did not receive the payload")
	}

	// The apply receipt keeps its own TLS floor and wording.
	agent, _ = prepare(nil, `INSERT INTO server_tls_transport_requirements VALUES(?,1)`)
	report := agentproto.ApplyReport{Revision: 1, Hash: "x", Status: "applied"}
	v, _ := keyRequest(t, c, "POST", agentproto.PathApplyReport, agent, report, without("X-Ctlvps-TLS-Transport-Version"), 409)
	if e, _ := v["error"].(map[string]any); e["code"] != "agent_upgrade_required" || e["message"] != "当前配置或清理需要支持普通 TLS 传输的 agent 回执" {
		t.Fatalf("apply receipt refusal changed: %v", v)
	}
}

// Save endpoints refuse early, with their own wording, once the enrolled
// agent has reported diagnostics without the capability.
func TestResolveStrategySavePrecheckKeepsWireContract(t *testing.T) {
	c := setupAPIKeyTest(t)
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	srv := c.do("POST", "/api/v1/servers", map[string]any{"name": "precheck"}, 201)
	path := fmt.Sprintf("/api/v1/servers/%.0f", srv["id"])
	token := c.do("POST", path+"/enroll-token", nil, 200)
	c.agent = c.do("POST", agentproto.PathEnroll, agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)["agent_token"].(string)
	fields := map[string]any{"name": "precheck", "resolve_strategy": "prefer_ipv6"}
	refused := func(label string) {
		t.Helper()
		v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 409)
		if e, _ := v["error"].(map[string]any); e["code"] != "agent_upgrade_required" || e["message"] != "该出口解析策略需要支持此设置的 agent；请先升级此服务器的 agent 后重试" {
			t.Fatalf("%s: refusal changed: %v", label, v)
		}
	}
	hb := agentproto.Heartbeat{TS: time.Now().UTC(), Epoch: "boot", Diagnostics: agentproto.Diagnostics{SecurityVersion: 1}}
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	refused("capability absent")
	// Only the exact current version counts.
	hb.TS, hb.Diagnostics.ResolveStrategyVersion = hb.TS.Add(time.Second), 2
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	refused("unknown newer version")
	hb.TS, hb.Diagnostics.ResolveStrategyVersion = hb.TS.Add(time.Second), 1
	c.do("POST", agentproto.PathHeartbeat, hb, 200)
	if v, _ := keyRequest(t, c, "PUT", path, write, fields, nil, 200); v["resolve_strategy"] != "prefer_ipv6" {
		t.Fatal("capable agent refused")
	}
}

// The same requirements which gate delivery can be compared with an agent
// described by its diagnostics or by a release, without fetching anything.
func TestAgentCapabilityGapsFollowDesiredStateAndFloors(t *testing.T) {
	c := setupAPIKeyTest(t)
	ctx := context.Background()
	srv := c.do("POST", "/api/v1/servers", map[string]any{"name": "gaps"}, 201)
	id := int64(srv["id"].(float64))
	list := func(agent agentcap.Supported) (string, string) {
		t.Helper()
		required, lacking, err := c.api.agentCapabilityGaps(ctx, id, agent)
		if err != nil {
			t.Fatal(err)
		}
		var need, lack []string
		for _, r := range required {
			need = append(need, r.Capability.Name)
		}
		for _, l := range lacking {
			if l.Hint == "" || l.Label == "" || l.Code == "" {
				t.Fatalf("lack without wording: %+v", l)
			}
			lack = append(lack, l.Name)
		}
		return strings.Join(need, " "), strings.Join(lack, " ")
	}
	old, ok := agentcap.SupportedByRelease("v0.1.8")
	if !ok {
		t.Fatal("release not ordered")
	}
	// A plain server requires nothing, and asking publishes nothing.
	revision := func() int64 {
		rec, err := c.api.Store.LatestDesiredState(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return rec.Revision
	}
	before := revision()
	if need, lack := list(old); need != "" || lack != "" {
		t.Fatal("requirements of a plain server:", need, lack)
	}
	if revision() != before {
		t.Fatal("reading the gaps published a desired state")
	}
	if _, err := c.api.Store.DB().Exec(`INSERT INTO server_xray_requirements VALUES(?,1)`, id); err != nil {
		t.Fatal(err)
	}
	if need, lack := list(old); need != "xray" || lack != "xray" {
		t.Fatal("floor alone:", need, lack)
	}
	ds := &agentproto.DesiredState{ServerID: id, ResolveStrategy: "prefer_ipv6", Forwards: []agentproto.ForwardSpec{{ForwardID: 1}}}
	ds.Hash = agentproto.ContentHash(ds)
	payload, _ := json.Marshal(ds)
	if _, err := c.api.Store.CreateDesiredState(ctx, id, payload, ds.Hash); err != nil {
		t.Fatal(err)
	}
	const all = "xray network_binding resolve_strategy network_forward"
	if need, lack := list(old); need != all || lack != "xray resolve_strategy" {
		t.Fatal("v0.1.8 agent:", need, "/", lack)
	}
	var reported agentproto.Diagnostics
	if need, lack := list(agentcap.SupportedByDiagnostics(&reported)); need != all || lack != all {
		t.Fatal("silent agent:", need, "/", lack)
	}
	agentcap.FillDiagnostics(&reported, agentcap.Platform{GOOS: "linux", GOARCH: "amd64", Xray: true})
	if need, lack := list(agentcap.SupportedByDiagnostics(&reported)); need != all || lack != "" {
		t.Fatal("current agent:", need, "/", lack)
	}
	if _, _, err := c.api.agentCapabilityGaps(ctx, id+1000, old); err != nil {
		t.Fatal("unknown server is judged as having no requirements:", err)
	}
}
