package api

import (
	"maps"
	"reflect"

	"ctlvps/internal/domain"
	"ctlvps/internal/failover"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/store"
)

func agentIPv6DeployRequestSchema(body map[string]any, preview bool) map[string]any {
	result := maps.Clone(body)
	props := maps.Clone(agentSchemaProperties(body))
	policy := agentJSONTypeSchema(reflect.TypeFor[networkconfig.Node](), map[reflect.Type]bool{}, 0)
	fields := agentSchemaProperties(policy)
	fields["ingress_family"] = map[string]any{"const": "ipv6"}
	fields["listen_mode"] = map[string]any{"type": "string", "enum": []string{"public_ipv6", "address"}}
	fields["advertise_mode"] = map[string]any{"type": "string", "enum": []string{"inherit_ipv6", "override"}}
	fields["on_unavailable"] = map[string]any{"const": "block"}
	policy["required"] = []string{"ingress_family", "listen_mode", "advertise_mode", "on_unavailable"}
	policy["description"] = "仅 IPv6 创建策略。address 要求公网 IPv6 listen_address 和 listen_interface_id。override 要求顶层 advertise_host。初次部署可在完成后再设置出口与来源限制。"
	props["network"] = map[string]any{"anyOf": []any{policy, map[string]any{"type": "null"}}}
	props["ingress_family"] = map[string]any{"type": "string", "enum": []string{"", "default", "ipv6"}}
	props["operation_id"] = map[string]any{"type": "string", "pattern": "^[a-f0-9]{32}$", "description": "仅 IPv6 提交时必填。重试使用同一个 ID 和请求。"}
	props["expected_ipv6"] = map[string]any{"type": "string", "pattern": "^[a-f0-9]{64}$", "description": "仅 IPv6 提交时必填。使用最近一次预览的 confirmation 和 port。"}
	props["trojan"] = agentTrojanCombinationSchema(!preview)
	props["vless"] = agentVLESSCombinationSchema(!preview)
	result["properties"] = props
	if preview {
		props["ingress_family"], props["network"] = map[string]any{"const": "ipv6"}, policy
		result["required"] = []string{"protocol", "ingress_family", "network"}
	}
	return result
}

func agentForwardRequestSchema(preview, create, remove bool) map[string]any {
	props := map[string]any{
		"expected_revision": map[string]any{"type": "integer", "minimum": 1, "maximum": store.MaxForwardRevisions - 1, "description": "从单条转发读取的 revision。"},
	}
	required := []string{"expected_revision"}
	shape := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if create {
		props["expected_revision"] = map[string]any{"const": 0}
		shape["description"] = "零节点服务器无需占位节点。首次启用转发时 agent 自动安装锁定版本的 sing-box，已安装的版本不匹配时拒绝启用。"
	}
	if preview {
		required = append(required, "action")
		if create {
			props["action"] = map[string]any{"const": "create"}
		} else {
			props["action"] = map[string]any{"enum": []string{"update", "delete"}}
		}
	} else {
		required = append(required, "operation_id", "expected_impact")
		props["operation_id"] = map[string]any{"type": "string", "pattern": "^[a-f0-9]{32}$", "description": "每次操作使用固定编号，超时先查询原编号。"}
		props["expected_impact"] = map[string]any{"type": "string", "pattern": "^[a-f0-9]{64}$", "description": "使用 ready=true 的预览返回的 impact.token，提交时省略 action。"}
	}
	if !remove {
		props["name"] = map[string]any{"type": "string", "minLength": 1, "description": "去除首尾空白后最多 128 字节。"}
		props["enabled"] = map[string]any{"type": "boolean"}
		props["config"] = agentForwardConfigSchema(preview && create)
		engine := "转发引擎。auto 仅在目标为公网 IPv4 字面量、监听全部地址、出口为本机默认路由或同一接口的直连出口，且 agent 上报内核转发就绪时选择 nftables，其余情况选择 sing-box；显式选择 nftables 而无法承载时预览的 forward_engine 检查不通过并给出原因。预览返回 engine.requested、engine.effective、engine.reason 与 engine.differences。"
		if create {
			engine += "省略时为 auto。"
		} else {
			engine += "省略时保持该转发已保存的引擎；已有转发不会自动迁移。"
		}
		props["engine"] = map[string]any{"enum": []string{networkconfig.ForwardEngineAuto, networkconfig.ForwardEngineSingBox, networkconfig.ForwardEngineNftables}, "description": engine}
		props["limits"] = agentForwardLimitsSchema(create)
		props["failover"] = agentForwardFailoverRequestSchema(create)
		fields := []string{"name", "enabled", "config"}
		if preview && !create {
			shape["if"] = map[string]any{"properties": map[string]any{"action": map[string]any{"const": "update"}}}
			shape["then"] = map[string]any{"required": fields}
			shape["else"] = map[string]any{"properties": map[string]any{"name": false, "enabled": false, "config": false, "engine": false, "limits": false}}
		} else {
			required = append(required, fields...)
		}
	}
	shape["required"] = required
	return shape
}

