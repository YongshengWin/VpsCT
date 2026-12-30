package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ctlvps/internal/domain"
	"ctlvps/internal/maintenance"
	"ctlvps/internal/store"
)

// channelMaintenance records which lookup the API asked the root helper for.
type channelMaintenance struct {
	version string
	lookups []string
}

func (f *channelMaintenance) Call(_ context.Context, method, path string, _, out any) error {
	if strings.HasPrefix(path, "/latest") {
		f.lookups = append(f.lookups, path)
		release := maintenance.Release{Version: "v0.2.0", URL: "https://github.com/example/VpsCT/releases/tag/v0.2.0"}
		if path == "/latest?prerelease=1" {
			release = maintenance.Release{Version: "v0.2.1-pre.1", URL: "https://github.com/example/VpsCT/releases/tag/v0.2.1-pre.1", Prerelease: true}
		}
		*(out.(*maintenance.Release)) = release
		return nil
	}
	*(out.(*maintenance.Info)) = maintenance.Info{Available: true, Version: f.version, Build: maintenance.BuildKind(f.version), Jobs: []maintenance.Job{}}
	return nil
}

func channelAudits(t *testing.T, c *client) []domain.AuditEvent {
	t.Helper()
	all, err := c.api.Store.ListAudit(context.Background(), 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.AuditEvent{}
	for _, e := range all {
		if e.Action == "maintenance.prerelease_channel" {
			out = append(out, e)
		}
	}
	return out
}

// The whole flow uses a Bearer key without cookies, Origin or CSRF headers.
func TestPrereleaseChannelBearerFlow(t *testing.T) {
	c := setupAPIKeyTest(t)
	fake := &channelMaintenance{version: "v0.1.10-pre"}
	c.api.Deps.Maintenance = fake
	admin, _ := issueTestAPIKey(t, c, 1, "read", "write")
	readOnly, _ := issueTestAPIKey(t, c, 1, "read")
	created := c.do("POST", "/api/v1/users", map[string]any{"username": "member", "password": "password123", "role": "user"}, 201)
	member, _ := issueTestMemberSession(t, c, int64(created["id"].(float64)))
	const key = domain.SettingMaintenancePrerelease

	// Default: stable only, and the status explains what an upgrade is checked against.
	status, _ := keyRequest(t, c, "GET", "/api/v1/system/maintenance", admin, nil, nil, 200)
	if status["prerelease_channel"] != false || status["build"] != maintenance.BuildPrerelease {
		t.Fatalf("unexpected default status: %v", status)
	}
	if int(status["schema_version"].(float64)) != store.SupportedSchemaVersion() || int(status["supported_schema_version"].(float64)) != store.SupportedSchemaVersion() {
		t.Fatalf("schema versions not reported: %v", status)
	}
	settings, _ := keyRequest(t, c, "GET", "/api/v1/settings", admin, nil, nil, 200)
	if settings[key] != "0" {
		t.Fatalf("channel default = %v", settings[key])
	}
	latest, _ := keyRequest(t, c, "GET", "/api/v1/system/maintenance/latest", admin, nil, nil, 200)
	if latest["version"] != "v0.2.0" || latest["prerelease"] != false || len(fake.lookups) != 1 || fake.lookups[0] != "/latest" {
		t.Fatalf("default lookup left the stable channel: %v %v", latest, fake.lookups)
	}
	// A request parameter is not the setting.
	keyRequest(t, c, "GET", "/api/v1/system/maintenance/latest?prerelease=1", admin, nil, nil, 200)
	if fake.lookups[1] != "/latest" {
		t.Fatalf("query parameter selected the channel: %v", fake.lookups)
	}

	// Only an administrator with write scope may change it.
	keyRequest(t, c, "PUT", "/api/v1/settings", readOnly, map[string]string{key: "1"}, nil, 403)
	keyRequest(t, c, "PUT", "/api/v1/settings", member, map[string]string{key: "1"}, nil, 403)
	keyRequest(t, c, "GET", "/api/v1/system/maintenance", member, nil, nil, 403)
	keyRequest(t, c, "GET", "/api/v1/system/maintenance/latest", member, nil, nil, 403)
	for _, invalid := range []string{"true", "yes", "2", ""} {
		keyRequest(t, c, "PUT", "/api/v1/settings", admin, map[string]string{key: invalid}, nil, 400)
	}
	if c.api.Store.GetSettingBool(context.Background(), key, false) || len(channelAudits(t, c)) != 0 {
		t.Fatal("rejected request changed or audited the channel")
	}

	saved, _ := keyRequest(t, c, "PUT", "/api/v1/settings", admin, map[string]string{key: "1"}, nil, 200)
	if saved[key] != "1" {
		t.Fatalf("channel not saved: %v", saved[key])
	}
	audits := channelAudits(t, c)
	var detail map[string]bool
	if len(audits) != 1 || audits[0].Username != "admin" || json.Unmarshal(audits[0].Detail, &detail) != nil || !detail["enabled"] {
		t.Fatalf("enabling was not audited: %+v", audits)
	}
	// Saving the same value again is not another transition.
	keyRequest(t, c, "PUT", "/api/v1/settings", admin, map[string]string{key: "1"}, nil, 200)
	if len(channelAudits(t, c)) != 1 {
		t.Fatal("unchanged channel audited as a transition")
	}
	status, _ = keyRequest(t, c, "GET", "/api/v1/system/maintenance", admin, nil, nil, 200)
	if status["prerelease_channel"] != true {
		t.Fatalf("status does not reflect the channel: %v", status)
	}
	latest, _ = keyRequest(t, c, "GET", "/api/v1/system/maintenance/latest", admin, nil, nil, 200)
	if latest["version"] != "v0.2.1-pre.1" || latest["prerelease"] != true || fake.lookups[len(fake.lookups)-1] != "/latest?prerelease=1" {
		t.Fatalf("enabled channel not used: %v %v", latest, fake.lookups)
	}

	keyRequest(t, c, "PUT", "/api/v1/settings", admin, map[string]string{key: "0"}, nil, 200)
	audits = channelAudits(t, c)
	if len(audits) != 2 || json.Unmarshal(audits[0].Detail, &detail) != nil || detail["enabled"] {
		t.Fatalf("disabling was not audited: %+v", audits)
	}
	keyRequest(t, c, "GET", "/api/v1/system/maintenance/latest", admin, nil, nil, 200)
	if fake.lookups[len(fake.lookups)-1] != "/latest" {
		t.Fatalf("disabled channel still used: %v", fake.lookups)
	}
}

func TestControllerMaintenanceReportsDevelopmentBuild(t *testing.T) {
	for version, want := range map[string]string{
		"v0.1.10":                  maintenance.BuildRelease,
		"v0.1.10-3-gabc1234-dirty": maintenance.BuildDevelopment,
		"dev":                      maintenance.BuildDevelopment,
	} {
		c := setupAPIKeyTest(t)
		c.api.Deps.Maintenance = &channelMaintenance{version: version}
		key, _ := issueTestAPIKey(t, c, 1, "read")
		status, _ := keyRequest(t, c, "GET", "/api/v1/system/maintenance", key, nil, nil, 200)
		if status["build"] != want || status["version"] != version {
			t.Errorf("%s: status %v, want build %s", version, status, want)
		}
	}
}

// The channel is enforced by the server, not only by what the panel offers.
func TestControllerUpdateToPrereleaseNeedsTheChannel(t *testing.T) {
	c := newTestAPI(t)
	fake := &fakeMaintenance{}
	c.api.Deps.Maintenance = fake
	c.do("POST", "/api/v1/auth/setup", map[string]any{"setup_token": testSetupToken, "username": "admin", "password": "password123"}, 200)
	const path = "/api/v1/system/maintenance"
	update := func(version string) maintenanceInput {
		return maintenanceInput{Request: maintenance.Request{ID: maintenance.NewID(), Role: "controller", Action: "update", Version: version}, Password: "password123"}
	}
	refused := maintenanceHTTP(t, c, path, update("v0.2.1-pre.1"), c.srv.URL, "", 409)
	if detail, _ := refused["error"].(map[string]any); detail["code"] != "prerelease_channel_disabled" || fake.calls != 0 {
		t.Fatalf("prerelease update not refused before the executor: %v calls=%d", refused, fake.calls)
	}
	maintenanceHTTP(t, c, path, update("v0.2.0"), c.srv.URL, "", 202)
	if fake.calls != 1 {
		t.Fatalf("stable update did not reach the executor: %d", fake.calls)
	}
	if err := c.api.Store.SetSetting(context.Background(), domain.SettingMaintenancePrerelease, "1"); err != nil {
		t.Fatal(err)
	}
	maintenanceHTTP(t, c, path, update("v0.2.1-pre.1"), c.srv.URL, "", 202)
	if fake.calls != 2 {
		t.Fatalf("enabled channel still refused the prerelease: %d", fake.calls)
	}
}
