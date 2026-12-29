package maintenance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildKind(t *testing.T) {
	for value, want := range map[string]string{
		"v0.1.10":                         BuildRelease,
		"v0.1.10 (abcdef1)":               BuildRelease,
		"v0.1.10-pre":                     BuildPrerelease,
		"v0.1.10-rc.1":                    BuildPrerelease,
		"v0.1.999-ci":                     BuildPrerelease,
		"v0.1.10-3-gabc1234":              BuildDevelopment,
		"v0.1.10-3-gabc1234-dirty":        BuildDevelopment,
		"v0.1.10-pre-12-g0123456789abcde": BuildDevelopment,
		"v0.1.10-dirty":                   BuildDevelopment,
		"abc1234":                         BuildDevelopment,
		"abc1234-dirty":                   BuildDevelopment,
		"dev":                             BuildDevelopment,
		"":                                BuildDevelopment,
		"v0.1":                            BuildDevelopment,
	} {
		if got := BuildKind(value); got != want {
			t.Errorf("BuildKind(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	ordered := []string{"v0.1.9", "v0.1.10-alpha", "v0.1.10-alpha.1", "v0.1.10-pre", "v0.1.10-pre.2", "v0.1.10-pre.10", "v0.1.10-rc.1", "v0.1.10", "v0.1.11-pre", "v0.2.0", "v1.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			got, ok := CompareVersions(a, b)
			if !ok || got != compareInt(i, j) {
				t.Errorf("CompareVersions(%q, %q) = %d, %v", a, b, got, ok)
			}
		}
	}
	for _, invalid := range []string{"dev", "", "0.1.10", "v0.1.10/../x"} {
		if _, ok := CompareVersions(invalid, "v0.1.10"); ok {
			t.Errorf("%q compared with a release", invalid)
		}
	}
}

func TestParseSchemaRefusal(t *testing.T) {
	if got, ok := ParseSchemaRefusal("schema_too_new database=131 target=128\n"); !ok || got.Database != 131 || got.Target != 128 {
		t.Fatalf("refusal = %+v, %v", got, ok)
	}
	for _, invalid := range []string{"", "schema_too_new database=1 target=x", "schema_too_new database=1 target=2\nextra", "x schema_too_new database=1 target=2"} {
		if _, ok := ParseSchemaRefusal(invalid); ok {
			t.Errorf("accepted %q", invalid)
		}
	}
}

type ghFixture struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Published  string `json:"published_at"`
}

func releaseServer(t *testing.T, latest ghFixture, list []ghFixture, listed *int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/VpsCT/releases/latest":
			_ = json.NewEncoder(w).Encode(latest)
		case "/repos/example/VpsCT/releases":
			*listed++
			_ = json.NewEncoder(w).Encode(list)
		default:
			http.NotFound(w, r)
		}
	}))
	old := releaseAPI
	releaseAPI = srv.URL
	t.Cleanup(func() { releaseAPI = old; srv.Close() })
}

func TestLatestPrereleaseChannel(t *testing.T) {
	list := []ghFixture{
		{Tag: "v0.1.12-pre.1", Draft: true, Prerelease: true},
		{Tag: "v0.1.11-pre.2", Prerelease: true, Published: "2026-12-02T00:00:00Z"},
		{Tag: "v0.1.11-pre.10", Prerelease: true, Published: "2026-12-03T00:00:00Z"},
		{Tag: "nightly", Prerelease: true},
		{Tag: "v0.1.11-3-gabc1234", Prerelease: true},
		{Tag: "v9.9.9"}, // not marked prerelease: only /releases/latest names the stable release
		{Tag: "v0.1.10"},
		{Tag: "v0.1.10-pre", Prerelease: true},
	}
	listed := 0
	releaseServer(t, ghFixture{Tag: "v0.1.10", Published: "2026-12-01T00:00:00Z"}, list, &listed)
	ctx := context.Background()

	stable, err := Latest(ctx, "example/VpsCT", false)
	if err != nil || stable.Version != "v0.1.10" || stable.Prerelease || listed != 0 {
		t.Fatalf("stable channel = %+v, %v, listed=%d", stable, err, listed)
	}
	pre, err := Latest(ctx, "example/VpsCT", true)
	if err != nil || pre.Version != "v0.1.11-pre.10" || !pre.Prerelease || pre.URL != "https://github.com/example/VpsCT/releases/tag/v0.1.11-pre.10" {
		t.Fatalf("prerelease channel = %+v, %v", pre, err)
	}
	if _, err := Latest(ctx, "example/../x", true); err == nil {
		t.Fatal("invalid repository accepted")
	}
}

func TestLatestPrereleaseChannelKeepsNewerStable(t *testing.T) {
	listed := 0
	releaseServer(t, ghFixture{Tag: "v0.1.11"}, []ghFixture{{Tag: "v0.1.11-pre.3", Prerelease: true}, {Tag: "v0.1.11"}}, &listed)
	got, err := Latest(context.Background(), "example/VpsCT", true)
	if err != nil || got.Version != "v0.1.11" || got.Prerelease || listed != 1 {
		t.Fatalf("older prerelease replaced stable: %+v, %v", got, err)
	}
}

func TestLatestRejectsPrereleaseAsStable(t *testing.T) {
	listed := 0
	releaseServer(t, ghFixture{Tag: "v0.1.11-pre", Prerelease: true}, nil, &listed)
	if _, err := Latest(context.Background(), "example/VpsCT", false); err == nil {
		t.Fatal("prerelease returned by the stable channel")
	}
}

func TestSchemaRefusalMessageNamesBothVersions(t *testing.T) {
	message := schemaRefusalMessage("v0.1.10", "schema_too_new database=131 target=128\n")
	for _, want := range []string{"v0.1.10", "128", "131", "服务未停止", "docs/operations.md"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q lacks %q", message, want)
		}
	}
	if len(message) > 512 {
		t.Fatalf("message exceeds the job report limit: %d", len(message))
	}
	if fallback := schemaRefusalMessage("v0.1.10", "unexpected"); strings.Contains(fallback, "unexpected") || !strings.Contains(fallback, "服务未停止") {
		t.Fatalf("unsafe fallback: %q", fallback)
	}
}
