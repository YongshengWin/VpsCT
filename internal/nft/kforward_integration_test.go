package nft

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// TestKernelForward runs only in the disposable privileged meter-test
// container. It proves with real packets that a forward the kernel carries
// delivers, restricts sources, is charged to its counters, keeps its
// connection limit, and stops when it is blocked or removed.
func TestKernelForward(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CTLVPS_KERNEL_TEST") != "1" {
		t.Skip("isolated Linux forwarding namespace test")
	}
	dir := t.TempDir()
	write := func(name, rules string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(rules), 0600); err != nil {
			t.Fatal(err)
		}
	}
	meters := func(blocked bool, engine string) (string, error) {
		return ForwardRules([]agentproto.ForwardMeterRule{
			{ForwardID: 1, ListenPort: 24001, Blocked: blocked, Engine: engine},
			{ForwardID: 2, ListenPort: 24002, Engine: engine},
			{ForwardID: 3, ListenPort: 24003, Engine: engine},
		})
	}
	plan := KernelForwardPlan{Fenced: []string{"v-wan"}, Forwards: []KernelForward{
		{ForwardID: 1, Network: "both", ListenPort: 24001, Aliases: map[string][]int{"tcp": {31001}}, AliasAddress: "192.0.2.1", Interface: "v-wan",
			Target: netip.MustParseAddr("192.0.2.50"), TargetPort: 8443, Sources: []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")}, MaxTCP: 2, MaxUDP: 4, UDPIdleSeconds: 30},
		{ForwardID: 2, Network: "tcp", ListenPort: 24002, Interface: "v-wan", Target: netip.MustParseAddr("192.0.2.50"), TargetPort: 8444,
			SourceAddress: netip.MustParseAddr("192.0.2.3"), MaxTCP: 8},
		{ForwardID: 3, Network: "udp", ListenPort: 24003, Interface: "v-wan", Target: netip.MustParseAddr("192.0.2.50"), TargetPort: 8443, MaxUDP: 1, UDPIdleSeconds: 2},
	}}
	rules, err := meters(false, "nftables")
	write("meters.nft", rules, err)
	rules, err = KernelForwardRules(plan)
	write("fenced.nft", rules, err)
	open := plan
	open.Fenced = nil
	rules, err = KernelForwardRules(open)
	write("open.nft", rules, err)
	rules, err = meters(true, "nftables")
	write("blocked.nft", rules, err)
	// What Manager.EnsureForwards applies once no forward uses the kernel.
	rules, err = meters(false, "")
	write("retired.nft", rules+"flush chain inet ctlvps_forwards forward\nadd rule inet ctlvps_forwards forward ct mark & 0xff000000 == 0x45000000 drop\n", err)

	out, err := exec.Command("python3", "/work/scripts/meter-test/kforward.py", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("kernel forward verification failed: %v\n%s", err, out)
	}
	t.Log(string(out))

	// The foreign tables the script left behind, as this nft reports them.
	m := New()
	ctx := context.Background()
	if err := m.ForwardHookConflict(ctx, []string{"v-wan"}); err != nil {
		t.Fatal("per-interface foreign rules must be accepted:", err)
	}
	if err := m.ForwardHookConflict(ctx, []string{"tailscale0"}); err == nil || !strings.Contains(err.Error(), "forward_policy_unsupported") {
		t.Fatal("a drop tied to our own interface must not be accepted:", err)
	}
	if _, err := m.run(ctx, "add table ip docker\nadd chain ip docker FORWARD { type filter hook forward priority 0; policy drop; }\n", "-f", "-"); err != nil {
		t.Fatal(err)
	}
	if err := m.ForwardHookConflict(ctx, []string{"v-wan"}); err == nil || !strings.Contains(err.Error(), "forward_policy_unsupported") {
		t.Fatal("a forward chain with policy drop must not be accepted:", err)
	}
	// The manager's own lifecycle against the real kernel.
	if err := m.EnsureKernelForwards(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if exists, err := m.KernelForwardsExist(ctx); err != nil || !exists {
		t.Fatal("table missing after apply", err)
	}
	if err := m.EnsureKernelForwards(ctx, open); err != nil {
		t.Fatal("replacing an existing table:", err)
	}
	if err := m.RemoveKernelForwards(ctx); err != nil {
		t.Fatal(err)
	}
	if exists, err := m.KernelForwardsExist(ctx); err != nil || exists {
		t.Fatal("table left after removal", err)
	}
	if err := m.RemoveKernelForwards(ctx); err != nil {
		t.Fatal("removal must be repeatable:", err)
	}
}

// TestKernelForwardLimit runs only in the disposable privileged meter-test
// container. It measures, with real packets, that the bandwidth ceiling of a
// forward bounds what is delivered in each direction for TCP and UDP, for a
// forward the kernel carries and for one relayed by a marked local process,
// and that a blocked forward passes and charges nothing.
func TestKernelForwardLimit(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CTLVPS_KERNEL_TEST") != "1" {
		t.Skip("isolated Linux forwarding namespace test")
	}
	const low, high = 1 << 20, 8 << 20
	dir := t.TempDir()
	write := func(name, rules string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(rules), 0600); err != nil {
			t.Fatal(err)
		}
	}
	meters := func(rate int64, blocked bool) (string, error) {
		return ForwardRules([]agentproto.ForwardMeterRule{
			{ForwardID: 11, ListenPort: 24011, Engine: "nftables", RateUp: rate, RateDown: rate, Blocked: blocked},
			{ForwardID: 12, ListenPort: 24012, RateUp: rate, RateDown: rate, Blocked: blocked},
		})
	}
	rules, err := KernelForwardRules(KernelForwardPlan{Fenced: []string{"l-wan"}, Forwards: []KernelForward{
		{ForwardID: 11, Network: "both", ListenPort: 24011, Interface: "l-wan", Target: netip.MustParseAddr("192.0.2.50"), TargetPort: 9001, MaxTCP: 64, MaxUDP: 64, UDPIdleSeconds: 30},
	}})
	write("kforward.nft", rules, err)
	rules, err = meters(0, false)
	write("unlimited.nft", rules, err)
	rules, err = meters(low, false)
	write("limit_low.nft", rules, err)
	rules, err = meters(high, false)
	write("limit_high.nft", rules, err)
	rules, err = meters(low, true)
	write("blocked.nft", rules, err)
	out, err := exec.Command("python3", "/work/scripts/meter-test/kforward_limit.py", dir,
		fmt.Sprint(low), fmt.Sprint(high), fmt.Sprint(networkconfig.ForwardRateBucket(low)), fmt.Sprint(networkconfig.ForwardRateBucket(high))).CombinedOutput()
	if err != nil {
		t.Fatalf("forward limit verification failed: %v\n%s", err, out)
	}
	t.Log(string(out))
}
