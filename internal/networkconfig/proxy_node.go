package networkconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"strings"
)

// ProxyNode 表示引用面板内已有节点（自己其他服务器部署或外部导入）作为服务端 sing-box 出站落地。
// 完整协议参数与凭据（UUID、密码、Reality 公钥等）仅保存在加密凭据存储与认证 agent 载荷中，
// 不出现在公开配置响应或客户端订阅里。
type ProxyNode struct {
	NodeID                int64    `json:"node_id"`
	Protocol              string   `json:"protocol"` // vless | trojan | hysteria2 | anytls | tuic | vmess | ss | socks5 | http
	Server                string   `json:"server"`
	ServerPort            int      `json:"server_port"`
	UDP                   bool     `json:"udp"`
	Family                string   `json:"family"`
	DNS                   Resolver `json:"dns"`
	Outer                 Direct   `json:"outer"`
	ConnectTimeoutSeconds int      `json:"connect_timeout_seconds"`
}

// ProxyNodeSingBoxType 返回节点协议对应的官方 sing-box outbound type。
func ProxyNodeSingBoxType(protocol string) (string, bool) {
	switch protocol {
	case "vless", "trojan", "hysteria2", "anytls", "tuic", "vmess", "http":
		return protocol, true
	case "ss":
		return "shadowsocks", true
	case "socks5":
		return "socks", true
	default:
		return "", false
	}
}

// ProxyNodeUDPOnlyWire 表示外层传输仅使用 UDP（无 TCP 连接）。
func ProxyNodeUDPOnlyWire(protocol string) bool {
	return protocol == "hysteria2" || protocol == "tuic"
}

func (p ProxyNode) Transport() SOCKS5 {
	purpose := "node"
	if ProxyNodeUDPOnlyWire(p.Protocol) {
		purpose = "node_udp"
	}
	return SOCKS5{
		Purpose:               purpose,
		Server:                p.Server,
		ServerPort:            p.ServerPort,
		Authentication:        "none",
		UDP:                   p.UDP,
		Family:                p.Family,
		DNS:                   p.DNS,
		Outer:                 p.Outer,
		ConnectTimeoutSeconds: p.ConnectTimeoutSeconds,
	}
}

func (p ProxyNode) Validate() error {
	if p.NodeID < 1 || p.NodeID > 1<<53-1 {
		return errors.New("节点出口必须指定有效的目标节点 ID")
	}
	if _, ok := ProxyNodeSingBoxType(p.Protocol); !ok {
		return errors.New("该节点协议暂不支持作为服务端出站落地")
	}
	if ProxyNodeUDPOnlyWire(p.Protocol) && !p.UDP {
		return errors.New("Hysteria2 / TUIC 节点出口必须启用 UDP")
	}
	return p.Transport().Validate()
}

var proxyNodeForbiddenKeys = map[string]bool{
	"tag":                true,
	"detour":             true,
	"bind_interface":     true,
	"inet4_bind_address": true,
	"inet6_bind_address": true,
	"routing_mark":       true,
	"domain_resolver":    true,
	"domain_strategy":    true,
	"server":             true,
	"server_port":        true,
	"server_ports":       true,
}

func (c SOCKS5Credentials) ValidateProxyNode(p ProxyNode) error {
	if c.Username != "" || c.Password != "" || c.PrivateKey != "" || c.PrivateKeyPassphrase != "" || c.WireGuardPrivateKey != "" || c.WireGuardPresharedKey != "" {
		return errors.New("节点出口凭据字段无效")
	}
	if len(c.OutboundJSON) == 0 || len(c.OutboundJSON) > 16384 {
		return errors.New("节点出口出站凭据缺失或超出大小限制")
	}
	wantType, ok := ProxyNodeSingBoxType(p.Protocol)
	if !ok {
		return errors.New("节点出口协议无效")
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(c.OutboundJSON), &obj); err != nil || len(obj) == 0 {
		return errors.New("节点出口出站凭据格式无效")
	}
	gotType, _ := obj["type"].(string)
	if gotType != wantType {
		return errors.New("节点出口出站类型与声明协议不一致")
	}
	for k := range obj {
		if proxyNodeForbiddenKeys[k] {
			return errors.New("节点出口凭据不能覆盖受控拨号或端点字段")
		}
	}
	return nil
}

func DecodeProxyNode(raw []byte) (ProxyNode, error) {
	var p ProxyNode
	if len(raw) == 0 || len(raw) > 16384 {
		return p, errors.New("节点出口配置大小无效")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil || d.Decode(new(any)) != io.EOF {
		return ProxyNode{}, errors.New("节点出口配置字段无效")
	}
	if err := p.Validate(); err != nil {
		return ProxyNode{}, err
	}
	if ip, err := netip.ParseAddr(p.Server); err == nil {
		p.Server = ip.String()
	} else {
		p.Server = strings.ToLower(strings.TrimSuffix(p.Server, "."))
	}
	return p, nil
}
