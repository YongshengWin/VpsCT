package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"ctlvps/internal/domain"
	"ctlvps/internal/httpx"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/proxynode"
	"ctlvps/internal/store"
	"ctlvps/internal/subscription"
)

func decodeEgressBody(r *http.Request, v any) error {
	var raw json.RawMessage
	if err := httpx.Decode(r, &raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return httpx.BadRequest("出口请求字段或类型无效")
	}
	return nil
}

func (a *API) listEgressProfiles(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	if _, err := a.Store.GetServer(r.Context(), id); err != nil {
		return networkOperationError(err)
	}
	profiles, err := a.Store.ListEgressProfiles(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.OK(w, profiles)
	return nil
}

func (a *API) getEgressProfile(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	view, err := a.Store.EgressProfileView(r.Context(), id, httpx.QueryInt(r, "limit", 50), httpx.QueryOffset(r, "offset", 0))
	if err != nil {
		return networkOperationError(err)
	}
	httpx.OK(w, view)
	return nil
}

func (a *API) getEgressRevision(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	revision, err := httpx.PathInt64(r, "revision")
	if err != nil {
		return err
	}
	p, err := a.Store.GetEgressProfile(r.Context(), id)
	if err != nil {
		return networkOperationError(err)
	}
	v, err := a.Store.GetEgressRevision(r.Context(), p.ServerID, id, revision)
	if err != nil {
		return networkOperationError(err)
	}
	httpx.OK(w, v)
	return nil
}

func (a *API) createEgressProfile(w http.ResponseWriter, r *http.Request) error {
	return a.saveEgressProfile(w, r, "create")
}
func (a *API) updateEgressProfile(w http.ResponseWriter, r *http.Request) error {
	return a.saveEgressProfile(w, r, "update")
}
func (a *API) hydrateNodeEgress(ctx context.Context, serverID int64, rawConfig json.RawMessage, supplied *networkconfig.SOCKS5Credentials) (json.RawMessage, *networkconfig.SOCKS5Credentials, error) {
	if supplied != nil {
		return nil, nil, httpx.BadRequest("节点出口由控制端自动编译目标节点凭据，不支持手工上传凭据字段")
	}
	var cfg networkconfig.ProxyNode
	dec := json.NewDecoder(bytes.NewReader(rawConfig))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, nil, httpx.BadRequest("节点出口配置字段无效")
	}
	if cfg.NodeID < 1 {
		return nil, nil, httpx.BadRequest("请选择一个有效的目标节点")
	}
	n, err := a.Store.GetNode(ctx, cfg.NodeID)
	if err != nil {
		return nil, nil, networkOperationError(err)
	}
	if n.Revoked || !n.Enabled {
		return nil, nil, httpx.BadRequest("所选节点已停用或已撤销，不能作为出口落地")
	}
	if n.ServerID != nil && *n.ServerID == serverID {
		return nil, nil, httpx.BadRequest("不能选择当前服务器自己的节点作为出口落地")
	}
	if _, ok := networkconfig.ProxyNodeSingBoxType(n.Protocol); !ok {
		return nil, nil, httpx.BadRequest("该节点的协议暂不支持作为服务端出站落地（支持 VLESS、Trojan、Hysteria2、AnyTLS、TUIC v5、VMess、SS、SOCKS5、HTTP）")
	}
	host := strings.TrimSpace(n.Server)
	if host == "" && n.Source == domain.NodeDeployed && n.ServerID != nil {
		if sv, err := a.Store.GetServer(ctx, *n.ServerID); err == nil {
			host = strings.TrimSpace(sv.PublicHost)
			if host == "" {
				if ag, err := a.Store.GetAgentByServer(ctx, sv.ID); err == nil {
					host = strings.TrimSpace(ag.PublicIPv4)
					if host == "" {
						host = strings.TrimSpace(ag.PublicIPv6)
					}
				}
			}
		}
	}
	if host == "" || n.Port < 1 || n.Port > 65535 {
		return nil, nil, httpx.BadRequest("目标节点缺少有效的连接地址或端口")
	}
	nodeForOutbound := n
	nodeForOutbound.Server = host
	p := proxynode.FromDomain(nodeForOutbound)
	outbound, ok := subscription.SingBoxOutbound(p, "")
	if !ok {
		return nil, nil, httpx.BadRequest("该节点的协议或传输参数暂不支持官方 sing-box 出站")
	}
	// 当目标节点通过域名启用 TLS 且未显式写 SNI 时，固定 server_name 为原域名，避免 agent 将 server 解析为 IP 后 TLS 校验失败。
	if tlsObj, ok := outbound["tls"].(map[string]any); ok && tlsObj["enabled"] == true {
		if sn, _ := tlsObj["server_name"].(string); sn == "" {
			if _, ipErr := netip.ParseAddr(host); ipErr != nil {
				tlsObj["server_name"] = host
			}
		}
	}
	for _, forbidden := range []string{
		"tag", "detour", "server", "server_port", "server_ports",
		"bind_interface", "inet4_bind_address", "inet6_bind_address",
		"routing_mark", "domain_resolver", "domain_strategy",
	} {
		delete(outbound, forbidden)
	}
	outBytes, err := json.Marshal(outbound)
	if err != nil {
		return nil, nil, err
	}

	udp := true
	switch n.Protocol {
	case "http":
		udp = false
	case "socks5":
		udp = p.Bool("udp")
	case "ss":
		if v, exists := p.Params["udp"]; exists && v == false {
			udp = false
		}
		if p.Str("network") == "tcp" {
			udp = false
		}
	}
	cfg.Protocol = n.Protocol
	cfg.Server = host
	cfg.ServerPort = n.Port
	cfg.UDP = udp
	if cfg.Family == "" {
		cfg.Family = "dual"
	}
	if cfg.ConnectTimeoutSeconds == 0 {
		cfg.ConnectTimeoutSeconds = 10
	}
	if cfg.DNS.Address == "" {
		transport := "udp"
		if !udp {
			transport = "tcp"
		}
		cfg.DNS = networkconfig.Resolver{Transport: transport, Address: "1.1.1.1", Port: 53}
	} else if !udp && cfg.DNS.Transport == "udp" {
		cfg.DNS.Transport = "tcp"
	}
	if cfg.Outer.Family == "" {
		cfg.Outer.Family = "dual"
	}
	if cfg.Outer.DNS.Address == "" {
		cfg.Outer.DNS = networkconfig.Resolver{Transport: "udp", Address: "1.1.1.1", Port: 53}
	}
	normalized, err := json.Marshal(cfg)
	if err != nil {
		return nil, nil, err
	}
	return normalized, &networkconfig.SOCKS5Credentials{OutboundJSON: string(outBytes)}, nil
}

