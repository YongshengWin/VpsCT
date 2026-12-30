package traffic

import (
	"ctlvps/internal/agentproto"
	"strings"
	"testing"
)

func TestTxQueueSkewAndSelection(t *testing.T) {
	id := strings.Repeat("a", 32)
	q := agentproto.TxQueue{InterfaceID: id, Kind: "fq", Bytes: 10000, Packets: 100, NICBytes: 9000, NICPackets: 90}
	hb := agentproto.Heartbeat{Metrics: agentproto.Metrics{Network: &agentproto.NetworkSnapshot{
		CollectorID: "collector", BootID: "boot", Status: "ok", Sequence: 1,
		Interfaces: []agentproto.NetworkInterface{{ID: id, Name: "ens3", Generation: "first", CountersValid: true}, {Name: "lo"}, {Name: "docker0"}, {Name: "veth0"}},
	}}, TxCompensation: &agentproto.TxQueueReport{Revision: 1, Queues: []agentproto.TxQueue{q}}}
	var prev queueSnapshot
	check := func(extra int64, status string) {
		t.Helper()
		hb.TxCompensation.Queues[0] = q
		next, got, state := nextQueueSnapshot(prev, agentproto.LegacyNetworkBilling(), hb, 1)
		if got != extra || state != status {
			t.Fatalf("delta=%d status=%s", got, state)
		}
		prev = next
		hb.Metrics.Network.Sequence++
	}
	check(0, "baseline")
	// A small timing shift between two reads followed by recovery is not traffic.
	q.Bytes += 1000
	q.NICBytes += 1066
	q.Packets++
	q.NICPackets += 2
	check(0, "active")
	q.Bytes += 1066
	q.NICBytes += 1000
	q.Packets += 2
	q.NICPackets++
	check(0, "active")
	q.Bytes += 1066
	q.NICBytes += 1000
	q.Packets += 2
	q.NICPackets++
	check(66, "active")
	q.Handle++
	check(0, "baseline")
	hb.Metrics.Network.Interfaces[0].Generation = "second"
	check(0, "baseline")
	hb.Metrics.Network.Status = "incomplete"
	check(0, "unavailable")
	hb.Metrics.Network.Status = "ok"
	check(0, "baseline")
	q.NICBytes += 2000
	check(0, "unavailable")
}
