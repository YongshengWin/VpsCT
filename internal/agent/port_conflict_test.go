package agent

import (
	"testing"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
)

func TestFindExternalPortConflictsExcludesManagedSocketsAndRemappedNAT(t *testing.T) {
	ds := &agentproto.DesiredState{
		NAT: &natconfig.Config{
			Schema: 1,
			Mappings: []natconfig.Mapping{
				{PublicPort: 31000, LocalPort: 41000, Count: 1, Network: "both"},
				{PublicPort: 31001, LocalPort: 31001, Count: 1, Network: "both"},
			},
		},
		Nodes: []agentproto.NodeSpec{
			// TCP port 21001 (0x5209) occupied by an external process (inode 9001)
			{NodeID: 1, Protocol: "vless", ListenPort: 21001},
			// TCP port 21002 (0x520A) owned by ctlvps itself (inode 8001) - must NOT report
			{NodeID: 2, Protocol: "trojan", ListenPort: 21002},
			// UDP port 21003 (0x520B) occupied by an external process (inode 9002)
			{NodeID: 3, Protocol: "hysteria2", ListenPort: 21003},
			// SS both on 31001 (0x7919) occupied on TCP and UDP by external processes
			{NodeID: 4, Protocol: "ss", ListenPort: 31001, Params: map[string]any{"network": "both"}},
			// Remapped NAT public port 31000 (0x7918) - must skip
			{NodeID: 5, Protocol: "vless", ListenPort: 31000},
			// Blocked node on 21004 (0x520C) - must skip
			{NodeID: 6, Protocol: "vless", ListenPort: 21004, Blocked: true},
		},
	}
	procNet := map[string]string{
		"tcp": stringsJoinLines(
			"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 00000000:5209 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 9001 1 000 100 0 0 10 0",
			"   1: 00000000:520A 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 8001 1 000 100 0 0 10 0",
			"   2: 00000000:7919 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 9003 1 000 100 0 0 10 0",
			"   3: 00000000:7918 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 9004 1 000 100 0 0 10 0",
			"   4: 00000000:520C 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 9005 1 000 100 0 0 10 0",
		),
		"udp6": stringsJoinLines(
			"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			"   0: 00000000000000000000000000000000:520B 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 9002 2 000 0",
			"   1: 00000000000000000000000000000000:7919 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 9006 2 000 0",
		),
	}
	managed := map[string]bool{"8001": true}
	got := findExternalPortConflicts(ds, procNet, managed)
	if len(got) != 3 {
		t.Fatalf("expected 3 conflicts, got %+v", got)
	}
	want := []agentproto.PortConflict{
		{Port: 21001, Transport: "tcp"},
		{Port: 21003, Transport: "udp"},
		{Port: 31001, Transport: "both"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("conflict[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func stringsJoinLines(lines ...string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}
