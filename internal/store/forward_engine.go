package store

import (
	"context"
	"errors"

	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

// ForwardEngineChoice explains which engine carries a forward and why.
type ForwardEngineChoice struct {
	// Requested is what the operator asked for: auto, singbox or nftables.
	Requested string `json:"requested"`
	// Effective is the engine the forward is delivered by.
	Effective string `json:"effective"`
	// Reason says why Effective was chosen, in particular by auto.
	Reason string `json:"reason"`
	// Previous is the engine in use before this change, when it differs.
	Previous string `json:"previous,omitempty"`
	// Unavailable says why the requested engine cannot carry the forward.
	Unavailable string `json:"unavailable,omitempty"`
	// Differences are the behaviours of Effective that differ from the
	// sing-box engine. They are stated, not hidden behind the same form.
	Differences []string `json:"differences,omitempty"`
}

// ForwardKernelDifferences is what an operator has to know before moving a
// forward into the kernel. Every line is a property of the rules the agent
// installs; none is a performance claim.
var ForwardKernelDifferences = []string{
	"只转发 IPv4：客户端与目标都必须是 IPv4，IPv6 客户端连到该端口不会被转发",
	"只接受从“到目标的路由接口”（通常即默认路由接口）进入的连接，出站也走同一接口；不做策略路由",
	"目标看到的源地址是本机接口地址（或直连出口指定的 IPv4 源地址），与 sing-box 相同，不保留客户端地址",
	"连接数与 UDP 会话上限由内核 conntrack 计数：超出后新连接被丢弃，客户端表现为超时而不是被拒绝",
	"任一内核转发变更都会重建规则：已建立的连接不中断，但上限只统计重建之后新建立的连接",
	"UDP 会话按设定的空闲时间由 conntrack 超时回收；没有 sing-box 的会话上报，面板不显示该转发的 UDP 活跃会话数",
	"连接不在本机终结：内核逐包改写地址后转发，没有代理进程的连接缓冲与超时行为",
	"流量按转发的每个数据包计入同一组入站/出站计数，口径与 sing-box 一致（含 IP 与传输层头部）",
	"启用时只打开所用接口的 IPv4 转发开关（不改全局开关），最后一条内核转发移除后恢复原值",
	"本机防火墙的转发链默认拒绝（如 Docker、ufw、firewalld）时无法使用，agent 不会改动外部规则",
}

// forwardEgressKind loads what engine selection needs to know of the egress.
func (s *Store) forwardEgressKind(ctx context.Context, q querier, f domain.PortForward) (string, *networkconfig.Direct, error) {
	if f.Config.EgressProfileID == 0 {
		return networkconfig.ForwardEgressDefault, nil, nil
	}
	var raw, kind string
	err := q.QueryRowContext(ctx, `SELECT r.config,p.kind FROM egress_profile_revisions r JOIN egress_profiles p ON p.id=r.profile_id WHERE r.profile_id=? AND r.revision=? AND r.server_id=?`,
		f.Config.EgressProfileID, f.Config.EgressRevision, f.ServerID).Scan(&raw, &kind)
	if err != nil {
		return "", nil, err
	}
	if kind != "direct" {
		return networkconfig.ForwardEgressProxied, nil, nil
	}
	direct, err := networkconfig.DecodeDirect([]byte(raw))
	if err != nil {
		return "", nil, err
	}
	return networkconfig.ForwardEgressDirect, &direct, nil
}

// kernelHostReady reports why this server's agent cannot carry a forward in
// the kernel right now, or nil.
func kernelHostReady(state networkReadinessState, direct *networkconfig.Direct) error {
	if state.view.ForwardNftablesVersion != networkconfig.ForwardNftablesVersion {
		return errors.New("agent 尚不支持 nftables 内核转发，请先升级 agent")
	}
	kernel := state.forwardKernel
	if kernel == nil {
		return errors.New("agent 尚未上报内核转发的就绪状态")
	}
	if !kernel.Ready {
		if kernel.Reason != "" {
			return errors.New(kernel.Reason)
		}
		return errors.New("本机当前无法进行内核转发")
	}
	if direct != nil && direct.InterfaceID != "" && state.inventory != nil {
		for _, iface := range state.inventory.Interfaces {
			if iface.ID == direct.InterfaceID && iface.Name != kernel.Interface {
				return errors.New("直连出口的接口不是本机默认路由接口；内核转发不做策略路由")
			}
		}
	}
	return nil
}

// chooseForwardEngine resolves a requested engine for one candidate.
//
// auto picks nftables only when the kernel can do the whole job: an IPv4
// literal public target, listening on all addresses, leaving by the host's
// default route or a direct profile on that same interface, on an agent that
// reports the engine and a host whose firewall lets forwarded packets pass.
// Everything else stays on sing-box. An explicit choice is never replaced:
// when it cannot work the choice says why and the preview is not ready.
func chooseForwardEngine(f domain.PortForward, requested, egress string, direct *networkconfig.Direct, state networkReadinessState) (choice ForwardEngineChoice) {
	choice = ForwardEngineChoice{Requested: requested, Effective: networkconfig.ForwardEngineSingBox}
	if f.EffectiveEngine != "" {
		choice.Previous = f.EffectiveEngine
	}
	defer func() {
		if choice.Previous == choice.Effective {
			choice.Previous = ""
		}
		if choice.Effective == networkconfig.ForwardEngineNftables {
			choice.Differences = ForwardKernelDifferences
		}
	}()
	if requested == networkconfig.ForwardEngineSingBox {
		choice.Reason = "已指定 sing-box 引擎"
		return choice
	}
	err := f.Config.KernelEligible(egress, direct)
	if err == nil {
		err = kernelHostReady(state, direct)
	}
	if requested == networkconfig.ForwardEngineNftables {
		choice.Effective, choice.Reason = networkconfig.ForwardEngineNftables, "已指定 nftables 内核转发"
		if err != nil {
			choice.Unavailable = err.Error()
		}
		return choice
	}
	if err != nil {
		choice.Reason = "自动选择 sing-box：" + err.Error()
		return choice
	}
	choice.Effective, choice.Reason = networkconfig.ForwardEngineNftables, "自动选择 nftables：目标为公网 IPv4 地址，经本机默认路由直接到达，可由内核转发"
	return choice
}

// resolveForwardEngine is the single place a stored engine comes from. The
// preview and the commit both call it inside their own snapshot.
func (s *Store) resolveForwardEngine(ctx context.Context, q querier, f domain.PortForward, requested string) (ForwardEngineChoice, error) {
	if requested == "" || requested == networkconfig.ForwardEngineSingBox {
		// No host state is consulted for the engine every agent has.
		return chooseForwardEngine(f, networkconfig.ForwardEngineSingBox, "", nil, networkReadinessState{}), nil
	}
	egress, direct, err := s.forwardEgressKind(ctx, q, f)
	if err != nil {
		return ForwardEngineChoice{}, err
	}
	state, err := s.networkReadiness(ctx, q, f.ServerID)
	if err != nil {
		return ForwardEngineChoice{}, err
	}
	return chooseForwardEngine(f, requested, egress, direct, state), nil
}

// kernelForward reports whether a desired forward travels with its engine.
func kernelForward(f domain.PortForward) bool {
	return f.EffectiveEngine == networkconfig.ForwardEngineNftables
}
