package subscription

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"ctlvps/internal/store"
)

func TestSeedPreservesEditedBuiltinAndRestoresDefault(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	svc := NewService(st)
	if err := svc.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListTemplates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var originalID int64
	for _, item := range list {
		if item.IsBuiltin && item.Kind == "mihomo" {
			originalID = item.ID
			item.IsBuiltin = false
			item.Content = "mixed-port: 12345\n"
			if err := st.UpdateTemplate(ctx, &item); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if originalID == 0 {
		t.Fatal("default template missing")
	}
	if err := svc.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	custom, err := st.GetTemplate(ctx, originalID)
	if err != nil || custom.IsBuiltin || custom.Content != "mixed-port: 12345\n" {
		t.Fatal("customized template overwritten", err)
	}
	list, err = st.ListTemplates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.ID != originalID && item.IsBuiltin && item.Kind == "mihomo" {
			return
		}
	}
	t.Fatal("default template was not restored")
}

// 验证内置模板与预设已脱离归档规则源，且不存在规则顺序覆盖或缺失声明等逻辑问题。
func TestBuiltinTemplatesRuleSourcesAndOrder(t *testing.T) {
	for _, tpl := range BuiltinTemplates() {
		for _, forbidden := range []string{"blackmatrix7", "ios_rule_script", "limbopro.com", "SagerNet/sing-geoip", "SagerNet/sing-geosite"} {
			if strings.Contains(tpl.Content, forbidden) {
				t.Fatalf("内置模板 %q 仍包含已归档或失效规则源 %q", tpl.Name, forbidden)
			}
		}
	}

	// 检查默认 Mihomo 模板的 rule-providers 与规则顺序。
	var mihomo struct {
		RuleProviders map[string]struct {
			Behavior string `yaml:"behavior"`
			Format   string `yaml:"format"`
			URL      string `yaml:"url"`
		} `yaml:"rule-providers"`
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(builtinMihomoTemplate), &mihomo); err != nil {
		t.Fatalf("解析默认 Mihomo 模板失败: %v", err)
	}
	for name, p := range mihomo.RuleProviders {
		if p.Format != "mrs" {
			t.Fatalf("Mihomo 规则提供者 %q 应使用 mrs 格式，实际为 %q", name, p.Format)
		}
		if strings.Contains(p.URL, "/geo/geoip/") && p.Behavior != "ipcidr" {
			t.Fatalf("Mihomo IP 规则提供者 %q 的 behavior 应为 ipcidr，实际为 %q", name, p.Behavior)
		}
		if strings.Contains(p.URL, "/geo/geosite/") && p.Behavior != "domain" {
			t.Fatalf("Mihomo 域名规则提供者 %q 的 behavior 应为 domain，实际为 %q", name, p.Behavior)
		}
	}
	checkRuleSetDeclared := func(label string, rules []string) {
		for _, r := range rules {
			parts := strings.Split(r, ",")
			if len(parts) >= 3 && strings.EqualFold(strings.TrimSpace(parts[0]), "RULE-SET") {
				name := strings.TrimSpace(parts[1])
				if _, ok := mihomo.RuleProviders[name]; !ok {
					t.Fatalf("%s 引用了未在 rule-providers 中声明的规则集 %q", label, name)
				}
			}
		}
	}
	checkRuleSetDeclared("默认 Mihomo 模板", mihomo.Rules)
	assertBefore(t, "默认 Mihomo 模板", mihomo.Rules, "RULE-SET,Gemini,", "RULE-SET,Google,")
	assertBefore(t, "默认 Mihomo 模板", mihomo.Rules, "RULE-SET,YouTube,", "RULE-SET,Google,")

	// 检查「标准分流」内置预设的规则引用与顺序。
	for _, preset := range BuiltinPresets() {
		if preset.Name != "标准分流" {
			continue
		}
		checkRuleSetDeclared("标准分流预设", preset.Rules)
		assertBefore(t, "标准分流预设 RULE-SET", preset.Rules, "RULE-SET,Gemini,", "RULE-SET,Google,")
		assertBefore(t, "标准分流预设 RULE-SET", preset.Rules, "RULE-SET,YouTube,", "RULE-SET,Google,")
		assertBefore(t, "标准分流预设 GEOSITE", preset.Rules, "GEOSITE,google-gemini,", "GEOSITE,google,")
		assertBefore(t, "标准分流预设 GEOSITE", preset.Rules, "GEOSITE,youtube,", "GEOSITE,google,")
	}

	// 检查默认 Shadowrocket 模板的规则顺序与 IP 规则 no-resolve 标记。
	srLines := strings.Split(builtinShadowrocketTemplate, "\n")
	assertBefore(t, "默认 Shadowrocket 模板", srLines, "classical/google-gemini.list,✨ Gemini", "classical/google.list,🔍 Google")
	assertBefore(t, "默认 Shadowrocket 模板", srLines, "classical/youtube.list,▶️ YouTube", "classical/google.list,🔍 Google")
	for _, want := range []string{
		"geo/geoip/classical/private.list,DIRECT,no-resolve",
		"geo/geoip/classical/telegram.list,✈️ Telegram,no-resolve",
	} {
		if !strings.Contains(builtinShadowrocketTemplate, want) {
			t.Fatalf("默认 Shadowrocket 模板缺少 %q", want)
		}
	}

	// 检查默认 sing-box 模板的规则集声明完整性与规则顺序。
	var sb struct {
		Route struct {
			RuleSet []struct {
				Tag string `json:"tag"`
				URL string `json:"url"`
			} `json:"rule_set"`
			Rules []struct {
				RuleSet []string `json:"rule_set"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal([]byte(builtinSingBoxTemplate), &sb); err != nil {
		t.Fatalf("解析默认 sing-box 模板失败: %v", err)
	}
	declaredSB := map[string]string{}
	for _, rs := range sb.Route.RuleSet {
		if !strings.HasPrefix(rs.URL, "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/") {
			t.Fatalf("sing-box 规则集 %q 未使用 MetaCubeX sing 分支: %q", rs.Tag, rs.URL)
		}
		declaredSB[rs.Tag] = rs.URL
	}
	if _, ok := declaredSB["geoip-telegram"]; !ok {
		t.Fatal("默认 sing-box 模板缺少 geoip-telegram 规则集")
	}
	var sbTags []string
	for _, r := range sb.Route.Rules {
		for _, tag := range r.RuleSet {
			if _, ok := declaredSB[tag]; !ok {
				t.Fatalf("默认 sing-box 模板规则引用了未声明的规则集 %q", tag)
			}
			sbTags = append(sbTags, tag)
		}
	}
	assertBeforeExact(t, "默认 sing-box 模板", sbTags, "geosite-google-gemini", "geosite-google")
	assertBeforeExact(t, "默认 sing-box 模板", sbTags, "geosite-youtube", "geosite-google")
}

func assertBefore(t *testing.T, label string, items []string, firstSub, secondSub string) {
	t.Helper()
	assertBeforeMatch(t, label, items, firstSub, secondSub, strings.Contains)
}

func assertBeforeExact(t *testing.T, label string, items []string, first, second string) {
	t.Helper()
	assertBeforeMatch(t, label, items, first, second, func(a, b string) bool { return a == b })
}

func assertBeforeMatch(t *testing.T, label string, items []string, firstKey, secondKey string, match func(string, string) bool) {
	t.Helper()
	first, second := -1, -1
	for i, item := range items {
		if first < 0 && match(item, firstKey) {
			first = i
		}
		if second < 0 && match(item, secondKey) {
			second = i
		}
	}
	if first < 0 {
		t.Fatalf("%s 缺少规则 %q", label, firstKey)
	}
	if second < 0 {
		t.Fatalf("%s 缺少规则 %q", label, secondKey)
	}
	if first >= second {
		t.Fatalf("%s 规则顺序错误：%q(位置 %d) 必须排在 %q(位置 %d) 之前", label, firstKey, first, secondKey, second)
	}
}
