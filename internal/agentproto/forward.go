package agentproto

import (
	"errors"

	"ctlvps/internal/networkconfig"
)

const NetworkForwardVersion = networkconfig.ForwardVersion
const NetworkForwardHeader = networkconfig.ForwardHeader

// ForwardSpec belongs to its own resource collection; it is never injected
// into Nodes or given a ShareID. Runtime observations cannot cross the wire.
type ForwardSpec struct {
	ForwardID int64                 `json:"forward_id"`
	Revision  int64                 `json:"revision"`
	Config    networkconfig.Forward `json:"config"`
	Direct    *networkconfig.Direct `json:"direct,omitempty"`
	SOCKS5    *SOCKS5Egress         `json:"socks5,omitempty"`
	SS2022    *SS2022Egress         `json:"ss2022,omitempty"`
	SSH       *SSHEgress            `json:"ssh,omitempty"`
	WireGuard *WireGuardEgress      `json:"wireguard,omitempty"`
	ProxyNode *ProxyNodeEgress      `json:"proxy_node,omitempty"`
	Blocked   bool                  `json:"blocked"`
	Retired   bool                  `json:"retired,omitempty"`
	// Engine is empty for the shared sing-box process, which keeps the wire
	// form of every such forward unchanged, or "nftables".
	Engine string `json:"engine,omitempty"`
	// Limit is absent for a forward without a bandwidth ceiling, which keeps
	// the wire form of every such forward unchanged.
	Limit *networkconfig.ForwardLimit `json:"limit,omitempty"`
	// Standby is the configured target the forward is not using right now.
	// It is probed, never forwarded to; Config always names the active one.
	Standby        *ForwardStandby              `json:"standby,omitempty"`
	RuntimeNetwork *networkconfig.Resolved      `json:"-"`
	ForwardGrants  []networkconfig.ForwardGrant `json:"-"`
}

// ForwardStandby is the other target of a forward with failover. Only
// literal addresses are accepted: a standby is not resolved.
type ForwardStandby struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// Validate checks the standby against the forward it belongs to.
func (s ForwardStandby) Validate(config networkconfig.Forward) error {
	ip, err := networkconfig.HostAddress(s.Host)
	if err != nil || ip.String() != s.Host || s.Port < 1 || s.Port > 65535 {
		return errors.New("转发备用目标须为规范的 IP 地址和 1–65535 的端口")
	}
	if s.Host == config.TargetHost && s.Port == config.TargetPort {
		return errors.New("转发备用目标不能与当前目标相同")
	}
	return nil
}

// StandbyConfig is the forward as it would be with the standby as target.
func (f ForwardSpec) StandbyConfig() networkconfig.Forward {
	config := f.Config
	if f.Standby != nil {
		config.TargetHost, config.TargetPort = f.Standby.Host, f.Standby.Port
	}
	return config
}

func (f ForwardSpec) Validate() error {
	if _, err := (ResourceIdentity{Kind: "forward", ID: f.ForwardID}).Mark(); err != nil {
		return err
	}
	if f.Revision < 1 || f.Revision > 4096 || (f.Retired && !f.Blocked) {
		return errors.New("转发版本或退役状态无效")
	}
	if err := f.Config.Validate(); err != nil {
		return err
	}
	if f.Limit != nil {
		if err := f.Limit.Validate(); err != nil || f.Limit.Unlimited() {
			return errors.New("转发限速无效")
		}
	}
	if f.Standby != nil {
		if f.Blocked || f.Retired {
			return errors.New("已停用或退役的转发不携带备用目标")
		}
		if err := f.Standby.Validate(f.Config); err != nil {
			return err
		}
	}
	count := 0
	for _, present := range []bool{f.Direct != nil, f.SOCKS5 != nil, f.SSH != nil, f.WireGuard != nil, f.SS2022 != nil, f.ProxyNode != nil} {
		if present {
			count++
		}
	}
	if count > 1 || (f.Config.EgressProfileID == 0) != (count == 0) {
		return errors.New("转发出口版本与配置不一致")
	}
	if f.ProxyNode != nil {
		if err := f.ProxyNode.Config.Validate(); err != nil {
			return err
		}
		return f.ProxyNode.Credentials.ValidateProxyNode(f.ProxyNode.Config)
	}
	if f.SOCKS5 != nil {
		if err := f.SOCKS5.Config.Validate(); err != nil {
			return err
		}
		return f.SOCKS5.Credentials.Validate(f.SOCKS5.Config.Authentication)
	}
	if f.SS2022 != nil {
		if err := f.SS2022.Config.Validate(); err != nil {
			return err
		}
		return f.SS2022.Credentials.ValidateSS2022(f.SS2022.Config.Method)
	}
	if f.SSH != nil {
		if err := f.SSH.Config.Validate(); err != nil {
			return err
		}
		return f.SSH.Credentials.ValidateSSH(f.SSH.Config)
	}
	if f.WireGuard != nil {
		return f.WireGuard.Credentials.ValidateWireGuard(f.WireGuard.Config)
	}
	if f.Direct != nil {
		return f.Direct.Validate()
	}
	return nil
}