// agentForwardLimitsSchema describes the quota and the bandwidth ceiling of a
// forward request. The object replaces all four values at once.
func agentForwardLimitsSchema(create bool) map[string]any {
	rate := func(direction string) map[string]any {
		return map[string]any{"anyOf": []any{map[string]any{"const": 0}, map[string]any{"type": "integer", "minimum": networkconfig.ForwardRateMin, "maximum": networkconfig.ForwardRateMax}},
			"description": direction + "的带宽上限，字节每秒；0 为不限。由 agent 的 nftables 规则丢弃超速数据包实现，是上限而非保证，不整形、不预留带宽；该方向一个令牌桶由此转发的全部连接共享。需要支持 forward_limit 的 agent，否则预览的 forward_limit_agent 检查不通过。"}
	}
	description := "流量配额与带宽上限，整体替换四个值。"
	if create {
		description += "省略时无配额、不限速。"
	} else {
		description += "省略时保持该转发已保存的值；传空对象 {} 清除配额与限速。"
	}
	description += "预览在 limits 中返回将保存的值、本期用量 quota、blocks_now、resumes_now 与 consequences。由转发线路创建的转发不能通过本接口修改，因此没有配额与限速。"
	return map[string]any{"type": "object", "additionalProperties": false, "description": description, "properties": map[string]any{
		"quota_bytes":                map[string]any{"type": "integer", "minimum": 0, "maximum": int64(1<<53 - 1), "description": "每个账期的流量配额，字节；0 为不限。账期跟随所属服务器的 quota_reset_day，服务器未设重置日时按最近 30 个 UTC 日期滚动统计。用量达到配额后转发被阻断（blocked=quota），账期重置、提高或移除配额后自动恢复。"},
		"quota_billing":              map[string]any{"enum": []string{domain.BillingDual, domain.BillingUp, domain.BillingDown, domain.BillingMax}, "description": "计费方式，与服务器和分享相同：dual 入站+出站，up 仅入站，down 仅出站，max 取整个账期入站与出站总量的较大值。省略时为 dual。"},
		"rate_up_bytes_per_second":   rate("上行（客户端到目标）"),
		"rate_down_bytes_per_second": rate("下行（目标到客户端）"),
	}}
}

func agentForwardConfigSchema(autoPort bool) map[string]any {
	shape := agentJSONTypeSchema(reflect.TypeFor[networkconfig.Forward](), map[reflect.Type]bool{}, 0)
	shape["additionalProperties"] = false
	shape["required"] = []string{"listen_mode", "listen_port", "network", "target_host", "target_port", "source_mode"}
	p := agentSchemaProperties(shape)
	p["listen_mode"] = map[string]any{"type": "string", "enum": []string{"all", "address"}, "description": "address 须同时指定 listen_address 和 listen_interface_id。"}
	port := map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "使用预览确认的实际监听端口。创建时若曾传 0，必须回填 resolved_listen_port。"}
	if autoPort {
		port["minimum"] = 0
		port["description"] = "传 0 自动选择可用端口，NAT 仅从已确认的匹配传输映射池选择。提交时将预览返回的 resolved_listen_port 回填到 config.listen_port，端口已绑定到 impact.token。"
	}
	p["listen_port"] = port
	p["network"] = map[string]any{"type": "string", "enum": []string{"tcp", "udp", "both"}}
	p["target_host"] = map[string]any{"type": "string", "description": "单个 IP 或域名，使用中转出口时须为字面量 IP。私网目标需要本机授权。"}
	p["target_port"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 65535}
	p["egress_profile_id"] = map[string]any{"type": "integer", "minimum": 0, "maximum": int64(1<<53 - 1), "description": "同一服务器的出口 ID，支持 direct、socks5、ssh、wireguard、ss2022、node。须同时指定 egress_revision，均省略或为 0 时使用宿主机路由。"}
	p["egress_revision"] = map[string]any{"type": "integer", "minimum": 0, "maximum": int64(1<<53 - 1), "description": "与出口 ID 配对的不可变版本。"}
	p["source_mode"] = map[string]any{"type": "string", "enum": []string{"all", "cidr"}, "description": "all 明确允许全部来源，source_cidrs 须为空。cidr 只允许命中所列网段的来源，空列表拒绝全部来源。"}
	p["source_cidrs"] = map[string]any{"type": "array", "maxItems": 64, "uniqueItems": true, "items": map[string]any{"type": "string", "description": "规范 IPv4 或 IPv6 CIDR，禁止 /0。"}}
	p["max_tcp_connections"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 4096, "description": "使用 TCP 时为 1–4096，否则为 0。"}
	p["max_udp_sessions"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 4096, "description": "使用 UDP 时至少为 1，启用时每条最多 1024，服务器合计最多 8192。仅 TCP 时为 0。"}
	p["udp_idle_seconds"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 600, "description": "使用 UDP 时为 2–600 秒，否则为 0。"}
	return shape
}

