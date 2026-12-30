# 1. 常用业务请求

此文件提供已对照服务端请求结构的示例，不是完整 schema。先读取部署实例的 `/api/v1/agent/capabilities`，确认目标路由、角色、scope、实时权限与版本。每次任务或更换 key 后重新查询，并按 operations 和 workflow 各步骤的 available 判断；资源范围仍需服务端校验。示例中的 ID、名称与 `example.com` 均为占位；不代表用户的实际 VPS。

## 1.1 查询状态

| 目的 | 方法与路径 | 需要关注 |
|---|---|---|
| 仪表盘 | `GET /api/v1/dashboard` | 成员只返回可访问的分享和订阅 |
| 服务器列表/详情 | `GET /api/v1/servers`、`GET /api/v1/servers/{id}` | 管理员；包含地址，勿回显整份响应 |
| 本期流量 | `GET /api/v1/servers/{id}/traffic?period=current` | 需要设置月重置日；滚动查询改用 `?days=7` |
| 节点筛选 | `GET /api/v1/nodes?server_id=1&source=deployed` | 可另用 `q`、`external_sub_id`、`share_id`；返回 URI/凭据 |
| 期望配置 | `GET /api/v1/servers/{id}/desired` | 配置包含秘密；检查 revision/status 及 agent 已应用状态 |
| 网络操作结果 | `GET /api/v1/network/operations/{op}` | 使用真实响应中的操作编号 |
| 分享/订阅 | `GET /api/v1/shares`、`GET /api/v1/subscriptions` | 成员仅能读取自己有权访问的记录，响应含访问链接 |

## 1.2 添加服务器与部署节点

`POST /api/v1/servers` 的示例 body：

```json
{
  "name": "示例服务器",
  "region": "TEST",
  "public_host": "vps.example.com",
  "tags": [],
  "notes": "",
  "quota_bytes": 107374182400,
  "quota_reset_day": 1,
  "quota_billing": "dual",
  "core_mode": "stable",
  "ipv4_only": false,
  "resolve_strategy": "prefer_ipv4",
  "cert_mode": "self_signed",
  "enabled": true
}
```

`quota_bytes=0` 表示不限量。计费方式 `dual`=入+出、`up`=入站、`down`=出站、`max`=整期两方向较大值。校准读数可使用 `quota_calibrated_inbound_bytes` 和 `quota_calibrated_outbound_bytes`，必须同时填写非负数且已配置重置日；请按用户实际服务商读数设置，不能推测。

`resolve_strategy` 取 `prefer_ipv4`、`prefer_ipv6`、`ipv4_only` 或 `ipv6_only`，决定域名目标使用哪种地址；`ipv4_only` 等同 `ipv4_only=true`（两个字段始终一致，只需提交本字段），是覆盖全部节点的硬限制。`prefer_ipv6` 和 `ipv6_only` 需要支持该设置的 agent。单个受管部署节点可用 `PUT /api/v1/nodes/{id}/resolve-strategy` 提交 `{"resolve_strategy": "ipv6_only"}` 覆盖，空字符串表示继承，节点的 `effective_resolve_strategy` 为生效值。保存后读取服务器详情，以 `desired.in_sync=true` 判定已应用。

保存前可预览影响：`POST /api/v1/servers/{id}/preview`（请求体同更新服务器）或 `POST /api/v1/nodes/{id}/resolve-strategy/preview`（请求体同节点覆盖），只读、read 范围可用，返回 `{"changed": bool, "impact": {...}}`。`impact.restart_scope=server_singbox` 表示共享的 sing-box 进程重新加载；`impact.nodes`、`impact.forwards` 按编号和名称列出受影响项，`effect=restart` 的会短暂中断，`other_restart_nodes`、`other_restart_forwards` 是除被修改节点外的数量。列表反映预览时刻的配置，保存时不需要提交预览结果。

已有记录通过 `PUT /api/v1/servers/{id}` 更新，先读再保留全份配置；遗漏普通字段可能将其重置。不要将详情中的派生信息、agent token 或 metrics 作为更新 body。

`POST /api/v1/servers/{id}/enroll-token` 无需 body，返回 15 分钟有效的 `token` 和 `install_command`。不要回显或持久化它们；生成安装命令不等于获准 SSH 到 VPS 执行。

`POST /api/v1/servers/{id}/nodes` 的基本部署 body：

```json
{"name":"示例 Snell 节点","protocol":"snell","port":0,"tags":[]}
```

`port=0` 由服务端分配。其它可用字段包括 `sni`、`domain`、`obfs`、`snell_version`、`mieru_transport`、`cert_id`、`cert_mode`，具体协议和能力以 `/api/v1/meta`、服务器网络能力及官方内核能力为准。服务端生成节点凭据，201 表示记录已创建；仍需查询服务器 desired/apply 状态。

普通接入部署 VLESS XHTTP 时，先读取服务器的 `xhttp_block_reason` 并确认字段存在且为空。请求中传 `"protocol":"vless","vless":{"transport":"xhttp","security":"reality","xhttp":{"path":"/connect","mode":"auto"}}`。缺省 VLESS 组合继续使用 TCP/Vision。201 或 202 后先按 `Location` 查节点和 desired/apply；202 的已有节点可在排除发布错误后调用服务器 `republish`。普通接入请求超时要先核对固定端口与节点 ID。

