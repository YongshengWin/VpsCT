package networkconfig

import (
	"errors"
	"net/netip"
)

// ValidForwardEngine checks a requested engine.
func ValidForwardEngine(engine string) bool {
	return engine == ForwardEngineAuto || engine == ForwardEngineSingBox || engine == ForwardEngineNftables
}

// Forward egress kinds as far as engine selection cares.
const (
	ForwardEgressDefault = ""       // the host's default route
	ForwardEgressDirect  = "direct" // a direct interface or source address
	ForwardEgressProxied = "proxy"  // SOCKS5, SS-2022, SSH, WireGuard or a proxy node
)

// KernelEligible reports why the kernel cannot carry this forward by itself,
// or nil. It judges the stored configuration only: whether the host's
// firewall and routes allow it is decided on the host.
//
// The kernel engine is IPv4 destination NAT. It has no resolver, no proxy
// client and no per-address listener, so everything that needs one stays on
// the shared sing-box process.
func (f Forward) KernelEligible(egress string, direct *Direct) error {
	if err := f.Validate(); err != nil {
		return err
	}
	if f.ListenMode != "all" {
		return errors.New("nftables 引擎只支持监听全部地址；指定监听地址或接口的转发由 sing-box 承载")
	}
	ip, err := HostAddress(f.TargetHost)
	if err != nil {
		return errors.New("nftables 引擎的目标须为 IPv4 地址；域名目标需要解析，由 sing-box 承载")
	}
	if !ip.Is4() {
		return errors.New("nftables 引擎目前只转发 IPv4 目标；IPv6 目标由 sing-box 承载")
	}
	if _, err := f.LiteralTarget(); err != nil {
		return errors.New("nftables 引擎只转发公网 IPv4 目标；内网或受限目标需要本机授权，由 sing-box 承载")
	}
	if f.SourceMode == "cidr" && len(f.KernelSources()) == 0 {
		return errors.New("nftables 引擎只接受 IPv4 客户端，来源地址段里没有 IPv4 网段")
	}
	switch egress {
	case ForwardEgressDefault:
	case ForwardEgressDirect:
		if direct == nil || direct.Family == "ipv6" {
			return errors.New("nftables 引擎只转发 IPv4，所选直连出口不提供 IPv4")
		}
	default:
		return errors.New("nftables 引擎只能走本机默认路由或直连接口；SOCKS5、Shadowsocks 2022、SSH、WireGuard 与代理节点出口由 sing-box 承载")
	}
	return nil
}

// KernelSources are the IPv4 source prefixes of a restricted forward.
func (f Forward) KernelSources() []netip.Prefix {
	var out []netip.Prefix
	for _, raw := range f.SourceCIDRs {
		if p, err := netip.ParsePrefix(raw); err == nil && p.Addr().Is4() {
			out = append(out, p.Masked())
		}
	}
	return out
}