// agentForwardFailoverRequestSchema describes the one optional backup target.
func agentForwardFailoverRequestSchema(create bool) map[string]any {
	description := "唯一的备用目标，配置后即启用自动故障切换；config.target_host/target_port 始终是主目标。两个目标都必须是 IP 地址，且互不相同。只有两个目标都可探测时预览才通过：仅 UDP、出口为隧道或代理、agent 不支持备用目标探测时，failover_agent 或 failover_measurable 检查不通过并说明原因；备用目标还须通过与主目标相同的地址、本机授权、出口和引擎检查（failover_backup_target、failover_backup_engine）。专线或中转管理的转发不能配置。"
	if create {
		description += "省略表示不配置。"
	} else {
		description += "省略表示保持不变；传 {} 或 backup_host=\"\"、backup_port=0 表示移除备用目标，转发回到主目标。更换备用目标不改变当前使用哪一个目标；切换目标使用 POST /api/v1/forwards/{id}/failover/switch，不在此处传入。"
	}
	return map[string]any{"type": "object", "additionalProperties": false, "description": description, "properties": map[string]any{
		"backup_host": map[string]any{"type": "string", "description": "规范的 IPv4 或 IPv6 地址，不接受域名。内网地址需要该转发在 VPS 本机的独立授权。"},
		"backup_port": map[string]any{"type": "integer", "minimum": 0, "maximum": 65535, "description": "1–65535；仅在移除时为 0。"},
	}}
}

func agentAccessRouteRequestSchema(create bool) map[string]any {
	shape := agentJSONTypeSchema(reflect.TypeFor[store.AccessRouteRequest](), map[reflect.Type]bool{}, 0)
	p := shape["properties"].(map[string]any)
	p["operation_id"] = map[string]any{"type": "string", "pattern": "^[a-f0-9]{32}$", "description": "一次创建固定一个随机编号。预览和提交使用同一编号；结果未知时先 GET 该编号，不生成新编号重复创建。"}
	p["network"] = map[string]any{"type": "string", "enum": []string{"tcp", "both"}, "description": "落地节点的线缆传输类型；VLESS 的 UDP 业务可能仍通过 TCP 传输，不能根据业务 UDP 推断。"}
	p["source_mode"] = map[string]any{"type": "string", "enum": []string{"all", "cidr"}}
	for _, field := range []string{"entry_port", "ix_port", "landing_port"} {
		p[field] = map[string]any{"type": "integer", "minimum": 0, "maximum": 65535, "description": "0 表示由预览分配或从落地节点读取；纯转发组网（landing_node_id=0）时 landing_port 必须为 1–65535；提交时保留 candidate 中的实际值。"}
	}
	p["ix_server_id"] = map[string]any{"type": "integer", "minimum": 0, "maximum": int64(1<<53 - 1), "description": "中转服务器 ID；0 或省略表示入口直接连落地，两台结构。三台结构须显式指定额外中转，不能与入口或受管落地相同。未选中转时 ix_host/ix_port/ix_egress_id/ix_egress_revision 必须为空或 0。"}
	p["landing_node_id"] = map[string]any{"type": "integer", "minimum": 0, "maximum": int64(1<<53 - 1), "description": "受管、导入或手动落地节点 ID；0 或省略表示纯端口目标组网（不绑定代理节点、不生成订阅），此时必须显式填写 landing_host 和 landing_port（1–65535）。"}
	p["expected_impact"] = map[string]any{"type": "string", "description": "提交时使用最近一次预览的 token；其余字段原样使用 candidate。409/428 后重新读取和预览。"}
	required := []string{"operation_id", "name", "entry_server_id", "network", "source_mode"}
	if create {
		required = append(required, "expected_impact")
	}
	shape["required"] = required
	shape["description"] = "线路不会创建物理专线。网络与路由须预先接通，私网授权按各 VPS 本机策略处理。不要手工改动由线路管理的底层转发。"
	return shape
}