VLESS 普通 TLS 的 TCP、WS、gRPC 及 Trojan WS/gRPC 先检查 `tls_transport_block_reason` 存在且为空。普通接入示例为 `{"protocol":"trojan","domain":"origin.example.org","trojan":{"transport":"grpc","security":"tls","grpc":{"service_name":"edge.RPC"}}}`。WS 改为 `"transport":"ws","ws":{"path":"/connect","host":"edge.example.org"}`。`domain` 是证书域名及 SNI；WS Host 是 HTTP 请求头。外部证书按本机登记 ID 引用。分享快照沿用相同结构。主机不兼容返回 `409 tls_transport_unavailable`；升级 agent 并等新心跳后重试。核对目标版本和 `tls_transport_version=1` 的应用回执。

仅 IPv6 部署使用服务器的 `public_host_ipv6` 或本节点的独立地址。可以先用 `GET /api/v1/servers/{id}/ipv6-endpoint/check` 检查 `host=v6.example.com` 的 DNS 和网卡匹配，再用 `POST /api/v1/servers/{id}/nodes/preview` 检查初始监听和端口。

```json
{
  "protocol": "anytls",
  "ingress_family": "ipv6",
  "network": {
    "ingress_family": "ipv6",
    "listen_mode": "public_ipv6",
    "advertise_mode": "inherit_ipv6",
    "on_unavailable": "block"
  }
}
```

预览 `readiness.ready=true` 后，用原部署接口提交相同策略、预览给出的 `port` 和 `expected_ipv6`（返回的 `confirmation`），以及固定的 32 位十六进制 `operation_id`。超时用同一请求重试。节点详情 `ipv6_ingress_ready=true` 时才请求连接参数。仅 IPv6 指客户端接入，业务出站按现有出口策略处理。

## 1.3 订阅预览与创建

`POST /api/v1/subscriptions/preview`：

```json
{
  "name": "示例订阅",
  "kind": "generated",
  "default_format": "mihomo",
  "format": "mihomo",
  "node_selection": {"node_ids": [1], "external_sub_ids": []},
  "enabled": true
}
```

现代 Surge 完整配置使用 `format="surge"` 和 `profile="surge-vless"`，旧档省略 `profile`。读取已保存预览或公开订阅时使用同名查询参数。响应含 `format`、`body`、实际输出的 `node_names`、`omitted_count`、`groups`，`body` 可能含节点密码。确认预览后，移除仅用于预览的 `format` 与 `profile`，向 `POST /api/v1/subscriptions` 提交。其它字段包括 `template_id`、`proxy_groups`、`chains`、`rules`、`rule_providers`、`expire_at`、`traffic_limit_bytes`、`reset_day`、`userinfo_header`、`show_info_nodes`、`allowed_user_ids`、`short_link`。空模板/代理组规则遵循模板默认语义，不能向其中写个人更新地址或网段。

创建订阅没有通用幂等 key；提交前可记录现有订阅 ID 与请求时间。创建请求超时后，通过列表/详情比对新增 ID、kind、节点选择、模板等完整请求字段及创建时间，不能只看同名记录；多个候选或证据不足时仍为结果未知，不再次 POST。用户索取链接时，可说明面板内的记录 ID/名称，让其在订阅详情领取，或使用其已授权的私有文件/秘密管理器交付，不在聊天展开 token。

转换外部订阅使用 `kind="imported"` 和 `source_external_id`；不接受 `uploaded_content`。`GET /api/v1/subscriptions/{id}/render?format=mihomo` 返回 JSON，其中 `body` 是客户端配置。轮换 token 使用 `POST /api/v1/subscriptions/{id}/rotate-token`，旧链接随之失效。

模板 `POST /api/v1/templates` 使用 `name`、`kind`、`description`、`content`、`variables`；`kind` 为 `mihomo`、`surge`、`singbox` 或 `shadowrocket`。预设 `POST /api/v1/presets` 使用 `name`、`groups`、`rules`，套用时需要把 groups 和 rules 一并写入订阅，不能只套一半。

## 1.4 创建和管理分享

同一服务器的不同组合可分别放入 `targets[].entries[]`。每项传稳定 `id`、`snapshot` 和独立 `quota_bytes`，其中 `snapshot.protocol`、`snapshot.vless` 与部署组合一致。`node_id` 由服务器分配。更新含组合入口的分享须读取完整目标并发送 `entry_version: 1`。

`POST /api/v1/shares`：

```json
{
  "name": "示例分享",
  "user_id": null,
  "targets": [{"server_id": 1, "protocols": ["snell"]}],
  "extra_node_ids": [],
  "quota_bytes": 10737418240,
  "billing_mode": "dual",
  "reset_day": 1,
  "expires_at": null,
  "template_id": null,
  "connlog_enabled": false,
  "notes": ""
}
```

`user_id` 可指向真实已存在成员，`targets` 为要生成专用节点的目标。`extra_node_ids` 是复用节点，不产生独立分享节点计量。expires_at 使用 RFC 3339 时间，quota/billing/reset 与服务器相同公式。分享不接受订阅预设覆盖。

拥有 `shares.create` 的成员可以创建绑定自己的分享；服务器范围授权会逐目标校验，不能替他人创建或绑定分享。分享的暂停、恢复、重置、撤销、重签和删除可分别按分享范围授权；配额、目标和网络编辑仍要求管理员。`shares.view` 只显示状态和用量，`shares.links` 才显示订阅链接、节点和凭据。

