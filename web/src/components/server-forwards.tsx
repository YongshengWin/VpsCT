import { udpStatusView } from "@/lib/udp-status";
import * as React from "react";
import { Link, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, get, post } from "@/lib/api";
import type { NetworkView, Node, Server } from "@/lib/types";
import { networkOperationID, networkRequestUncertain, type EgressProfile, type ForwardConfig, type NetworkOperation, type NetworkReadiness, type PortForward } from "@/lib/network";
import { ACCESS_ROUTE_STAGES, ACCESS_ROUTE_STATUSES, RouteEditor, type AccessRoute } from "@/components/access-routes";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Dialog, Empty, Field, Input, Select, Spinner, Switch, Textarea } from "@/components/ui";
import { NetworkAddressSelect } from "@/components/network-address";
import { NetworkChecks, NetworkOperationReceipt, NetworkOperations } from "@/components/network-operations";
import { NetworkImpactPreview } from "@/components/network-impact";
import { fmtBytes } from "@/lib/utils";
import { trafficIO } from "@/lib/traffic-billing";
import { useToast } from "@/components/toast";

type Draft = { initial: PortForward | null; deleting?: boolean };
type ForwardWrite = { expected_revision: number; operation_id: string; expected_impact?: string; name?: string; enabled?: boolean; config?: ForwardConfig };
const endpoint = (host: string, port: number) => `${host.includes(":") ? `[${host}]` : host}:${port}`;

