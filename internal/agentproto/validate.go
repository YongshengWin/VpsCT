package agentproto

import (
	"crypto/sha256"
	"ctlvps/internal/agentbudget"
	"ctlvps/internal/corecompat"
	"ctlvps/internal/mieruconfig"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/wgconfig"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ValidateDesired is repeated at the final privileged execution boundary.
// UsesForwardNftables reports whether a forward, live or awaiting cleanup,
// names the kernel engine.
func (d *DesiredState) UsesForwardNftables() bool {
	for _, f := range d.Forwards {
		if f.Engine == networkconfig.ForwardEngineNftables {
			return true
		}
	}
	return false
}

// UsesForwardLimit reports whether a forward carries a bandwidth ceiling an
// agent without that capability would silently ignore.
func (d *DesiredState) UsesForwardLimit() bool {
	for _, f := range d.Forwards {
		if f.Limit != nil {
			return true
		}
	}
	return false
}

// UsesForwardFailover reports whether a forward names a standby target.
func (d *DesiredState) UsesForwardFailover() bool {
	for _, f := range d.Forwards {
		if f.Standby != nil {
			return true
		}
	}
	return false
}

// UsesResolveStrategy reports whether the state carries a resolve strategy an
// agent without that capability would silently ignore.
func (d *DesiredState) UsesResolveStrategy() bool {
	if d.ResolveStrategy != "" {
		return true
	}
	for _, n := range d.Nodes {
		if n.ResolveStrategy != "" {
			return true
		}
	}
	return false
}

func ValidateDesired(d *DesiredState, serverID, lastRevision int64, lastHash string) error {
	if d == nil || d.ServerID != serverID || d.Revision < 1 || d.Revision < lastRevision || (d.Revision == lastRevision && lastHash != "" && d.Hash != lastHash) {
		return errors.New("配置身份或代次无效")
	}
	if len(d.Nodes) > 2048 || len(d.Hash) != 64 || d.Hash != ContentHash(d) {
		return errors.New("配置大小或摘要无效")
	}
	if d.ForwardNftablesVersion != 0 && (d.ForwardNftablesVersion != networkconfig.ForwardNftablesVersion || !d.UsesForwardNftables()) {
		return errors.New("nftables 固定转发能力声明无效")
	}
	if d.ForwardUDPVersion < 0 || d.ForwardUDPVersion > networkconfig.ForwardUDPVersion {
		return errors.New("UDP 会话管理版本不支持")
	}
	if d.NATVersion != 0 && d.NATVersion != NATVersion || d.NAT != nil && d.NATVersion != NATVersion {
		return errors.New("NAT 面板配置缺少受支持的版本声明")
	}
	if d.NAT != nil {
		if err := d.NAT.Validate(); err != nil {
			return err
		}
	}
	if d.TLSTransportVersion != 0 && d.TLSTransportVersion != TLSTransportVersion {
		return errors.New("普通 TLS 传输能力版本无效")
	}
	if d.XrayVersion != 0 && d.XrayVersion != XrayVersion {
		return errors.New("Xray 能力版本无效")
	}
	if d.MitaVersion != 0 && d.MitaVersion != 1 {
		return errors.New("mita 能力版本无效")
	}
	if d.NetworkForwardVersion != 0 && (d.NetworkForwardVersion != NetworkForwardVersion || d.NetworkBindingVersion != NetworkBindingVersion) {
		return errors.New("不支持的固定转发版本或缺少网络绑定声明")
	}
	if len(d.Forwards) > agentbudget.ActiveForwards || (len(d.Forwards) > 0 && d.NetworkForwardVersion != NetworkForwardVersion) {
		return errors.New("固定转发数量或版本声明无效")
	}
	if d.NetworkBindingVersion != 0 && d.NetworkBindingVersion != NetworkBindingVersion {
		return errors.New("不支持的网络绑定配置版本")
	}
	overrides := make([]string, 0, len(d.Nodes))
	for _, n := range d.Nodes {
		overrides = append(overrides, n.ResolveStrategy)
	}
	if !networkconfig.ValidWireStrategy(d.ResolveStrategy, d.IPv4Only, overrides...) {
		return errors.New("解析策略无效或与仅 IPv4 冲突")
	}
	if d.IPv6IngressVersion != 0 && (d.IPv6IngressVersion != networkconfig.IPv6IngressVersion || d.NetworkBindingVersion != NetworkBindingVersion) {
		return errors.New("仅 IPv6 接入能力版本无效")
	}
	if d.NetworkIngressVersion != 0 && (d.NetworkIngressVersion != NetworkIngressVersion || d.NetworkBindingVersion != NetworkBindingVersion) {
		return errors.New("不支持的入口来源策略版本")
	}
	if d.NetworkEgressVersion != 0 && (d.NetworkEgressVersion != NetworkEgressVersion || d.NetworkBindingVersion != NetworkBindingVersion) {
		return errors.New("不支持的中转出口配置版本或缺少网络绑定声明")
	}
	if d.NetworkWireGuardVersion != 0 && (d.NetworkWireGuardVersion != NetworkWireGuardVersion || d.NetworkEgressVersion != NetworkEgressVersion) {
		return errors.New("WireGuard 中转协议版本无效")
	}
	if d.NetworkSSHVersion != 0 && (d.NetworkSSHVersion != NetworkSSHVersion || d.NetworkEgressVersion != NetworkEgressVersion) {
		return errors.New("SSH 中转协议版本无效")
	}
	if d.NetworkGeneration < 0 || d.NetworkGeneration > 1<<53-1 || (d.NetworkGeneration > 0 && d.NetworkBindingVersion != NetworkBindingVersion) {
		return errors.New("网络配置代次或版本声明无效")
	}
	if d.Tuning.MemoryMaxMB < 0 || d.Tuning.MemoryMaxMB > 65536 || d.Tuning.GoMemLimitMB < 0 || d.Tuning.GoMemLimitMB > 65536 || d.Tuning.LimitNOFILE < 0 || d.Tuning.LimitNOFILE > 1048576 || d.Tuning.RestartSec < 0 || d.Tuning.RestartSec > 300 {
		return errors.New("调优参数超出本机允许范围")
	}
	if d.Connlog.BatchSize < 0 || d.Connlog.BatchSize > 10000 || d.Connlog.MaxBufferMB < 0 || d.Connlog.MaxBufferMB > 64 || d.Connlog.FlushSec < 0 || d.Connlog.FlushSec > 3600 {
		return errors.New("日志参数越界")
	}
	ids := map[int64]bool{}
	ports := map[int]bool{}
	for _, n := range d.Nodes {
		if n.NodeID < 1 || ids[n.NodeID] || n.ListenPort < 1 || n.ListenPort > 65535 || ports[n.ListenPort] {
			return errors.New("节点标识或端口无效")
		}
		ids[n.NodeID] = true
		ports[n.ListenPort] = true
		if n.Protocol == "vless" && n.Cert != nil && !NeedsTLSTransport(n.Protocol, n.Params) {
			return errors.New("VLESS 普通证书必须声明 TLS 传输配置")
		}
		if NeedsTLSTransport(n.Protocol, n.Params) {
			if n.Cert != nil && (n.Cert.CertPath != "" || n.Cert.KeyPath != "") {
				return errors.New("TLS 证书文件路径只能由 agent 本机解析")
			}
			if err := ValidateTLSTransportNode(d, n); err != nil {
				return err
			}
		}
		if n.Core == "xray" || n.Protocol == "vless" && n.Params["network"] == "xhttp" {
			if err := ValidateXrayNode(d, n); err != nil {
				return err
			}
		}
		if n.Core != "singbox" && n.Core != "snell" && n.Core != "mieru" && n.Core != "xray" {
			return errors.New("不支持的代理内核")
		}
		if n.Core == "snell" && n.Protocol != "snell" {
			return errors.New("协议与内核不一致")
		}
		if n.Core == "mieru" || n.Protocol == "mieru" {
			if d.MitaVersion != 1 {
				return errors.New("mita 缺少能力版本声明")
			}
			if n.Core != "mieru" || n.Protocol != "mieru" || n.ListenPort < 1025 {
				return errors.New("mieru 内核、端口或网络策略不受支持")
			}
			if _, err := mieruconfig.Decode(n.Params); err != nil {
				return err
			}
		}
		if n.Protocol == "wireguard" {
			if n.Core != "singbox" || n.Network != nil || d.NetworkWireGuardVersion != NetworkWireGuardVersion {
				return errors.New("WireGuard 接入能力或配置无效")
			}
			if _, err := wgconfig.DecodeServer(n.Params); err != nil {
				return err
			}
		}
		if err := ValidateParams(n.Params, 0); err != nil {
			return err
		}
		if n.Network != nil {
			if d.NetworkBindingVersion != NetworkBindingVersion {
				return errors.New("网络绑定配置缺少版本声明")
			}
			if n.Network.Policy.IngressFamily == "ipv6" && (d.IPv6IngressVersion != networkconfig.IPv6IngressVersion || n.Core != "singbox" || d.NAT != nil) {
				return errors.New("仅 IPv6 节点需要兼容的独立公网 sing-box 部署")
			}
			if n.Network.Policy.Ingress != nil && d.NetworkIngressVersion != NetworkIngressVersion {
				return errors.New("入口来源策略缺少独立版本声明")
			}
			if n.Core != "singbox" && (n.Network.Policy.EgressProfileID != 0 || n.Network.OuterBinding() != nil || n.Network.HasTransport()) {
				return errors.New("独立内核仅支持指定监听")
			}
			if err := n.Network.Validate(); err != nil {
				return err
			}
			if !n.Blocked && n.Network.SS2022 != nil && !corecompat.SS2022Outbound(d.Versions["sing-box"].Version) {
				return errors.New(corecompat.SS2022Requirement)
			}
			if n.Network.WireGuard != nil && d.NetworkWireGuardVersion != NetworkWireGuardVersion {
				return errors.New("WireGuard 中转缺少独立版本声明")
			}
			if n.Network.SSH != nil && d.NetworkSSHVersion != NetworkSSHVersion {
				return errors.New("SSH 中转缺少独立版本声明")
			}
			if n.Network.HasTransport() && (d.NetworkEgressVersion != NetworkEgressVersion || n.Core != "singbox") {
				return errors.New("SOCKS5 出口缺少版本声明或使用了不支持的内核")
			}
		}
		if n.Cert != nil && n.Cert.Mode != "self_signed" && n.Cert.Mode != "acme" && n.Cert.Mode != "external" {
			return errors.New("证书模式无效")
		}
	}
	forwardIDs := map[int64]bool{}
	udpSessions := 0
	for _, f := range d.Forwards {
		if !f.Blocked {
			if f.Config.MaxUDPSessions > agentbudget.ForwardUDPPerListener {
				return errors.New("UDP 转发会话上限超过官方内核容量 1024")
			}
			udpSessions += f.Config.MaxUDPSessions
			if udpSessions > agentbudget.ForwardUDPSessions {
				return errors.New("UDP 转发总会话预算超过服务器上限")
			}
		}
		kernel := f.Engine == networkconfig.ForwardEngineNftables
		if f.Engine != "" && !kernel {
			return errors.New("固定转发引擎无效")
		}
		if kernel && d.ForwardNftablesVersion != networkconfig.ForwardNftablesVersion {
			return errors.New("nftables 固定转发缺少能力声明")
		}
		if kernel && !f.Blocked {
			if err := f.KernelEligible(); err != nil {
				return err
			}
		}
		if !kernel && !f.Blocked && f.Config.Network != "tcp" && d.ForwardUDPVersion != networkconfig.ForwardUDPVersion {
			return errors.New("UDP 固定转发缺少会话管理版本")
		}
		if err := f.Validate(); err != nil {
			return err
		}
		if !f.Blocked && f.SS2022 != nil && !corecompat.SS2022Outbound(d.Versions["sing-box"].Version) {
			return errors.New(corecompat.SS2022Requirement)
		}
		if !kernel && !f.Blocked && f.Config.Network != "tcp" && !corecompat.UDPForward(d.Versions["sing-box"].Version) {
			return errors.New(corecompat.UDPForwardUnavailable)
		}
		if forwardIDs[f.ForwardID] || ports[f.Config.ListenPort] {
			return errors.New("重复转发身份或跨资源端口冲突")
		}
		if f.HasTransport() && d.NetworkEgressVersion != NetworkEgressVersion {
			return errors.New("固定转发中转缺少出口能力声明")
		}
		if f.SSH != nil && d.NetworkSSHVersion != NetworkSSHVersion {
			return errors.New("固定转发 SSH 中转缺少能力声明")
		}
		if f.WireGuard != nil && d.NetworkWireGuardVersion != NetworkWireGuardVersion {
			return errors.New("固定转发 WireGuard 中转缺少能力声明")
		}
		forwardIDs[f.ForwardID], ports[f.Config.ListenPort] = true, true
		if !f.Blocked {
			if err := f.ValidateTargetSelection(); err != nil {
				return err
			}
		}
	}
	return nil
}

func ValidateParams(v any, depth int) error {
	if depth > 16 {
		return errors.New("参数嵌套过深")
	}
	switch x := v.(type) {
	case string:
		if len(x) > 16384 || strings.ContainsAny(x, "\x00\r\n") {
			return errors.New("参数包含非法字符或过长")
		}
	case map[string]any:
		if len(x) > 128 {
			return errors.New("参数过多")
		}
		for k, v := range x {
			if len(k) > 128 || strings.ContainsAny(k, "\x00\r\n") {
				return errors.New("参数名无效")
			}
			if err := ValidateParams(v, depth+1); err != nil {
				return err
			}
		}
	case []any:
		if len(x) > 2048 {
			return errors.New("参数集合过大")
		}
		for _, v := range x {
			if err := ValidateParams(v, depth+1); err != nil {
				return err
			}
		}
	case nil, bool, int, int64, float64, json.Number:
	default:
		return errors.New("不支持的参数类型")
	}
	return nil
}

// ContentHash binds every desired-state field other than versioning metadata.
func ContentHash(d *DesiredState) string {
	cp := *d
	cp.Revision = 0
	cp.Hash = ""
	cp.GeneratedAt = time.Time{}
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