暂停/恢复分别为 `POST /api/v1/shares/{id}/pause`、`POST /api/v1/shares/{id}/resume`，无需 body。`reset` 会改变用量，`revoke`/`reissue` 会改变凭据，均为写操作且需属于用户请求。创建响应含节点/订阅秘密；即使返回 201，也应检查专用节点是否真正应用。

成员通过 `GET /api/v1/me/templates` 和 `POST /api/v1/me/templates` 管理个人模板，创建 body 与管理员模板相同；单条资源支持 GET、PUT、DELETE。最多 32 个，正文和变量各最多 256 KiB。使用中的模板不能修改，应复制成新模板，预览并应用后再按需删除旧模板；删除会使引用它的分享恢复默认。

管理员可分别授予 `templates.create`、`templates.edit`、`templates.delete`。先 `GET /api/v1/users/{id}/permissions`，再 `POST` 同路径提交 `{"grants":[{"permission":"templates.create","scope":{"kind":"all"}}],"password":"当前账户密码","code":"已启用两步验证时填写"}`；此操作原子替换当前授权者对目标的授权，保留其他授权者的记录。先核对完整列表，避免无意删除自己的其他授权。目标账户及其下级授权链的现有会话和 API key 会失效。权限和所有者变更需要二次认证，不要记录认证字段；其他模块仍要求管理员。

对自己的分享，`POST /api/v1/shares/{id}/personal-templates/preview` 提交 `{"template_id":1,"format":"mihomo"}`，响应 body 含实际节点凭据。确认后 `PUT /api/v1/shares/{id}/personal-templates/mihomo` 提交 `{"template_id":1}`，用 `GET /api/v1/shares/{id}/personal-templates` 核对对应格式的模板 ID；`DELETE` 同一格式路径恢复默认。格式为 mihomo、surge、shadowrocket、singbox。自动链接按识别出的格式选择模板，raw/uri 不应用完整配置模板。分享转交会清除旧选择，客户端下次更新订阅才生效。创建超时先核对列表，应用超时先核对选择；409 时重新读取并预览。

## 1.5 网络变更与维护

网络 preview 字段取决于目标资源，复用对应实例返回的确认凭证，不伪造它们。服务器网络能力为 `GET /api/v1/servers/{id}/network/capabilities`，当前网络为 `/network`。网络操作重试使用 `POST /api/v1/network/operations/{op}/retry`，body 为：

```json
{"expected_retry_revision": 0}
```

实际 revision 必须来自读取结果，示例 0 不能原样用于真实重试。409 后重新查询状态。

节点入口来源限制也使用节点网络 preview/PUT。`network.ingress` 支持：

```json
{
  "mode": "relay_only",
  "source_cidrs": ["203.0.113.10/32"]
}
```

`relay_only` 是仅允许指定中转出口的强保证模式；`deny_countries` 使用 `countries`（ISO 3166-1 两位代码），控制端预览时会固定“设置 → IP 数据”中选定的地址库版本并返回物化的 `geo_provider`、`geo_version`、`geo_ipv4_cidrs` 和 `geo_ipv6_cidrs`，这些字段随完整 `network` 原样提交。实际源 IP 不等于被中转前的客户端 IP，不能用它判断原始客户端地区。保存后查询 `/api/v1/network/operations/{op}`，只有 `status=applied` 才算 agent 已应用。管理员可调用 `POST /api/v1/geoip/refresh` 更新并重新发布已有地区拒绝策略；数据更新失败时保留上一份已验证集合，不自动放宽入口。

控制端维护前检查 `GET /api/v1/system/maintenance` 和 `GET /api/v1/system/maintenance/latest`；agent 维护前检查 `GET /api/v1/servers/{id}/maintenance`。其 `required_capabilities` 列出本机当前配置依赖的 agent 能力（`name`、`label`、首个支持版本 `since`、在线 agent 是否缺少 `missing`）：不支持这些能力的 agent 会被拒绝下发配置，也无法降级安装，需先关闭对应设置。维护请求统一字段为 `id`（32 位小写十六进制任务编号）、`role`（`controller`/`agent`）、`action`（`update`/`uninstall`）、`version`、`purge`、`remove_caddy`、`delete_server`、`password`、`code`、`confirm`。使用权限为 0600 的临时 body 文件，密码/验证码不进入命令参数或聊天。

目标路径为 `POST /api/v1/system/maintenance` 或 `POST /api/v1/servers/{id}/maintenance`。update 需正式发行版本且不可 purge；agent 版本必须与控制端当前提供的发行版相符。卸载控制端 `confirm="VpsCT"`，卸载 agent 使用完整服务器名称；卸载不传 version，默认不清空数据。`remove_caddy` 只用于控制端卸载且须 `purge=true`；`delete_server` 只用于 agent 卸载。具体执行能力以当前维护状态为准。

为一次维护生成一个 task id；请求断连后查询该 id 的状态，不生成新 id 盲目再次提交。202/queued/running 均不能报告成功。

`GET /api/v1/system/maintenance` 另返回以下字段，提交控制端升级前先读：

| 字段 | 含义 |
|---|---|
| `build` | `release`（正式版）、`prerelease`（预发布标签）或 `development`（开发构建：带 git describe 后缀、`-dirty`、只有提交号或 `dev`） |
| `schema_version` / `supported_schema_version` | 现有数据库的结构版本，以及当前程序能打开的最高结构版本 |
| `prerelease_channel` | 是否接收预发布版本，对应设置 `maintenance.prerelease_channel` |

