package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/domain"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/netinventory"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/proxynode"
)

func routeHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (in AccessRouteRequest) fingerprint() string {
	in.ExpectedImpact = ""
	in.ExpectedRevision = 0
	return routeHash(in)
}
func routeForward(in AccessRouteRequest, ix bool) networkconfig.Forward {
	f := networkconfig.Forward{ListenMode: "all", ListenPort: in.EntryPort, Network: in.Network, TargetHost: in.IXHost, TargetPort: in.IXPort, SourceMode: in.SourceMode, SourceCIDRs: in.SourceCIDRs, MaxTCPConnections: 128, EgressProfileID: in.EntryEgressID, EgressRevision: in.EntryEgressRevision}
	if in.IXServerID == 0 {
		f.TargetHost = in.LandingHost
		f.TargetPort = in.LandingPort
	}
	if ix {
		f.ListenPort = in.IXPort
		f.TargetHost = in.LandingHost
		f.TargetPort = in.LandingPort
		f.SourceMode = "all"
		f.SourceCIDRs = []string{}
		f.EgressProfileID = in.IXEgressID
		f.EgressRevision = in.IXEgressRevision
	}
	if in.Network == "both" {
		f.MaxUDPSessions = 128
		f.UDPIdleSeconds = 30
	}
	return f
}

