package api

import (
	"fmt"
	"testing"
)

// The server maintenance status names the agent capabilities the current
// configuration depends on, so an operator can tell which setting keeps an
// older agent from being installed.
func TestServerMaintenanceListsRequiredCapabilities(t *testing.T) {
	c := setupAPIKeyTest(t)
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	sv, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, map[string]any{"name": "caps", "public_host": "203.0.113.30"}, nil, 201)
	path := fmt.Sprintf("/api/v1/servers/%d", int64(sv["id"].(float64)))
	names := func() map[string]map[string]any {
		t.Helper()
		v, _ := keyRequest(t, c, "GET", path+"/maintenance", read, nil, nil, 200)
		list, ok := v["required_capabilities"].([]any)
		if !ok {
			t.Fatalf("required_capabilities must always be a list: %v", v["required_capabilities"])
		}
		out := map[string]map[string]any{}
		for _, raw := range list {
			item := raw.(map[string]any)
			out[item["name"].(string)] = item
		}
		return out
	}
	if got := names(); got["resolve_strategy"] != nil {
		t.Fatalf("default strategy must not require the capability: %v", got)
	}
	keyRequest(t, c, "PUT", path, write, map[string]any{"name": "caps", "public_host": "203.0.113.30", "resolve_strategy": "prefer_ipv6"}, nil, 200)
	item := names()["resolve_strategy"]
	if item == nil || item["label"] == "" || item["missing"] != false {
		t.Fatalf("prefer_ipv6 must list the capability, not missing for an agent that never reported: %v", item)
	}
	keyRequest(t, c, "PUT", path, write, map[string]any{"name": "caps", "public_host": "203.0.113.30", "resolve_strategy": "prefer_ipv4"}, nil, 200)
	if got := names(); got["resolve_strategy"] != nil {
		t.Fatalf("returning to the default must release the requirement: %v", got)
	}
}