`build=development` 时不要比较版本号先后：把 `latest` 返回的 `version` 作为目标提交 update 即可（面板中显示为「安装正式版」）。升级执行器在停止服务之前，比较目标发行包支持的结构版本与 `schema_version`；目标较低时任务以 `status=failed`、`stage=schema_preflight` 结束，`message` 给出两个版本号，服务和数据均未改动。这种失败用相同目标重试不会成功，需安装结构版本不低于 `schema_version` 的版本，或由主机管理员按 `docs/operations.md` 第 6.3 节恢复测试前备份后再安装。发行包不含结构版本信息的旧版本不做这项检查。

预发布通道默认关闭。只有管理员明确要求时，才用 `PUT /api/v1/settings` 提交 `{"maintenance.prerelease_channel":"1"}`（关闭为 `"0"`，其他值返回 400）；需管理员和 `write` scope，变化会写入 `maintenance.prerelease_channel` 审计。开启后 `GET /api/v1/system/maintenance/latest` 仅在存在比最新正式版更新的预发布版时返回它，并带 `prerelease=true`；通道不能通过请求参数选择，也不改变下载仓库、标签格式、发行包校验和二次认证。

通道关闭时，向预发布版本发起控制端升级（`POST /api/v1/system/maintenance`，`action=update` 且 `version` 为预发布标签）返回 409 `prerelease_channel_disabled`，任务不会创建；改用正式版本，或由管理员先开启通道。

## 1.6 设置与动态字段

`PUT /api/v1/settings` 是合并更新，只提交本次要修改的允许键；可写键及范围查看部署版本的接口合约。不要把 `GET /api/v1/settings` 整份回传，其中可能包含内部键、不可写键和密钥掩码。在线 GeoIP 默认关闭，启用需用户明确请求。

手工节点 `params`、出口 `config`、订阅 `rule_providers` 等字段使用不透明 JSON，通用 OpenAPI object 只表示外层类型。内部字段以对应协议/出口的产品定义及已有合法配置为准；新建时若没有足够字段依据，先取得该类型的实际 schema，不能借用其他协议的参数或随意填入。

## 1.7 连接日志导出

`GET /api/v1/connlog/export` 返回 CSV，需使用 `--output` 保存。`from`、`to` 可用 RFC 3339 时间或 `YYYY-MM-DD`；另可按 `server_id`、`node_id`、`share_id`、`host`、`src` 过滤。导出忽略传入 `limit`/`offset`，按内部固定批量读取且有固有行数上限；不能用 offset 将 CSV 分页拼接成完整历史。客户端上限 16 MiB，较大结果应缩小 from/to 时间范围并核对范围边界与服务端上限。

## 1.8 转发线路：两台、三台及导入落地

能力目录的 `workflows` 给出从查询、预览、创建到核对结果的操作顺序，每一步含实时 `operation_id` 和 `available`。`available` 仅表示当前 key/角色能否调用；资源归属、端点变化、网络与内核能力仍在实际执行时校验。不要把整个 workflow 当成自动授权的批量任务。

三台结构为“入口 → 中转 → 落地节点”；两台结构为“入口 → 落地节点”。落地服务始终需要，可运行在第 2 台机器上。面板默认三台，API 不提供隐含中转，`ix_server_id=0` 或省略表示两台。以下三台预览示例的 ID 必须换成查询到的实际 ID；一次创建自行生成 32 位小写十六进制 `operation_id` 并保持固定：

```json
{
  "operation_id": "0123456789abcdef0123456789abcdef",
  "name": "示例线路",
  "entry_server_id": 1,
  "ix_server_id": 2,
  "landing_node_id": 3,
  "entry_port": 0,
  "ix_port": 0,
  "network": "tcp",
  "source_mode": "all",
  "source_cidrs": []
}
```

两台时明确设置 `ix_server_id=0`，同时不填写中转地址/端口/出口字段；受管落地须在入口以外的服务器。若不需要绑定代理节点或自动生成订阅（纯 2～3 跳端口转发专线），可将 `landing_node_id` 设为 `0` 并显式提供 `landing_host` 与 `landing_port`（1–65535），此时 `subscription_id` 为 `null` 且 `GET /api/v1/access-routes/{op}/node` 返回 409。**入口与中转均不需要部署任何代理节点**，即使尚未安装 `sing-box`（`installed_core_version == ""`），只要当前锁定版本兼容，预览会放行首次按需安装并由 agent 自动拉取锁定版官方 `sing-box`（若已安装旧版仍须先在设置页显式升级，禁止创建临时占位节点）。绑定落地节点时用户使用投影后的入口订阅。产品配置不会自动购买、建立物理专线；主机之间的网络与路由需预先接通。