func (a *API) saveEgressProfile(w http.ResponseWriter, r *http.Request, action string) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		OperationID      string                           `json:"operation_id"`
		ExpectedRevision *int64                           `json:"expected_revision"`
		Name             string                           `json:"name"`
		Kind             string                           `json:"kind"`
		Enabled          *bool                            `json:"enabled"`
		Config           json.RawMessage                  `json:"config"`
		ExpectedImpact   string                           `json:"expected_impact"`
		Credentials      *networkconfig.SOCKS5Credentials `json:"credentials,omitempty"`
	}
	if err := decodeEgressBody(r, &in); err != nil {
		return err
	}
	if in.Enabled == nil || in.ExpectedRevision == nil {
		return httpx.BadRequest("需要明确的启用状态和出口编辑版本；创建时版本为 0")
	}
	if in.Kind != "direct" && in.Kind != "socks5" && in.Kind != "ssh" && in.Kind != "wireguard" && in.Kind != "ss2022" && in.Kind != "node" {
		return httpx.BadRequest("不支持该出口类型")
	}
	if in.Kind == "node" {
		targetServerID := id
		if action != "create" {
			prof, err := a.Store.GetEgressProfile(r.Context(), id)
			if err != nil {
				return networkOperationError(err)
			}
			targetServerID = prof.ServerID
		}
		in.Config, in.Credentials, err = a.hydrateNodeEgress(r.Context(), targetServerID, in.Config, in.Credentials)
		if err != nil {
			return err
		}
	}
	req := store.EgressProfileRequest{ID: in.OperationID, Action: action, ExpectedRevision: *in.ExpectedRevision, Name: in.Name, Kind: in.Kind, Enabled: *in.Enabled, Config: in.Config, ExpectedImpact: in.ExpectedImpact, Credentials: in.Credentials}
	if action == "create" {
		req.ServerID = id
	} else {
		req.ProfileID = id
	}
	op, err := a.Store.RequestReviewedEgressProfile(r.Context(), req, a.auditIdentity(r))
	if err != nil {
		return networkOperationError(err)
	}
	httpx.JSON(w, http.StatusAccepted, op)
	return nil
}