func agentAccessRouteUpdateSchema(commit bool) map[string]any {
	shape := agentAccessRouteRequestSchema(commit)
	p := shape["properties"].(map[string]any)
	p["expected_revision"] = map[string]any{"type": "integer", "minimum": 1, "description": "从 GET /api/v1/access-routes/{op} 读取的最新 revision；冲突时返回 409 需重新读取和预览。"}
	required := []string{"name", "entry_server_id", "network", "source_mode"}
	if commit {
		required = append(required, "expected_revision", "expected_impact")
	}
	shape["required"] = required
	shape["description"] = "原地修改已有组网的名称、落地节点或目标端点、端口、连接类型、接入地址、出站路径或来源限制；入口/中转服务器与跳数不可原地更改，须停止后新建。"
	return shape
}

func agentRouteResponseSchema(handler string) map[string]any {
	var shape map[string]any
	switch handler {
	case "previewPortForward":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.NetworkReadiness](), map[reflect.Type]bool{}, 0)
		agentSchemaProperties(shape)["resolved_listen_port"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "仅创建预览自动选端口时返回。提交时必须回填 config.listen_port。"}
	case "savePortForward", "getNetworkOperation", "retryNetworkOperation":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.NetworkOperation](), map[reflect.Type]bool{}, 0)
		shape["description"] = "202 仅表示操作已入队。按 id 查询 status，核对 resource_id 和 resource_revision，等待 applied。"
	case "getPortForward":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.PortForwardView](), map[reflect.Type]bool{}, 0)
		agentSchemaProperties(shape)["config"] = agentForwardConfigSchema(false)
		agentSchemaProperties(shape)["blocked"] = map[string]any{"const": store.ForwardBlockedQuota, "description": "仅当已启用的转发因配额用尽被阻断时出现；此时 quota.exhausted=true。账期重置、提高或移除配额后自动消失。"}
		shape["description"] = "核对 server_id、revision、实际保存的 config 与 limits。设有配额时 quota 给出本期入站、出站、计入配额的 billed、配额、period_start 与 next_reset；blocked=quota 表示已因配额阻断。应用状态按操作 id 查询。配置了备用目标时返回 failover：config 中是主目标，failover.active 说明当前实际使用 primary 还是 backup。"
	case "forwardFailoverState", "pauseForwardFailover":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.ForwardFailoverState](), map[reflect.Type]bool{}, 0)
		p := agentSchemaProperties(shape)
		p["active"] = map[string]any{"enum": []string{failover.Primary, failover.Backup}, "description": "当前使用的目标。它是已保存的配置；agent 是否已应用按 last_switch.operation_id 查询。"}
		p["active_cause"] = map[string]any{"enum": []string{failover.CauseAuto, failover.CauseManual, failover.CauseConfig}, "description": "最近一次改变目标的原因；从未切换时为空。"}
		shape["description"] = "configured=false 表示该转发没有备用目标，此时 message 说明原因（包括由专线或中转管理）。automatic.code 说明此刻自动切换的判断：active_unreachable、primary_recovered 表示即将切换；其余为不切换的原因，not_before 给出最早可切换的时间。suspended_by_cap=true 表示最近一小时的自动切换已达上限。quota_blocked=true 表示转发因配额用尽被阻断：此时不探测、不自动切换，automatic.code=quota_blocked，解除阻断后自动恢复判断；手动切换仍可用。暂停只影响自动切换，不改变 revision。"
	case "switchForwardTarget":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.ForwardSwitch](), map[reflect.Type]bool{}, 0)
		shape["description"] = "202 仅表示切换已保存为新的转发 revision 并入队。按 operation.id 查询 GET /api/v1/network/operations/{op} 直到 status=applied，才表示 agent 已使用新目标。"
	case "getServer":
		shape = agentJSONTypeSchema(reflect.TypeFor[ServerView](), map[reflect.Type]bool{}, 0)
		agentSchemaProperties(shape)["tls_transport_block_reason"] = map[string]any{"type": "string", "description": "空字符串允许新普通 TLS 组合，非空时说明服务器需要满足的条件。"}
	case "listServers":
		shape = agentJSONTypeSchema(reflect.TypeFor[[]ServerView](), map[reflect.Type]bool{}, 0)
	case "renderSubscription":
		shape = agentJSONTypeSchema(reflect.TypeFor[subscriptionRenderResult](), map[reflect.Type]bool{}, 0)
	case "previewSubscription":
		shape = agentJSONTypeSchema(reflect.TypeFor[subscriptionPreviewResult](), map[reflect.Type]bool{}, 0)
	case "getShareByPublicID":
		shape = agentJSONTypeSchema(reflect.TypeFor[ShareView](), map[reflect.Type]bool{}, 0)
		shape["description"] = "按分享的公开标识查询，仍须通过账户或委派授权；标识不是访问凭证。"
	case "previewShareTemplateDraft", "previewAdminShareTemplateDraft":
		shape = agentJSONTypeSchema(reflect.TypeFor[personalTemplateDraftResult](), map[reflect.Type]bool{}, 0)
		shape["description"] = "预览不保存模板；body 包含节点连接信息。nodes 的 source 表示地区来源，groups 表示实际生成的成员。"
	case "listTemplateVersions", "listPersonalTemplateVersions":
		shape = agentJSONTypeSchema(reflect.TypeFor[[]store.TemplateVersion](), map[reflect.Type]bool{}, 0)
	case "setNodeExitRegion", "setNodeResolveStrategy", "getNode":
		shape = agentJSONTypeSchema(reflect.TypeFor[NodeView](), map[reflect.Type]bool{}, 0)
		shape["properties"].(map[string]any)["ipv6_ingress_ready"] = map[string]any{"type": "boolean", "description": "仅 IPv6 节点可见。为 true 时，当前配置已收到 IPv6 监听回执并通过地址检查，可导出客户端配置。"}
	case "previewIPv6Node":
		shape = agentJSONTypeSchema(reflect.TypeFor[ipv6DeployPreview](), map[reflect.Type]bool{}, 0)
		shape["description"] = "预检不创建节点。readiness.ready 为 true 时，提交本次 port、confirmation 和固定 operation_id。"
	case "checkServerIPv6Endpoint", "getServerIPv6Endpoint":
		shape = agentJSONTypeSchema(reflect.TypeFor[ipv6EndpointStatus](), map[reflect.Type]bool{}, 0)
		shape["description"] = "检查 IPv6 地址草稿。matched 表示匹配本机可用接口，该操作不保存地址或探测公网端口。"
	case "listUnavailablePorts":
		shape = agentJSONTypeSchema(reflect.TypeFor[[]store.UnavailablePort](), map[reflect.Type]bool{}, 0)
	case "getUnavailablePort", "saveUnavailablePort":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.UnavailablePort](), map[reflect.Type]bool{}, 0)
		shape["description"] = "不可用端口黑名单记录，唯一键为 server_id+port。包含换端口顺手记录、agent 本机端口冲突自动记录和手工记录。自动选端口与随机换端口会自动跳过匹配传输的记录；显式指定端口仅提示。"
	case "nodePortCandidate":
		shape = agentJSONTypeSchema(reflect.TypeFor[nodePortCandidateView](), map[reflect.Type]bool{}, 0)
		shape["description"] = "为受管部署节点挑选一个当前未占用且不在不可用端口黑名单中的候选端口（NAT 主机仅从已确认映射池挑选），不修改节点配置。"
	case "changeNodePort":
		shape = agentJSONTypeSchema(reflect.TypeFor[nodePortChangeResult](), map[reflect.Type]bool{}, 0)
		shape["description"] = "返回已保存的新端口、是否已将原端口记入黑名单，以及对应的持久化 network_operation。202 仅表示已入队，须查询 operation.id 至 status=applied 后才代表服务器已生效。"
	case "previewAccessRoute", "previewUpdateAccessRoute":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.AccessRoutePreview](), map[reflect.Type]bool{}, 0)
	case "getAccessRoute", "createAccessRoute", "updateAccessRoute", "stopAccessRoute", "retryAccessRoute":
		shape = agentJSONTypeSchema(reflect.TypeFor[store.AccessRoute](), map[reflect.Type]bool{}, 0)
		shape["properties"].(map[string]any)["stage"] = map[string]any{"type": "string", "enum": []string{"pending_landing", "pending_ix", "pending_entry", "applied", "blocked", "stopping_entry", "stopping_ix", "retired"}}
	}
	return shape
}
