# 1. AI agent 接口

当前发行支持仅为 Linux AMD64（x86_64），适用于控制端、Docker 与被控 agent。ARM 不提供安装、升级或分发附件；待真实机器验证后再恢复。

VpsCT 使用开发者 API key，让 AI agent 通过现有 `/api/v1/` 业务接口管理产品功能。面板与 agent 共用权限、字段校验、审计及异步任务机制。仓库提供 [VpsCT skill](../skills/vpsct/SKILL.md)、标准库 [Python 客户端](../skills/vpsct/scripts/vpsct.py) 和 [常用请求示例](../skills/vpsct/references/api.md)。

这里的 AI agent 与 VPS 上的 `ctlvps-agent` 是两种客户端：前者使用开发者 key 调用管理接口；后者通过专用 `/api/agent/v1/` 协议主动连接控制端。开发者 key 不能作为 VPS enroll token 或 agent token 使用。

## 1.1 创建与撤销 key

管理员和被授予 ai.access 权限的普通用户可在面板「头像菜单 → AI 能力」创建 key。普通用户默认没有该权限；撤销后其 key 无法认证。填写名称、权限和可选有效期。创建需要当前账户密码；已启用两步验证时，还需要有效验证码。明文只在创建成功后显示一次，服务器只存储哈希。每个账户最多保留 32 个有效 key。

建议按 agent/用途分别发 key，先使用默认的只读权限；需要修改配置时选择读写组合，并设置合适的有效期。将明文交给秘密管理工具或注入进程环境，不写入仓库、配置示例、聊天或日志。

key 过期或撤销后不能继续调用。账户禁用/删除、密码或角色等安全状态变化会使旧 key 失效；原有 SSE 连接也会关闭。重新启用账户不能恢复已失效的 key。出现 401 时先确认这些状态，不能把旧 Cookie 作为降级认证方式。

以下 API key 管理接口需要已登录的面板会话。写操作还需通过 CSRF 验证。

| 操作 | 方法与路径 | 响应 |
|---|---|---|
| 列出本账户 key | `GET /api/v1/api-keys` | `{"list":[...]}`，仅元数据，不含明文 |
| 创建 | `POST /api/v1/api-keys` | 201，`{"api_key":{...},"key":"..."}`，明文仅此一次 |
| 调整功能 | `PUT /api/v1/api-keys/{id}/operations` | 200，保存本账户 key 的功能范围，需密码和已启用的两步验证码 |
| 撤销 | `DELETE /api/v1/api-keys/{id}` | 204；只能撤销本账户 key，重复撤销同一记录幂等 |

创建 body 字段为 `name`（1–80 字，不能含控制字符）、`scopes`（`["read"]`、`["write"]` 或 `["read","write"]`）、`expires_at`（可省略；RFC 3339 且晚于当前时间）、`operations`（可省略或为 null 表示全部获授权功能；数组为能力目录的 operation_id 白名单）、`password`、`code`。省略 expires_at 表示不过期。密码和验证码只用于当次二次认证。调整功能请求为 `{"operations":["..."],"password":"...","code":"..."}`；`operations: []` 只保留发现接口。每个 ID 必须是当前账户可调用的非会话专用操作，最多 512 项。调整立即生效并记录审计；原有 key 的默认值为 null。选择全部功能时，未来账户获授的新操作也可能可用。

## 1.2 认证与权限

业务请求只需 `Authorization: Bearer <API_KEY>`，不需要 Cookie、浏览器登录或 CSRF token。仅使用最终的 HTTPS 面板 origin；不要跟随重定向或关闭证书验证。开发测试可显式允许回环 HTTP，不允许公网明文 HTTP。

| scope | 能调用的业务方法 | 限制 |
|---|---|---|
| `read` | GET、HEAD | 仍需满足账户角色和资源归属 |
| `write` | POST、PUT、DELETE 等写方法 | 不隐含 read；POST preview 也属于 write |
| `read` + `write` | 读与写 | 常见“读取 → 预览 → 修改 → 验证”任务需要两者 |

普通用户的 AI 接入仅涵盖其分享、分享中的个人模板及另行明确授权的管理操作；默认不会开放服务器、独立订阅、用户管理等页面外的功能。每项操作必须同时满足账户权限、资源归属、read/write scope 和该 key 的功能白名单。能力发现接口不受白名单限制，但仍需要 read scope；它返回当前 key 的实时可用操作及工作流步骤。key 继承签发账户的角色。例如，获授 `templates.edit` 的成员可用具备 `write` scope 且允许该操作的 key 编辑公共模板。

**只读不等于秘密脱敏。** 授权范围内的节点密码/URI、订阅 token/访问链接、外部订阅 URL、服务器地址和渲染配置可能出现在 GET 响应中。只将结果交给有权限的用户，agent 日常回复应提取状态、计数、用量等必要字段。完整响应存放在权限受限的临时文件，用后清理，不写入仓库或发送到不相关服务。

API key 无法调用登录/初始化接口，不能获取 CSRF、修改自己或他人的两步验证设置、管理 API keys。资料、头像、密码及其他业务接口按原有权限和所需 scope 工作；改密码会令当前 key 失效。控制端/agent 升级和卸载依旧要求管理员密码、已启用的两步验证及实际目标确认，key 不替代这些条件。

每个 key 和来源 IP 各有每分钟 240 次请求限制；请求体一般最多 4 MiB，认证与维护等接口有更小限制。响应提供 `X-Request-ID` 供排查，请勿用它代替任务编号。

## 1.3 动态接口目录

先用 key 调用以下发现接口，按实际部署版本及权限选择操作：

| 方法与路径 | 内容 |
|---|---|
| `GET /api/v1/agent/capabilities` | 产品/版本、认证角色与 scopes、请求限制、操作目录、workflows 及部署入口说明 |
| `GET /api/v1/agent/openapi.json` | OpenAPI 3.1 路由、认证、安全边界、路径/查询参数及提取的请求字段类型 |
| `GET /api/v1/agent/skill.zip` | 完整 skill 包，包含 `vpsct/SKILL.md`、`vpsct/scripts/vpsct.py`、`vpsct/references/api.md`；不含用户数据 |
| `GET /api/v1/agent/skill` | 与部署版本一致的 SKILL.md |
| `GET /api/v1/agent/client.py` | 同版本的标准库 Python HTTP 客户端 |
| `GET /api/v1/agent/reference` | 常用请求示例，可保存为 skill 的 `references/api.md` |

首次安装无需 key，可下载公开的 `GET /agent/skill/install.py`。该脚本与控制端版本一致，内含完整 skill ZIP 的 base64 和 SHA256，不含面板地址、API key 或用户数据；此路径是安装入口，不属于 `/api/v1/` 业务接口目录。

`workflows` 给出接入 VPS、部署/导入节点、两台或三台线路、停止清理、已有节点出口、订阅、分享、监控和维护的步骤、完成条件和恢复语义。每一步引用实际业务 method/path/operation_id，并按当前 key 的 scopes、功能白名单及账户权限返回 available。流程说明不会自动授予主机访问或写入权限；资源校验仍在执行时进行。

`deployment` 标明原生 systemd 与 Docker Compose 的部署方式、主机授权要求、初始化令牌和会话签发 key 的边界，并指向同版本 reference 第 2 章。控制端尚未运行时可从可信仓库内的 `skills/vpsct/` 使用同一指引，无需先假定存在可用 API。Docker 运维使用宿主机脚本，不能调用原生维护执行器。

目录从现有受认证路由自动登记。`available`/`x-available` 表示当前身份的调用权限，不保证目标资源存在、资源归属正确或对应 VPS 已具备运行能力。请求字段类型从处理器提取；业务必填组合、字段范围、协议能力及响应语义仍须遵循业务校验和请求示例，不能把未列出的约束当作不存在。

