package nft

import (
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
)

// The bandwidth ceiling is two rules per forward, ahead of the rule which
// charges the packet, in the hook where that engine's packets arrive.
func TestForwardRateRulesForBothEngines(t *testing.T) {
	rules, err := ForwardRules([]agentproto.ForwardMeterRule{
		{ForwardID: 1, ListenPort: 24001, RateUp: 1 << 20, RateDown: 8 << 20},
		{ForwardID: 2, ListenPort: 24002, Engine: "nftables", RateDown: 64 << 10},
		{ForwardID: 3, ListenPort: 24003, Engine: "nftables"},
		{ForwardID: 4, ListenPort: 24004, Blocked: true, RateUp: 1 << 20, RateDown: 1 << 20},
		{ForwardID: 5, Blocked: true, Retired: true, RateUp: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(rules, "\n")
	index := func(want string) int {
		t.Helper()
		found := -1
		for i, line := range lines {
			if line == want {
				if found >= 0 {
					t.Fatalf("rule rendered twice: %s", want)
				}
				found = i
			}
		}
		if found < 0 {
			t.Fatalf("missing rule: %s\n%s", want, rules)
		}
		return found
	}
	// Shared process: both connections of the forward arrive on input. One
	// second of the rate is the kernel's bucket; the burst tops a slow rate
	// up to 256 KiB.
	up := index(`add rule inet ctlvps_forwards input iifname != "lo" ct mark 0x45000001 ct direction original limit rate over 1048576 bytes/second burst 4096 bytes drop`)
	down := index(`add rule inet ctlvps_forwards input iifname != "lo" ct mark 0x45000001 ct direction reply limit rate over 8388608 bytes/second burst 4096 bytes drop`)
	charge := index(`add rule inet ctlvps_forwards input iifname != "lo" ct mark 0x45000001 counter name f1_rx return`)
	if !(up < down && down < charge) {
		t.Fatal("a packet over the rate must be dropped before it is charged")
	}
	// Kernel engine: the forward hook, and the input rules for a forward
	// still held by the shared process during an engine change.
	kernel := index(`add rule inet ctlvps_forwards forward ct mark 0x45000002 ct direction reply limit rate over 65536 bytes/second burst 196608 bytes drop`)
	if kernel > index(`add rule inet ctlvps_forwards forward ct mark 0x45000002 counter name f2_rx counter name f2_tx return`) {
		t.Fatal("kernel limit after its counter")
	}
	index(`add rule inet ctlvps_forwards input iifname != "lo" ct mark 0x45000002 ct direction reply limit rate over 65536 bytes/second burst 196608 bytes drop`)
	// Unlimited, blocked and retired forwards get no limit rule, and the
	// output hook never limits: packets are bounded where they arrive.
	if n := strings.Count(rules, "limit rate"); n != 4 {
		t.Fatalf("%d limit rules, want 4:\n%s", n, rules)
	}
	for _, line := range lines {
		if strings.Contains(line, "limit rate") && (strings.Contains(line, " output ") || strings.Contains(line, "0x45000003") || strings.Contains(line, "0x45000004") || strings.Contains(line, "0x45000005") || strings.Contains(line, "0x46")) {
			t.Fatal("unexpected limit rule:", line)
		}
	}
	for _, bad := range []agentproto.ForwardMeterRule{{ForwardID: 1, ListenPort: 24001, RateUp: 1}, {ForwardID: 1, ListenPort: 24001, RateDown: -5}, {ForwardID: 1, ListenPort: 24001, RateDown: 11 << 30}} {
		if _, err := ForwardRules([]agentproto.ForwardMeterRule{bad}); err == nil {
			t.Fatal("invalid rate rendered:", bad)
		}
	}
}