1. 用 `GET /api/v1/nodes` 按 `q`、`source`、`server_id` 等筛选。落地支持 `deployed`、`imported`、`manual`，不是只支持 SS。用 `/nodes/parse` 和 `/nodes/import` 导入时通过私有 body 文件传 `text`，不要把 URI 放命令参数。
2. 向 `POST /api/v1/access-routes/preview` 提交选择。`network` 为 `tcp` 或 `both`，应根据节点的实际线缆传输协议选择；VLESS 的 UDP 业务并不等于要 UDP 转发。按实际能力/错误提示处理，不擅自降级。
3. 检查 `ready`、`waiting_authorization` 和 `checks`；不就绪先处理网络、节点状态或本机授权。成功后**完整使用返回的 `candidate`**，仅增加 `expected_impact=token`，向 `POST /api/v1/access-routes` 提交，不能重新拼接表单默认值。
4. 202 后按返回 `id` 查询 `GET /api/v1/access-routes/{op}`，关注 `stage`、`message`、`revision`。`pending_landing`、`pending_ix`、`pending_entry` 是待应用，`blocked` 是阻塞；只有 `applied` 才可继续。用有界轮询和合理间隔，不无限等待。
5. `GET /api/v1/access-routes/{op}/node` 在线路应用后返回入口节点 `node`。若 `uri` 为空，表示单节点链接无法完整表达连接参数（例如仅 TCP 的 SS），可按 `subscription_id` 获取兼容订阅。线路未就绪时返回 409。响应含认证信息，应保存到私有输出文件。
6. 超时或断连后先 GET 原 `id`；不存在时也先确认是否请求尚在执行。创建支持同一 `operation_id` 和相同完整 candidate 的核对后重放；同编号但配置不同会冲突。409/428 重新读取和预览，不生成新编号盲目重建。
7. 用户要求修改已有线路时，先 `GET /api/v1/access-routes/{op}` 获取当前配置和最新 `revision`，保持 `entry_server_id` 与 `ix_server_id` 不变，向 `POST /api/v1/access-routes/{op}/preview` 预览，再携带 `expected_revision` 和 `expected_impact=token` 提交 `PUT /api/v1/access-routes/{op}`（202 后轮询至 `applied`）。如需更换入口/中转服务器或增减中转跳数，须先停止再新建。
8. 用户要求停止时，GET 当前线路，把最新 `revision` 作为 `expected_revision` 提交 `DELETE /api/v1/access-routes/{op}`。继续查询至 `retired`；`stopping_entry`、`stopping_ix` 尚未清理完成。阻塞重试使用 `POST /api/v1/access-routes/{op}/retry` 和最新 `expected_revision`。不要直接删除其底层转发。

接口字段保留 `ix_*` 兼容已有客户端，这些字段的产品含义是“中转”，不表示所有专线均为 IX。导入订阅更新导致落地端点/身份变化时，线路可能阻塞，应重新核对并按产品流程处理。

## 1.9 已有节点更换出口

用户仍连接原节点，服务端再通过目标出口访问网站，与端口接入转发不同。

- 受管 VPS：使用 `/transits/preview`、`/transits`，从实际网络能力选择可用协议；源节点可为服务端已支持的 VLESS 等协议，不根据旧 SS 示例限制。落地 VPS 无需预先部署代理节点（未安装 `sing-box` 时首次应用自动安装锁定版本）。查询 `/servers/{id}/transits` 的两端状态及 stage。
- 已有代理/面板节点/网卡：先查询 `/servers/{id}/network` 和出口列表；按 OpenAPI `config` 的 `x-kind-schemas` 创建 direct、SOCKS5、SS-2022、SSH、WireGuard 或 `node`（直接传 `node_id`，支持自己其他服务器部署或外部导入的 VLESS/Trojan/Hysteria2/AnyTLS/TUIC v5/VMess/SS/SOCKS5/HTTP 节点，由控制端自动编译出站凭据，不可手工上传 `credentials`）出口。随后 `/nodes/{id}/network/preview` 预览绑定、`PUT /nodes/{id}/network` 提交，并查询返回的网络任务。
- 仅转发固定端口（单机直转）：使用 `POST /api/v1/servers/{id}/forwards/preview` 和 `POST /api/v1/servers/{id}/forwards`（支持零节点服务器直接创建并首次自动安装锁定版 `sing-box`）。创建预览时可传 `config.listen_port: 0` 由控制端自动分配可用端口（NAT 机自动从已确认映射池挑选），响应返回 `resolved_listen_port` 与 `impact.token`；提交时须将 `config.listen_port` 设为 `resolved_listen_port` 并携带 `expected_impact` 与固定 `operation_id`。出口支持默认路由、`direct`、`socks5`、`ssh`、`wireguard`、`ss2022` 与 `node`；`source_mode: "cidr"` 时 `source_cidrs` 留空将拒绝任何来源。202 后轮询 `GET /api/v1/network/operations/{op}` 至 `status=applied`，并可用 `GET /api/v1/forwards/{id}` 单条核对最新配置与 revision（首次安装内核耗时略长，超时先查原 `operation_id` 再决定是否原样重放）。多段线路交给 `access-routes` 管理，不在不同功能中重复创建。
- 转发配额与限速：请求可带 `limits`（`quota_bytes`、`quota_billing`、`rate_up_bytes_per_second`、`rate_down_bytes_per_second`，整体替换；更新时省略为保持原值，`{}` 为清除）。按 `forward_limits` workflow 执行：GET 单条转发取 `revision` → 预览并把 `limits.consequences`、`limits.quota`、`limits.blocks_now`/`resumes_now` 转述给用户 → 提交 → 轮询操作到 `applied` → GET 核对 `limits`。用量与阻断状态读 `GET /api/v1/forwards/{id}` 的 `quota` 与 `blocked`（`quota` 表示配额用尽被阻断，转发未被删除或停用，账期重置、提高或移除配额后自动恢复）。向用户说明限速是丢包实现的上限而非保证，一个方向的全部连接共享；不要承诺精确速率。`forward_limit_agent` 检查不通过时需先升级 agent；只设配额不需要。线路创建的转发不支持。
- 转发引擎：请求可带 `engine`（`auto`/`singbox`/`nftables`，创建省略为 `auto`，更新省略为保持原值）。预览后读取 `engine.effective` 与 `engine.reason`；为 `nftables` 时把 `engine.differences` 转述给用户（仅 IPv4、同网卡进出、连接上限超出表现为超时、UDP 由 conntrack 超时回收且无活跃会话数等）。`forward_engine` 检查不通过时按 `message` 处理或改用 `auto`。应用后用 `GET /api/v1/forwards/{id}` 核对 `effective_engine`。已有转发不会自动迁移；切换引擎需用户明确同意，并说明经旧路径建立的连接会结束。不要为了使用内核转发而修改主机防火墙、sysctl 或 Docker 配置。