func (a *API) deleteEgressProfile(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		OperationID      string `json:"operation_id"`
		ExpectedRevision *int64 `json:"expected_revision"`
		ExpectedImpact   string `json:"expected_impact"`
	}
	if err := decodeEgressBody(r, &in); err != nil {
		return err
	}
	if in.ExpectedRevision == nil {
		return httpx.BadRequest("缺少出口编辑版本")
	}
	op, err := a.Store.RequestReviewedEgressProfile(r.Context(), store.EgressProfileRequest{ID: in.OperationID, Action: "delete", ProfileID: id, ExpectedRevision: *in.ExpectedRevision, ExpectedImpact: in.ExpectedImpact}, a.auditIdentity(r))
	if errors.Is(err, store.ErrEgressInUse) {
		view, readErr := a.Store.EgressProfileView(r.Context(), id, 100, 0)
		if readErr != nil {
			return networkOperationError(err)
		}
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": httpx.Error{Code: "egress_in_use", Message: err.Error()}, "references": view.References, "reference_count": view.ReferenceCount})
		return nil
	}
	if err != nil {
		return networkOperationError(err)
	}
	httpx.JSON(w, http.StatusAccepted, op)
	return nil
}

func (a *API) previewEgressCreate(w http.ResponseWriter, r *http.Request) error {
	return a.previewEgress(w, r, true)
}
func (a *API) previewEgressProfile(w http.ResponseWriter, r *http.Request) error {
	return a.previewEgress(w, r, false)
}
func (a *API) previewEgress(w http.ResponseWriter, r *http.Request, create bool) error {
	id, err := httpx.PathInt64(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Action           string                           `json:"action"`
		ExpectedRevision *int64                           `json:"expected_revision"`
		Name             string                           `json:"name"`
		Kind             string                           `json:"kind"`
		Enabled          *bool                            `json:"enabled"`
		Config           json.RawMessage                  `json:"config"`
		Credentials      *networkconfig.SOCKS5Credentials `json:"credentials,omitempty"`
	}
	if err = decodeEgressBody(r, &in); err != nil {
		return err
	}
	if in.ExpectedRevision == nil || (in.Action != "delete" && in.Enabled == nil) {
		return httpx.BadRequest("需要明确的启用状态和出口编辑版本")
	}
	if (create && in.Action != "create") || (!create && in.Action != "update" && in.Action != "delete") {
		return httpx.BadRequest("出口预览操作无效")
	}
	if in.Action != "delete" && in.Kind != "direct" && in.Kind != "socks5" && in.Kind != "ssh" && in.Kind != "wireguard" && in.Kind != "ss2022" && in.Kind != "node" {
		return httpx.BadRequest("不支持该出口类型")
	}
	if in.Action != "delete" && in.Kind == "node" {
		targetServerID := id
		if !create {
			prof, err := a.Store.GetEgressProfile(r.Context(), id)
			if err != nil {
				return networkOperationError(err)
			}
			targetServerID = prof.ServerID
		}
		in.Config, in.Credentials, err = a.hydrateNodeEgress(r.Context(), targetServerID, in.Config, in.Credentials)
		if err != nil {
			return err
		}
	}
	req := store.EgressProfileRequest{Action: in.Action, ExpectedRevision: *in.ExpectedRevision, Name: in.Name, Kind: in.Kind, Config: in.Config, Credentials: in.Credentials}
	if in.Enabled != nil {
		req.Enabled = *in.Enabled
	}
	if create {
		req.ServerID = id
	} else {
		req.ProfileID = id
	}
	view, err := a.Store.PreviewEgressProfile(r.Context(), req)
	if err != nil {
		return networkOperationError(err)
	}
	httpx.OK(w, view)
	return nil
}
