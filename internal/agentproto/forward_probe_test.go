package agentproto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProbeResultValidation(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	request := strings.Repeat("a", 32)
	valid := []ProbeResult{
		{ID: 1, Revision: 3, Status: ProbeOK, LatencyUS: 1200, At: at},
		{Kind: ProbeForward, ID: 2, Status: ProbeFail, Reason: "timeout", Failures: 4, At: at, Request: request},
		{ID: 3, Status: ProbeUnsupported, Reason: "udp_only", At: at},
		{ID: 4, Status: ProbeUnsupported, Reason: "tunnel_egress", At: at},
		{ID: 5, Status: ProbeSkipped, Reason: "not_applied", At: at},
		{Kind: ProbeNode, ID: 1, Status: ProbeOK, LatencyUS: 1, At: at},
		{Kind: ProbeNode, ID: 1 << 30, Status: ProbeFail, Reason: "refused", Failures: 1, At: at},
	}
	if err := ValidateProbeResults(valid); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]ProbeResult{
		"kind":                {Kind: "server", ID: 1, Status: ProbeOK, At: at},
		"id":                  {Status: ProbeOK, At: at},
		"forward mark range":  {ID: 1 << 24, Status: ProbeOK, At: at},
		"status":              {ID: 1, Status: "reachable", At: at},
		"reason":              {ID: 1, Status: ProbeFail, Reason: "dial tcp 203.0.113.1:443: i/o timeout", Failures: 1, At: at},
		"reason of status":    {ID: 1, Status: ProbeOK, Reason: "timeout", At: at},
		"latency on failure":  {ID: 1, Status: ProbeFail, Reason: "timeout", Failures: 1, LatencyUS: 5, At: at},
		"latency range":       {ID: 1, Status: ProbeOK, LatencyUS: -1, At: at},
		"failure without one": {ID: 1, Status: ProbeFail, Reason: "timeout", At: at},
		"failures on success": {ID: 1, Status: ProbeOK, Failures: 2, At: at},
		"time":                {ID: 1, Status: ProbeOK},
		"request":             {ID: 1, Status: ProbeOK, At: at, Request: "now"},
	} {
		if p.Validate() == nil {
			t.Fatal("accepted invalid result:", name)
		}
	}
	if ValidateProbeResults([]ProbeResult{valid[0], {Kind: ProbeForward, ID: 1, Status: ProbeOK, At: at}}) == nil {
		t.Fatal("accepted a subject twice")
	}
	if ValidateProbeResults(make([]ProbeResult, MaxProbeResults+1)) == nil {
		t.Fatal("accepted an oversized report")
	}
	// The same number names a forward and a node independently.
	if err := ValidateProbeResults([]ProbeResult{valid[0], valid[5]}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []ProbeRequest{{ID: "x", Subject: 1}, {ID: request}, {ID: request, Kind: "server", Subject: 1}} {
		if r.Validate() == nil {
			t.Fatalf("accepted invalid request %+v", r)
		}
	}
	if (ProbeRequest{ID: request, Subject: 1}).Validate() != nil || (ProbeRequest{ID: request, Kind: ProbeNode, Subject: 1}).Validate() != nil {
		t.Fatal("rejected a valid request")
	}
}

// Agents and controllers of other versions exchange heartbeats which lack, or
// carry, the probe fields.
func TestProbeFieldsAreOptionalOnTheWire(t *testing.T) {
	raw, err := json.Marshal(Heartbeat{})
	if err != nil || strings.Contains(string(raw), "forward_probe") {
		t.Fatalf("an idle heartbeat mentions probes: %s %v", raw, err)
	}
	raw, err = json.Marshal(HeartbeatResponse{})
	if err != nil || strings.Contains(string(raw), "forward_probe") {
		t.Fatalf("a legacy response mentions probes: %s %v", raw, err)
	}
	var hb Heartbeat
	if err := json.Unmarshal([]byte(`{"version":"0.1.5","diagnostics":{"cores":null}}`), &hb); err != nil || hb.ForwardProbes != nil || hb.Diagnostics.ForwardProbeVersion != 0 {
		t.Fatal("legacy heartbeat", err)
	}
	if err := ValidateProbeResults(hb.ForwardProbes); err != nil {
		t.Fatal(err)
	}
}