func (f ForwardSpec) HasTransport() bool {
	return f.SOCKS5 != nil || f.SSH != nil || f.WireGuard != nil || f.SS2022 != nil || f.ProxyNode != nil
}

func (f ForwardSpec) TransportConfig() (networkconfig.SOCKS5, bool) {
	if f.ProxyNode != nil {
		return f.ProxyNode.Config.Transport(), true
	}
	if f.SS2022 != nil {
		return f.SS2022.Config.Transport(), true
	}
	if f.SOCKS5 != nil {
		return f.SOCKS5.Config, true
	}
	if f.SSH != nil {
		return f.SSH.Config.Transport(), true
	}
	if f.WireGuard != nil {
		return f.WireGuard.Config.Transport(), true
	}
	return networkconfig.SOCKS5{}, false
}

func (f ForwardSpec) OuterBinding() *networkconfig.Direct {
	if f.ProxyNode != nil {
		return &f.ProxyNode.Config.Outer
	}
	if f.SS2022 != nil {
		return &f.SS2022.Config.Outer
	}
	if f.SOCKS5 != nil {
		return &f.SOCKS5.Config.Outer
	}
	if f.SSH != nil {
		return &f.SSH.Config.Outer
	}
	if f.WireGuard != nil {
		return &f.WireGuard.Config.Outer
	}
	return f.Direct
}

// ValidateTargetSelection admits only the configurations the agent can resolve.
// Runtime inventory, DNS answers and leases are checked locally before apply.
func (f ForwardSpec) ValidateTargetSelection() error {
	if err := f.Validate(); err != nil {
		return err
	}
	if f.HasTransport() {
		cfg, _ := f.TransportConfig()
		if f.Config.Network != "tcp" && (f.SSH != nil || !cfg.UDP) {
			return errors.New("UDP 固定转发需要支持 UDP 的中转出口")
		}
		ip, err := networkconfig.HostAddress(cfg.Server)
		if err != nil {
			return errors.New("固定转发中转端点须使用公网字面量 IP")
		}
		if err = (networkconfig.ResolvedSOCKS5{Purpose: cfg.Purpose, Address: ip.String(), Port: cfg.ServerPort, UDP: cfg.UDP}).Validate(); err != nil {
			return err
		}
		if _, err = networkconfig.HostAddress(f.Config.TargetHost); err != nil {
			return errors.New("中转出口的固定目标目前须使用字面量 IP")
		}
	}
	if _, err := networkconfig.HostAddress(f.Config.TargetHost); err == nil {
		ip, _ := networkconfig.HostAddress(f.Config.TargetHost)
		if f.Config.Network == "tcp" && networkconfig.NeedsTransportGrant(ip) {
			return nil
		} // root authorization is agent-local
		_, err = f.Config.LiteralTarget()
		return err
	}
	if f.Direct == nil {
		return errors.New("域名目标需要选择带 DNS 的直连出口")
	}
	// Reuse the public endpoint policy without any private transport grant.
	return (networkconfig.ResolvedSOCKS5{Address: f.Direct.DNS.Address, Port: f.Direct.DNS.Port}).Validate()
}

// KernelEligible reports why the nftables engine cannot carry the forward.
func (f ForwardSpec) KernelEligible() error {
	egress := networkconfig.ForwardEgressDefault
	switch {
	case f.HasTransport() || f.SS2022 != nil || f.SSH != nil || f.WireGuard != nil || f.ProxyNode != nil || f.SOCKS5 != nil:
		egress = networkconfig.ForwardEgressProxied
	case f.Direct != nil:
		egress = networkconfig.ForwardEgressDirect
	case f.Config.EgressProfileID != 0:
		egress = networkconfig.ForwardEgressProxied
	}
	return f.Config.KernelEligible(egress, f.Direct)
}