设置写入目录列出当前可编辑键，包含尚未配置的可选项；出口的 `config` 按 `kind` 提供 direct、SOCKS5、SS-2022、SSH、WireGuard 以及 `node`（引用面板已有 VLESS/Trojan/Hysteria2/AnyTLS/TUIC/VMess/SS/SOCKS5/HTTP 节点，由控制端自动编译加密出站凭据）的字段类型分支。这些描述只包含产品结构，不带用户配置或凭据值。

转发线路（组网）支持 `GET /api/v1/access-routes/{op}` 按稳定编号查询，不必扫描最多 256 条的列表，并支持通过 `POST /api/v1/access-routes/{op}/preview` 与 `PUT /api/v1/access-routes/{op}` 原地编辑名称、落地节点/目标端点、端口、连接类型、接入地址、出站路径及来源限制（入口/中转服务器与跳数不可原地更改，须停止后新建）。预览/创建合约提供两台/三台结构、端口自动分配、来源模式和影响凭证说明；这些操作的响应提供 stage、message、revision 或 candidate/token/checks 的结构。API 的 `ix_server_id=0` 或省略明确表示无额外中转；`landing_node_id=0` 或省略表示纯端口目标组网（须显式提供 `landing_host` 和 `landing_port`，不生成订阅与节点链接）。绑定落地节点时，`GET /api/v1/access-routes/{op}/node` 在线路应用后返回结构化节点。仅 TCP 的 SS 等无法生成等价链接的组合会返回空 `uri`，可使用线路订阅。完整请求与超时恢复示例见 [线路指引](../skills/vpsct/references/api.md#18-转发线路两台三台及导入落地)。

独立端口转发支持在**零节点服务器**上直接创建（无需先建占位代理节点）；当目标服务器尚未安装 `sing-box` 且当前锁定版本兼容时，预览放行首次按需安装，提交后 agent 自动安装锁定版本并启动转发（已安装不匹配旧版仍严格拒绝，不静默升级）。创建预览 `POST /api/v1/servers/{id}/forwards/preview` 支持 `config.listen_port=0` 由控制端自动挑选可用端口（NAT 机自动从已确认映射池分配）并在 `resolved_listen_port` 中返回；提交 `POST /api/v1/servers/{id}/forwards` 须原样携带该已解析端口与 `expected_impact`。出口支持宿主机默认路由、直连网卡、SOCKS5、SSH、WireGuard、SS-2022 以及代理节点（`node`）出口；202 后按返回的 `operation.id` 轮询 `GET /api/v1/network/operations/{op}` 至 `status=applied`，并可通过 `GET /api/v1/forwards/{id}` 按单条转发编号查询最新配置与版本（首次自动安装内核耗时略长，不得将 202 当作已应用）。同样，托管双端中转（`/transits`）的落地服务器与跨机接入组网的入口/中转服务器均无需预先部署代理节点。

独立端口转发的请求可带 `engine`：`auto`（创建时省略即为此值）、`singbox` 或 `nftables`；更新时省略表示保持已保存的设置，删除请求不能携带。预览返回 `engine.requested`、`engine.effective`、`engine.reason`，引擎发生变化时返回 `engine.previous`，选中 nftables 时返回 `engine.differences`（与 sing-box 的行为差异，应向用户转述）。`auto` 只在目标为公网 IPv4 字面量、监听全部地址、出口为默认路由或同网卡直连出口且 agent 上报 `forward_kernel.ready=true` 时选择 nftables，否则选择 sing-box 并在 `engine.reason` 说明。显式 `nftables` 无法承载时预览 `ready=false`，`forward_engine` 检查的 `message` 给出原因；提交时若所选引擎已不可用，请求被拒绝（未就绪的预览或 409 `forward_engine_unavailable`），需重新预览。`GET /api/v1/forwards/{id}` 与列表返回 `engine`、`effective_engine`、`engine_reason`。`impact.restart_scope` 为 `kernel_forward` 时本次只改内核规则；为 `server_singbox` 时列出的受影响转发不包含内核转发。切换已有转发的引擎使用同一预览与提交流程，该转发在 `impact.forwards` 中的 `effect` 为 `engine`。已有转发保持 `singbox`，不会自动迁移；线路与托管中转创建的转发固定为 sing-box。旧 agent 在转发实际使用 nftables 时拉取期望状态得到 409 `agent_upgrade_required`，操作停留在 `waiting_agent`，需升级 agent 或把转发改回 `singbox`。完整差异见 [网络指南 5.3](network.md#53-转发引擎)。

独立端口转发的请求可带 `limits`：`quota_bytes`、`quota_billing`（`dual`/`up`/`down`/`max`，与服务器和分享同一公式）、`rate_up_bytes_per_second`、`rate_down_bytes_per_second`（`0` 为不限，否则 16384–10737418240）。对象整体替换四个值；创建时省略为无配额不限速，更新时省略为保持已保存的值，`{}` 为清除，删除请求不能携带。预览在 `limits` 中返回将保存的值、`previous`、本期用量 `quota`、`blocks_now`、`resumes_now` 与逐条 `consequences`；设有限速且 agent 不支持时 `forward_limit_agent` 检查不通过。提交后仍按 `operation_id` 轮询到 `applied`，再用 `GET /api/v1/forwards/{id}` 核对 `limits`。该接口设有配额时返回 `quota`（`inbound`、`outbound`、`billed`、`quota`、`percent`、`exhausted`、`period_start`、`next_reset`），已启用的转发因配额被阻断时返回 `blocked: "quota"`。阻断由控制端在 agent 心跳结算后经新一版期望配置下发，不是独立的异步任务：按转发编号轮询 `blocked` 与 `quota.exhausted` 即可，实际用量可能略超配额；账期重置、提高或移除配额后自动恢复。限速是 nftables 丢包实现的上限，不保证速率；带限速的转发需要支持 `forward_limit` 的 agent，否则 agent 拉取配置时得到 `409 agent_upgrade_required`。由转发线路创建的转发不支持 `limits`。完整步骤见 capabilities 的 `forward_limits` workflow，行为与测量范围见 [网络与中转使用指南](network.md) 5.4 节。

目录覆盖服务器、节点、外部订阅、订阅、模板、预设、分享、流量、网络/出口/转发/中转、连接日志、账户、设置、审计、封禁、系统状态与维护。会话专用接口会标记 `session_only=true`；发现并不授权绕过该限制。公开订阅与 VPS 专用通信接口使用各自凭据，不接收开发者 key。

## 1.4 配合 skill 使用

在面板「头像菜单 → AI 能力」选择 Codex 或 Claude Code，复制网络一键安装命令，在运行 AI 客户端的本机终端执行。需要 macOS/Linux 和 Python 3.9+；使用当前用户执行，不需要 sudo 或 API key。命令先将同版本安装器完整下载到临时文件，下载成功后才执行，不跟随重定向；公网入口要求 HTTPS，回环 HTTP 仅用于本机开发。

安装器不再联网，先检查内嵌 ZIP 的 SHA256、大小、文件名白名单及链接类型，再在目标父目录暂存完整文件，通过目录 rename 安装。完整包只有 SKILL.md、scripts 和 references 三个产品文件，不写入 key 或用户配置。默认客户端为 Codex：

| 参数 | 目标 skill 父目录 |
|---|---|
| `--client codex` | `$CODEX_HOME/skills`，未配置时为 `~/.codex/skills` |
| `--client claude` | `~/.claude/skills` |
| `--dir /your/skill-directory` | 使用指定父目录，最终安装为其下的 `vpsct/` |

同版本重复安装不会修改已有文件。遇到不同版本或修改过的完整 VpsCT skill 时拒绝覆盖，需核对后显式加 `--update`；不覆盖任意目录、非产品文件或符号链接。升级失败会恢复旧目录；若恢复也失败，错误会给出保留的完整旧目录位置，按该位置恢复后再试。自定义资源应先手动备份/移出或选择新的 `--dir`。完成安装后重新加载客户端的技能，再配置业务 API 环境变量。

也可在同一页面下载完整 VpsCT skill ZIP，手动将其中的 `vpsct/` 目录解压到 skill 父目录；例如默认 Codex 安装后为 `~/.codex/skills/vpsct/SKILL.md`。

也可将仓库 `skills/vpsct/` 整个目录交给 agent 的 skill 系统。自动化下载使用 `GET /api/v1/agent/skill.zip` 并保存为 ZIP；单文件入口保留供检查，下载单独的 SKILL.md 时，需同时保存 `/agent/client.py` 到 `scripts/vpsct.py`、`/agent/reference` 到 `references/api.md`，保留相同目录结构。

通过环境/秘密管理工具提供：

```text
VPSCT_URL=https://panel.example.com
VPSCT_API_KEY=<由秘密管理工具注入，不粘贴到命令参数>
```

已具备客户端后，从仓库根目录调用发现与查询：

```bash
python3 skills/vpsct/scripts/vpsct.py GET /api/v1/agent/capabilities
python3 skills/vpsct/scripts/vpsct.py GET /api/v1/agent/openapi.json
python3 skills/vpsct/scripts/vpsct.py GET '/api/v1/servers/1/traffic?days=7'
```

创建/修改用 JSON 文件或 stdin 传 body，避免把敏感字段放在命令行。节点、订阅等响应使用 `--output`，在仓库外的私有临时目录保存：

```bash
python3 skills/vpsct/scripts/vpsct.py POST /api/v1/subscriptions/preview \
  --body request.json --output /private/tmp/vpsct-preview-response.json
```

上面的请求字段见 [订阅预览示例](../skills/vpsct/references/api.md#13-订阅预览与创建)。更适合持续自动化的方式是由 agent 建立权限为 0700 的临时目录，body 和输出均放入其中，避免共享临时目录出现可预测文件名。

客户端支持 GET、POST、PUT、DELETE；`--body -` 从 stdin 读取，`--timeout` 设置连接/读超时，默认 30 秒。它验证 JSON、拒绝所有重定向、忽略环境代理、不保存 Cookie、不自动重试。输出文件在请求前以 0600 新建，不覆盖已有文件；无法新建时不发送请求，网络失败时可能留下空文件。错误退出码非零。开发环境 `--allow-http-localhost` 只允许 localhost 或回环 IP 的 HTTP。

SSE `/api/v1/events` 使用客户端的有界流式模式，按完整事件即时输出 NDJSON，每行是 `{"event":"...","data":...}`：

```bash
python3 skills/vpsct/scripts/vpsct.py GET /api/v1/events \
  --stream --max-events 20 --timeout 30
```

初始 `hello` 在服务端完成事件订阅后发送，可作为本次连接已开始监听的确认；它不代表业务资源已应用，断线期间的事件不补发。

默认最多 20 个事件，包含初始 `hello`，忽略 ping 注释；`--timeout` 在流式模式下限制整个连接的总期限。单事件最多 1 MiB，整条流最多 16 MiB；到达事件数返回成功，超时/断连/截断返回非零，已经收到的完整事件保留。只支持 GET、不能带 body、不能同时用 `--output`，不自动重连。事件 data 可能含业务秘密，脚本只遮盖认证 key；只在用户授权的本机终端处理，不将完整流回显到聊天或无关服务。头像、导出等二进制响应需要 `--output`。

连接日志 CSV 为 `GET /api/v1/connlog/export`，可用 `from`、`to`（RFC 3339 或 `YYYY-MM-DD`）缩小时间范围。导出内部使用固定批量和固有行数上限，会忽略传入的 `limit`/`offset`；不能通过 offset 分页拼出完整 CSV。客户端完整响应上限为 16 MiB，大导出应缩短时间范围，不能将超限或受行数上限约束的结果宣称为完整导出。

## 1.5 变更、结果确认与错误

读取目标后构造符合原接口的请求，PUT 不应默认视作 PATCH；服务器/分享等接口需保留不相关字段。`PUT /api/v1/settings` 是合并更新，只提交本次修改且允许写入的键，不能回传整份 GET 的内部键和密钥掩码。节点 `params`、出口 `config`、订阅 `rule_providers` 等动态 JSON 的内部字段仍须有对应产品 schema 或已有配置依据，通用 object 类型不代表字段不限。网络、出口、中转、转发等提供 preview 的操作，应先取得实际影响与确认凭证，遵守版本/能力校验。

保存配置、201 创建或 202 接受任务后，继续查询应用状态。服务器 desired/agent 的 revision 和 apply 状态、网络 operation 的状态、维护 job 的状态才说明执行进展。面板保存成功和 VPS 应用成功是两个阶段，agent 离线或失败时应如实报告。

错误一般为 `{"error":{"code":"...","message":"..."}}`，可结合 HTTP 状态和 X-Request-ID 排查：

| 状态 | agent 应采取的动作 |
|---|---|
| 401 | key 缺失/无效/过期/撤销或账户安全状态变化，停止依赖它的操作 |
| 403 | 检查 scopes、角色、资源权限或二次认证；不能自动更换更高权限身份 |
| 409 / 428 | 状态、版本或网络影响已变化，重新读取/预览后再决定 |
| 429 | 遵循 `Retry-After`，限制并发与轮询频率 |
| 5xx / 超时 / 断连 | 结果可能未知；先查询目标及任务状态，不能盲目再次写入 |

普通业务写操作没有统一的幂等保证；创建节点/分享、轮换凭据等不得自动重试。网络操作和维护有各自 operation/id 与版本检查，按该接口核对原任务后再处理。查看维护能力和任务字段见 [网络变更与维护](../skills/vpsct/references/api.md#15-网络变更与维护)。

## 1.6 功能覆盖与执行边界

已将前端功能调用逐项对照受认证业务路由与能力目录。以下业务模块均复用原接口，管理员持有 read/write key 时可调用；被授予 ai.access 的普通用户也可通过 key 按原资源归属和产品权限访问。部署版本的实时 `/agent/capabilities` 和 OpenAPI 才是当前可调用范围，表格不代替逐资源校验。

| 业务模块 | AI 可执行内容 | 角色与额外条件 |
|---|---|---|
| 服务器、节点 | 状态/用量/能力查询，添加/修改记录，部署/导入/链式节点，凭据轮换，配置下发 | 管理员；部署依赖 VPS 的协议/内核能力，保存后继续核对应用状态 |
| 订阅、模板、预设、分享 | 查询、预览、生成/转换外部订阅，维护模板/预设，创建/暂停/恢复/撤销分享 | 成员可为自己的分享管理个人模板，按委派权限管理公共模板或指定分享。独立订阅管理仍需管理员。POST 预览需要 write，响应可含凭据 |
| 网络、出口、转发、中转 | 能力/拓扑查询，预览影响，创建/更新/退出操作，查询进展及受控重试 | 管理员；遵守 preview、确认凭证、版本和官方内核能力约束 |
| 流量、日志、审计 | 查询方向/账期/配额，校准、计费配置，日志查询/导出、审计及封禁管理 | 管理员管理全局；成员仅访问其授权分享的用量/事件；日志与导出按原隐私设置工作 |
| 账户、用户、设置 | 读取本人资料、更新昵称/头像/密码，管理员管理账户及产品设置 | 成员限本人资料；用户/设置管理要求管理员；修改密码令旧 key 失效；两步验证管理需面板会话 |
| 控制端与 VPS agent 维护 | 查看能力/版本/任务，提交升级或卸载，核对结果 | 管理员、密码及已启用的两步验证码；卸载需目标确认；控制端需维护 worker，VPS 需在线且支持维护的 agent |
| 控制端更新通道与升级前检查 | 读取构建类型、数据库结构版本和通道；开启或关闭预发布通道 | 读取需管理员和 `read`；修改通道用 `PUT /api/v1/settings`，需管理员和 `write`，变化写入审计 |
| 实时事件 | 使用有界 SSE 监听产品事件，逐事件读取进展 | 成员与管理员按原权限；read scope，流式客户端，不自动重连 |

公共模板的创建、编辑和删除可以分别授权给成员；目标账户的 `/api/v1/me/permissions` 可查询有效授权，操作目录的 `required_permission` 和 `available` 反映当前权限。AI 接入由 `ai.access` 独立控制，默认不授予普通用户，不能因此获得其他业务权限。Skill 每次任务应使用当前 key 重新读取能力清单和工作流的可用步骤；资源范围仍由实际接口校验。授权与撤销需要当前账户密码及已启用的两步验证码；权限变化令受影响账户和下级授权链的会话及 API key 失效。拥有 `write` scope 不会授予未授权操作。其他管理模块仍遵循现有管理员边界。

分享响应中的 `public_id` 是随机生成、持久化的页面标识，可用 `GET /api/v1/share-pages/{public_id}` 查询；该接口仍要求登录及分享归属或委派权限，标识本身不是凭证。原有数字 ID 和接口继续用于 API 操作；网页不再接受数字分享地址。分享转交后标识不变，但访问权限随归属变化。

Mihomo 模板直接编辑 YAML 正文。个人用户可用 `POST /api/v1/shares/{id}/personal-templates/preview-draft` 提交草稿 `content`，仅针对本人分享生成预览；管理员可用 `POST /api/v1/shares/{id}/template-preview-draft` 按指定分享预览。响应 `groups` 和 `nodes` 展示组成员及地区来源，`warnings` 指出常见规则引用缺失，`body` 可能含节点凭据。草稿预览不保存模板，POST 需要 write scope。保存后应再次预览已保存版本并应用，按选择接口核对结果。管理员可以用 `PUT /api/v1/nodes/{id}/exit-region` 设置或清空经核实的实际出口地区（`exit_region` 为两位代码或空字符串），再读取节点核对；该字段只影响模板分组。

`GET /api/v1/nodes/{id}` 返回节点当前网络版本和保存的 `network`。修改监听、出口或入口来源时，先提交完整候选到 `POST /api/v1/nodes/{id}/network/preview`，再用 `PUT /api/v1/nodes/{id}/network` 提交预览返回的完整 `network`、稳定的 `operation_id` 和节点当前的 `expected_revision`，并将 `expected_impact` 设为预览的 `impact.token`。地区拒绝模式的 `network` 含固定的 `geo_provider`、`geo_version` 和 IPv4/IPv6 地址段。不要只提交国家代码后跳过预览；保存成功只表示请求进入队列。

创建或更新服务器时，新增或修改的 `public_host_ipv6` 会自动核对格式、DNS 及近期可用的网卡清单。校验失败时本次表单内容不会保存。没有近期网卡清单时可先保存，部署时再验证归属。已有服务器可使用 `GET /api/v1/servers/{id}/ipv6-endpoint/check?host=v6.example.net` 单独诊断地址，读取 `dns_ready`、`matched` 和 `checked_at`。

创建仅 IPv6 节点时，先查询服务器的 `public_host_ipv6` 与 `network/capabilities`。用普通部署字段加 `ingress_family: "ipv6"` 和初始 `network` 调用 `POST /api/v1/servers/{id}/nodes/preview`。初始策略使用 `network.ingress_family: "ipv6"` 和 `on_unavailable: "block"`。监听选 `public_ipv6` 或 `address`（指定时必填 `listen_address` 和 `listen_interface_id`）。访问地址选 `inherit_ipv6` 或 `override`（后者必填 `advertise_host`）。部署后可以通过节点网络接口附加出口或入口来源策略。

预览返回 `readiness.ready=true` 时，将原请求的 `port` 改为预览返回的端口，附上 `expected_ipv6`（预览的 `confirmation`）和固定的 32 位十六进制 `operation_id`，提交原部署接口。201/202 返回节点 ID。超时后用同一请求重试，或按节点 ID 核对 `GET /api/v1/nodes/{id}`。仅在 `ipv6_ingress_ready=true` 后请求节点 URI。条件变化返回 409 时重新预览。已有节点可在网络预览中指定 `network.ingress_family`。显式选择 `default` 才能迁回普通接入。

入口来源模式使用 `network.ingress`：`relay_only` 需要 `source_cidrs`。`deny_countries` 需要 `countries`，先从 `GET /api/v1/geoip/countries` 读取管理员所选地址库支持的国家代码。控制端据此生成匹配的地址段。当前支持 `dbip-country-lite` 和 `maxmind-geolite2-country`。成功后查询 `/api/v1/network/operations/{op}`，等待 `status=applied`；超时先查原操作，不能把 202 当成 agent 已应用。管理员可调用 `POST /api/v1/geoip/refresh` 更新所有地区拒绝节点的固定数据版本并重新发布，随后逐台核对 desired 和 agent 回执。

`GET /api/v1/me/templates/{id}/versions` 和 `GET /api/v1/templates/{id}/versions` 分别读取本人及公共模板的加密历史快照（返回时为解密内容），最多 30 条。恢复时以选中的历史内容创建副本，预览后再切换应用；使用中的个人模板不能直接修改。历史内容可能包含秘密，不应回显。

委派成员查看他人分享时，可按分享 ID 授予 `shares.view` 以读取状态和配额。若还需读取订阅链接和客户端凭据，须额外授予 `shares.links`。分享绑定用户可按归属访问自己的链接。服务器范围只有在分享的全部专属目标和附加节点都落在该范围内时才覆盖这份分享。对受委派的非归属成员，备注、网络目标和附加节点 ID 始终隐藏。读取详情时，订阅和专属节点连接数据仅在同时具备链接权限时返回。`shares.create` 可按服务器范围授予，但被授权账户创建的分享只能绑定自己；暂停、恢复、重置、撤销、重签和删除可按分享范围分别授予。配额、目标和网络编辑仍要求管理员，避免把资源范围误当成服务器或部署权限。

首次管理员初始化、登录、创建/撤销 API key 及两步验证管理使用面板会话，属于接入和安全边界。VPS 首次安装与旧安装的信任迁移可由 API 生成命令；执行仍需要用户授权该目标操作系统上的操作，不会因为读取命令就自动获准 SSH。离线 VPS 可以保存部分配置，但只能报告待应用，不能宣称部署已完成。

公开订阅 `/s`、短链接 `/r` 与 VPS agent 专用协议使用各自凭据。已移除的配置上传与托管功能不在支持范围，旧记录不恢复下载。

### 1.6.1 VLESS 传输与分享组合

部署 VLESS 时，省略 `vless` 沿用 TCP + REALITY + Vision。`vless.transport="xhttp"` 选择独立 Xray，`vless.xhttp` 可设置 `path`、`host`、`mode`。提交前读取服务器的 `xhttp_block_reason`，字段存在且为空才表示控制端准入通过。首次范围为标准模式下具备本机安全策略和 nftables 计量的 Linux AMD64/systemd 普通公网入口。

部署普通 TLS 时，先读取 `GET /api/v1/servers/{id}` 并确认 `tls_transport_block_reason` 存在且为空。VLESS 可选 `tcp`、`ws`、`grpc`；Trojan 原生 TCP 沿用旧请求，另可选 `ws`、`grpc`。新组合使用普通接入、默认监听和默认出口。`domain` 设置证书域名及客户端 SNI。`cert_mode` 可继承服务器，或选 `self_signed`、`acme`、`external`。外部证书另需 `cert_id`，对应 VPS 本机已登记的证书。自签模式沿用客户端跳过证书校验的现有语义。

```json
{"protocol":"vless","domain":"origin.example.org","cert_mode":"external","cert_id":"edge","vless":{"transport":"ws","security":"tls","ws":{"path":"/connect","host":"edge.example.org"}}}
```

Trojan 使用同形的 `trojan` 对象。gRPC 改用 `{"transport":"grpc","security":"tls","grpc":{"service_name":"edge.RPC"}}`。WS 路径默认 `/`，可选 `host` 用于客户端 HTTP 请求；sing-box 入站校验路径，Host 路由由前置 HTTP 服务实现。gRPC 服务名必填，最多 128 字符，以字母或数字开头，其余可含字母、数字、点、下划线及连字符。普通 TLS 不携带 Vision 或 REALITY。分享在 `targets[].entries[].snapshot` 中填写相同的协议组合与证书选项。

服务器尚未上报新能力时，部署接口返回 `409 tls_transport_unavailable`。升级后等待新心跳，再以原参数部署。成功创建后按 `Location` 读回节点，核对目标配置版本及应用回执。新组合的成功节点回执应带 `tls_transport_version=1`。

普通部署持久化后用 `Location` 查询节点，按响应的 `X-Revision` 与服务器应用回执核对。若返回 202，先查该节点和服务器期望状态，排除发布阻塞后使用 `POST /api/v1/servers/{id}/republish`。普通接入请求超时且没有收到响应时，应先按服务器与固定端口查找节点。客户端实际收发还需单独验证。

分享可用 `targets[].entries[]` 保存稳定入口 `id`、无凭据组合 `snapshot` 和独立 `quota_bytes`。读取时的 `node_id` 由服务端分配。修改已有组合的分享要带 `entry_version: 1` 和完整目标列表，保留仍要使用的入口 ID。旧分享仍可使用 `protocols` 入口。

### 1.6.2 服务器流量单位与出站分段补偿

管理员使用 `server_traffic_settings` 工作流。先以 read 范围读取 `GET /api/v1/servers/{id}`，再以 write 范围向 `PUT /api/v1/servers/{id}` 提交完整可编辑字段。创建时也可在 `POST /api/v1/servers` 指定两项设置。更新时省略这两个字段保留原值。保留其他可编辑字段，不要原样提交只读响应或重新提交旧校准。

- `traffic_unit` 取 `GiB`（默认，2³⁰ 字节）或 `GB`（10⁹ 字节）。API 配额、校准和累计量始终使用整数 bytes，单独切换单位保持 `quota_bytes` 不变。
- `tx_compensation` 为布尔值，默认 false。每次开关变更会递增 `tx_compensation_revision`。保存后或请求超时，先按同一服务器编号 GET 并核对开关和版本。重复保存相同开关不会丢弃当前基线。
- 核对在线状态、`usage.tx_compensation_sampled_at` 与 `usage.tx_compensation_status`。关闭为 `off`，开启后从 `pending` 等待心跳、`waiting` 等待支持队列报告的 agent、`baseline` 建立基线，到 `active` 才确认有连续采样。`unavailable` 或 `inconsistent` 表示本次无可用队列或计数异常，仍按网卡计量。检查 agent 版本、计费接口与根队列，采样恢复后自动重建基线。可关闭开关停止新补偿。
- `usage.tx_compensation_bytes` 表示本期累计估算量。已经记录的补偿在关闭后保留到移出账期。`usage.billed` 已考虑补偿、方向公式和校准，不可再加一次。原始 RX/TX、图表和分享不变。详见[流量计算与对账](traffic-accounting.md)。

### 1.6.3 出口解析策略

管理员用 `server_resolve_strategy` 工作流设置整台服务器的默认值，用 `node_resolve_strategy` 工作流为单个受管部署节点覆盖。

服务器：先以 read 范围读取 `GET /api/v1/servers/{id}`，再以 write 范围向 `PUT /api/v1/servers/{id}` 提交完整可编辑字段。创建时也可在 `POST /api/v1/servers` 指定。

- `resolve_strategy` 取 `prefer_ipv4`（默认）、`prefer_ipv6`、`ipv4_only` 或 `ipv6_only`。更新时省略该字段保留原值，其他取值返回 400 `resolve_strategy_invalid`。
- `ipv4_only` 与旧布尔字段 `ipv4_only=true` 是同一设置，响应中两者始终一致。只需提交 `resolve_strategy`；`ipv4_only=true` 与其他取值同时提交返回 400 `resolve_strategy_conflict`。只提交布尔字段的旧客户端仍可开关该限制。
- 首次改为 `prefer_ipv6` 或 `ipv6_only` 时，已上报诊断的 agent 必须支持该设置，否则返回 409 `agent_upgrade_required` 且不保存。从未上报的 agent 可以保存，由取配置时的同一约束兜底。

节点：`PUT /api/v1/nodes/{id}/resolve-strategy`，body 为 `{"resolve_strategy": "ipv6_only"}`，空字符串表示继承服务器。响应和 `GET /api/v1/nodes/{id}` 中的 `resolve_strategy` 是保存的覆盖值，`effective_resolve_strategy` 是继承和限制后的生效值。

- 仅受管部署节点可设置。Snell 节点只接受空、`prefer_ipv4` 或 `ipv4_only`；其余情况返回 400 `resolve_strategy_unsupported`。
- 服务器为 `ipv4_only` 时新增或修改覆盖返回 409 `resolve_strategy_restricted`，清空仍可提交。已保存的覆盖保留但不生效，解除限制后恢复。
- 任何非空覆盖都要求 agent 支持该设置，条件与服务器相同。

两处的共同语义：

- PUT 200 只表示已保存并发布。读取节点所在服务器的详情，等 `desired.in_sync=true` 且 `desired.error` 为空才算内核配置已应用。超时先 GET 核对，重复提交相同值是幂等的。
- 只有服务器的 `ipv4_only` 是硬限制。其余取值和节点覆盖只决定域名目标使用哪些解析结果：`ipv6_only` 下没有 AAAA 记录的域名无法访问，客户端直接发送的 IP 字面量不受影响。显式 `ipv4`/`ipv6` 的节点出口、隧道端点解析和固定转发目标不受影响。范围和内核映射见[网络与中转指南](network.md#36-出口解析策略)。

### 1.6.4 控制端构建类型、结构版本预检与预发布通道

`GET /api/v1/system/maintenance` 返回 `build`、`schema_version`、`supported_schema_version` 和 `prerelease_channel`：

| 字段 | 取值与用途 |
|---|---|
| `build` | `release`、`prerelease` 或 `development`。带 git describe 后缀（如 `v0.1.10-3-gabc1234`）、`-dirty`、只有提交号或 `dev` 的程序为 `development` |
| `schema_version` | 现有数据库的结构版本 |
| `supported_schema_version` | 当前程序能打开的最高结构版本 |
| `prerelease_channel` | 是否接收预发布版本，默认 `false` |

开发构建不参与版本先后比较。要回到正式版，把 `GET /api/v1/system/maintenance/latest` 返回的 `version` 作为 update 目标提交；二次认证、固定下载仓库和发行包校验不变。

升级执行器在停止服务之前读取目标发行包的 `SCHEMA_VERSION`，并与现有数据库比较。目标较低时任务结束为 `status=failed`、`stage=schema_preflight`，`message` 写明两个版本号；此时服务未停止，程序和数据未改动。处理方法只有两种：安装结构版本不低于 `schema_version` 的版本，或由主机管理员按 [运维手册第 6.3 节](operations.md#63-从测试或开发构建回到正式版)恢复测试前备份后再安装。恢复备份目前没有 API，需要主机 root 终端。早于此功能的发行包不含 `SCHEMA_VERSION`，不做预检，仍由启动检查和自动恢复兜底。

预发布通道是设置 `maintenance.prerelease_channel`，取值只能是 `"0"` 或 `"1"`：

```json
{"maintenance.prerelease_channel": "1"}
```

用 `PUT /api/v1/settings` 提交，需管理员和 `write` scope；`read` key 和成员返回 403，其他取值返回 400。取值实际变化时写入 `maintenance.prerelease_channel` 审计（`detail.enabled`），审计无法写入时返回 `503 audit_unavailable` 且不更改通道。开启后 `latest` 仅在存在比最新正式版更新的预发布版时返回它并带 `prerelease=true`，否则仍返回正式版。通道由已保存的设置决定，请求参数不能选择；它只影响查询结果，安装仍要单独提交维护任务。

通道关闭时，向预发布版本发起控制端升级（`POST /api/v1/system/maintenance`，`action=update` 且 `version` 为预发布标签）返回 409 `prerelease_channel_disabled`，任务不会创建；改用正式版本，或由管理员先开启通道。

### 1.6.5 agent 能力依赖

`GET /api/v1/servers/{id}/maintenance` 返回 `required_capabilities`，列出这台服务器当前配置依赖的 agent 能力，始终是数组：

| 字段 | 含义 |
|---|---|
| `name` | 稳定的能力标识，如 `resolve_strategy` |
| `label` | 面板显示的名称 |
| `since` | 首个实现该能力的 agent 版本 |
| `missing` | 在线 agent 已上报且不具备该能力时为 `true`；agent 从未上报时为 `false` |

列表非空时，不支持其中任一能力的 agent 拉取配置会收到 409，agent 自身也会拒绝被这样的程序替换。要安装更早的 agent，先关闭对应设置并等待新配置应用；回到默认值后该能力从列表中消失。部分历史能力启用后会保留下限，不随设置关闭而释放。
### 1.6.6 转发与线路连通性

连通状态由 agent 实测并随心跳上报，与 `status=applied` 是两件事。对应 workflow 是 `forward_reachability`，全部接口需要管理员；GET 需要 `read` scope，立即复测需要 `write` scope。

| 接口 | 用途 |
|---|---|
| `GET /api/v1/servers/{id}/reachability` | 一次读取该服务器全部转发的状态和最近 6 小时序列（`recent`），以及它参与的专线（`routes`）和托管中转（`transits`）的线路状态 |
| `GET /api/v1/forwards/{id}/reachability` | 单条转发的当前状态 |
| `GET /api/v1/forwards/{id}/reachability/history?hours=24` | 10 分钟一档的历史，`hours` 为 1–48 |
| `POST /api/v1/forwards/{id}/reachability/probe` | 排队一次立即复测，返回 202 |
| `GET /api/v1/forward-probes/{probe}` | 按编号查询立即复测的进展和结果 |
| `GET /api/v1/access-routes/{op}/reachability` | 专线各段状态与决定线路状态的那一段 |
| `GET /api/v1/transits/{op}/reachability` | 托管中转入口到落地一段的状态 |

单条状态的字段：

| 字段 | 说明 |
|---|---|
| `state` | `reachable`、`degraded`、`unreachable`、`unsupported` 或 `unknown` |
| `reason` | 机器可读原因。失败：`refused`、`timeout`、`unreachable`、`bind`、`error`；恢复中：`recovering`；不支持：`udp_only`、`tunnel_egress`、`budget`、`platform`、`wireguard_udp`；未知：`agent_upgrade_required`、`agent_offline`、`pending`、`stale`、`not_applied`、`disabled`、`retired`、`quota_blocked`（配额用尽被阻断，agent 不探测；此时不返回阻断前的结果，立即探测返回 409） |
| `message` | 给人看的中文说明 |
| `method` | 固定为 `tcp_connect` |
| `latency_ms` | 最近一次成功握手的耗时，仅在最近一次探测成功时出现 |
| `consecutive_failures`、`failing_since`、`last_ok_at` | 连续失败次数、本轮失败开始时间、最近一次成功时间 |
| `checked_at`、`since` | 最近一次探测时间、进入当前状态的时间 |
| `revision` | 结果对应的转发 revision |

判定规则：

- `reachable` 只表示转发所在服务器经该转发使用的直连网卡，到目标 IP 和端口的 TCP 握手成功。它不验证协议、认证、UDP、入口监听端口或客户端到入口的链路。
- `unsupported` 和 `unknown` 都不是可达。仅 UDP 的转发、经隧道或代理出口的转发、WireGuard 中转为 `unsupported`；agent 过旧（`agent_upgrade_required`）、离线、尚无结果或结果超过 15 分钟为 `unknown`。
- 连续 3 次失败才进入 `unreachable`，恢复需连续 2 次成功，其间为 `degraded`。
- 线路的 `state` 由各段合成：有一段 `unreachable` 即为 `unreachable`，其次 `degraded`、`unknown`、`unsupported`，全部 `reachable` 才是 `reachable`。`deciding_hop` 是决定结果的那一段在 `hops` 中的下标，`hops[].forward_id` 可继续查询该段。线路未处于 `applied` 阶段时 `state=unknown`、`reason=not_applied`。

立即复测是异步的：

1. `POST /api/v1/forwards/{id}/reachability/probe`，正文可为空，或携带 `{"operation_id": "<32 位小写十六进制>"}` 作为幂等编号。202 的响应只表示已排队，`status=queued`，没有 `result`。
2. 按响应的 `id` 退避轮询 `GET /api/v1/forward-probes/{probe}`。`status` 依次为 `queued`（等待 agent 下一次心跳，约 10 秒）、`sent`（已下发）、`done`（`result` 给出这一次握手的 `outcome`、`reason`、`latency_ms`，`reachability` 给出带滞后判定的当前状态）。
3. `expires_at`（创建后约 11 分钟）之前没有结果则 `status=expired`，表示没有测得任何数据，可重新提交。

超时或断连后用同一 `operation_id` 重放，或直接按编号查询；同一转发在等待期间重复提交会返回原请求，不会重复探测。错误：`409 agent_upgrade_required`（先升级该服务器的 agent）、`409 probe_unavailable`（转发已停用或正在清理）、`409 probe_request_conflict`（编号已用于另一条转发）、`429 probe_busy`（该服务器已有 16 个请求在等待）、`400`（编号格式不对）。

状态变化时 `GET /api/v1/events` 推送 `forward.reachability`（`server_id`、`subject_kind`、`subject_id`、`from`、`to`）。探测结果本身不改变任何配置、revision 或网络代次。只有配置了备用目标的转发才会依据它自动切换，见 1.6.8。

### 1.6.7 服务器与节点设置的影响预览

同一台服务器上的全部 sing-box 节点和由 sing-box 承载的转发共用一个进程。会改变该进程配置的设置（服务器的 `resolve_strategy`、`ipv4_only`、`cert_mode`、`public_host`、`enabled`，节点的解析策略覆盖等）保存后会让它重新加载，其中的节点和转发短暂中断。`setting_impact_preview` 工作流在保存前给出范围：

- 服务器：`POST /api/v1/servers/{id}/preview`，请求体与 `PUT /api/v1/servers/{id}` 相同。
- 节点：`POST /api/v1/nodes/{id}/resolve-strategy/preview`，请求体与 `PUT /api/v1/nodes/{id}/resolve-strategy` 相同。

两者只读，不保存、不发布，read 范围的 key 即可调用，仍要求管理员。响应：

```json
{
  "changed": true,
  "impact": {
    "server_id": 1,
    "server_enabled": true,
    "runtime_change": true,
    "restart_count": 4,
    "other_restart_nodes": 2,
    "other_restart_forwards": 1,
    "restart_scope": "server_singbox",
    "nodes": [{"node_id": 7, "name": "tokyo-ss", "protocol": "ss", "core": "singbox", "listen_port": 21001, "effect": "strategy", "restart_possible": true}],
    "forwards": [{"forward_id": 3, "name": "relay", "listen_port": 25001, "effect": "restart", "restart_possible": true}]
  }
}
```

| 字段 | 含义 |
|---|---|
| `changed` | 保存后 agent 收到的配置是否不同。为 false 时保存不会发布新版本 |
| `impact.runtime_change` | 是否有进程或内核规则变化。名称等 agent 不使用的字段只让 `changed` 为 true |
| `impact.restart_scope` | `server_singbox` 表示共享的 sing-box 进程重新加载；`kernel_forward` 表示只有内核转发规则变化；空表示只涉及独立运行的节点或没有重启 |
| `impact.nodes`、`impact.forwards` | 受影响的节点和转发，含编号与名称。`effect` 为 `restart`（随进程重启，短暂中断）、`strategy`（被修改的节点本身）、`disable`（停止服务）、`resume`（恢复服务）或 `engine` |
| `impact.restart_count` | 列表中会重启的总数，包含被修改的节点 |
| `impact.other_restart_nodes`、`impact.other_restart_forwards` | 除被修改节点外，会随进程重启的节点数和转发数。两者均为 0 时不需要额外确认 |

影响由控制端分别构建当前配置和保存后的配置，再按进程比较各内核实际使用的输入得出，不按修改了哪个字段推断：

- Snell、Xray、mieru 节点各自独立运行，只有自身配置变化时才列出。例如 Snell 只能关闭 IPv6，服务器在两种“优先”取值之间切换不会重启它。
- 内核（nftables）转发不属于 sing-box 进程，不随其重新加载而中断。
- 已停用的服务器没有运行中的节点和转发，修改其设置不会中断任何连接。
- sing-box 的权限组由 agent 本机决定，控制端按整个共享进程估计，`restart_possible` 表示可能重启。

列表依据预览时刻已保存的配置计算，不代表实时运行状态；预览与保存之间节点或转发有增减时范围会变化，需要时重新预览。保存接口不变，不需要也不接受预览结果，未预览直接保存的行为与之前一致。预览返回与保存相同的字段校验和 agent 能力错误；服务器 IPv6 地址可达性、NAT 公网地址等只在保存时检查。

### 1.6.8 转发备用目标与自动故障切换

一条固定转发可以有一个备用目标。对应 workflow 是 `forward_failover`，全部接口需要管理员；GET 需要 `read` scope，其余需要 `write` scope。

| 接口 | 用途 |
|---|---|
| `POST /api/v1/servers/{id}/forwards/preview`、`POST /api/v1/forwards/{id}/preview` | 请求体的 `failover` 字段配置、更换或移除备用目标；预览返回是否允许及原因 |
| `POST /api/v1/servers/{id}/forwards`、`PUT /api/v1/forwards/{id}` | 按预览提交，返回 202 与 network operation |
| `GET /api/v1/forwards/{id}` | `failover.backup_host`、`failover.backup_port`、`failover.active`；`config` 始终是主目标 |
| `GET /api/v1/forwards/{id}/failover` | 故障切换状态，按转发编号稳定可读 |
| `POST /api/v1/forwards/{id}/failover/switch` | 手动切换，返回 202 |
| `POST /api/v1/forwards/{id}/failover/pause` | 暂停或恢复自动切换，返回最新状态 |

配置：在转发的预览和提交请求中加入

```json
{"failover": {"backup_host": "203.0.113.20", "backup_port": 8443}}
```

更新时省略 `failover` 表示保持不变，`{"failover": {}}` 表示移除备用目标（转发回到主目标）。两个目标都必须是 IP 地址。预览在 `checks` 中增加四项，任一 `ready=false` 即不能提交：

| `code` | 不通过的含义 |
|---|---|
| `failover_agent` | 该服务器的 agent 不支持备用目标探测，先升级 agent |
| `failover_measurable` | 这条转发无法探测：仅 UDP、出口为隧道或代理、主目标是域名 |
| `failover_backup_target` | 备用目标与主目标相同，或不满足主目标要满足的地址、本机授权、地址族限制 |
| `failover_backup_engine` | 备用目标不能由主目标使用的转发引擎承载 |

备用目标格式错误（域名、端口越界）直接返回 400。专线或中转管理的转发返回 `409 route_owned`。

状态字段（`GET /api/v1/forwards/{id}/failover`）：

| 字段 | 说明 |
|---|---|
| `configured` | 是否有备用目标；`false` 时 `message` 说明原因，`managed=true` 表示由专线或中转管理 |
| `active`、`active_host`、`active_port` | 当前使用 `primary` 还是 `backup` 及其地址。这是已保存的配置，是否已在 VPS 生效看 `last_switch.operation_id` 对应的 operation |
| `active_since`、`active_cause`、`active_reason` | 切到当前目标的时间、原因类别（`auto`、`manual`、`config`）和原因代码；从未切换时不出现 |
| `targets[]` | 两个目标各自的 `role`、`host`、`port`、`active` 和 `reachability`（字段同 1.6.6） |
| `last_switch`、`events[]` | 最近的切换记录（`events` 最多 64 条，新的在前）：`at`、`from`、`to`、`cause`、`reason`、`message`、`operation_id`、`revision`。记录保留 30 天 |
| `switches_last_hour`、`suspended_by_cap` | 最近一小时的自动切换次数；达到上限时为 `true` |
| `paused`、`paused_at`、`manual_hold` | 是否暂停自动切换；`manual_hold=true` 表示手动切到了备用目标，不会自动切回 |
| `automatic` | 此刻的判断：`code`、`message`，被限制时的 `wanted`（本来要做的切换）和 `not_before`（最早可切换的时间），以及最近一次被常规检查拒绝的 `last_error`、`last_error_at` |
| `agent_online` | agent 是否在线；离线时不自动切换 |
| `quota_blocked` | 转发因配额用尽被阻断（`GET /api/v1/forwards/{id}` 的 `blocked=quota`）；此时不探测、不自动切换 |
| `limits` | 固定常量：`min_switch_interval_seconds=180`、`switch_back_dwell_seconds=300`、`max_switches_per_hour=4` |

`automatic.code` 的取值：将要切换为 `active_unreachable`、`primary_recovered`；不切换为 `healthy`、`paused`、`disabled`、`quota_blocked`、`agent_offline`、`active_unmeasured`、`standby_unreachable`、`standby_unconfirmed`、`standby_unmeasurable`、`manual_hold`、`primary_unconfirmed`、`dwell`、`min_interval`、`hourly_cap`。

判定规则：

- 切走：当前目标 `state=unreachable`（连续 3 次失败），且另一个目标不是 `degraded`、`unreachable`、`unsupported`。另一个目标为 `unknown`（尚未测出）时允许切走。
- 切回：当前为 `backup`、没有 `manual_hold`，且主目标 `state=reachable` 已持续 5 分钟。
- 两次切换至少间隔 3 分钟；每条转发每小时最多自动切换 4 次。手动切换不受这两项限制，也不计入次数，但会重新开始 3 分钟间隔。
- agent 离线、结果超过 15 分钟或属于旧 revision 时目标为 `unknown`，不会据此切换。
- 配额与限速（`limits`）和备用目标可同时设置。切换请求不改动 `limits`，本期用量不清零。转发因配额阻断期间期望配置不含待命目标，`automatic.code=quota_blocked`，不自动切换；阻断解除后重新探测并继续判断。阻断期间手动切换仍返回 202，转发保持阻断，解除后使用所选目标。

切换是异步的，也是一次普通的转发更新：

1. 自动或手动切换都会让转发的 `revision` 加一，产生一条 `kind=forward_update` 的 network operation 和一条 `action=forward.switch` 的审计记录。自动切换的操作者为 `system`，`detail.switch` 含 `from`、`to`、`cause`、`automatic`、`reason`、`message`。
2. 手动切换：`POST /api/v1/forwards/{id}/failover/switch`，正文 `{"target": "backup", "operation_id": "<32 位小写十六进制>"}`，`operation_id` 可省略。202 的响应含 `operation`，只表示已保存并入队。
3. 按 `operation.id`（自动切换用 `last_switch.operation_id`）退避轮询 `GET /api/v1/network/operations/{op}`，`status=applied` 才表示 agent 已使用新目标。`apply_failed` 按普通转发的重试流程处理。
4. 切换后两个目标的探测结果从新的 revision 重新开始，短时间内为 `unknown`。

超时或断连后用同一 `operation_id` 重放手动切换会返回原来那次切换，不会切第二次；也可以直接读取状态。错误：`409 failover_already_active`（已在该目标）、`409 failover_not_configured`（没有备用目标）、`409 route_owned`、`409 network_conflict` 或 `409 network_impact_changed`（转发或其影响范围同时被修改，重新读取后再试）、`409 network_not_ready`（常规检查不通过，`message` 给出原因）、`400`（`target` 或编号格式不对）。暂停：`POST /api/v1/forwards/{id}/failover/pause`，正文 `{"paused": true}` 或 `{"paused": false}`，不改变 revision，重复提交结果相同。

切换时 `GET /api/v1/events` 推送 `forward.failover`（`server_id`、`forward_id`、`from`、`to`、`cause`、`reason`、`operation_id`），事件不含目标地址，只作提示，结论以按编号读取的状态为准。自动切换另经已配置的 Telegram 通知发送一条消息。

限制：备用目标只有一个；待命目标没有历史曲线和立即复测；每次切换消耗一个转发 revision（上限 4096）；判断只依据 TCP 握手，不代表业务可用。

## 1.7 本地验证与后续扩展

新增功能的 agent 友好要求已写入 `AGENTS.md`：业务 API、权限、请求合约、状态/完成判定、恢复方式与 Skill 示例同步交付；关键新写流程需测试无 Cookie 的 Bearer 调用。

业务路由通过统一注册入口进入能力目录。修改处理器请求类型或查询参数后，从仓库根目录运行 `go generate ./internal/api` 更新内嵌字段合约；`make check` 和 `scripts/check.sh` 会检查合约是否过期，并验证客户端安全行为。前端改动仍需先 typecheck/build，再构建带内嵌页面的控制端。

客户端安全测试只启动 127.0.0.1 临时测试服务器，使用虚构凭据，不连接真实面板或 VPS：

```bash
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover \
  -s skills/vpsct/scripts -p 'test_*.py' -v
```

安装器安全和行为测试仅使用隔离临时目录，不接触用户的真实 skill 目录，也不联网：

```bash
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover \
  -s skills -p 'test_install_vpsct.py' -v
```

接口发现与 skill 复用现有业务能力，API keys、登录和两步设置等会话专用操作仍遵守前述安全边界。下一步可按实际自动化需求增加更细的资源 scopes、统一幂等 key、稳定的全量响应 schema 和 MCP 适配；这些扩展需复用现有权限/任务机制。目前不提供这些额外协议或权限层，不能让 agent 假定它们已可用。

UDP 容量自动化须区分准入上限和已验证负载：8192 是整机启用配置预算上限，默认 256 MiB 代理预算的发布负载基线为 1024 个持续活跃会话。不要把配置通过或 202 接受当成 8192 会话容量认证；必须核对应用状态与 UDP 健康诊断，发生保护性暂停时应降低负载并查询错误。

## 1.8 节点换端口与不可用端口黑名单

快捷换端口使用 `GET /api/v1/nodes/{id}/port-candidate`（按需获取避开黑名单的候选随机端口）与 `POST /api/v1/nodes/{id}/port`（管理员 write scope，支持全部受管部署协议，传 `port: 0` 自动随机分配可用端口，`mark_old_unavailable: true` 同步将原端口记入黑名单）。返回 `202 Accepted` 及持久化 `operation`，须查询 `GET /api/v1/network/operations/{op}` 至 `status=applied` 才表示服务器已确认新端口；相同 `operation_id` 与完整请求支持幂等重放。原 `/api/v1/nodes/{id}/network/preview` 与 `PUT /api/v1/nodes/{id}/network` 继续支持同时调整监听、来源限制、出口与 `listen_port`。

不可用端口黑名单同时汇总三类来源：换端口时顺手标记、agent 检测到本机外部进程占用目标节点端口自动上报记录，以及管理员手工维护。部署新节点、创建分享与随机换端口自动跳过匹配传输（`tcp`/`udp`/`both`）的黑名单端口；显式手填端口仅在 preview 中以 `unavailable_port` 提示而不阻断。

管理员 read scope 可 GET `/api/v1/servers/{id}/unavailable-ports` 或 `/api/v1/servers/{id}/unavailable-ports/{port}`；管理员 write scope 可 PUT/DELETE 单条记录，无 Cookie 可执行。PUT 正文为 `{"transport":"tcp","network":"本地网络或地区","reason":"原因"}`，transport 必填且为 tcp/udp/both；network/reason 可选，去除首尾空格后分别最多 120/500 UTF-8 字节，不允许 NUL。端口为 1–65535，每台服务器最多 512 条。普通用户无权访问，删除节点不删除记录，删除服务器时级联清理。延迟、代理请求与分段探测接口已移除。

## 1.9 链式节点与节点排序

链式节点通过 `POST /api/v1/nodes/chain` 创建、原地更新或解除（管理员 write scope，请求体 `{"front_id": 1, "landing_id": 2, "name": "可选名称"}`）。前置节点 `front_id` 必须为未撤销的原始节点，不能嵌套链式节点：

- 当 `landing_id` 为原始节点（已部署、手动或导入）时，创建新的 `source=chain` 节点；若已存在相同前置与落地端点的链式节点则复用并按需更新名称。
- 当 `landing_id` 已是 `source=chain` 节点时，原地更换其 `chain_front_node_id`（并可选重命名），**保留原节点 ID**，不破坏已有订阅对该链式节点的引用；前置与落地端点相同返回 400，与其它链式冲突返回 409。
- 解除链式时提交 `front_id: 0` 且 `landing_id` 为该链式节点，返回 204；仅删除链式组合记录，不影响原始前置和落地节点。

自定义订阅顺序通过 `POST /api/v1/nodes/reorder` 提交 `{"ids": [...]}` 调整。新创建的节点统一使用全局单调递增的 `sort_order`；提交部分节点 ID 子集重排时，仅在传入子集原有位置槽内互换顺序，不与其它来源或未传入的节点发生 `sort_order` 碰撞。
