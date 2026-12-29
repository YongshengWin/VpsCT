package nft

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"ctlvps/internal/agentproto"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite golden files")

// The accounting rules of forwards carried by the shared proxy process were
// recorded before a second engine existed. They must stay byte-identical for
// a host which uses that engine only.
func TestSharedProcessForwardRulesGolden(t *testing.T) {
	rules, err := ForwardRules([]agentproto.ForwardMeterRule{
		{ForwardID: 3, ListenPort: 24003},
		{ForwardID: 1, ListenPort: 24001},
		{ForwardID: 4, ListenPort: 24004, Blocked: true},
		{ForwardID: 5, Blocked: true, Retired: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "forward_rules_shared.golden.nft")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(rules), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rules != string(want) {
		t.Fatalf("shared-process forward accounting changed:\n%s", rules)
	}
}