// routeNodeNetworks describes the wire transport, independent of the proxy's
// business UDP support. VLESS UDP, for example, travels inside its TCP transport.
func routeNodeNetworks(n domain.Node) ([]string, error) {
	p := proxynode.FromDomain(n)
	switch n.Protocol {
	case domain.ProtocolVLESS, domain.ProtocolVMess, domain.ProtocolTrojan:
		switch p.Str("network") {
		case "", "tcp", "ws", "httpupgrade", "grpc", "h2", "http":
		default:
			return nil, ErrAccessRoute
		}
	}
	if proxynode.IsSubscriptionInfo(p) {
		return nil, ErrAccessRoute
	}
	if n.Protocol == domain.ProtocolSocks5 || n.Protocol == domain.ProtocolHTTP {
		return []string{"tcp"}, nil
	}
	return natconfig.ProtocolNetworks(n.Protocol, p.Params)
}
func routeSourceValid(n domain.Node, in AccessRouteRequest) bool {
	if !n.Enabled || n.Revoked || n.Port != in.LandingPort {
		return false
	}
	if in.LandingProtocol != "" && n.Protocol != in.LandingProtocol {
		return false
	}
	if in.LandingProtocol == "" && (n.Source != domain.NodeDeployed || n.Protocol != domain.ProtocolShadowsocks) {
		return false
	}
	switch n.Source {
	case domain.NodeDeployed:
		if n.ServerID == nil || *n.ServerID == in.EntryServerID || *n.ServerID == in.IXServerID {
			return false
		}
	case domain.NodeImported, domain.NodeManual:
		if n.ServerID != nil || n.Network != nil || in.LandingSourceHost == "" || n.Server != in.LandingSourceHost {
			return false
		}
	default:
		return false
	}
	networks, err := routeNodeNetworks(n)
	if err != nil {
		return false
	}
	if in.Network == "tcp" && len(networks) == 1 && networks[0] == "udp" {
		return false
	}
	// For SS only, business UDP uses a second wire transport.
	p := proxynode.FromDomain(n)
	if in.Network == "both" && n.Protocol == domain.ProtocolShadowsocks && (p.Params["udp"] == false || p.Str("network") == "tcp") {
		return false
	}
	return true
}
func routeServerHost(ctx context.Context, q querier, id int64) (string, error) {
	var host string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(public_host,''),(SELECT COALESCE(NULLIF(public_ipv4,''),NULLIF(public_ipv6,'')) FROM agents WHERE server_id=servers.id),'') FROM servers WHERE id=? AND enabled=1`, id).Scan(&host)
	if isNoRows(err) {
		err = ErrNotFound
	}
	return host, err
}
func (s *Store) routeFreePort(ctx context.Context, q querier, id int64, wanted int, network string) (int, error) {
	if wanted != 0 {
		if wanted < 1 || wanted > 65535 {
			return 0, fmt.Errorf("%w: 端口须为 1–65535", ErrAccessRoute)
		}
		return wanted, nil
	}
	if network != "tcp" && network != "udp" && network != "both" {
		return 0, fmt.Errorf("%w: 转发传输类型须为 TCP、UDP 或两者", ErrForwardRequest)
	}
	config, err := s.natPortConfig(ctx, q, id)
	if err != nil {
		return 0, err
	}
	used, err := s.usedListenPorts(ctx, q, id)
	if err != nil {
		return 0, err
	}
	blocked, err := unavailablePortsForNetworks(ctx, q, id, natForwardNetworks(network))
	if err != nil {
		return 0, err
	}
	var ports []int
	if config != nil {
		pools, err := config.Pools()
		if err != nil {
			return 0, err
		}
		ports = pools[network]
		// A public port can also be a different mapping's local entry.
		// Match natCheckLocalPort even when the transports differ.
		pairs, err := config.Expand()
		if err != nil {
			return 0, err
		}
		for _, pair := range pairs {
			if pair.LocalPort != pair.PublicPort {
				used[pair.LocalPort] = true
			}
		}
	} else {
		for port := 24000; port < 25000; port++ {
			ports = append(ports, port)
		}
	}
	for _, port := range ports {
		if port >= 1025 && !used[port] && !blocked[port] {
			return port, nil
		}
	}
	return 0, ErrListenPortConflict
}
func routePrivateTargetValid(f networkconfig.Forward, snapshot *agentproto.NetworkSnapshot) bool {
	grant := networkconfig.ForwardGrant{ForwardID: 1, EgressProfileID: f.EgressProfileID, Address: f.TargetHost, Port: f.TargetPort}
	_, err := netinventory.ResolveForwardLiteral(agentproto.ForwardSpec{ForwardID: 1, Config: f, ForwardGrants: []networkconfig.ForwardGrant{grant}}, snapshot)
	return err == nil
}

func (s *Store) routePreview(ctx context.Context, q querier, in AccessRouteRequest, existing *AccessRoute) (AccessRoutePreview, error) {
	v := AccessRoutePreview{Ready: true, Checks: []NetworkReadinessCheck{}}
	in.ExpectedImpact = ""
	in.ExpectedRevision = 0
	in.Name = strings.TrimSpace(in.Name)
	if existing != nil {
		if existing.Stage == "retired" || strings.HasPrefix(existing.Stage, "stopping_") {
			return v, ErrNetworkConflict
		}
		in.ID = existing.ID
		if in.EntryServerID != existing.Request.EntryServerID || in.IXServerID != existing.Request.IXServerID {
			return v, fmt.Errorf("%w: 编辑组网暂不支持更换入口或中转服务器、或增减中转跳数，请停止后新建", ErrAccessRoute)
		}
		if (in.LandingNodeID > 0) != (existing.Request.LandingNodeID > 0) {
			return v, fmt.Errorf("%w: 编辑组网不能在代理节点组网与纯端口转发链之间切换", ErrAccessRoute)
		}
		if in.EntryPort == 0 {
			in.EntryPort = existing.Request.EntryPort
		}
		if in.IXServerID != 0 && in.IXPort == 0 {
			in.IXPort = existing.Request.IXPort
		}
	}
	if !networkconfig.ValidIdentity(in.ID) || in.Name == "" || len(in.Name) > 100 || strings.ContainsAny(in.Name, "\x00\r\n") || in.EntryServerID < 1 || in.IXServerID < 0 || in.EntryServerID == in.IXServerID || in.LandingNodeID < 0 || in.EntryServerID > 1<<53-1 || in.IXServerID > 1<<53-1 || in.LandingNodeID > 1<<53-1 {
		return v, ErrAccessRoute
	}
	if in.IXServerID == 0 && (in.IXHost != "" || in.IXPort != 0 || in.IXEgressID != 0 || in.IXEgressRevision != 0) {
		return v, fmt.Errorf("%w: 未选择额外中转时不能设置中转地址、端口或出口", ErrAccessRoute)
	}
	if in.Network != "tcp" && in.Network != "both" {
		return v, fmt.Errorf("%w: 连接类型须为 TCP 或 TCP + UDP", ErrAccessRoute)
	}
	if in.SourceMode != "all" && in.SourceMode != "cidr" {
		return v, fmt.Errorf("%w: 请明确允许的客户端来源", ErrAccessRoute)
	}
	var err error
	sourceHash := ""
	if in.LandingNodeID > 0 {
		var n domain.Node
		n, err = s.scanNode(q.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, in.LandingNodeID))
		if err != nil {
			return v, err
		}
		in.LandingProtocol = n.Protocol
		in.LandingSourceHost = n.Server
		host := n.Server
		if n.Source == domain.NodeDeployed && n.ServerID != nil {
			host, err = routeServerHost(ctx, q, *n.ServerID)
			if err != nil {
				return v, err
			}
		}
		if in.LandingHost == "" {
			in.LandingHost = host
		}
		if in.LandingPort == 0 {
			in.LandingPort = n.Port
		}
		if !routeSourceValid(n, in) {
			return v, fmt.Errorf("%w: 请选择有效的受管、导入或手动节点；UDP 传输节点需使用 TCP + UDP，目标端口须与节点一致", ErrAccessRoute)
		}
		if n.Network != nil && n.Network.EgressProfileID != 0 {
			var active bool
			if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM egress_profiles WHERE id=? AND server_id=? AND enabled=1)`, n.Network.EgressProfileID, *n.ServerID).Scan(&active); err != nil {
				return v, err
			}
			if !active {
				return v, fmt.Errorf("%w: 落地节点绑定的出口已停用或不存在，请先恢复或更换出口", ErrAccessRoute)
			}
		}
		sourceHash = routeHash(n)
	} else {
		// 纯端口目标组网：不绑定代理节点、不生成订阅，要求显式提供目标地址与端口。
		in.LandingProtocol = ""
		in.LandingSourceHost = ""
		in.LandingHost = strings.TrimSpace(in.LandingHost)
		if in.LandingHost == "" || in.LandingPort < 1 || in.LandingPort > 65535 {
			return v, fmt.Errorf("%w: 纯转发组网必须填写有效的目标地址和目标端口（1–65535）", ErrAccessRoute)
		}
	}
	if in.AdvertiseHost == "" {
		in.AdvertiseHost, err = routeServerHost(ctx, q, in.EntryServerID)
		if err != nil {
			return v, err
		}
	}
	if in.IXServerID != 0 && in.IXHost == "" {
		in.IXHost, err = routeServerHost(ctx, q, in.IXServerID)
		if err != nil {
			return v, err
		}
	}
	hosts := []*string{&in.AdvertiseHost, &in.LandingHost}
	if in.IXServerID != 0 {
		hosts = append(hosts, &in.IXHost)
	}
	for _, h := range hosts {
		*h = strings.TrimSpace(*h)
		if err = networkconfig.ValidateAdvertiseHost(*h); err != nil {
			return v, fmt.Errorf("%w: 地址须为单个 IP 或域名", ErrAccessRoute)
		}
	}
	in.EntryPort, err = s.routeFreePort(ctx, q, in.EntryServerID, in.EntryPort, in.Network)
	if err != nil {
		return v, err
	}
	if in.IXServerID != 0 {
		in.IXPort, err = s.routeFreePort(ctx, q, in.IXServerID, in.IXPort, in.Network)
		if err != nil {
			return v, err
		}
	}
	for _, part := range []struct{ id, rev, server int64 }{{in.EntryEgressID, in.EntryEgressRevision, in.EntryServerID}, {in.IXEgressID, in.IXEgressRevision, in.IXServerID}} {
		if part.id == 0 {
			if part.rev != 0 {
				return v, ErrAccessRoute
			}
			continue
		}
		var kind string
		if err = q.QueryRowContext(ctx, `SELECT p.kind FROM egress_profiles p JOIN egress_profile_revisions r ON r.profile_id=p.id AND r.revision=? WHERE p.id=? AND p.server_id=? AND p.enabled=1`, part.rev, part.id, part.server).Scan(&kind); err != nil {
			return v, err
		}
		if kind != "direct" {
			return v, fmt.Errorf("%w: 线路路径只支持宿主机路由或直连网卡出口", ErrAccessRoute)
		}
	}
	for i, server := range routeServers(in) {
		// Persist the same canonical CIDRs and target that scanForward reads.
		// Otherwise even an omitted source_cidrs (null vs []) prevents the
		// first enable when reconciliation compares the two configurations.
		raw, err := json.Marshal(routeForward(in, i == 1))
		if err != nil {
			return v, err
		}
		f, err := networkconfig.DecodeForward(raw)
		if err != nil {
			return v, fmt.Errorf("%w: %s", ErrAccessRoute, err)
		}
		if i == 0 {
			in.SourceCIDRs = f.SourceCIDRs
		}
		if i == 0 && in.IXServerID != 0 {
			in.IXHost = f.TargetHost
		} else {
			in.LandingHost = f.TargetHost
		}
		var p NetworkReadiness
		var e error
		if existing != nil {
			fid := existing.EntryForwardID
			if i == 1 {
				fid = existing.IXForwardID
			}
			curF, fe := scanForward(q.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, fid))
			if fe != nil {
				return v, fe
			}
			p, e = s.previewPortForward(ctx, q, curF, PortForwardRequest{Action: "update", ForwardID: curF.ID, ExpectedRevision: curF.Revision, ServerID: server, Name: in.Name, Enabled: true, Config: &f})
		} else {
			p, e = s.previewPortForward(ctx, q, domain.PortForward{ServerID: server}, PortForwardRequest{Action: "create", ServerID: server, Name: in.Name, Enabled: true, Config: &f})
		}
		if e != nil {
			return v, e
		}
		if ip, e := networkconfig.HostAddress(f.TargetHost); e == nil && networkconfig.NeedsTransportGrant(ip) && f.Network == "tcp" {
			st, e := s.networkReadiness(ctx, q, server)
			if e != nil {
				return v, e
			}
			// Only the missing per-resource grant is deferred; local/metadata/unsafe endpoints remain rejected.
			if p.ForwardPrivateVersion == 1 && routePrivateTargetValid(f, st.inventory) {
				for j, c := range p.Checks {
					if c.Code == "forward_target" && !c.Ready {
						p.Checks[j].Message = "创建后等待这台 VPS 的 root 为本线路转发 ID 授权私网目标"
						v.WaitingAuthorization = true
					}
				}
			}
		}
		ready := true
		for _, c := range p.Checks {
			if !c.Ready && !(c.Code == "forward_target" && strings.HasPrefix(c.Message, "创建后等待")) {
				ready = false
			}
		}
		v.Ready = v.Ready && ready
		if i == 0 {
			v.Entry = p
		} else {
			v.IX = p
		}
	}
	v.Candidate = in
	// Bind the preview to current source settings without exposing credentials.
	ixToken := ""
	if v.IX.Impact != nil {
		ixToken = v.IX.Impact.Token
	}
	var baseRev int64
	if existing != nil {
		baseRev = existing.Revision
	}
	v.Token = routeHash(struct {
		Candidate AccessRouteRequest
		Entry, IX string
		Source    string
		BaseRev   int64
	}{in, v.Entry.Impact.Token, ixToken, sourceHash, baseRev})
	return v, nil
}
func (s *Store) PreviewAccessRoute(ctx context.Context, in AccessRouteRequest) (AccessRoutePreview, error) {
	var v AccessRoutePreview
	err := s.Tx(ctx, func(tx *sql.Tx) error { var e error; v, e = s.routePreview(ctx, tx, in, nil); return e })
	return v, err
}

func (s *Store) PreviewUpdateAccessRoute(ctx context.Context, id string, in AccessRouteRequest) (AccessRoutePreview, error) {
	var v AccessRoutePreview
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		existing, e := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if e != nil {
			return e
		}
		if in.ExpectedRevision > 0 && in.ExpectedRevision != existing.Revision {
			return ErrNetworkConflict
		}
		v, e = s.routePreview(ctx, tx, in, &existing)
		return e
	})
	return v, err
}
