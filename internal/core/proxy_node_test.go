package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/corecompat"
	"ctlvps/internal/domain"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/proxynode"
	"ctlvps/internal/subscription"
)

func TestCompileResourceProxyNodeAllProtocolsPassSingBoxCheck(t *testing.T) {
	dns := networkconfig.Resolver{Transport: "udp", Address: "192.0.2.53", Port: 53}
	outerCfg := networkconfig.Direct{Family: "ipv4", DNS: dns}
	snapshot := &agentproto.NetworkSnapshot{
		Version:     1,
		CollectorID: strings.Repeat("a", 32),
		BootID:      "fixture",
		Sequence:    1,
		SampledAt:   time.Now(),
		Status:      "ok",
		Interfaces: []agentproto.NetworkInterface{{
			ID:              strings.Repeat("1", 32),
			Generation:      strings.Repeat("b", 32),
			Name:            "wan0",
			Index:           2,
			Kind:            "ether",
			Up:              true,
			Carrier:         true,
			Addresses:       []string{"192.0.2.1/24"},
			UsableAddresses: []string{"192.0.2.1/24"},
		}},
	}

	mustRaw := func(m map[string]any) json.RawMessage {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	cases := []struct {
		name     string
		wantType string
		node     domain.Node
	}{
		{
			name:     "vless-reality",
			wantType: "vless",
			node: domain.Node{
				ID: 11, Name: "US-Reality", Protocol: domain.ProtocolVLESS, Server: "203.0.113.21", Port: 443,
				Params: mustRaw(map[string]any{
					"uuid": "11111111-1111-1111-1111-111111111111", "flow": "xtls-rprx-vision",
					"tls": true, "servername": "www.example.com", "client-fingerprint": "chrome",
					"reality-opts": map[string]any{"public-key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "short-id": "a1b2c3d4"},
				}),
			},
		},
		{
			name:     "trojan-tls",
			wantType: "trojan",
			node: domain.Node{
				ID: 12, Name: "JP-Trojan", Protocol: domain.ProtocolTrojan, Server: "203.0.113.22", Port: 443,
				Params: mustRaw(map[string]any{"password": "super-secret-password", "sni": "jp.example.com"}),
			},
		},
		{
			name:     "hysteria2",
			wantType: "hysteria2",
			node: domain.Node{
				ID: 13, Name: "US-Hy2", Protocol: domain.ProtocolHysteria2, Server: "203.0.113.23", Port: 49059,
				Params: mustRaw(map[string]any{"password": "hy2-secret-password", "sni": "hy2.example.com", "up": "100 Mbps", "down": "200 Mbps"}),
			},
		},
		{
			name:     "anytls",
			wantType: "anytls",
			node: domain.Node{
				ID: 14, Name: "DE-AnyTLS", Protocol: domain.ProtocolAnyTLS, Server: "203.0.113.24", Port: 32740,
				Params: mustRaw(map[string]any{"password": "anytls-secret-password", "sni": "de.example.com"}),
			},
		},
		{
			name:     "tuic-v5",
			wantType: "tuic",
			node: domain.Node{
				ID: 15, Name: "SG-TUIC", Protocol: domain.ProtocolTUIC, Server: "203.0.113.25", Port: 8443,
				Params: mustRaw(map[string]any{"uuid": "22222222-2222-2222-2222-222222222222", "password": "tuic-secret-password", "sni": "sg.example.com"}),
			},
		},
		{
			name:     "ss-classic",
			wantType: "shadowsocks",
			node: domain.Node{
				ID: 16, Name: "HK-SS", Protocol: domain.ProtocolShadowsocks, Server: "203.0.113.26", Port: 8388,
				Params: mustRaw(map[string]any{"cipher": "aes-256-gcm", "password": "ss-secret-password", "udp": true}),
			},
		},
	}

	sbBin, _ := exec.LookPath("sing-box")
	driver := &SingBox{}
	ds := &agentproto.DesiredState{
		ServerID: 1,
		Versions: map[string]agentproto.CoreVersion{"sing-box": {Version: corecompat.NetworkBaseline}},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outbound, ok := subscription.SingBoxOutbound(proxynode.FromDomain(tc.node), "")
			if !ok {
				t.Fatalf("SingBoxOutbound returned ok=false for %s", tc.name)
			}
			for _, k := range []string{"tag", "detour", "server", "server_port", "server_ports"} {
				delete(outbound, k)
			}
			rawOut, err := json.Marshal(outbound)
			if err != nil {
				t.Fatal(err)
			}
			cfg := networkconfig.ProxyNode{
				NodeID:                tc.node.ID,
				Protocol:              tc.node.Protocol,
				Server:                tc.node.Server,
				ServerPort:            tc.node.Port,
				UDP:                   true,
				Family:                "ipv4",
				DNS:                   dns,
				Outer:                 outerCfg,
				ConnectTimeoutSeconds: 10,
			}
			creds := networkconfig.SOCKS5Credentials{OutboundJSON: string(rawOut)}
			if err := creds.ValidateProxyNode(cfg); err != nil {
				t.Fatalf("ValidateProxyNode failed: %v", err)
			}

			policy := networkconfig.Node{
				ListenMode:      "all",
				AdvertiseMode:   "inherit",
				OnUnavailable:   "block",
				EgressProfileID: 100 + int64(i),
				EgressRevision:  1,
			}
			resolved, err := netinventory.ResolveSOCKS5(policy, cfg.Transport(), snapshot, true, time.Now())
			if err != nil {
				t.Fatalf("ResolveSOCKS5 failed: %v", err)
			}
			nodeSpec := specFor(t, domain.Server{ID: 1, PublicHost: "entry.example.test", CoreMode: domain.CoreModeStable}, int64(200+i), "ss", 20000+i, false)
			nodeSpec.Network = &agentproto.NodeNetworkSpec{
				Policy:    policy,
				ProxyNode: &agentproto.ProxyNodeEgress{Config: cfg, Credentials: creds},
			}
			nodeSpec.RuntimeNetwork = &resolved

			compiled, err := driver.BuildConfig(ds, []agentproto.NodeSpec{nodeSpec})
			if err != nil {
				t.Fatalf("BuildConfig(%s) failed: %v", tc.name, err)
			}
			outs := compiled["outbounds"].([]any)
			firstOut := outs[0].(map[string]any)
			if firstOut["type"] != tc.wantType {
				t.Fatalf("expected outbound type %s, got %v", tc.wantType, firstOut["type"])
			}
			if firstOut["server"] != tc.node.Server || firstOut["server_port"] != tc.node.Port {
				t.Fatalf("unexpected outbound endpoint: %v:%v", firstOut["server"], firstOut["server_port"])
			}

			if sbBin != "" {
				// macOS 下 sing-box check 不支持 Linux 专属 routing_mark，校验副本移除该字段以验证协议出站语法
				if runtime.GOOS != "linux" {
					stripRoutingMark(compiled)
				}
				rawCfg, err := json.Marshal(compiled)
				if err != nil {
					t.Fatal(err)
				}
				p := filepath.Join(t.TempDir(), tc.name+".json")
				if err := os.WriteFile(p, rawCfg, 0600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(sbBin, "check", "-c", p).CombinedOutput(); err != nil {
					t.Fatalf("sing-box check failed for %s: %v\n%s", tc.name, err, string(out))
				}
			}
		})
	}
}

func stripRoutingMark(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "routing_mark")
		for _, val := range x {
			stripRoutingMark(val)
		}
	case []any:
		for _, item := range x {
			stripRoutingMark(item)
		}
	}
}
