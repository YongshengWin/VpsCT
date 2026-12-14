package core

import (
	"encoding/json"
	"errors"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/networkconfig"
)

// CompileResourceProxyNode 将受控的节点出站配置（VLESS / Trojan / Hysteria2 / AnyTLS / TUIC / VMess / SS / SOCKS5 / HTTP）
// 与本机隔离拨号、引导 DNS、业务 DNS 及地址族规则合并为标准官方 sing-box 出站配置。
func CompileResourceProxyNode(resource agentproto.ResourceIdentity, cfg networkconfig.ProxyNode, credentials networkconfig.SOCKS5Credentials, transport networkconfig.SOCKS5, outer networkconfig.ResolvedDirect) (SOCKS5Compilation, error) {
	var empty SOCKS5Compilation
	if err := cfg.Validate(); err != nil {
		return empty, err
	}
	if err := credentials.ValidateProxyNode(cfg); err != nil {
		return empty, err
	}
	expectedPurpose := "node"
	if networkconfig.ProxyNodeUDPOnlyWire(cfg.Protocol) {
		expectedPurpose = "node_udp"
	}
	if transport.Purpose != expectedPurpose || transport.ServerPort != cfg.ServerPort || transport.UDP != cfg.UDP {
		return empty, errors.New("节点出口端点与配置不一致")
	}
	compiled, err := CompileResourceSOCKS5(resource, transport, networkconfig.SOCKS5Credentials{}, outer)
	if err != nil {
		return empty, err
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(credentials.OutboundJSON), &parsed); err != nil {
		return empty, errors.New("节点出口出站凭据解析失败")
	}
	// 清除 SOCKS5 专属默认字段，同时保留由 CompileResourceSOCKS5 生成的受控拨号/标签/端点字段。
	delete(compiled.Outbound, "version")
	delete(compiled.Outbound, "udp_over_tcp")
	delete(compiled.Outbound, "username")
	delete(compiled.Outbound, "password")
	delete(compiled.Outbound, "network")

	protected := map[string]bool{
		"tag":                true,
		"server":             true,
		"server_port":        true,
		"connect_timeout":    true,
		"domain_resolver":    true,
		"domain_strategy":    true,
		"routing_mark":       true,
		"bind_interface":     true,
		"inet4_bind_address": true,
		"inet6_bind_address": true,
		"detour":             true,
	}
	for k, v := range parsed {
		if protected[k] {
			continue
		}
		compiled.Outbound[k] = v
	}
	return compiled, nil
}