这些步骤需实际 preview 凭证和 revision。完成条件由最新节点回执与网络任务决定，不能仅凭 PUT 成功或旧的 applied 状态认定本次修改成功。

## 1.10 换端口与不可用黑名单

快捷换端口适用于全部受管部署协议，先 GET `/api/v1/nodes/{id}` 读取 `network_revision`（可选调用 `GET /api/v1/nodes/{id}/port-candidate` 预览候选端口），再 POST `/api/v1/nodes/{id}/port`：

```json
{"operation_id":"0123456789abcdef0123456789abcdef","expected_revision":0,"port":0,"mark_old_unavailable":true}
```

`port: 0` 表示自动随机分配一个避开已占用端口和不可用黑名单的新端口，`mark_old_unavailable: true` 同步将原端口记入黑名单。202 后 GET `/api/v1/network/operations/{op}` 至 `status=applied`；超时或断连可先查原操作，相同 `operation_id` 与完整请求可幂等重放。若需同时变更监听、来源限制或出口，仍可使用 `/api/v1/nodes/{id}/network/preview` 与 `PUT /api/v1/nodes/{id}/network`。节点 ID、凭据、分享归属及用量保留；云安全组由主机管理员预先放行。NAT 须有商家确认映射；正被线路管理的节点不允许独立改端口。

不可用端口黑名单按服务器保存：部署节点、创建分享与随机换端口会自动跳过匹配传输（tcp/udp/both）的黑名单端口；agent 检测到宿主机外部进程占用目标节点端口也会自动写入。管理员可通过 GET `/api/v1/servers/{id}/unavailable-ports` 读取列表，PUT `/api/v1/servers/{id}/unavailable-ports/{port}` 补录/更新，DELETE 移除恢复可用（成员无权访问，每台服务器最多 512 条）。显式手填端口时，preview 仅以 `unavailable_port` 提示而不阻断准入。

延迟、实际代理请求及分段探测接口已移除。用户本地视角的端口验证需要用户本地工具或当地实际探测服务，不能把普通同地区 IP 当作可发起 Ping/TCPing 的 API。

## 1.11 链式节点与自定义排序

先用 `GET /api/v1/nodes` 确定未撤销的原始前置节点与落地节点，调用 `POST /api/v1/nodes/chain`：

```json
{"front_id": 10, "landing_id": 20, "name": "香港→美国 链式"}
```

- `landing_id` 为原始节点时创建新的链式节点；若已存在相同前置与落地端点的链式节点则直接返回原记录并按需更新名称。
- `landing_id` 已是 `source=chain` 节点时，原地更换 `chain_front_node_id`（并可选更新 `name`），**保留原节点 ID** 与既有订阅引用。前置不能为链式节点，且前置与落地端点不能相同；与其它链式冲突返回 409。
- 解除链式时提交 `{"front_id": 0, "landing_id": <链式节点 ID>}`，返回 204，仅删除链式组合，原前置和落地节点不受影响。链式节点依赖客户端代理链配置，需更新订阅生效，无独立单节点 `/uri`。

调整自定义订阅顺序使用 `POST /api/v1/nodes/reorder`：

```json
{"ids": [12, 8, 15]}
```

新节点按全局单调递增 `sort_order` 分配；传入子集 ID 仅在该子集原有槽位内重排，不会覆盖或碰撞其它来源未传入节点的顺序。

## 1.12 转发与线路连通性

读取一台服务器上全部转发和线路的连通状态：

```text
GET /api/v1/servers/{id}/reachability
```

响应的 `agent_supported=false` 表示该服务器的 agent 不支持探测，所有转发为 `state=unknown`、`reason=agent_upgrade_required`，需先升级 agent。`forwards[]` 每项含 `subject_id`（转发编号）、`state`、`reason`、`message`、`latency_ms`、`consecutive_failures`、`failing_since`、`checked_at` 和最近 6 小时的 `recent[]`；`routes[]`、`transits[]` 为线路状态，含 `hops[]` 与 `deciding_hop`。

单条查询与历史：

```text
GET /api/v1/forwards/{id}/reachability
GET /api/v1/forwards/{id}/reachability/history?hours=24
GET /api/v1/access-routes/{op}/reachability
GET /api/v1/transits/{op}/reachability
```

