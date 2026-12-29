//go:build linux

package agentnet

import (
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"ctlvps/internal/networkconfig"
	"ctlvps/internal/nodecombo"
)

// Opt-in because the actual dedicated unprivileged helper needs a fixture CA
// and a system identity. The runner guarantees a disposable offline container.
func TestNetworkContractContainer(t *testing.T) {
	if os.Getenv("CTLVPS_NETWORK_CONTRACT_TEST") != "1" {
		t.Skip("disposable container required")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 0 {
		t.Fatal("container root required")
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Unrelated-Header") != "" {
			t.Error("arbitrary header escaped the isolated transport allowlist")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"xray": r.Header.Get(nodecombo.XrayHeader), "tls": r.Header.Get(nodecombo.TLSTransportHeader), "version": r.Header.Get(networkconfig.BindingHeader), "egress": r.Header.Get(networkconfig.EgressHeader), "ssh": r.Header.Get(networkconfig.SSHHeader), "forward": r.Header.Get(networkconfig.ForwardHeader), "udp": r.Header.Get(networkconfig.ForwardUDPHeader), "ipv6": r.Header.Get(networkconfig.IPv6IngressHeader), "prefer": r.Header.Get(networkconfig.ResolveStrategyHeader)})
	}))
	srv.Listener.Close()
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatal("fixture requires IPv6 loopback", err)
	}
	srv.Listener = listener
	srv.StartTLS()
	defer srv.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile("/usr/local/share/ca-certificates/ctlvps-network-contract-fixture.crt", cert, 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("update-ca-certificates").CombinedOutput(); err != nil {
		t.Fatalf("fixture CA: %v %s", err, out)
	}
	for _, tc := range []struct {
		method, path, version, want, egress, wantEgress, ipv6, wantIPv6 string
		public                                                          bool
	}{
		{"GET", "/api/agent/v1/desired", "1", "1", "1", "1", "1", "1", false},
		{"GET", "/api/agent/v1/desired", "1", "1", "", "", "", "", false},
		{"GET", "/api/agent/v1/desired", "", "", "", "", "", "", false},
		{"POST", "/api/agent/v1/apply-report", "1", "", "", "", "", "", false},
		{"POST", "/api/agent/v1/heartbeat", "1", "", "1", "", "1", "", false},
		{"GET", "/dl/fixture", "1", "", "1", "", "1", "", true},
	} {
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, nil)
		req.Header.Set(nodecombo.XrayHeader, tc.version)
		req.Header.Set(nodecombo.TLSTransportHeader, tc.version)
		req.Header.Set(networkconfig.BindingHeader, tc.version)
		req.Header.Set(networkconfig.EgressHeader, tc.egress)
		req.Header.Set(networkconfig.IngressHeader, tc.version)
		req.Header.Set(networkconfig.IPv6IngressHeader, tc.ipv6)
		req.Header.Set(networkconfig.ResolveStrategyHeader, tc.version)
		req.Header.Set(networkconfig.SSHHeader, tc.egress)
		req.Header.Set(networkconfig.ForwardHeader, tc.version)
		if tc.version == "1" {
			req.Header.Set(networkconfig.ForwardUDPHeader, "2")
		}
		req.Header.Set("X-Unrelated-Header", "must-not-forward")
		resp, err := (Transport{Public: tc.public, PrivateOrigin: tc.public}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		err = json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		wantTLS := ""
		if tc.path == "/api/agent/v1/desired" || tc.path == "/api/agent/v1/apply-report" {
			wantTLS = tc.version
		}
		if err != nil || got["xray"] != tc.want || got["tls"] != wantTLS || got["version"] != tc.want || got["egress"] != tc.wantEgress || got["ssh"] != tc.wantEgress || got["forward"] != tc.want || got["udp"] != strings.ReplaceAll(tc.want, "1", "2") || got["ipv6"] != tc.wantIPv6 || got["prefer"] != tc.want {
			t.Fatal("isolated worker lost or invented parent capability", got, tc, err)
		}
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/agent/v1/desired", nil)
	req.Header.Set(nodecombo.XrayHeader, "2")
	if _, err := (Transport{}).RoundTrip(req); err == nil || !strings.Contains(err.Error(), "unsupported Xray request version") {
		t.Fatal("unknown Xray request capability accepted", err)
	}
	req.Header.Del(nodecombo.XrayHeader)
	req.Header.Set(networkconfig.BindingHeader, "2")
	if _, err := (Transport{}).RoundTrip(req); err == nil {
		t.Fatal("unknown protocol version accepted")
	}
	req.Header.Set(networkconfig.BindingHeader, "1")
	req.Header.Set(networkconfig.EgressHeader, "2")
	if _, err := (Transport{}).RoundTrip(req); err == nil {
		t.Fatal("unknown egress version accepted")
	}
	req.Header.Set(networkconfig.EgressHeader, "1")
	req.Header.Set(networkconfig.ForwardHeader, "1")
	req.Header.Set(networkconfig.ForwardUDPHeader, "3")
	if _, err := (Transport{}).RoundTrip(req); err == nil {
		t.Fatal("unknown UDP forwarding version accepted")
	}
	req.Header.Set(networkconfig.ForwardUDPHeader, "2")
	req.Header.Del(networkconfig.ForwardHeader)
	if _, err := (Transport{}).RoundTrip(req); err == nil {
		t.Fatal("UDP capability accepted without forwarding capability")
	}
	req.Header.Del(networkconfig.BindingHeader)
	req.Header.Set(networkconfig.EgressHeader, "1")
	if _, err := (Transport{}).RoundTrip(req); err == nil {
		t.Fatal("egress capability accepted without binding capability")
	}
	req.Header.Set(networkconfig.BindingHeader, "1")
	req.Header.Del(networkconfig.EgressHeader)
	req.Header.Del(networkconfig.ForwardUDPHeader)
	req.Header.Set(networkconfig.IPv6IngressHeader, "1")
	if _, err := (Transport{}).RoundTrip(req); err == nil || !strings.Contains(err.Error(), "unsupported IPv6 ingress request version") {
		t.Fatal("IPv6 capability accepted without ingress capability", err)
	}
}
