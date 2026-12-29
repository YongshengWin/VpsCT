package agentproto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/networkconfig"
)

func standbyForward() ForwardSpec {
	return ForwardSpec{ForwardID: 1, Revision: 2, Config: networkconfig.Forward{ListenMode: "all", ListenPort: 24443, Network: "tcp", TargetHost: "203.0.113.10", TargetPort: 443, SourceMode: "all", MaxTCPConnections: 32},
		Standby: &ForwardStandby{Host: "203.0.113.20", Port: 8443}}
}

func TestForwardStandbyValidation(t *testing.T) {
	f := standbyForward()
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := f.StandbyConfig(); got.TargetHost != "203.0.113.20" || got.TargetPort != 8443 || got.ListenPort != f.Config.ListenPort || f.Config.TargetHost != "203.0.113.10" {
		t.Fatalf("%+v", got)
	}
	for name, standby := range map[string]ForwardStandby{
		"domain":             {Host: "backup.example.com", Port: 443},
		"empty":              {Port: 443},
		"port":               {Host: "203.0.113.20"},
		"port range":         {Host: "203.0.113.20", Port: 65536},
		"not canonical":      {Host: "2001:DB8::1", Port: 443},
		"same as the target": {Host: "203.0.113.10", Port: 443},
	} {
		bad := standbyForward()
		bad.Standby = &standby
		if bad.Validate() == nil {
			t.Fatal("accepted standby:", name)
		}
	}
	// A forward which does not run names no standby.
	for _, edit := range []func(*ForwardSpec){func(f *ForwardSpec) { f.Blocked = true }, func(f *ForwardSpec) { f.Blocked, f.Retired = true, true }} {
		stopped := standbyForward()
		edit(&stopped)
		if stopped.Validate() == nil {
			t.Fatal("a stopped forward kept its standby")
		}
		stopped.Standby = nil
		if err := stopped.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

// The standby is part of what the agent agreed to: it is hashed, it is absent
// from the wire for forwards without one, and its presence is what makes the
// capability required.
func TestForwardStandbyIsBoundAndOptionalOnTheWire(t *testing.T) {
	plain := standbyForward()
	plain.Standby = nil
	without := &DesiredState{ServerID: 1, Revision: 1, Forwards: []ForwardSpec{plain}}
	with := &DesiredState{ServerID: 1, Revision: 1, Forwards: []ForwardSpec{standbyForward()}}
	other := &DesiredState{ServerID: 1, Revision: 1, Forwards: []ForwardSpec{standbyForward()}}
	other.Forwards[0].Standby.Port = 9443
	if ContentHash(without) == ContentHash(with) || ContentHash(with) == ContentHash(other) {
		t.Fatal("the standby is not part of the content hash")
	}
	if without.UsesForwardFailover() || !with.UsesForwardFailover() {
		t.Fatal("capability use does not follow the standby")
	}
	wire, _ := json.Marshal(without)
	if strings.Contains(string(wire), "standby") {
		t.Fatal("a forward without a standby changed on the wire:", string(wire))
	}
	wire, _ = json.Marshal(with)
	var back DesiredState
	if err := json.Unmarshal(wire, &back); err != nil || back.Forwards[0].Standby == nil || *back.Forwards[0].Standby != *with.Forwards[0].Standby || ContentHash(&back) != ContentHash(with) {
		t.Fatal("standby did not survive the wire", err)
	}
}

func TestStandbyProbeSubject(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// The active and the standby target of one forward are two subjects.
	if err := ValidateProbeResults([]ProbeResult{
		{ID: 1, Revision: 3, Status: ProbeOK, LatencyUS: 900, At: at},
		{Kind: ProbeForwardStandby, ID: 1, Revision: 3, Status: ProbeFail, Reason: "timeout", Failures: 3, At: at},
		{Kind: ProbeForwardStandby, ID: 2, Revision: 1, Status: ProbeUnsupported, Reason: "standby_target", At: at},
	}); err != nil {
		t.Fatal(err)
	}
	if ValidateProbeResults([]ProbeResult{{Kind: ProbeForwardStandby, ID: 1, Status: ProbeOK, At: at}, {Kind: ProbeForwardStandby, ID: 1, Status: ProbeOK, At: at}}) == nil {
		t.Fatal("accepted a standby twice")
	}
	if (ProbeResult{Kind: ProbeForwardStandby, ID: 1 << 24, Status: ProbeOK, At: at}).Validate() == nil {
		t.Fatal("standby id outside the forward range")
	}
	// A standby is probed on schedule only: there is no on-demand request.
	if (ProbeRequest{ID: strings.Repeat("a", 32), Kind: ProbeForwardStandby, Subject: 1}).Validate() == nil {
		t.Fatal("accepted an on-demand standby probe")
	}
}