历史的 `points[]` 每项为一个 10 分钟档：`bucket`、`ok`、`fail`、`latency_ms`（平均）、`latency_min_ms`、`latency_max_ms`；没有成功握手的档不含延迟字段。`hours` 为 1–48。

立即复测一条转发（需要 write scope）：

```json
{"operation_id": "0123456789abcdef0123456789abcdef"}
```

提交到 `POST /api/v1/forwards/{id}/reachability/probe`，返回 202 与 `id`、`status=queued`、`expires_at`。随后轮询 `GET /api/v1/forward-probes/{probe}`：

- `queued`、`sent`：继续等待，agent 在下一次心跳领取，通常十几秒内完成。
- `done`：`result.outcome` 为 `ok`、`fail`、`unsupported` 或 `skipped`，`result.latency_ms` 仅在 `ok` 时出现；`reachability` 是带连续失败判定的当前状态，一次失败只会让它变成 `degraded`。
- `expired`：到 `expires_at` 仍无结果，本次没有测得数据，可重新提交。

超时后用同一 `operation_id` 重放或直接查询，不会重复探测。`409 agent_upgrade_required`、`409 probe_unavailable`、`429 probe_busy` 的处理见 `forward_reachability` workflow 的 recovery。

可达的含义仅限于：转发所在服务器经该转发使用的直连网卡，到目标 IP 和端口的 TCP 握手成功。仅 UDP 的转发、经 SOCKS5/SSH/WireGuard/SS-2022/代理节点出口的转发和 WireGuard 中转返回 `unsupported`，不要报告为可达。

## 1.13 转发备用目标与故障切换

给已有转发配置备用目标：先读取转发，再预览。`config` 原样带回（它是主目标），只增加 `failover`：

```json
{
  "action": "update",
  "name": "web",
  "enabled": true,
  "expected_revision": 3,
  "config": {"listen_mode": "all", "listen_port": 24443, "network": "tcp", "target_host": "203.0.113.10", "target_port": 443, "source_mode": "all", "max_tcp_connections": 256},
  "failover": {"backup_host": "203.0.113.20", "backup_port": 8443}
}
```

提交到 `POST /api/v1/forwards/{id}/preview`。`ready=true` 后去掉 `action`，加上固定的 `operation_id` 和 `expected_impact`（预览的 `impact.token`），`PUT /api/v1/forwards/{id}`，返回 202；按 `operation_id` 轮询 `GET /api/v1/network/operations/{op}` 到 `status=applied`。新建转发时同样在 `POST /api/v1/servers/{id}/forwards/preview` 与 `POST /api/v1/servers/{id}/forwards` 的请求里加入 `failover`。

预览不通过时看 `checks` 中这四项的 `message`：`failover_agent`（先升级该服务器的 agent）、`failover_measurable`（仅 UDP、隧道或代理出口、域名目标无法探测）、`failover_backup_target`、`failover_backup_engine`。备用目标必须是 IP；域名或端口越界返回 400。专线或中转管理的转发返回 `409 route_owned`。

更新时省略 `failover` 保持不变；`"failover": {}` 移除备用目标并回到主目标。

读取状态：

```text
GET /api/v1/forwards/{id}/failover
```

主要字段：`configured`、`active`（`primary` 或 `backup`）、`active_host`、`active_port`、`active_since`、`active_cause`（`auto`、`manual`、`config`）、`active_reason`、`targets[]`（每个目标的 `role`、`host`、`port`、`active`、`reachability`）、`last_switch`、`events[]`、`switches_last_hour`、`suspended_by_cap`、`paused`、`manual_hold`、`agent_online`、`automatic`（`code`、`message`、`wanted`、`not_before`、`last_error`）和 `limits`。

手动切换（需要 write scope）：

```json
{"target": "backup", "operation_id": "0123456789abcdef0123456789abcdef"}
```

提交到 `POST /api/v1/forwards/{id}/failover/switch`，返回 202 与 `operation`。轮询 `GET /api/v1/network/operations/{op}` 到 `status=applied` 才算生效。超时后用同一 `operation_id` 重放，不会切第二次。`409 failover_already_active` 表示已在该目标，`409 failover_not_configured` 表示没有备用目标。

暂停或恢复自动切换（需要 write scope）：

```json
{"paused": true}
```

提交到 `POST /api/v1/forwards/{id}/failover/pause`，返回最新状态；不改变目标和 revision。

`quota_blocked=true` 且 `automatic.code=quota_blocked` 表示转发因配额用尽被阻断（`GET /api/v1/forwards/{id}` 的 `blocked=quota`）：阻断期间不探测、不自动切换，解除后自动恢复；切换请求不改动 `limits`。

自动切换的规则固定：当前目标连续 3 次握手失败、另一个目标未被测为异常时切走；主目标持续可达 5 分钟后切回；两次切换间隔至少 3 分钟；每条转发每小时最多自动切换 4 次。自动切换同样产生 network operation（`last_switch.operation_id`）和 `action=forward.switch` 的审计记录。

# 2. 部署与恢复

## 2.1 部署前识别

控制端是 `ctlvpsd`；被控主机是 `ctlvps-agent`；AI 客户端使用 API key。先识别用户授权目标、操作系统/架构、原有安装方式、当前版本、反向代理、数据及密钥位置。主机清单由用户的实时管理工具提供，本文不提供任何实际服务器清单。没有目标主机操作权限时可准备方案与命令，不连接或修改主机。