// 端口转发中心（对标 ForwardX / realm）：统一管理单机端口转发与 2~3 跳多段纯端口转发链，不关联代理节点、不生成订阅。
export function ServerForwards({ server, standaloneOnly = false, showOperations = true, stretch = false }: { server: Server; standaloneOnly?: boolean; showOperations?: boolean; stretch?: boolean }) {
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const [draft, setDraft] = React.useState<Draft | null>(null);
  const [chainOpen, setChainOpen] = React.useState(false);
  const [editChain, setEditChain] = React.useState<AccessRoute | null>(null);
  const [stopChain, setStopChain] = React.useState<AccessRoute | null>(null);
  const [receipt, setReceipt] = React.useState("");
  const [help, setHelp] = React.useState(false);

  const udp = server.diagnostics?.forward_udp;
  const udpView = udpStatusView(udp, server.agent_status === "online");
  const forwards = useQuery({ queryKey: ["server-forwards", server.id], queryFn: () => get<PortForward[]>(`/api/v1/servers/${server.id}/forwards`), refetchInterval: 5000 });
  const routes = useQuery({ queryKey: ["access-routes", server.id], queryFn: () => get<AccessRoute[]>(`/api/v1/servers/${server.id}/access-routes`), refetchInterval: 5000 });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers") });
  const inventory = useQuery({ queryKey: ["server-network", server.id], queryFn: () => get<NetworkView>(`/api/v1/servers/${server.id}/network`), refetchInterval: 10000 });
  const profiles = useQuery({ queryKey: ["egress-profiles", server.id], queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${server.id}/egress-profiles`) });

  const visibleForwards = forwards.data?.filter(f => !standaloneOnly || !f.route_id) ?? [];
  const rawChains = React.useMemo(() => (routes.data ?? []).filter(r => r.request.landing_node_id === 0), [routes.data]);
  const serverName = (id: number) => servers.data?.find(s => s.id === id)?.name ?? `服务器 #${id}`;
  const totalCount = visibleForwards.length + rawChains.filter(r => r.stage !== "retired").length;

  const refreshAll = () => {
    for (const key of ["server-forwards", "access-routes", "network-operations", "egress-profile"]) {
      void qc.invalidateQueries({ queryKey: [key] });
    }
  };
  const saved = (op: NetworkOperation) => {
    setReceipt(op.id);
    setDraft(null);
    refreshAll();
  };
  const removeChain = useMutation({
    mutationFn: (r: AccessRoute) => api(`/api/v1/access-routes/${r.id}`, { method: "DELETE", json: { expected_revision: r.revision } }),
    onSuccess: () => {
      setStopChain(null);
      refreshAll();
      toast.success("正在停止多跳转发链，按顺序清理转发");
    },
    onError: e => toast.fromError(e),
  });
  const retryChain = useMutation({
    mutationFn: (r: AccessRoute) => post(`/api/v1/access-routes/${r.id}/retry`, { expected_revision: r.revision }),
    onSuccess: refreshAll,
    onError: e => toast.fromError(e),
  });

  return <div className={stretch ? "space-y-4 lg:flex lg:flex-col lg:gap-4 lg:space-y-0" : "space-y-4"}>
    <Card className={stretch ? "lg:flex-1" : undefined}>
      <CardHeader className="gap-3 p-5 pb-4 sm:flex-row sm:items-start sm:justify-between sm:p-5 sm:pb-4">
        <div className="min-w-0 space-y-2">
          <CardTitle className="flex flex-wrap items-center gap-2">
            端口转发
            {forwards.isSuccess && <Badge variant="secondary">{totalCount} 条规则</Badge>}
          </CardTitle>
          <p className="max-w-2xl text-sm leading-relaxed text-muted-foreground">
            纯 TCP/UDP 流量转发（不绑定代理节点、不生成订阅），支持单机直转及 2～3 台多跳转发链；需要生成可用节点和订阅请使用「组网」。
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          <Button size="sm" variant="ghost" onClick={() => setHelp(true)}>使用说明</Button>
          <Button size="sm" variant="outline" onClick={() => setChainOpen(true)}>添加多跳转发链</Button>
          <Button size="sm" onClick={() => setDraft({ initial: null })}>添加单机转发</Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-4 px-5 pb-5 sm:px-5 sm:pb-5">
        {help && (
          <Dialog open size="md" title="端口转发使用说明" onClose={() => setHelp(false)}>
            <div className="space-y-4 text-sm">
              <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3.5">
                <h4 className="font-semibold text-foreground">1. 两种转发模式怎么选</h4>
                <ul className="list-disc space-y-1 pl-5 text-xs leading-relaxed text-muted-foreground">
                  <li><strong className="text-foreground">单机转发</strong>：在本机开放一个监听端口，直接将流量转发到任意目标 IP:端口（支持按来源白名单、连接数限流及指定出口规则）。</li>
                  <li><strong className="text-foreground">多跳转发链</strong>：自动串联 2～3 台受管服务器（入口 → 可选中转 → 目标 IP:端口），不绑定代理节点、不生成订阅。</li>
                  <li>如需为海外代理节点自动生成可导入的客户端订阅，请优先使用「<strong className="text-foreground">组网</strong>」。</li>
                </ul>
              </div>

              <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3.5">
                <h4 className="font-semibold text-foreground">2. 协议与出口限制</h4>
                <ul className="list-disc space-y-1 pl-5 text-xs leading-relaxed text-muted-foreground">
                  <li>支持 <strong className="text-foreground">TCP / UDP / TCP + UDP</strong>；可选宿主机路由、直连网卡、SOCKS5、SSH、WireGuard 或 SS-2022 出站规则。</li>
                  <li><strong className="text-foreground">UDP 要求</strong>：需支持会话回收的新版 agent 与官方 sing-box 1.14.1+；SSH 仅支持 TCP，SOCKS5 出口需开启 UDP 转发。</li>
                  <li><strong className="text-foreground">SS-2022 出口</strong>：需在设置中选择官方 sing-box 1.14.1 或兼容的 1.14.x 稳定版。</li>
                </ul>
              </div>

              <div className="space-y-1.5 rounded-xl border border-amber-500/35 bg-amber-500/5 p-3.5">
                <h4 className="font-semibold text-foreground">3. 目标地址与安全边界</h4>
                <ul className="list-disc space-y-1 pl-5 text-xs leading-relaxed text-muted-foreground">
                  <li><strong className="text-foreground">域名目标</strong>：仅适用于配置了 DNS 的直连出口规则。</li>
                  <li><strong className="text-foreground">私网 / 内网目标</strong>：需在目标机器本机由 root 配置对应私网授权，避免被误用为内网探测跳板。</li>
                </ul>
              </div>
            </div>
          </Dialog>
        )}

        {visibleForwards.some(f => f.enabled && !f.retired && f.config.network !== "tcp") && <div role={udpView.warning ? "alert" : "status"} className="space-y-1 rounded-md border p-3 text-sm">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1"><p className="font-medium">{udpView.title}</p>{udpView.fresh && udp && <span className="text-xs text-muted-foreground">整机活跃 UDP 会话 {Object.values(udp.active ?? {}).reduce((sum, n) => sum + n, 0)} 个</span>}</div>{udpView.warning && <p className="text-muted-foreground">{udpView.description}</p>}
        </div>}
        {server.agent?.apply_error && <p role="alert" className="break-all text-sm text-destructive">服务器最近应用失败：{server.agent.apply_error}</p>}

        {/* 多跳转发链列表（landing_node_id === 0） */}
        {rawChains.length > 0 && (
          <div className="space-y-2.5">
            <p className="text-xs font-medium text-muted-foreground">多跳转发链（{rawChains.filter(r => r.stage !== "retired").length}）</p>
            {rawChains.map(r => (
              <div key={r.id} className="space-y-2.5 rounded-lg border p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h3 className="flex flex-wrap items-center gap-2 font-medium">
                    {r.name}
                    <Badge variant="outline">多跳转发链</Badge>
                  </h3>
                  <Badge variant={r.stage === "applied" ? "outline" : "secondary"}>{ACCESS_ROUTE_STAGES[r.stage] ?? r.stage}</Badge>
                </div>
                <p className="wrap-break-word text-sm">
                  {serverName(r.request.entry_server_id)}（:{r.request.entry_port}） → {r.request.ix_server_id > 0 && <>{serverName(r.request.ix_server_id)}（:{r.request.ix_port}） → </>}{r.request.landing_host}:{r.request.landing_port}
                </p>
                <p className="text-xs text-muted-foreground">
                  入口：{ACCESS_ROUTE_STATUSES[r.entry_status] ?? "等待"}{r.request.ix_server_id > 0 && <> · 中转：{ACCESS_ROUTE_STATUSES[r.ix_status] ?? "等待"}</>} · {r.request.network === "both" ? "TCP + UDP" : "仅 TCP"} · 客户端接入 {r.request.advertise_host}:{r.request.entry_port}
                </p>
                {r.message && <p className="text-xs text-muted-foreground">{r.message}</p>}
                {r.stage !== "retired" && (
                  <div className="flex flex-wrap items-center gap-2">
                    {!r.stage.startsWith("stopping_") && <Button size="sm" variant="outline" onClick={() => setEditChain(r)}>编辑</Button>}
                    {!r.stage.startsWith("stopping_") && <Button size="sm" variant="outline" onClick={() => setStopChain(r)}>停止并清理</Button>}
                    {r.stage !== "applied" && <Button size="sm" variant="link" disabled={retryChain.isPending} onClick={() => retryChain.mutate(r)}>重试配置</Button>}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}

        {/* 单机端口转发列表 */}
        {forwards.isPending ? <Spinner /> : forwards.isError ? <p role="alert" className="text-destructive">{forwards.error.message}</p> : !visibleForwards.length && rawChains.length === 0 ? (
          <Empty compact title="暂无端口转发" description="点击「添加单机转发」设置本机端口到目标地址的转发，或点击「添加多跳转发链」串联 2～3 台服务器。" />
        ) : visibleForwards.length > 0 ? (
          <div className="space-y-2.5">
            {rawChains.length > 0 && <p className="text-xs font-medium text-muted-foreground">单机端口转发（{visibleForwards.length}）</p>}
            <div className="space-y-3">{visibleForwards.map((f) => <div key={f.id} className="space-y-2 rounded-lg border p-4">
              <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="font-medium">{f.name} <span className="text-xs text-muted-foreground">#{f.id} · 版本 {f.revision}</span></h3><Badge variant={f.retired ? "warning" : f.enabled ? "outline" : "secondary"}>{f.retired ? "等待清理回执" : f.enabled ? "配置：启用" : "配置：停用"}</Badge></div>
              <p className="break-all text-sm">{f.config.network.toUpperCase()} · {endpoint(f.config.listen_address || "全部本机地址", f.config.listen_port)} → {endpoint(f.config.target_host, f.config.target_port)}</p>
              <p className="break-all text-xs text-muted-foreground">来源：{f.config.source_mode === "all" ? "任意来源" : f.config.source_cidrs.length ? f.config.source_cidrs.join("、") : "不允许任何来源"}{f.config.network !== "udp" ? ` · 最多 ${f.config.max_tcp_connections} 个 TCP 连接` : ""}{f.config.network !== "tcp" ? ` · 最多 ${f.config.max_udp_sessions} 个 UDP 会话，空闲 ${f.config.udp_idle_seconds} 秒` : ""}{f.config.egress_profile_id ? ` · 出口 #${f.config.egress_profile_id} 固定版本 ${f.config.egress_revision}` : " · 按宿主机路由"}</p>
              {f.config.network !== "tcp" && f.enabled && udpView.fresh && udp?.state === "healthy" && <p className="text-xs text-muted-foreground">最近观测 UDP 会话：{udp.active?.[f.id] ?? 0} 个</p>}
              <p className="text-xs text-muted-foreground">近 30 个 UTC 日期：入站 {fmtBytes(f.rx_30_days)} · 出站 {fmtBytes(f.tx_30_days)} · 汇总 {fmtBytes(trafficIO(f.rx_30_days, f.tx_30_days).total)}；独立统计，不重复计入分享。</p>
              {f.reserved_ports?.length > 1 && <p className="text-xs text-amber-700">仍保留的监听端口：{f.reserved_ports.join("、")}；旧端口等待清理确认。</p>}
              {f.config.max_udp_sessions > 1024 && <p role="alert" className="text-sm text-destructive">旧 UDP 会话上限超过官方内核容量。请编辑为不超过 1024 后重新预览应用；仍可停用或删除。</p>}
              {server.diagnostics?.network_forward_errors?.[f.id] && <p role="alert" className="text-sm text-destructive">最近诊断：{server.diagnostics.network_forward_errors[f.id]}</p>}
              {f.route_id ? <Link className="inline-block text-sm text-primary underline" to={`/servers/${server.id}?tab=routes`}>由组网维护，前往组网查看或停止</Link> : f.retired ? <p className="text-xs text-muted-foreground">agent 关闭监听、结算流量后自动移除，并释放端口。</p> : <div className="flex gap-2"><Button size="sm" variant="outline" onClick={() => setDraft({ initial: f })}>编辑</Button><Button size="sm" variant="outline" onClick={() => setDraft({ initial: f, deleting: true })}>删除</Button></div>}
            </div>)}</div>
          </div>
        ) : null}
      </CardContent>
    </Card>
    {receipt && <NetworkOperationReceipt key={receipt} id={receipt} />}
    {showOperations && <NetworkOperations serverID={server.id} />}
    {draft && <ForwardEditor serverID={server.id} draft={draft} inventory={inventory.data} profiles={profiles.data ?? []} onClose={() => setDraft(null)} onSaved={saved} />}
    {chainOpen && <RouteEditor key={`raw-${server.id}`} server={server} servers={servers.data ?? []} mode="raw" onClose={() => setChainOpen(false)} onSaved={r => { setChainOpen(false); refreshAll(); if (r.request.entry_server_id !== server.id) navigate(`/servers/${r.request.entry_server_id}?tab=routes&route_view=ports`); }} />}
    {editChain && <RouteEditor key={`edit-raw-${editChain.id}-${editChain.revision}`} server={server} servers={servers.data ?? []} mode="raw" editing={editChain} onClose={() => setEditChain(null)} onSaved={() => { setEditChain(null); refreshAll(); }} />}
    {stopChain && <Dialog open title={`停止多跳转发链 · ${stopChain.name}`} onClose={() => { if (!removeChain.isPending) setStopChain(null); }} footer={<><Button variant="outline" disabled={removeChain.isPending} onClick={() => setStopChain(null)}>取消</Button><Button variant="destructive" loading={removeChain.isPending} onClick={() => removeChain.mutate(stopChain)}>停止并清理</Button></>}><p className="text-sm">关闭入口并结算用量；有中转机时按顺序清理中转段。离线端会等待恢复，清理回执确认前端口继续保留。</p></Dialog>}
  </div>;
}

function ForwardEditor({ serverID, draft: { initial, deleting }, inventory, profiles, onClose, onSaved }: { serverID: number; draft: Draft; inventory?: NetworkView; profiles: EgressProfile[]; onClose: () => void; onSaved: (op: NetworkOperation) => void }) {
  const toast = useToast();
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers") });
  const nodes = useQuery({ queryKey: ["route-landing-nodes"], queryFn: () => get<Node[]>("/api/v1/nodes") });
  const [name, setName] = React.useState(initial?.name ?? "");
  const [enabled, setEnabled] = React.useState(initial?.enabled ?? true);
  const [config, setConfig] = React.useState<ForwardConfig>(initial?.config ?? { listen_mode: "all", listen_port: 25000, network: "tcp", target_host: "", target_port: 443, source_mode: "cidr", source_cidrs: [], max_tcp_connections: 128, max_udp_sessions: 0, udp_idle_seconds: 0 });
  const [cidrs, setCIDRs] = React.useState(config.source_cidrs.join("\n"));
  const [review, setReview] = React.useState<{ request: ForwardWrite; result: NetworkReadiness } | null>(null);
  const action = deleting ? "delete" : initial ? "update" : "create";
  const path = initial ? `/api/v1/forwards/${initial.id}` : `/api/v1/servers/${serverID}/forwards`;
  const patch = (value: Partial<ForwardConfig>) => setConfig({ ...config, ...value });
  const preview = useMutation({ mutationFn: async () => {
    const body = { expected_revision: initial?.revision ?? 0, ...(deleting ? {} : { name: name.trim(), enabled, config: { ...config, target_host: config.target_host.trim(), source_cidrs: config.source_mode === "all" ? [] : cidrs.split(/[\s,]+/).filter(Boolean) } }) };
    const result = await post<NetworkReadiness>(`${path}/preview`, { ...body, action });
    return { request: { ...body, operation_id: networkOperationID(), expected_impact: result.impact?.token }, result };
  }, onSuccess: setReview, onError: (e) => toast.fromError(e, "无法预览转发变更") });
  const save = useMutation({ mutationFn: () => api<NetworkOperation>(path, { method: deleting ? "DELETE" : initial ? "PUT" : "POST", json: review!.request }), onSuccess: onSaved, onError: (e) => toast.fromError(e) });
  const busy = preview.isPending || save.isPending;
  const validPort = (n: number) => Number.isInteger(n) && n >= 1 && n <= 65535;
  const valid = deleting || (name.trim() !== "" && config.target_host.trim() !== "" && validPort(config.listen_port) && validPort(config.target_port) && (config.listen_mode !== "address" || !!config.listen_address));
  return <Dialog open size="md" title={deleting ? `删除转发 · ${name}` : initial ? `编辑转发 · ${name}` : "添加单机端口转发"} onClose={() => { if (!busy) onClose(); }} footer={<>
    <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
    {review ? <><Button variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); save.reset(); }}>返回编辑</Button><Button variant={deleting ? "destructive" : "default"} disabled={!review.result.ready || !review.result.impact} loading={save.isPending} onClick={() => save.mutate()}>{save.isError ? "重试同一请求" : deleting ? "提交删除" : "提交转发变更"}</Button></> : <Button disabled={!valid} loading={preview.isPending} onClick={() => preview.mutate()}>预览变更</Button>}
  </>}>
    {review ? <div className="space-y-4 text-sm">
      {!deleting && <p className="break-all">{review.request.name} · {endpoint(review.request.config!.listen_address || "全部本机地址", review.request.config!.listen_port)} → {endpoint(review.request.config!.target_host, review.request.config!.target_port)} · {review.request.enabled ? "启用" : "停用"}</p>}
      <NetworkChecks view={review.result} />{review.result.impact && <NetworkImpactPreview impact={review.result.impact} />}
      <p>提交后等待 agent 应用回执。旧监听端口在清理确认前保持占用。</p>
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}。{networkRequestUncertain(save.error) ? "请重试同一请求确认结果。" : "请返回编辑并重新预览。"}</p>}
    </div> : deleting ? <p className="text-sm">将停用并删除此转发。关闭监听和结算流量后才释放端口；同一代理进程中的连接可能中断。</p> : <fieldset disabled={busy} className="space-y-4">
      <Field label="转发名称"><Input aria-label="转发名称" value={name} maxLength={128} placeholder="例如 转发到美国落地或 SSH" onChange={(e) => setName(e.target.value)} /></Field>
      <div className="grid gap-3 sm:grid-cols-2"><Field label="这台 VPS 的端口"><Input aria-label="监听端口" type="number" min={1} max={65535} value={config.listen_port} onChange={(e) => patch({ listen_port: Number(e.target.value) })} /></Field><Field label="连接类型"><Select aria-label="传输类型" value={config.network} onChange={(e) => { const network = e.target.value as ForwardConfig["network"]; patch({ network, max_tcp_connections: network === "udp" ? 0 : config.max_tcp_connections || 128, max_udp_sessions: network === "tcp" ? 0 : config.max_udp_sessions || 128, udp_idle_seconds: network === "tcp" ? 0 : config.udp_idle_seconds || 30 }); }}><option value="tcp">TCP</option><option value="udp">UDP</option><option value="both">TCP + UDP</option></Select></Field></div>
      {!initial && (
        <Field label="快速填入目标（可选）" hint="可一键填入面板里已有服务器或节点的地址和端口；面板外机器或内网专线请在下方手写。">
          <Select
            aria-label="快速填入转发目标"
            value=""
            onChange={(e) => {
              const raw = e.target.value;
              if (!raw) return;
              if (raw.startsWith("node:")) {
                const nid = Number(raw.slice(5));
                const n = nodes.data?.find((item) => item.id === nid);
                if (!n) return;
                const srv = n.server_id ? servers.data?.find((s) => s.id === n.server_id) : undefined;
                const host = (n.source === "deployed" ? srv?.public_host || srv?.agent?.public_ipv4 : n.server) || n.server || "";
                patch({ target_host: host, target_port: n.port || config.target_port });
                if (!name.trim()) setName(`转发 → ${n.name}`.slice(0, 128));
              } else if (raw.startsWith("srv:")) {
                const sid = Number(raw.slice(4));
                const srv = servers.data?.find((s) => s.id === sid);
                if (!srv) return;
                const host = srv.public_host || srv.agent?.public_ipv4 || "";
                if (host) patch({ target_host: host });
                if (!name.trim()) setName(`转发 → ${srv.name}`.slice(0, 128));
              }
            }}
          >
            <option value="">手写任意 IP / 域名，或从此处点选已有服务器 / 节点…</option>
            {(nodes.data?.filter((n) => n.enabled && !n.revoked && n.server_id !== serverID) ?? []).length > 0 && (
              <optgroup label="已有节点（自动填地址与端口）">
                {nodes.data?.filter((n) => n.enabled && !n.revoked && n.server_id !== serverID).map((n) => {
                  const srvName = n.server_id ? servers.data?.find((s) => s.id === n.server_id)?.name : n.source === "imported" ? "导入节点" : "手动节点";
                  return <option key={`node-${n.id}`} value={`node:${n.id}`}>{srvName ? `${srvName} / ` : ""}{n.name}（:{n.port}）</option>;
                })}
              </optgroup>
            )}
            {(servers.data?.filter((s) => s.id !== serverID && s.enabled) ?? []).length > 0 && (
              <optgroup label="受管服务器（自动填地址）">
                {servers.data?.filter((s) => s.id !== serverID && s.enabled).map((s) => (
                  <option key={`srv-${s.id}`} value={`srv:${s.id}`}>{s.name}（{s.public_host || s.agent?.public_ipv4 || "未设置公网地址"}）</option>
                ))}
              </optgroup>
            )}
          </Select>
        </Field>
      )}
      <div className="grid gap-3 sm:grid-cols-[2fr_1fr]"><Field label="目标 IP 或域名"><Input aria-label="目标 IP 或域名" placeholder="例如 203.0.113.10 或 node.example.com" value={config.target_host} onChange={(e) => patch({ target_host: e.target.value })} /></Field><Field label="目标端口"><Input aria-label="目标端口" type="number" min={1} max={65535} value={config.target_port} onChange={(e) => patch({ target_port: Number(e.target.value) })} /></Field></div>
      <Field label="谁能连接这个端口？"><Select aria-label="允许的来源" value={config.source_mode} onChange={(e) => patch({ source_mode: e.target.value as "cidr" | "all" })}><option value="cidr">仅指定 IP 地址</option><option value="all">任何人</option></Select></Field>
      {config.source_mode === "cidr" ? <Field label="允许访问的地址段" hint="每行一个 CIDR；单个 IPv4 地址末尾加 /32。留空时任何人都无法连接。"><Textarea aria-label="来源 CIDR" rows={3} value={cidrs} onChange={(e) => setCIDRs(e.target.value)} /></Field> : <p className="text-sm text-amber-700">任何人都能连接这台 VPS 的这个端口。</p>}
      <details className="rounded-lg border p-3"><summary className="cursor-pointer text-sm font-medium">高级设置：监听地址、出口与连接数</summary><div className="mt-4 space-y-4">
        <Field label="监听范围"><Select aria-label="监听范围" value={config.listen_mode} onChange={(e) => patch({ listen_mode: e.target.value as "all" | "address", listen_address: undefined, listen_interface_id: undefined })}><option value="all">全部本机地址</option><option value="address">指定网卡地址</option></Select></Field>
        {config.listen_mode === "address" && <Field label="监听地址"><NetworkAddressSelect optional={false} label="监听地址" inventory={inventory} value={config.listen_address ? { interface_id: config.listen_interface_id!, address: config.listen_address } : undefined} onChange={(v) => patch({ listen_address: v?.address, listen_interface_id: v?.interface_id })} /></Field>}
        <Field label="业务出口" hint="选择已有出口后会固定使用当前版本，不会自动跟随模板更新。"><Select aria-label="业务出口" value={config.egress_profile_id ?? ""} onChange={(e) => { const p = profiles.find((p) => p.id === Number(e.target.value)); patch({ egress_profile_id: p?.id, egress_revision: p?.current_revision }); }}><option value="">按宿主机路由</option>{config.egress_profile_id && !profiles.some((p) => p.id === config.egress_profile_id) && <option value={config.egress_profile_id}>出口 #{config.egress_profile_id}</option>}{profiles.filter((p) => ["direct", "socks5", "ssh", "wireguard", "ss2022", "node"].includes(p.kind)).map((p) => <option key={p.id} value={p.id} disabled={!p.enabled && p.id !== config.egress_profile_id}>{p.name}（{p.kind === "node" ? "节点落地" : p.kind}）{!p.enabled ? "（已停用）" : ""}</option>)}</Select></Field>
        {!!config.egress_profile_id && <Field label="固定出口版本"><Input aria-label="固定出口版本" type="number" min={1} max={profiles.find((p) => p.id === config.egress_profile_id)?.current_revision} value={config.egress_revision ?? 1} onChange={(e) => patch({ egress_revision: Number(e.target.value) })} /></Field>}
        {config.network !== "udp" && <Field label="最大 TCP 连接数"><Input aria-label="最大 TCP 连接数" type="number" min={1} max={4096} value={config.max_tcp_connections} onChange={(e) => patch({ max_tcp_connections: Number(e.target.value) })} /></Field>}
        {config.network !== "tcp" && <div className="grid gap-3 sm:grid-cols-2"><Field label="最大 UDP 会话数"><Input aria-label="最大 UDP 会话数" type="number" min={1} max={1024} value={config.max_udp_sessions} onChange={(e) => patch({ max_udp_sessions: Number(e.target.value) })} /></Field><Field label="UDP 空闲超时（秒）"><Input aria-label="UDP 空闲超时（秒）" type="number" min={2} max={600} value={config.udp_idle_seconds} onChange={(e) => patch({ udp_idle_seconds: Number(e.target.value) })} /></Field></div>}
        <p className="text-xs text-muted-foreground">域名目标需要带 DNS 的直连出口；私网目标须先在 VPS 本机配置对应授权，再启用转发。</p>
      </div></details>
      <Switch checked={enabled} onChange={setEnabled} label="启用转发" />
    </fieldset>}
    {preview.isError && !review && <p role="alert" className="mt-3 text-sm text-destructive">{preview.error.message}</p>}
  </Dialog>;
}
