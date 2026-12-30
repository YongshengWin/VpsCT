package traffic_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/store"
	"ctlvps/internal/traffic"
)

func TestTxCompensationLifecycle(t *testing.T) {
	ctx := context.Background()
	st, ing, s, sh, nodes, now := accurateLedgerFixture(t, 1, 1)
	if s.TxCompensation || s.TrafficUnit != "GiB" {
		t.Fatal("wrong defaults")
	}
	s.QuotaResetDay = 1
	id := strings.Repeat("a", 32)
	seq := int64(0)
	sample := func(gap, packets int64) agentproto.Heartbeat {
		seq++
		*now = now.Add(30 * time.Second)
		nic := seq * 10000
		n := agentproto.NetworkInterface{ID: id, Generation: strings.Repeat("b", 32), Name: "eth0", Index: 2, Kind: "physical", CountersValid: true, Rx: nic, Tx: nic}
		snap := &agentproto.NetworkSnapshot{Version: 1, BootID: "boot", CollectorID: strings.Repeat("c", 32), Sequence: seq, SampledAt: *now, Status: "ok", Interfaces: []agentproto.NetworkInterface{n}}
		q := agentproto.TxQueue{InterfaceID: id, Kind: "fq", Bytes: nic + gap, Packets: seq*10 + packets, NICBytes: nic, NICPackets: seq * 10}
		return agentproto.Heartbeat{TS: *now, Epoch: "boot", Metrics: agentproto.Metrics{Interface: n.Name, NetRx: nic, NetTx: nic, Network: snap}, TxCompensation: &agentproto.TxQueueReport{Revision: max(1, s.TxCompensationRevision), Queues: []agentproto.TxQueue{q}}, Ports: []agentproto.PortCounter{{Port: nodes[0].ListenPort, Rx: seq, Tx: seq}}}
	}
	send := func(hb agentproto.Heartbeat) {
		t.Helper()
		if _, err := ing.Ingest(ctx, s, hb); err != nil {
			t.Fatal(err)
		}
	}
	check := func(extra, billed int64, status string) {
		t.Helper()
		u, err := ing.ServerUsage(ctx, s)
		if err != nil || u.TxCompensationBytes != extra || u.Billed != billed || u.TxCompensationStatus != status {
			t.Fatalf("usage=%+v err=%v want extra=%d billed=%d %s", u, err, extra, billed, status)
		}
	}
	save := func(on bool) {
		s.TxCompensation = on
		if err := st.UpdateServer(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	send(sample(1000, 20))
	send(sample(1600, 30))
	check(0, 20000, "off")
	save(true)
	check(0, 20000, "pending")
	old := sample(2200, 40)
	old.TxCompensation = nil
	send(old)
	check(0, 40000, "waiting")
	base := sample(2800, 50)
	send(base)
	check(0, 60000, "baseline")
	h := sample(3460, 60)
	// A node error after queue accounting must also roll back its baseline.
	failed := h
	failed.Ports = []agentproto.PortCounter{{NodeID: nodes[0].ID, Source: "invalid"}}
	if _, err := ing.Ingest(ctx, s, failed); err == nil {
		t.Fatal("expected transaction rollback")
	}
	check(0, 60000, "baseline")
	send(h)
	send(h)
	send(base)
	check(660, 80660, "active")
	requireAccurateTotals(t, st, store.SubjectServer, s.ID, *now, 40000, 40000)
	requireAccurateTotals(t, st, store.SubjectNode, nodes[0].ID, *now, 4, 4)
	requireAccurateTotals(t, st, store.SubjectShare, sh.ID, *now, 4, 4)
	for mode, want := range map[string]int64{"up": 40000, "down": 40660, "dual": 80660, "max": 40660} {
		s.QuotaBilling = mode
		check(660, want, "active")
	}
	s.QuotaBilling = "dual"
	calibrated := int64(90000)
	if err := st.UpdateServerWithCalibration(ctx, &s, &calibrated, traffic.PeriodStart(*now, 1)); err != nil {
		t.Fatal(err)
	}
	check(660, 90000, "active")
	send(sample(4120, 70))
	check(1320, 110660, "active")
	save(false)
	send(sample(4780, 80))
	check(1320, 130660, "off")
	save(true)
	stale := sample(5440, 90)
	stale.TxCompensation.Revision = 1
	send(stale)
	check(1320, 150660, "unavailable")
	send(sample(6100, 100))
	check(1320, 170660, "baseline")
	missing := sample(6760, 110)
	missing.TxCompensation.Queues = nil
	send(missing)
	check(1320, 190660, "unavailable")
	send(sample(7420, 120))
	check(1320, 210660, "baseline")
	reset := sample(0, 0)
	reset.TxCompensation.Queues[0].Bytes = 1
	reset.TxCompensation.Queues[0].Packets = 1
	send(reset)
	check(1320, 230660, "baseline")
	bad := sample(9000, 1)
	send(bad)
	check(1320, 250660, "inconsistent")
	send(sample(9660, 11))
	check(1980, 271320, "active")
	*now = now.AddDate(0, 1, 0)
	check(0, 0, "active")
}

func TestTxCompensationSelectedInterfaces(t *testing.T) {
	ctx := context.Background()
	st, ing, s, _, _, now := accurateLedgerFixture(t, 0, 1)
	s.TxCompensation = true
	if err := st.UpdateServer(ctx, &s); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	pol, err := st.RequestNetworkBilling(ctx, s.ID, 0, agentproto.NetworkBillingPolicy{Mode: "interfaces", InterfaceIDs: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	snap := &agentproto.NetworkSnapshot{Version: 1, BootID: "boot", CollectorID: strings.Repeat("c", 32), Sequence: 1, SampledAt: *now, Status: "ok", Interfaces: []agentproto.NetworkInterface{
		{ID: id, Generation: strings.Repeat("b", 32), Name: "eth1", Index: 2, Kind: "physical", CountersValid: true},
		{ID: strings.Repeat("d", 32), Generation: strings.Repeat("e", 32), Name: "eth0", Index: 3, Kind: "physical", CountersValid: true},
	}}
	sw := &agentproto.NetworkBillingSwitch{ID: strings.Repeat("f", 32), Next: pol, TS: *now, Legacy: agentproto.LegacyNetworkCounters{Epoch: "boot"}, Snapshot: snap}
	if _, err = ing.Ingest(ctx, s, agentproto.Heartbeat{NetworkBillingSwitch: sw}); err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 2; i++ {
		*now = now.Add(time.Second)
		snap.Sequence++
		snap.SampledAt = *now
		hdr := &agentproto.TxQueueReport{Revision: 1}
		for j, n := range snap.Interfaces {
			snap.Interfaces[j].Tx = i * 1000
			hdr.Queues = append(hdr.Queues, agentproto.TxQueue{InterfaceID: n.ID, Kind: "fq", Bytes: i * (1066 + int64(j)*10), Packets: i * 2, NICBytes: i * 1000, NICPackets: i})
		}
		if _, err := ing.Ingest(ctx, s, agentproto.Heartbeat{NetworkBillingRevision: 1, TS: *now, Metrics: agentproto.Metrics{Interface: "eth0", Network: snap}, TxCompensation: hdr}); err != nil {
			t.Fatal(err)
		}
	}
	u, err := ing.ServerUsage(ctx, s)
	if err != nil || u.Outbound != 2000 || u.Billed != 2066 || u.TxCompensationBytes != 66 {
		t.Fatalf("%+v %v", u, err)
	}
}
