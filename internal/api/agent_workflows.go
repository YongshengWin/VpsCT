package api

// Workflow steps refer to the registered product operations. They introduce no
// alternate authorization or execution path; availability is identity-specific.
type agentWorkflowStep struct {
	Purpose     string `json:"purpose"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	OperationID string `json:"operation_id"`
	Available   bool   `json:"available"`
}
type agentWorkflow struct {
	ID         string              `json:"id"`
	Title      string              `json:"title"`
	Steps      []agentWorkflowStep `json:"steps"`
	Completion string              `json:"completion"`
	Recovery   string              `json:"recovery"`
}

func agentWorkflows(operations []agentOperation) []agentWorkflow {
	step := func(purpose, method, path string) agentWorkflowStep {
		return agentWorkflowStep{Purpose: purpose, Method: method, Path: path}
	}
	items := []agentWorkflow{
		{ID: "unavailable_ports", Title: "不可用端口黑名单管理", Steps: []agentWorkflowStep{step("读取服务器不可用端口黑名单", "GET", "/api/v1/servers/{id}/unavailable-ports"), step("补充或更新不可用端口记录", "PUT", "/api/v1/servers/{id}/unavailable-ports/{port}"), step("按服务器和端口核对保存结果", "GET", "/api/v1/servers/{id}/unavailable-ports/{port}"), step("端口恢复后从黑名单移除", "DELETE", "/api/v1/servers/{id}/unavailable-ports/{port}")}, Completion: "黑名单包含换端口顺手记录、agent 检测到本机外部进程占用自动记录及手动记录。部署节点、创建分享和随机换端口会自动避开匹配传输的黑名单端口；PUT 200 后 GET 核对。", Recovery: "断连先 GET 同一服务器和端口，完整 PUT 可重放；DELETE 可重放，删除后 GET 为 404。"},
		{ID: "node_port", Title: "已有节点快捷更换端口", Steps: []agentWorkflowStep{step("读取节点当前监听端口和 network_revision", "GET", "/api/v1/nodes/{id}"), step("按需预览一个避开黑名单的随机可用端口", "GET", "/api/v1/nodes/{id}/port-candidate"), step("提交固定 operation_id、expected_revision、目标或随机端口（port=0）及 mark_old_unavailable", "POST", "/api/v1/nodes/{id}/port"), step("核对应用结果", "GET", "/api/v1/network/operations/{op}")}, Completion: "返回的 operation 达到 status=applied；适用于全部受管部署协议，保留凭据、流量和原有网络策略，mark_old_unavailable=true 时原端口已进入黑名单。", Recovery: "超时先查 GET /api/v1/network/operations/{op}，或用同一 operation_id 与相同请求重放 POST /api/v1/nodes/{id}/port；apply_failed 按 retry_revision 重试，不删除重建节点。"},
		{ID: "node_ingress_policy", Title: "限制节点入口来源", Steps: []agentWorkflowStep{step("读取受管节点的 network 和当前版本", "GET", "/api/v1/nodes/{id}"), step("读取当前数据源可用的国家清单（选择国家前必须先配置地址库）", "GET", "/api/v1/geoip/countries"), step("在 network.ingress 中设置 relay_only 或 deny_countries 并预览", "POST", "/api/v1/nodes/{id}/network/preview"), step("提交预览返回的完整 network 与 impact.token", "PUT", "/api/v1/nodes/{id}/network"), step("核对 agent 已应用的 network operation", "GET", "/api/v1/network/operations/{op}"), step("需要更新地区库时显式刷新并再次核对", "POST", "/api/v1/geoip/refresh")}, Completion: "网络操作 status=applied；relay_only 表示仅指定中转出口 CIDR 可进入，deny_countries 表示按固定 GeoIP 地址集合拒绝实际源地址。", Recovery: "超时先查询原 operation_id；GeoIP 更新失败继续使用上一份已验证集合，不把地区未知当成策略已应用。地区判断不能识别被中转隐藏的原始客户端。"},
		{ID: "server_enrollment", Title: "接入 VPS", Steps: []agentWorkflowStep{
			step("复用已有服务器，避免重复创建", "GET", "/api/v1/servers"),
			step("仅缺少记录时创建", "POST", "/api/v1/servers"),
			step("确认 Linux AMD64 后生成临时安装命令；执行需要目标主机授权", "POST", "/api/v1/servers/{id}/enroll-token"),
			step("安装后核对 agent_status 和实际能力", "GET", "/api/v1/servers/{id}"),
		}, Completion: "目标 agent_status=online，能力满足请求；生成安装命令不算安装完成。", Recovery: "先查询是否已接入；安装令牌不得写入日志或回显。"},
		{ID: "deploy_ipv6_node", Title: "从首次启动仅接受 IPv6", Steps: []agentWorkflowStep{
			step("读取服务器独立 IPv6 地址和 agent 状态", "GET", "/api/v1/servers/{id}"),
			step("使用 host 查询参数核对 IPv6 地址与 agent 网卡清单", "GET", "/api/v1/servers/{id}/ipv6-endpoint/check"),
			step("验证初始监听、访问地址与端口", "POST", "/api/v1/servers/{id}/nodes/preview"),
			step("提交确认值和稳定操作 ID", "POST", "/api/v1/servers/{id}/nodes"),
			step("等待节点 IPv6 监听确认", "GET", "/api/v1/nodes/{id}"),
		}, Completion: "仅 IPv6 节点返回 ipv6_ingress_ready=true；201/202 只代表已记录部署。", Recovery: "用相同 operation_id 和完整载荷安全重试，条件变化时重新预览。"},
		{ID: "deploy_node", Title: "部署代理节点", Steps: []agentWorkflowStep{
			step("确认协议支持和运行条件", "GET", "/api/v1/servers/{id}/network/capabilities"),
			step("XHTTP 检查 xhttp_block_reason；VLESS 普通 TLS、Trojan WS/gRPC 检查 tls_transport_block_reason。所需字段须存在且为空", "GET", "/api/v1/servers/{id}"),
			step("普通接入按协议提交 vless 或 trojan 传输组合、TLS 域名及证书模式，保存 Location", "POST", "/api/v1/servers/{id}/nodes"),
			step("核对创建的节点及归属", "GET", "/api/v1/nodes/{id}"),
			step("核对服务器期望配置与实际回执", "GET", "/api/v1/servers/{id}"),
			step("必要时检查实际发布的 revision", "GET", "/api/v1/servers/{id}/desired"),
		}, Completion: "目标节点存在，服务器 desired.in_sync=true、desired.status=applied 且无 apply_error；仅有 201 或服务器在线不足以证明节点成功。", Recovery: "201/202 后先按 Location 查询节点及回执。202 发布受阻时，解除阻塞后 republish 原服务器。普通接入超时先按服务器、端口核对，不重复创建。"},
		{ID: "import_nodes", Title: "导入外部节点", Steps: []agentWorkflowStep{
			step("先解析并核对内容", "POST", "/api/v1/nodes/parse"), step("保存用户选择的节点", "POST", "/api/v1/nodes/import"), step("筛选 source、协议、服务器和名称", "GET", "/api/v1/nodes"),
		}, Completion: "节点记录存在且协议、来源、端点与请求一致；导入不代表已测试可达。", Recovery: "先比对导入结果，避免重复导入；不要回显 URI。"},
		{ID: "node_exit_region", Title: "设置节点的实际出口地区", Steps: []agentWorkflowStep{
			step("读取节点", "GET", "/api/v1/nodes/{id}"), step("设置或清空经核实的出口地区", "PUT", "/api/v1/nodes/{id}/exit-region"), step("核对保存的地区", "GET", "/api/v1/nodes/{id}"),
		}, Completion: "节点 exit_region 与请求一致；只影响 Mihomo 地区分组，客户端需更新订阅。链式或转发线路应设置落地节点。", Recovery: "超时先读取节点确认，PUT 同一地区可重放；未核实的出口留空。"},
		{ID: "node_chain", Title: "创建或原地更新链式节点", Steps: []agentWorkflowStep{
			step("筛选可用的原始前置节点与落地节点（或已有链式节点）", "GET", "/api/v1/nodes"),
			step("landing_id 为原始节点时创建链式；landing_id 为已有链式节点时原地更换 front_id 或重命名", "POST", "/api/v1/nodes/chain"),
			step("核对链式节点 ID、前置引用与端点", "GET", "/api/v1/nodes/{id}"),
		}, Completion: "返回的节点 source=chain 且 chain_front_node_id 与目标前置一致；对已有链式节点调用会原地更新并保留原节点 ID 与既有订阅引用。客户端需更新订阅生效。", Recovery: "前置必须为未撤销的原始节点，不能嵌套链式节点。超时先 GET /api/v1/nodes?source=chain 核对，避免重复创建；解除链式提交 front_id=0 且 landing_id 为该链式节点（返回 204）。"},
		{ID: "access_route", Title: "两台或三台转发线路", Steps: []agentWorkflowStep{
			step("选择受管、导入或手动落地节点。纯端口转发链跳过此步，指定 landing_node_id=0、landing_host 和 landing_port", "GET", "/api/v1/nodes"),
			step("入口和中转无需占位节点。固定 operation_id，两台用 ix_server_id=0，三台指定中转。entry_port 和已选中转的 ix_port 传 0 可自动分配，检查 ready 和各端检查项", "POST", "/api/v1/access-routes/preview"),
			step("提交完整 candidate 并附 expected_impact=token", "POST", "/api/v1/access-routes"),
			step("按 id 退避轮询 stage、message 和 revision，等待各端首次自动安装锁定版 sing-box 并应用", "GET", "/api/v1/access-routes/{op}"),
			step("仅代理组网在 applied 后取得入口节点，uri 为空时按 subscription_id 获取兼容格式", "GET", "/api/v1/access-routes/{op}/node"),
		}, Completion: "202 仅表示已受理。等待 stage=applied，代理组网还需核对入口节点。纯转发链不生成节点或订阅。", Recovery: "超时先 GET 同一 id。blocked 时检查 message，修复后按原线路重试。409/428 重新预览，避免重复创建。"},
		{ID: "update_access_route", Title: "原地编辑已有组网", Steps: []agentWorkflowStep{
			step("读取最新 revision 与当前请求配置", "GET", "/api/v1/access-routes/{op}"),
			step("保持 entry_server_id/ix_server_id 不变，提交修改后的配置获取 candidate/token", "POST", "/api/v1/access-routes/{op}/preview"),
			step("提交完整 candidate、expected_revision 与 expected_impact=token", "PUT", "/api/v1/access-routes/{op}"),
			step("查询 stage/message/revision 直到 applied", "GET", "/api/v1/access-routes/{op}"),
		}, Completion: "stage=applied 且 revision 递增、配置与预期一致。", Recovery: "409/428 重新读取最新 revision 并预览；如需更换入口/中转服务器或增减跳数，先停止旧线路再新建。"},
		{ID: "stop_access_route", Title: "停止并清理线路", Steps: []agentWorkflowStep{
			step("读取最新 revision", "GET", "/api/v1/access-routes/{op}"), step("提交 expected_revision", "DELETE", "/api/v1/access-routes/{op}"), step("等待逐段清理结束", "GET", "/api/v1/access-routes/{op}"),
		}, Completion: "stage=retired；stopping_entry/stopping_ix 仍在清理。", Recovery: "读取 message 和最新 revision；不得删除线路管理的底层转发来绕过清理。"},
		{ID: "managed_transit", Title: "已有节点通过受管 VPS 出网", Steps: []agentWorkflowStep{
			step("核对入口节点所在服务器已安装的 sing-box 与锁定版本一致", "GET", "/api/v1/servers/{id}/network/capabilities"),
			step("落地服务器无需占位节点。指定 landing_port（1025–65535），预览两端影响并核对 ready", "POST", "/api/v1/transits/preview"),
			step("使用固定 operation_id 和 expected_impact=token 提交", "POST", "/api/v1/transits"),
			step("按 id 匹配中转，退避轮询并等待落地机首次自动安装锁定版 sing-box 和两端回执", "GET", "/api/v1/servers/{id}/transits"),
		}, Completion: "202 仅表示已受理。等待 stage、landing_status 和 entry_status 均为 applied。", Recovery: "超时先按原 id 核对进度，失败时检查两端状态和 entry_checks。修复后使用最新 updated_at 作为 expected_updated_at 重试。"},
		{ID: "existing_exit", Title: "已有代理或指定网卡出口", Steps: []agentWorkflowStep{
			step("读取可用出口与网卡", "GET", "/api/v1/servers/{id}/network"), step("预览出口创建", "POST", "/api/v1/servers/{id}/egress-profiles/preview"), step("创建出口版本", "POST", "/api/v1/servers/{id}/egress-profiles"), step("预览节点绑定", "POST", "/api/v1/nodes/{id}/network/preview"), step("提交节点网络绑定", "PUT", "/api/v1/nodes/{id}/network"), step("查询实际操作结果", "GET", "/api/v1/network/operations/{op}"),
		}, Completion: "实际网络操作达到成功状态，节点当前配置已应用。", Recovery: "遵循 preview 影响凭证及版本校验；节点入口协议与出口协议分别判断。"},
		{ID: "subscription", Title: "生成或转换订阅", Steps: []agentWorkflowStep{
			step("验证模板、节点选择和分流", "POST", "/api/v1/subscriptions/preview"), step("创建订阅", "POST", "/api/v1/subscriptions"), step("核对资源配置", "GET", "/api/v1/subscriptions/{id}"), step("检查客户端格式渲染", "GET", "/api/v1/subscriptions/{id}/render"),
		}, Completion: "保存与目标格式渲染均成功，实际输出节点数和 omitted_count 已核对。现代 Surge 使用 format=surge 和 profile=surge-vless。渲染正文可能包含凭据。", Recovery: "无通用幂等保证；超时比对资源 ID、字段和创建时间，不按名称盲目重建。"},
		{ID: "share", Title: "创建资源分享", Steps: []agentWorkflowStep{
			step("核对目标与权限", "GET", "/api/v1/servers"), step("创建专用资源及配额", "POST", "/api/v1/shares"), step("核对分享状态、节点和用量", "GET", "/api/v1/shares/{id}"), step("按公开标识查询分享", "GET", "/api/v1/share-pages/{public_id}"),
		}, Completion: "核对各组合入口的稳定 ID、快照、独立配额和服务端 node_id，并确认专用节点已应用。", Recovery: "更新包含组合入口的分享时，读取既有目标并以 entry_version=1 提交完整选择。重签后核对入口 ID 与用量。"},
		{ID: "personal_share_template", Title: "为自己的分享设置客户端模板", Steps: []agentWorkflowStep{
			step("读取自己获分配的分享", "GET", "/api/v1/shares/{id}"), step("读取个人模板", "GET", "/api/v1/me/templates"), step("按需读取历史版本", "GET", "/api/v1/me/templates/{id}/versions"), step("预览未保存草稿", "POST", "/api/v1/shares/{id}/personal-templates/preview-draft"), step("创建个人模板", "POST", "/api/v1/me/templates"), step("用分享节点预览", "POST", "/api/v1/shares/{id}/personal-templates/preview"), step("应用模板", "PUT", "/api/v1/shares/{id}/personal-templates/{format}"), step("核对格式选择", "GET", "/api/v1/shares/{id}/personal-templates"),
		}, Completion: "选择表中对应格式的 template_id 与请求一致；客户端下次更新订阅时生效，预览内容可能包含凭据。", Recovery: "创建超时先查个人模板并比对字段，无法唯一判断时不盲目重建；应用超时先查格式选择，409 时重新读取模板及分享并预览。使用中的模板先复制再修改。"},
		{ID: "delegate_template_management", Title: "授权公共模板管理", Steps: []agentWorkflowStep{
			step("读取目标账户现有授权", "GET", "/api/v1/users/{id}/permissions"), step("二次认证并替换自己授予的权限", "POST", "/api/v1/users/{id}/permissions"), step("核对目标授权", "GET", "/api/v1/users/{id}/permissions"),
		}, Completion: "目标账户的授权列表含期望权限及 effective=true；目标旧会话和 API key 失效，需要重新登录。", Recovery: "超时先读取目标授权核对；替换只影响当前授权者授予的权限，不能覆盖其他人的授权。凭据和验证码不得记录。"},
		{ID: "observe", Title: "监控和排查", Steps: []agentWorkflowStep{
			step("查看服务器回执与诊断", "GET", "/api/v1/servers/{id}"), step("查看本期或时间段用量", "GET", "/api/v1/servers/{id}/traffic"), step("查看操作状态", "GET", "/api/v1/servers/{id}/network/operations"), step("按需有界监听事件", "GET", "/api/v1/events"),
		}, Completion: "报告实际状态与证据；离线、失败、待应用分别说明。", Recovery: "限制查询范围与事件数量；429 遵循 Retry-After，不自动重试写操作。"},
		{ID: "fixed_port", Title: "独立端口转发", Steps: []agentWorkflowStep{
			step("确认协议和授权。零节点服务器无需占位节点，未安装内核时以转发预览的 ready 为准", "GET", "/api/v1/servers/{id}/network/capabilities"),
			step("传 action=create、expected_revision=0。config.listen_port=0 可自动选端口；engine 可选 auto（省略时的默认值）、singbox、nftables。核对 ready、impact 以及 engine.effective、engine.reason，选中 nftables 时阅读 engine.differences", "POST", "/api/v1/servers/{id}/forwards/preview"),
			step("自动选端口时将 resolved_listen_port 回填 config.listen_port，省略 action，提交固定 operation_id 和 expected_impact=impact.token", "POST", "/api/v1/servers/{id}/forwards"),
			step("按 operation_id 退避轮询，首次启用可能需要等待自动安装锁定版 sing-box", "GET", "/api/v1/network/operations/{op}"),
			step("按 resource_id 核对 server_id、revision、监听端口和 effective_engine", "GET", "/api/v1/forwards/{id}"),
			step("切换已有转发的引擎：传 action=update、当前 revision、完整 config 与新的 engine，核对 impact 中该转发的 effect=engine，再按预览提交", "POST", "/api/v1/forwards/{id}/preview"),
			step("配额与限速见 forward_limits 流程", "GET", "/api/v1/forwards/{id}"),
		}, Completion: "202 仅表示已入队。等待 status=applied 并核对 resource_revision 与 effective_engine，UDP 还需实际业务验证。impact.restart_scope=kernel_forward 表示只改内核规则、不重启 sing-box。", Recovery: "超时先查原 operation_id。apply_failed 修复后按 retry_revision 提交 expected_retry_revision 重试。端口或影响冲突时重新预览，避免重复创建。forward_engine 检查不通过时按 message 处理，或改用 engine=auto / singbox；agent 返回 agent_upgrade_required 时先升级 agent，或把该转发改回 singbox。切换引擎由 agent 先建立新路径、确认后再移除旧路径，失败时旧路径继续承载并报告 apply_failed。已有转发不会自动迁移。"},
		{ID: "forward_limits", Title: "转发流量配额与限速", Steps: []agentWorkflowStep{
			step("读取转发的 revision、config、limits；设有配额时 quota 为本期用量，blocked=quota 表示已因配额阻断", "GET", "/api/v1/forwards/{id}"),
			step("传 action=update、当前 revision、name、enabled、完整 config 与 limits（quota_bytes、quota_billing、rate_up_bytes_per_second、rate_down_bytes_per_second，整体替换，{} 为清除）。核对 ready、limits.quota、limits.blocks_now、limits.resumes_now 并阅读 limits.consequences；设有限速时 forward_limit_agent 检查须通过", "POST", "/api/v1/forwards/{id}/preview"),
			step("省略 action，提交固定 operation_id 和 expected_impact=impact.token，body 其余字段与预览一致", "PUT", "/api/v1/forwards/{id}"),
			step("按 operation_id 退避轮询到 applied", "GET", "/api/v1/network/operations/{op}"),
			step("核对 limits 已保存，并按需轮询 quota.billed、quota.exhausted 与 blocked", "GET", "/api/v1/forwards/{id}"),
		}, Completion: "202 仅表示已入队。status=applied 且单条转发的 limits 与请求一致才算设置完成。配额由控制端按转发自身账本和所属服务器账期判定：用量随 agent 心跳结算，达到配额后经下一版期望配置阻断，实际用量可能略超配额；blocked=quota 期间转发、端口预留与历史流量都保留，账期重置、提高或移除配额后自动恢复，无需再次启用。限速是丢包实现的上限，不是保证速率。", Recovery: "超时先查原 operation_id，不要换编号重复提交。forward_limit_agent 检查不通过或 agent 返回 agent_upgrade_required 时先升级 agent，或把两个速率设为 0 后保存；只设配额不需要新 agent。想立即恢复被阻断的转发，提高或移除配额并按预览提交。由转发线路创建的转发不支持配额与限速，接口返回归属冲突。"},
		{ID: "forward_reachability", Title: "转发与线路连通性探测", Steps: []agentWorkflowStep{
			step("一次读取服务器全部转发的 state、reason、latency_ms、最近序列，以及所在专线和中转的线路状态；agent_supported=false 表示需要先升级 agent", "GET", "/api/v1/servers/{id}/reachability"),
			step("按转发编号读取当前状态、连续失败次数与 failing_since", "GET", "/api/v1/forwards/{id}/reachability"),
			step("用 hours（1–48，默认 24）读取 10 分钟一档的成功/失败次数与握手延迟", "GET", "/api/v1/forwards/{id}/reachability/history"),
			step("需要立即复测时提交固定 operation_id；202 只表示已排队", "POST", "/api/v1/forwards/{id}/reachability/probe"),
			step("按返回的 id 退避轮询到 status=done 或 expired，读取 result 与 reachability", "GET", "/api/v1/forward-probes/{probe}"),
			step("读取专线各段状态与 deciding_hop（决定线路状态的那一段）", "GET", "/api/v1/access-routes/{op}/reachability"),
			step("读取中转入口到落地一段的状态；WireGuard 为 unsupported", "GET", "/api/v1/transits/{op}/reachability"),
		}, Completion: "state=reachable 表示转发所在服务器经该转发使用的直连网卡，到目标 IP 和端口的 TCP 握手连续成功，latency_ms 为握手耗时。它与 status=applied 是两件事：applied 只说明配置已下发生效。探测不发送业务数据，不验证协议、UDP、入口监听端口或客户端到入口的链路。unsupported（仅 UDP、经隧道或代理出口、WireGuard 中转）与 unknown（agent 过旧或离线、尚无结果、结果超过 15 分钟）都不是可达；线路只有每一段均为 reachable 才是 reachable。连续 3 次失败才判为 unreachable，恢复需连续 2 次成功。", Recovery: "立即复测的 202 不是结果：超时后用同一 operation_id 重放或直接按 id 查询，同一转发在等待期间不会重复排队。agent 下一次心跳（约 10 秒）领取请求，约 11 分钟未返回即 expired，表示没有测得数据，可重新提交。409 agent_upgrade_required 时先走 agent_maintenance 升级；409 probe_unavailable 表示转发已停用；429 probe_busy 表示该服务器排队已满（16 个），稍后再试。探测本身不会改变任何配置或 revision。只有配置了备用目标的转发才会依据探测结果自动切换，见 forward_failover。"},
		{ID: "forward_failover", Title: "转发备用目标与自动故障切换", Steps: []agentWorkflowStep{
			step("读取转发当前的 revision、config 与 failover（没有该字段表示未配置备用目标）", "GET", "/api/v1/forwards/{id}"),
			step("传 action=update、当前 revision、完整 config 和 failover.backup_host/backup_port（均为 IP 与端口）。核对 ready 以及 failover_agent、failover_measurable、failover_backup_target、failover_backup_engine 四项检查的 message", "POST", "/api/v1/forwards/{id}/preview"),
			step("省略 action，提交固定 operation_id 与 expected_impact=impact.token；202 仅表示已入队", "PUT", "/api/v1/forwards/{id}"),
			step("按 operation_id 退避轮询到 status=applied", "GET", "/api/v1/network/operations/{op}"),
			step("读取 active、active_cause、active_reason、active_since、两个目标各自的 reachability、last_switch、switches_last_hour、suspended_by_cap、paused、quota_blocked 与 automatic（此刻自动切换的判断及 not_before）；quota_blocked=true 时转发因配额用尽被阻断，不探测也不自动切换，解除后自动恢复", "GET", "/api/v1/forwards/{id}/failover"),
			step("手动切换：传 target=primary 或 backup 和固定 operation_id；202 返回 operation，按其 id 轮询到 applied", "POST", "/api/v1/forwards/{id}/failover/switch"),
			step("传 paused=true 暂停自动切换，paused=false 恢复；不改变目标和 revision，手动切换仍可用", "POST", "/api/v1/forwards/{id}/failover/pause"),
			step("需要长时间观察时有界监听 forward.failover 事件，事件只是提示，结论以按编号读取的状态为准", "GET", "/api/v1/events"),
		}, Completion: "配置完成的判定：保存操作 status=applied，且 GET failover 返回 configured=true、两个目标的 reachability.state 均不是 unsupported。自动切换的规则固定：当前目标连续 3 次握手失败被确认为 unreachable，且另一个目标没有被测为 degraded、unreachable 或 unsupported 时切换；位于备用目标时，主目标持续 reachable 满 5 分钟后切回。两次切换至少间隔 3 分钟，每条转发每小时最多自动切换 4 次，达到上限后 suspended_by_cap=true，一小时窗口滑出后自动恢复。agent 离线、结果超过 15 分钟或属于旧 revision 时不切换。每次切换都是一次普通的转发更新：revision 加一、产生一条 network operation 和一条 action=forward.switch 的审计记录（自动切换的操作者为 system，detail.switch.automatic=true），切换是否已在 VPS 生效仍以该 operation 的 status=applied 为准。手动切到备用目标后不会被自动切回，除非备用目标自身被确认不可达；手动切回主目标即恢复自动。", Recovery: "超时后用同一 operation_id 重放手动切换，或直接读取 failover 状态与 last_switch.operation_id，不要换编号重复切换。409 failover_already_active 表示已在该目标；409 failover_not_configured 表示没有备用目标；409 route_owned 表示转发由专线或中转管理。预览的 failover_agent 不通过时先走 agent_maintenance 升级该服务器的 agent，其他服务器不受影响；failover_measurable 不通过说明这条转发无法探测（仅 UDP、隧道或代理出口、域名目标），不能启用故障切换。automatic.last_error 非空表示一次自动切换被常规检查拒绝（例如 agent 维护中、本机策略暂停、端口或授权变化），原因消除后会自动重试。切换后的 operation 为 apply_failed 时按普通转发的 retry_revision 流程处理，未应用的 revision 没有探测结果，期间不会继续自动切换。要彻底停用，提交 failover={} 移除备用目标，转发回到主目标。"},
		{ID: "nat_mapping", Title: "NAT 端口映射", Steps: []agentWorkflowStep{
			step("读取当前 revision 与商家映射", "GET", "/api/v1/servers/{id}/nat"), step("提交 expected_revision 与明确配置", "PUT", "/api/v1/servers/{id}/nat"), step("核对当前映射及 agent 确认", "GET", "/api/v1/servers/{id}/nat"),
		}, Completion: "映射已被 agent 确认；面板不会代替商家建立公网转发。", Recovery: "版本冲突重新读取；本机 root 文件优先时遵守只读约束。"},
		{ID: "server_traffic_settings", Title: "服务器流量单位与出站分段补偿", Steps: []agentWorkflowStep{
			step("读取当前服务器配置与原始配额字节数", "GET", "/api/v1/servers/{id}"),
			step("保留完整可编辑配置，设置 traffic_unit 和 tx_compensation", "PUT", "/api/v1/servers/{id}"),
			step("核对单位、补偿版本、最近采样状态与本期补偿字节数", "GET", "/api/v1/servers/{id}"),
		}, Completion: "核对返回的 tx_compensation_revision 和设置。启用后等待在线 agent 的 usage.tx_compensation_status=active，关闭为 off。", Recovery: "超时先查询同一编号。pending、waiting 或 baseline 时等待采样并检查 agent 版本，unavailable 或 inconsistent 时检查计费网卡和根队列。关闭后保留本期已记补偿。"},
		{ID: "server_resolve_strategy", Title: "服务器出口解析策略（IPv4 / IPv6 优先或仅用一种）", Steps: []agentWorkflowStep{
			step("读取当前 resolve_strategy 与 desired.revision", "GET", "/api/v1/servers/{id}"),
			step("可选：用同一请求体预览影响，核对将随进程重启的其他节点与转发", "POST", "/api/v1/servers/{id}/preview"),
			step("保留完整可编辑配置，设置 resolve_strategy 为 prefer_ipv4、prefer_ipv6、ipv4_only 或 ipv6_only；不要同时提交与之矛盾的 ipv4_only", "PUT", "/api/v1/servers/{id}"),
			step("退避轮询，核对 resolve_strategy 已保存、desired.revision 已前进且 desired.in_sync=true", "GET", "/api/v1/servers/{id}"),
		}, Completion: "PUT 200 只表示已保存并发布新配置。等待在线 agent 使 desired.in_sync=true 且 desired.error 为空，才算内核配置已应用。prefer_* 只调整域名解析的先后；ipv6_only 只使用 AAAA 记录，无 IPv6 记录的域名将无法访问，客户端发送 IPv4 字面量时仍走 IPv4；ipv4_only 是硬限制并覆盖全部节点。Snell 节点只能关闭 IPv6。", Recovery: "400 resolve_strategy_conflict 时去掉 ipv4_only 字段只提交 resolve_strategy。409 agent_upgrade_required 时设置未保存，先升级该服务器 agent 再重试同一请求。超时先读取服务器详情，重复提交相同值是幂等的；desired.error 非空或 ipv6_only 导致站点不可达时改回 prefer_ipv6 或 prefer_ipv4。"},
		{ID: "node_resolve_strategy", Title: "单个节点覆盖出口解析策略", Steps: []agentWorkflowStep{
			step("读取节点的 server_id、resolve_strategy 与 effective_resolve_strategy", "GET", "/api/v1/nodes/{id}"),
			step("可选：用同一请求体预览影响，核对将随进程重启的其他节点与转发", "POST", "/api/v1/nodes/{id}/resolve-strategy/preview"),
			step("设置覆盖值，空字符串表示继承服务器", "PUT", "/api/v1/nodes/{id}/resolve-strategy"),
			step("核对 resolve_strategy 与 effective_resolve_strategy", "GET", "/api/v1/nodes/{id}"),
			step("退避轮询节点所在服务器，直到 desired.in_sync=true", "GET", "/api/v1/servers/{id}"),
		}, Completion: "PUT 200 只表示已保存并发布。节点 effective_resolve_strategy 与预期一致，且所在服务器 desired.in_sync=true、desired.error 为空，才算已应用。节点级取值只影响该节点域名目标的解析；不需要客户端更新订阅。", Recovery: "409 resolve_strategy_restricted 时服务器为 ipv4_only，先按 server_resolve_strategy 修改服务器或放弃覆盖。400 resolve_strategy_unsupported 表示节点不是受管部署节点或 Snell 不支持该取值。409 agent_upgrade_required 时未保存，升级 agent 后重试。超时先读取节点，重复提交相同值是幂等的；要撤销提交空字符串。"},
		{ID: "setting_impact_preview", Title: "保存服务器或节点设置前预览影响范围", Steps: []agentWorkflowStep{
			step("读取服务器当前可编辑配置", "GET", "/api/v1/servers/{id}"),
			step("服务器设置：提交与 PUT /api/v1/servers/{id} 相同的完整请求体，只预览不保存", "POST", "/api/v1/servers/{id}/preview"),
			step("节点解析策略覆盖：提交与 PUT 相同的请求体，只预览不保存", "POST", "/api/v1/nodes/{id}/resolve-strategy/preview"),
			step("核对影响并取得用户确认后，按原流程保存服务器设置", "PUT", "/api/v1/servers/{id}"),
			step("或按原流程保存节点覆盖", "PUT", "/api/v1/nodes/{id}/resolve-strategy"),
		}, Completion: "预览只读，read 范围即可调用，不保存也不发布。changed=false 表示 agent 收到的配置不变；impact.runtime_change=false 表示没有进程或内核规则变化。impact.restart_scope=server_singbox 表示该服务器共享的 sing-box 进程重新加载，impact.nodes 与 impact.forwards 中 effect=restart 的其他节点和转发会短暂中断，数量见 other_restart_nodes、other_restart_forwards；effect=strategy 是被修改的节点本身，disable、resume 表示停止或恢复服务。Snell、Xray、mieru 节点各自独立运行，只在自身配置变化时列出；内核（nftables）转发不随 sing-box 重新加载而中断。保存不需要预览结果，直接 PUT 的行为不变。", Recovery: "列表依据预览时刻已保存的配置计算，不代表实时运行状态；预览后节点或转发有增减时重新预览。预览返回与保存相同的字段校验错误（如 resolve_strategy_invalid、resolve_strategy_restricted、agent_upgrade_required），按对应保存流程处理；服务器 IPv6 地址可达性等只在保存时检查。预览没有副作用，超时可直接重试。"},
		{ID: "network_billing", Title: "网卡流量计费来源", Steps: []agentWorkflowStep{
			step("读取现有计费来源与 revision", "GET", "/api/v1/servers/{id}/network/billing"), step("按用户要求修改来源", "PUT", "/api/v1/servers/{id}/network/billing"), step("核对配置与实际应用状态", "GET", "/api/v1/servers/{id}/network/billing"),
		}, Completion: "来源配置已被 agent 确认；计费来源不等于业务出口。", Recovery: "按整个账期方向聚合后计费；不要用节点计量要求网卡计量数值相同。"},
		{ID: "agent_maintenance", Title: "受管 VPS agent 升级或卸载", Steps: []agentWorkflowStep{
			step("查询目标主机维护能力、版本与任务", "GET", "/api/v1/servers/{id}/maintenance"), step("按明确授权提交带二次认证及目标确认的任务", "POST", "/api/v1/servers/{id}/maintenance"), step("查询同一任务并核对结果", "GET", "/api/v1/servers/{id}/maintenance"),
		}, Completion: "对应任务 succeeded；升级后 agent 在线且版本符合控制端分发目标。", Recovery: "202 或主机失联不能当成功；先查原任务，保留固定任务编号和备份。"},
		{ID: "maintenance", Title: "原生安装升级或卸载", Steps: []agentWorkflowStep{
			step("确认控制端维护能力、阻塞原因、build（release/prerelease/development）、schema_version 与 prerelease_channel", "GET", "/api/v1/system/maintenance"), step("核对实际发行目标；prerelease=true 表示来自已开启的预发布通道", "GET", "/api/v1/system/maintenance/latest"), step("仅授权时提交目标任务，需密码与已启用的两步验证", "POST", "/api/v1/system/maintenance"), step("按返回任务编号核对结果", "GET", "/api/v1/system/maintenance"),
		}, Completion: "对应任务 succeeded；Docker 部署使用宿主机 Compose 流程，不调用原生维护执行器。build=development 时不比较版本先后，直接把 latest 返回的版本作为目标安装正式版。", Recovery: "同一任务编号查询结果；升级失败核对备份和回滚状态，不能将 202 当成功。任务 failed 且 stage=schema_preflight 表示目标支持的数据库结构版本低于现有数据库，服务未停止、未改动：改装结构版本不低于 schema_version 的版本，或由主机管理员按 docs/operations.md 第 6.3 节恢复测试前备份后再安装；相同目标重试不会成功。"},
		{ID: "maintenance_prerelease_channel", Title: "开启或关闭预发布更新通道", Steps: []agentWorkflowStep{
			step("读取当前通道 prerelease_channel 与构建类型", "GET", "/api/v1/system/maintenance"), step("仅在管理员明确要求时提交 maintenance.prerelease_channel 为 \"1\"（接收预发布版本）或 \"0\"（仅正式版）", "PUT", "/api/v1/settings"), step("核对通道已变化", "GET", "/api/v1/system/maintenance"), step("查询该通道下的发行目标", "GET", "/api/v1/system/maintenance/latest"),
		}, Completion: "GET /api/v1/system/maintenance 的 prerelease_channel 与提交值一致。默认关闭；开启后 latest 仅在存在比最新正式版更新的预发布版时返回它（prerelease=true），否则仍返回正式版。通道同时约束查询结果和升级请求：关闭时向预发布版本发起升级返回 409 prerelease_channel_disabled。安装仍需单独提交带二次认证的维护任务，下载仓库、标签格式和发行包校验不变。", Recovery: "PUT 可用相同值重放，只有实际变化才写入 maintenance.prerelease_channel 审计。400 表示取值不是 \"0\" 或 \"1\"；503 audit_unavailable 表示审计未写入且通道未更改。不要为了让升级通过而自行开启，测试机用完后改回 \"0\"。"},
	}
	// Keep the original workflow ID discoverable for existing clients.
	for _, flow := range items {
		if flow.ID == "managed_transit" {
			flow.ID = "managed_exit"
			items = append(items, flow)
			break
		}
	}
	for i := range items {
		for j := range items[i].Steps {
			s := &items[i].Steps[j]
			for _, op := range operations {
				if op.Method == s.Method && op.Path == s.Path {
					s.OperationID, s.Available = op.OperationID, op.Available
					break
				}
			}
		}
	}
	return items
}