| 安装方式 | 使用条件 | 执行入口 | 完成判定 |
|---|---|---|---|
| 原生控制端 | Debian/Ubuntu、systemd、Linux amd64 | 可信 Release 的 install.sh；源码脚本须明确 repo/version | ctlvpsd 服务正常、本机深度就绪检查、HTTPS 页面及登录正常 |
| Docker 控制端 | Linux AMD64、可用的本机 Docker Engine、Compose v2；包括 Alpine/OpenRC 宿主机 | 可信源码的 deploy/docker-compose.yml | 容器 running/healthy、重启计数稳定、卷持久化、HTTPS 正常 |
| 被控 VPS | Linux AMD64 及系统隔离能力 | 服务器 API 生成的短期安装命令，在明确授权的目标主机执行 | agent_status=online、能力满足请求、后续节点实际已应用 |

第一台控制端尚未运行时从用户指定的可信仓库/发行包读取这份 Skill；不能假定已有 API。不要硬编码个人面板域名、机器清单、GitHub owner 或 latest 版本。

## 2.2 原生控制端

从已校验的发行包执行；源码 checkout 的脚本使用用户确认的真实仓库和目标版本：

```bash
sudo bash install.sh --repo "$vpsct_repository" --version "$vpsct_version" --domain "$vpsct_domain"
```

已有 HTTPS 代理则用 `--site-url "$vpsct_origin" --no-proxy`，保留现有代理配置。`install.sh --help` 获取当前版本参数，不自行构造未支持的开关。安装需要该目标的 root 权限；首次管理员初始化必须携带数据目录的 setup-token，不能重开无令牌 setup。初始化凭据和 API key 由用户通过授权的账户流程配置，不能为自动化削弱这些要求。

安装后分别检查本机服务和深度就绪接口，再检查实际 HTTPS origin；本机就绪不表示公网反代配置已正确。初始化令牌、环境配置及 secrets.key 不回显、不提交仓库、不发送到其他主机。

## 2.3 Docker 控制端

使用包含 Dockerfile 和 deploy/ 的完整可信源码；先配置 `deploy/.env` 的 `CTLVPS_SITE_URL` 为用户实际 HTTPS origin，然后在源码目录执行：

```bash
cd deploy
docker compose config --quiet
docker compose up -d --build
docker compose ps
docker compose exec -T ctlvpsd wget -T 8 -qO- 'http://127.0.0.1:8080/healthz?ready=1'
```

Compose 默认 UID 10001、只读根文件系统，`/data` 和 `/keys` 为两个可写命名卷；端口仅绑定 `127.0.0.1:8080`。通过宿主机 Caddy/Nginx 等提供 HTTPS，可信代理只填写实际相邻代理 CIDR。默认 `ctlvps:latest` 是本机构建标签，不表示已发布可拉取的公共镜像。不要猜测镜像仓库地址。

初始化 token 位于容器 `/data/setup-token`；如需在终端处理，重定向到仓库外 0700 私有目录中的 0600 文件，通过用户授权渠道交付，不直接打印。数据卷与密钥卷必须一起持久化和备份，不能只拷贝 SQLite 文件。控制端容器不挂载 Docker socket，不使用 privileged 或关闭安全策略。

## 2.4 升级、恢复和卸载

先确定原安装方式；禁止把升级请求擅自变成原生/Docker 迁移。完成配置写入不等于完成升级，核对运行版本、实际目标文件、深度就绪、持久化数据和必要的业务回执。

- 原生安装：可信安装器 `--update`，按需求使用已支持的 `--auto-rollback`。通过产品维护 API 时仍需要受支持的本机 worker、密码及已启用的两步验证。备份包含数据库、加密密钥和安装配置，不能只换回旧二进制去读取已迁移数据。
- Docker：获取已校验目标源码/本地镜像后，在 `deploy/` 执行 `sh compose-upgrade.sh upgrade`，或 `sh compose-upgrade.sh upgrade "$vpsct_image"`。后者要求本机已有目标镜像，且 `.env` 的 `CTLVPS_IMAGE` 与目标一致。脚本先校验配置及挂载，再停服快照、更新和就绪检查，失败配套回退。
- Docker 恢复：`sh compose-upgrade.sh rollback "$vpsct_backup_directory"`，使用实际脚本返回的备份目录。恢复后普通 compose 操作前，核对 `CTLVPS_IMAGE` 与备份 rollback-tag 一致。脚本仅支持本机 Docker 引擎、默认 UID/路径和 `/data`、`/keys` 两个命名卷；自定义绑定目录/布局按实际备份方案手动处理，不绕过检查。
- 升级失败：区分 failed/rolled_back/unknown，先查服务、日志和恢复点，再采取下一步。保留可用的完整备份；控制端回退不会自动回退远端 VPS agent。
- 卸载仅在用户明确要求的目标与范围内执行。原生使用独立 uninstall.sh，先 `--dry-run`；默认保留数据，`--purge` 才清理。Docker 普通升级不执行 `docker compose down -v`，也不删除命名卷或整个 /opt/ctlvps 共享父目录。

# 3. 新功能验收

新增能力应同时具备：实时目录与请求合约、权限/运行前提、明确完成条件、可查询的资源或任务状态、失败后的恢复方式，以及匹配的 Skill 示例。仅提供网页按钮不算已支持 AI。首次信任建立、操作系统权限和敏感维护仍按实际授权边界执行，不以“agent 友好”为由取消验证。
