package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
)

func TestServerTrafficSettingsBearer(t *testing.T) {
	c := setupAPIKeyTest(t)
	member := c.do("POST", "/api/v1/users", map[string]any{"username": "member", "password": "test-password"}, 201)
	other, _ := issueTestMemberSession(t, c, int64(member["id"].(float64)), "read", "write")
	write, _ := issueTestAPIKey(t, c, 1, "read", "write")
	read, _ := issueTestAPIKey(t, c, 1, "read")
	create := func(name string) string {
		v, _ := keyRequest(t, c, "POST", "/api/v1/servers", write, map[string]any{"name": name}, nil, 201)
		if v["traffic_unit"] != "GiB" || v["tx_compensation"] != false {
			t.Fatal("defaults")
		}
		return fmt.Sprintf("/api/v1/servers/%.0f", v["id"])
	}
	path, second := create("fixture-a"), create("fixture-b")
	fields := map[string]any{"name": "fixture-a", "quota_bytes": int64(1e12), "quota_reset_day": 1, "traffic_unit": "GB", "tx_compensation": true}
	for _, key := range []string{read, other} {
		keyRequest(t, c, "PUT", path, key, fields, nil, 403)
	}
	fields["traffic_unit"] = "invalid"
	keyRequest(t, c, "PUT", path, write, fields, nil, 400)
	fields["traffic_unit"] = "GB"
	keyRequest(t, c, "PUT", path, write, fields, nil, 200)
	// An old client editing other fields must preserve both settings.
	delete(fields, "traffic_unit")
	delete(fields, "tx_compensation")
	keyRequest(t, c, "PUT", path, write, fields, nil, 200)
	verify := func(status string, extra float64) {
		t.Helper()
		v, _ := keyRequest(t, c, "GET", path, read, nil, nil, 200)
		u := v["usage"].(map[string]any)
		if v["quota_bytes"] != float64(1e12) || v["traffic_unit"] != "GB" || v["tx_compensation"] != (status != "off") || u["tx_compensation_status"] != status || u["tx_compensation_bytes"] != extra {
			t.Fatalf("status %v extra %v", u["tx_compensation_status"], u["tx_compensation_bytes"])
		}
	}
	verify("pending", 0)
	v, _ := keyRequest(t, c, "GET", second, read, nil, nil, 200)
	if v["traffic_unit"] != "GiB" || v["tx_compensation"] != false {
		t.Fatal("settings leaked")
	}
	token := c.do("POST", path+"/enroll-token", nil, 200)
	enrolled := c.do("POST", "/api/agent/v1/enroll", agentproto.EnrollRequest{EnrollToken: token["token"].(string)}, 200)
	c.agent = enrolled["agent_token"].(string)
	id := strings.Repeat("a", 32)
	hb := agentproto.Heartbeat{TS: time.Now().UTC(), Epoch: "boot", Metrics: agentproto.Metrics{NetTx: 100, Interface: "eth0"}}
	const heartbeat = "/api/agent/v1/heartbeat"
	response := c.do("POST", heartbeat, hb, 200)
	if response["tx_compensation_revision"] != float64(1) {
		t.Fatal("missing negotiation")
	}
	verify("waiting", 0)
	for i := int64(1); i <= 2; i++ {
		hb.TS = hb.TS.Add(time.Second)
		hb.Metrics.NetTx = i * 1000
		hb.Metrics.Network = &agentproto.NetworkSnapshot{Version: 1, CollectorID: strings.Repeat("b", 32), BootID: "boot", Sequence: i, SampledAt: hb.TS, Status: "ok", Interfaces: []agentproto.NetworkInterface{{ID: id, Name: "eth0", Index: 2, Kind: "physical", Generation: strings.Repeat("c", 32), CountersValid: true, Tx: i * 1000}}}
		q := agentproto.TxQueue{InterfaceID: id, Kind: "fq", Bytes: i * 1066, Packets: 2 * i, NICBytes: i * 1000, NICPackets: i}
		hb.TxCompensation = &agentproto.TxQueueReport{Revision: 1, Queues: []agentproto.TxQueue{q, q}}
		c.do("POST", heartbeat, hb, 400)
		hb.TxCompensation.Queues = hb.TxCompensation.Queues[:1]
		c.do("POST", heartbeat, hb, 200)
		if i == 1 {
			verify("baseline", 0)
		}
	}
	verify("active", 66)
	fields["tx_compensation"] = false
	keyRequest(t, c, "PUT", path, write, fields, nil, 200)
	verify("off", 66)
	if c.do("POST", heartbeat, hb, 200)["tx_compensation_revision"] != nil {
		t.Fatal("disabled still requesting queues")
	}
}
