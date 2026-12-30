import { udpStatusView } from "@/lib/udp-status";
import * as React from "react";
import { ArrowRight, Plus, SlidersHorizontal } from "lucide-react";
import { Link, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, get, post } from "@/lib/api";
import type { NetworkView, Node, Server } from "@/lib/types";
import { networkEndpoint, networkOperationID, networkRequestUncertain, type EgressProfile, type ForwardConfig, forwardEngineLabels, type ForwardEngine, type NetworkOperation, type NetworkReadiness, type PortForward } from "@/lib/network";
import { matchesRoute, RouteCard, RouteEditor, RuleHeading, RuleSearch, type AccessRoute } from "@/components/access-routes";
import { ServerEgress } from "@/components/server-egress";
import { EgressEditor } from "@/components/egress-editor";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Dialog, Empty, Field, Input, Select, Spinner, Switch, Textarea } from "@/components/ui";
import { NetworkAddressSelect } from "@/components/network-address";
import { NetworkChecks, NetworkOperationReceipt, NetworkOperations, ReviewRow } from "@/components/network-operations";
import { NetworkImpactPreview } from "@/components/network-impact";
import { cn, fmtBytes } from "@/lib/utils";
import { trafficIO } from "@/lib/traffic-billing";
import { useToast } from "@/components/toast";
import { ForwardReachability } from "@/components/reachability";
import { ForwardLimitsFields, ForwardLimitsReview, ForwardLimitTags, ForwardQuotaBlocked } from "@/components/forward-limits";
import { forwardLimitsDraft, forwardLimitsError, forwardLimitsPayload, type ForwardLimits } from "@/lib/forward-limits";
import { ForwardFailoverFields, ForwardFailoverLine } from "@/components/forward-failover";
import { failoverDraft, failoverDraftProblem, failoverRequest } from "@/lib/failover";

type Draft = { initial: PortForward | null; deleting?: boolean };
type ForwardWrite = { expected_revision: number; operation_id: string; expected_impact?: string; name?: string; enabled?: boolean; config?: ForwardConfig; engine?: ForwardEngine; limits?: ForwardLimits; failover?: { backup_host?: string; backup_port?: number } };
const filters = { all: "全部", enabled: "已启用", disabled: "已停用" };

function ForwardPath({ config }: { config: ForwardConfig }) {
  return <div className="flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-sm font-medium wrap-anywhere">
    <span className="text-primary">{networkEndpoint(config.listen_address || "", config.listen_port)}</span>
    <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
    <span>{networkEndpoint(config.target_host, config.target_port)}</span>
  </div>;
}

function ForwardCard({ forward: f, profile, activeUDP, error, onEdit, onDelete }: {
  forward: PortForward; profile?: EgressProfile; activeUDP?: number; error?: string;
  onEdit: () => void; onDelete: () => void;
}) {
  const c = f.config;
  const sources = c.source_cidrs ?? [];
  const blocked = c.source_mode === "cidr" && !sources.length;
  const reserved = f.reserved_ports?.length > 1;
  const overLimit = c.max_udp_sessions > 1024;
  const quotaBlocked = f.blocked === "quota" && !f.retired;
  const tag = "rounded-lg bg-muted px-2 py-1";
  return <article className="min-w-0 rounded-xl border bg-card p-3 sm:p-4">
    <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
      <div className="min-w-0 flex-1 space-y-2.5">
        <RuleHeading name={f.name} protocol={c.network}
          tone={f.retired ? "warning" : quotaBlocked ? "destructive" : f.enabled ? "success" : "secondary"}
          status={f.retired ? "清理中" : quotaBlocked ? "配额用尽 · 已阻断" : f.enabled ? "已启用" : "已停用"} />
        <ForwardPath config={c} />
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          <span className={cn(tag, blocked && "bg-destructive/10 text-destructive")}
            title={c.source_mode === "cidr" ? sources.join("\n") || "白名单为空，所有来源均被阻断" : undefined}>
            {c.source_mode === "all" ? "任意来源" : blocked ? "已阻断" : `白名单 ${sources.length} 段`}
          </span>
          <span className={cn(tag, "wrap-anywhere")}>
            {c.egress_profile_id ? `${profile?.name || `出口 #${c.egress_profile_id}`} · v${c.egress_revision}` : "默认路由"}
          </span>
          {c.network !== "udp" && <span className={tag}>TCP ≤{c.max_tcp_connections}</span>}
          {c.network !== "tcp" && <span className={tag} title={`空闲 ${c.udp_idle_seconds} 秒后回收`}>
            {activeUDP === undefined ? `UDP ≤${c.max_udp_sessions}` : `UDP 活跃 ${activeUDP}/${c.max_udp_sessions}`}
          </span>}
          <span className={tag} title={f.engine_reason || undefined}>
            {f.effective_engine === "nftables" ? "内核转发" : "sing-box"}{f.engine === "auto" ? " · 自动" : ""}
          </span>
          <ForwardLimitTags limits={f.limits} quota={f.quota} blocked={f.blocked} className={tag} />
          <span className="px-1 text-2xs">#{f.id} · v{f.revision}</span>
        </div>
        {/* A quota-blocked forward is no longer probed by the agent: its last
            result would go stale under a badge that already says why. */}
        <ForwardReachability serverID={f.server_id} forwardID={f.id} enabled={f.enabled && !f.retired && !quotaBlocked} />
        {!f.retired && !f.route_id && <ForwardFailoverLine forwardID={f.id} name={f.name} failover={f.failover} />}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2 md:flex-col md:items-end">
        <div className="min-w-0 flex-1 space-y-0.5 text-xs text-muted-foreground md:flex-none md:text-right">
          <p>近30天 <strong className="ml-1 font-mono text-base font-semibold text-foreground">{fmtBytes(trafficIO(f.rx_30_days, f.tx_30_days).total)}</strong></p>
          <div className="flex flex-wrap gap-x-3 gap-y-0.5 md:justify-end">
            <span>↓ 入站 <span className="font-mono">{fmtBytes(f.rx_30_days)}</span></span>
            <span>↑ 出站 <span className="font-mono">{fmtBytes(f.tx_30_days)}</span></span>
          </div>
        </div>
        {f.route_id ? (
          <Link className="ml-auto text-xs font-medium text-primary hover:underline" to={`/servers/${f.server_id}?tab=routes&route_view=forward`}>前往组网</Link>
        ) : !f.retired && (
          <div className="ml-auto flex gap-1.5 max-sm:[&>button]:px-2.5">
            <Button size="sm" variant="outline" onClick={onEdit}>编辑</Button>
            <Button size="sm" variant="outline" onClick={onDelete}>删除</Button>
          </div>
        )}
      </div>
    </div>
    {(reserved || overLimit || error || quotaBlocked) && <div role="alert" className="mt-3 space-y-1 rounded-lg bg-amber-500/10 px-3 py-2 text-xs leading-relaxed wrap-anywhere">
      {reserved && <p className="text-amber-700 dark:text-amber-300">旧端口等待清理，仍保留 {f.reserved_ports.join("、")}</p>}
      {quotaBlocked && <ForwardQuotaBlocked quota={f.quota} />}
      {overLimit && <p className="text-destructive">请将 UDP 会话上限调至 1024 以内再预览。仍可停用或删除。</p>}
      {error && <p className="text-destructive">最近诊断显示 {error}</p>}
    </div>}
  </article>;
}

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
  const [egressOpen, setEgressOpen] = React.useState(false);
  const [search, setSearch] = React.useState("");
  const [filter, setFilter] = React.useState<keyof typeof filters>("all");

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
  const totalCount = visibleForwards.length + rawChains.length;
  const showFilters = totalCount > 5;
  const keyword = showFilters ? search.trim().toLowerCase() : "";
  const status = showFilters ? filter : "all";
  const filteredForwards = visibleForwards.filter(f => {
    if (status === "enabled" && (f.retired || !f.enabled)) return false;
    if (status === "disabled" && (f.retired || f.enabled)) return false;
    const c = f.config;
    return !keyword || [f.name, networkEndpoint(c.listen_address || "", c.listen_port), networkEndpoint(c.target_host, c.target_port)]
      .join(" ").toLowerCase().includes(keyword);
  });
  const filteredChains = rawChains.filter(r => {
    if (status === "enabled" && r.stage !== "applied") return false;
    if (status === "disabled" && r.stage !== "retired" && r.stage !== "blocked") return false;
    return matchesRoute(r, keyword, serverName);
  });
  const profileById = new Map(profiles.data?.map(p => [p.id, p]));
  const healthyUDP = udpView.fresh && udp?.state === "healthy";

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

  return <div className={cn("space-y-4 [&_h2]:wrap-anywhere", stretch && "lg:flex lg:flex-col lg:gap-4 lg:space-y-0")}>
    <Card className={stretch ? "lg:flex-1" : undefined}>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
        <div>
          <CardTitle className="flex flex-wrap items-center gap-2">
            端口转发
            {forwards.isSuccess && routes.isSuccess && <Badge variant="secondary" title="包含清理中和已停止的规则">{totalCount} 条规则</Badge>}
          </CardTitle>
          <p className="mt-1 text-sm text-muted-foreground">单机直转或多跳转发，无需部署代理节点。</p>
        </div>
        <div className="grid w-full grid-cols-2 items-center gap-1.5 max-sm:[&>button]:px-2 sm:flex sm:w-auto sm:flex-wrap">
          <Button size="sm" variant="ghost" onClick={() => setHelp(true)}>使用说明</Button>
          <Button size="sm" variant="outline" onClick={() => setEgressOpen(true)}>
            <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" />出口库
          </Button>
          <Button size="sm" variant="outline" onClick={() => setChainOpen(true)}>添加多跳转发链</Button>
          <Button size="sm" onClick={() => setDraft({ initial: null })}>
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />添加单机转发
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {egressOpen && <Dialog open size="lg" title={`代理 / 网卡出口库 · ${server.name}`} onClose={() => setEgressOpen(false)}>
          <ServerEgress server={server} hideManaged showOperations={false}
            title="已保存的代理 / 网卡出口"
            description="保存出口后，在转发规则中选择使用。域名目标需选择带 DNS 的直连出口。" />
        </Dialog>}
        {help && (
          <Dialog open size="md" title="端口转发使用说明" onClose={() => setHelp(false)}>
            <div className="space-y-4 text-sm">
              <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3.5">
                <h4 className="font-semibold text-foreground">1. 两种转发模式怎么选</h4>
                <ul className="list-disc space-y-1 pl-5 text-xs leading-relaxed text-muted-foreground">
                  <li><strong className="text-foreground">单机转发</strong>：在本机开放一个监听端口，直接将流量转发到任意目标 IP:端口（支持按来源白名单、连接数限流及指定出口规则）。</li>
                  <li><strong className="text-foreground">多跳转发链</strong>：自动串联 2～3 台受管服务器（入口 → 可选中转 → 目标 IP:端口），不绑定代理节点、不生成订阅。</li>
                  <li>流量按最近 30 个 UTC 日期统计，汇总为入站与出站之和。转发独立计量，不重复计入分享。</li>
                  <li>如需为海外代理节点自动生成可导入的客户端订阅，请优先使用「<strong className="text-foreground">组网</strong>」。</li>
                </ul>
              </div>

              <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3.5">
                <h4 className="font-semibold text-foreground">2. 协议与出口限制</h4>
                <ul className="list-disc space-y-1 pl-5 text-xs leading-relaxed text-muted-foreground">
                  <li>支持 <strong className="text-foreground">TCP / UDP / TCP + UDP</strong>；可选宿主机路由、直连网卡、SOCKS5、SSH、WireGuard 或 SS-2022 出站规则。</li>
                  <li><strong className="text-foreground">UDP 要求</strong>：sing-box 引擎需支持会话回收的新版 agent 与官方 sing-box 1.14.1+，内核转发引擎由 conntrack 超时回收；SSH 仅支持 TCP，SOCKS5 出口需开启 UDP 转发。</li>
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

        {showFilters && (
          <RuleSearch label="搜索名称、端口或目标" value={search} onChange={setSearch}>
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              {(Object.keys(filters) as (keyof typeof filters)[]).map(id => (
                <button key={id} type="button" aria-pressed={filter === id} onClick={() => setFilter(id)}
                  className={cn("rounded-lg px-2.5 py-1 font-medium transition-colors", filter === id
                    ? "bg-primary text-primary-foreground" : "bg-card text-muted-foreground hover:text-foreground")}>
                  {filters[id]}
                </button>
              ))}
            </div>
          </RuleSearch>
        )}
        {routes.isError && <p role="alert" className="text-sm text-destructive">多跳转发链加载失败，{routes.error.message}</p>}
        {forwards.isError && <p role="alert" className="text-sm text-destructive">单机转发加载失败，{forwards.error.message}</p>}
        {(routes.isPending || forwards.isPending) && <Spinner />}
        {forwards.isSuccess && routes.isSuccess && !totalCount && (
          <Empty compact title="暂无端口转发" description="添加单机转发直达目标，或添加多跳转发链选择中转服务器。" />
        )}
        {showFilters && !filteredForwards.length && !filteredChains.length && (
          <p role="status" className="py-3 text-center text-sm text-muted-foreground">没有匹配的转发规则</p>
        )}
        {filteredChains.length > 0 && (
          <div className="space-y-2.5">
            <p className="text-xs font-medium text-muted-foreground">多跳转发链（{filteredChains.length}）</p>
            {filteredChains.map(r => (
              <RouteCard key={r.id} route={r} serverName={serverName} onEdit={() => setEditChain(r)} onStop={() => setStopChain(r)}
                onRetry={() => retryChain.mutate(r)} retryPending={retryChain.isPending} />
            ))}
          </div>
        )}
        {filteredForwards.length > 0 && (
          <div className="space-y-2.5">
            {filteredChains.length > 0 && <p className="text-xs font-medium text-muted-foreground">单机端口转发（{filteredForwards.length}）</p>}
            {filteredForwards.map(f => (
              <ForwardCard key={f.id} forward={f} profile={profileById.get(f.config.egress_profile_id ?? 0)}
                activeUDP={healthyUDP && f.enabled && !f.retired && f.effective_engine !== "nftables" ? udp.active?.[f.id] ?? 0 : undefined}
                error={server.diagnostics?.network_forward_errors?.[f.id]}
                onEdit={() => setDraft({ initial: f })} onDelete={() => setDraft({ initial: f, deleting: true })} />
            ))}
          </div>
        )}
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

// 预览确认页里的引擎一行。原因只在系统替用户做了选择、或引擎发生变化时才显示。
function ForwardEngineReview({ choice }: { choice: NonNullable<NetworkReadiness["engine"]> }) {
  const explain = choice.requested === "auto" || !!choice.previous;
  return <ReviewRow label="引擎">
    {forwardEngineLabels[choice.effective]}
    {choice.previous && <span className="ml-2 text-xs text-muted-foreground">原为 {forwardEngineLabels[choice.previous]}</span>}
    {explain && choice.reason && <p className="text-xs text-muted-foreground">{choice.reason}</p>}
    {choice.unavailable && <p role="alert" className="text-destructive">无法使用该引擎：{choice.unavailable}</p>}
    {choice.previous && <p className="text-amber-700 dark:text-amber-300">切换引擎后，这条转发上已有的连接会断开，需要客户端重连。</p>}
    {!!choice.differences?.length && <details className="text-xs text-muted-foreground">
      <summary className="cursor-pointer">内核转发和 sing-box 有什么不同</summary>
      <ul className="mt-1 list-disc space-y-1 pl-4">{choice.differences.map(d => <li key={d}>{d}</li>)}</ul>
    </details>}
  </ReviewRow>;
}

function ForwardEditor({ serverID, draft: { initial, deleting }, inventory, profiles, onClose, onSaved }: { serverID: number; draft: Draft; inventory?: NetworkView; profiles: EgressProfile[]; onClose: () => void; onSaved: (op: NetworkOperation) => void }) {
  const toast = useToast();
  const qc = useQueryClient();
  const [creatingDirect, setCreatingDirect] = React.useState(false);
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers") });
  const nodes = useQuery({ queryKey: ["route-landing-nodes"], queryFn: () => get<Node[]>("/api/v1/nodes") });
  const [name, setName] = React.useState(initial?.name ?? "");
  const [enabled, setEnabled] = React.useState(initial?.enabled ?? true);
  const [config, setConfig] = React.useState<ForwardConfig>(initial?.config ?? {
    listen_mode: "all", listen_port: 0, network: "tcp", target_host: "", target_port: 443,
    source_mode: "cidr", source_cidrs: [], max_tcp_connections: 128, max_udp_sessions: 0, udp_idle_seconds: 0,
  });
  const [cidrs, setCIDRs] = React.useState((config.source_cidrs ?? []).join("\n"));
  const [engine, setEngine] = React.useState<ForwardEngine>(initial?.engine ?? "auto");
  const [limits, setLimits] = React.useState(() => forwardLimitsDraft(initial?.limits));
  const [backup, setBackup] = React.useState(() => failoverDraft(initial?.failover));
  const [review, setReview] = React.useState<{ request: ForwardWrite; result: NetworkReadiness } | null>(null);
  const action = deleting ? "delete" : initial ? "update" : "create";
  const path = initial ? `/api/v1/forwards/${initial.id}` : `/api/v1/servers/${serverID}/forwards`;
  const patch = (value: Partial<ForwardConfig>) => setConfig(previous => ({ ...previous, ...value }));
  const target = config.target_host.trim();
  const profile = profiles.find(p => p.id === config.egress_profile_id);
  const domainTarget = !target.includes(":") && /\p{L}/u.test(target);
  const sourceCIDRs = config.source_mode === "all" ? [] : cidrs.split(/[\s,]+/).filter(Boolean);
  const missingSources = config.source_mode === "cidr" && sourceCIDRs.length === 0;
  const autoPort = !initial && config.listen_port === 0;
  const preview = useMutation({ mutationFn: async () => {
    const body = {
      expected_revision: initial?.revision ?? 0,
      ...(deleting ? {} : { name: name.trim(), enabled, engine, limits: forwardLimitsPayload(limits), failover: failoverRequest(backup, initial?.failover), config: { ...config, target_host: target, source_cidrs: sourceCIDRs } }),
    };
    const result = await post<NetworkReadiness>(`${path}/preview`, { ...body, action });
    const request: ForwardWrite = { ...body, operation_id: networkOperationID(), expected_impact: result.impact?.token };
    if (request.config) {
      request.config = { ...request.config, listen_port: result.resolved_listen_port || config.listen_port };
    }
    return { request, result };
  }, onSuccess: setReview, onError: (e) => toast.fromError(e, "无法预览转发变更") });
  const save = useMutation({ mutationFn: () => api<NetworkOperation>(path, { method: deleting ? "DELETE" : initial ? "PUT" : "POST", json: review!.request }), onSuccess: onSaved, onError: (e) => toast.fromError(e) });
  const busy = preview.isPending || save.isPending;
  const validPort = (n: number) => Number.isInteger(n) && n >= 1 && n <= 65535;
  const valid = deleting || (name.trim() !== "" && target !== "" && !missingSources && !forwardLimitsError(limits)
    && (autoPort || validPort(config.listen_port)) && validPort(config.target_port)
    && (config.listen_mode !== "address" || !!config.listen_address)
    && !failoverDraftProblem(backup, target, config.target_port));
  const portMissing = review?.request.config && !validPort(review.request.config.listen_port);

  if (creatingDirect) {
    return <EgressEditor serverID={serverID} initial={null} inventory={inventory} defaultKind="direct"
      onClose={() => setCreatingDirect(false)}
      onSaved={async op => {
        const queryKey = ["egress-profiles", serverID];
        await qc.invalidateQueries({ queryKey });
        void qc.invalidateQueries({ queryKey: ["network-operations", serverID] });
        const created = qc.getQueryData<EgressProfile[]>(queryKey)?.find(p => p.id === op.resource_id);
        if (created?.kind === "direct" && created.enabled) {
          patch({ egress_profile_id: created.id, egress_revision: op.resource_revision });
          toast.success(`已保存并选用直连出口「${created.name}」`);
        } else {
          toast.success("已保存到出口库，请选择启用的直连出口");
        }
        setCreatingDirect(false);
      }} />;
  }
  return <Dialog
    open
    size="md"
    title={deleting ? `删除转发 · ${name}` : initial ? `编辑转发 · ${name}` : "添加单机端口转发"}
    onClose={() => { if (!busy) onClose(); }}
    footer={<>
      <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
      {review ? <>
        <Button variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); save.reset(); }}>返回编辑</Button>
        <Button variant={deleting ? "destructive" : "default"} disabled={!review.result.ready || !review.result.impact || portMissing}
          loading={save.isPending} onClick={() => save.mutate()}>
          {save.isError ? "重试同一请求" : deleting ? "提交删除" : "提交转发变更"}
        </Button>
      </> : <Button disabled={!valid} loading={preview.isPending} onClick={() => preview.mutate()}>预览变更</Button>}
    </>}
  >
    {review ? <div className="space-y-4 text-sm">
      {review.request.config && <div className="rounded-xl border px-3 py-2">
        <p className="pb-1 font-medium wrap-anywhere">{review.request.name}{!review.request.enabled && <span className="ml-2 text-xs font-normal text-muted-foreground">停用</span>}</p>
        {portMissing ? (
          <p role="alert" className="text-destructive">未获得有效监听端口，请返回编辑后重新预览或手动指定端口。</p>
        ) : <dl className="divide-y">
          <ReviewRow label="路径"><ForwardPath config={review.request.config} />{autoPort && <p className="text-xs text-muted-foreground">监听端口由系统自动分配</p>}</ReviewRow>
          {review.request.failover?.backup_host && <ReviewRow label="备用目标"><span className="font-mono">{networkEndpoint(review.request.failover.backup_host, review.request.failover.backup_port ?? 0)}</span><p className="text-xs text-muted-foreground">主目标不通时自动切换</p></ReviewRow>}
          {review.request.failover && !review.request.failover.backup_host && <ReviewRow label="备用目标">移除，转发回到主目标</ReviewRow>}
          {review.result.engine && <ForwardEngineReview choice={review.result.engine} />}
          {review.result.limits && <ForwardLimitsReview preview={review.result.limits} />}
        </dl>}
      </div>}
      <NetworkChecks view={review.result} />{review.result.impact && <NetworkImpactPreview impact={review.result.impact} />}
      {initial && initial.config.listen_port !== review.request.config?.listen_port && <p className="text-xs text-muted-foreground">原端口 {initial.config.listen_port} 要等清理完成后才释放。</p>}
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}。{networkRequestUncertain(save.error) ? "请重试同一请求确认结果。" : "请返回编辑并重新预览。"}</p>}
    </div> : deleting ? <p className="text-sm">将停用并删除此转发。关闭监听和结算流量后才释放端口；同一代理进程中的连接可能中断。</p> : <fieldset disabled={busy} className="min-w-0 space-y-4">
      <Field label="转发名称"><Input aria-label="转发名称" value={name} maxLength={128} placeholder="例如 转发到美国落地或 SSH" onChange={(e) => setName(e.target.value)} /></Field>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="监听端口">
          <Input aria-label="监听端口" type="number" min={initial ? 1 : 0} max={65535}
            placeholder={initial ? "1–65535" : "留空自动分配"} value={config.listen_port || ""}
            onChange={e => patch({ listen_port: Number(e.target.value) })} />
        </Field>
        <Field label="连接类型">
          <Select aria-label="传输类型" value={config.network} onChange={e => {
            const network = e.target.value as ForwardConfig["network"];
            patch({
              network,
              max_tcp_connections: network === "udp" ? 0 : config.max_tcp_connections || 128,
              max_udp_sessions: network === "tcp" ? 0 : config.max_udp_sessions || 128,
              udp_idle_seconds: network === "tcp" ? 0 : config.udp_idle_seconds || 30,
            });
          }}>
            <option value="tcp">TCP</option><option value="udp">UDP</option><option value="both">TCP + UDP</option>
          </Select>
        </Field>
      </div>
      {!initial && (
        <Field label="快速填入目标（可选）" hint="也可在下方手动填写地址和端口。">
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
            <option value="">选择已有服务器或节点</option>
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
      <ForwardFailoverFields draft={backup} onChange={setBackup} primaryHost={target} primaryPort={config.target_port} active={initial?.failover?.active} />
      <Field label="业务出口" hint="选择出口后固定使用当前版本，可在高级设置中更改。">
        <Select aria-label="业务出口" value={config.egress_profile_id ?? ""} onChange={e => {
          const p = profiles.find(p => p.id === Number(e.target.value));
          patch({ egress_profile_id: p?.id, egress_revision: p?.current_revision });
        }}>
          <option value="">默认路由</option>
          {!!config.egress_profile_id && !profile && <option value={config.egress_profile_id}>出口 #{config.egress_profile_id}</option>}
          {profiles.map(p => (
            <option key={p.id} value={p.id} disabled={!p.enabled && p.id !== config.egress_profile_id}>
              {p.name}（{p.kind === "direct" ? "直连" : p.kind === "node" ? "节点落地" : p.kind}）{!p.enabled ? "（已停用）" : ""}
            </option>
          ))}
        </Select>
      </Field>
      {domainTarget && profile?.kind !== "direct" && (
        <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-amber-500/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-300">
          域名目标需选择带 DNS 的直连出口
          <Button type="button" size="sm" variant="outline" onClick={() => setCreatingDirect(true)}>新建直连出口</Button>
        </div>
      )}
      <Field label="谁能连接这个端口？"><Select aria-label="允许的来源" value={config.source_mode} onChange={(e) => patch({ source_mode: e.target.value as "cidr" | "all" })}><option value="cidr">仅指定 IP 地址</option><option value="all">任何人</option></Select></Field>
      {config.source_mode === "cidr" ? (
        <Field label="允许访问的地址段" hint="每行一个 CIDR，单个 IPv4 地址末尾加 /32。">
          <Textarea aria-label="来源 CIDR" rows={3} value={cidrs} onChange={e => setCIDRs(e.target.value)}
            aria-invalid={missingSources} aria-describedby={missingSources ? "forward-source-warning" : undefined} />
          {missingSources && <p id="forward-source-warning" role="alert" className="mt-1.5 text-xs text-amber-700 dark:text-amber-300">
            白名单为空会阻断所有连接。请填写至少一个地址段，或选择「任何人」。
          </p>}
        </Field>
      ) : <p className="text-sm text-amber-700 dark:text-amber-300">任何人都能连接这台 VPS 的这个端口。</p>}
      <details className="rounded-lg border p-3"><summary className="cursor-pointer text-sm font-medium">高级设置（监听地址、出口版本与连接数）</summary><div className="mt-4 space-y-4">
        <Field label="监听范围"><Select aria-label="监听范围" value={config.listen_mode} onChange={(e) => patch({ listen_mode: e.target.value as "all" | "address", listen_address: undefined, listen_interface_id: undefined })}><option value="all">全部本机地址</option><option value="address">指定网卡地址</option></Select></Field>
        {config.listen_mode === "address" && <Field label="监听地址"><NetworkAddressSelect optional={false} label="监听地址" inventory={inventory} value={config.listen_address ? { interface_id: config.listen_interface_id!, address: config.listen_address } : undefined} onChange={(v) => patch({ listen_address: v?.address, listen_interface_id: v?.interface_id })} /></Field>}
        {!!config.egress_profile_id && <Field label="固定出口版本"><Input aria-label="固定出口版本" type="number" min={1} max={profile?.current_revision} value={config.egress_revision ?? 1} onChange={(e) => patch({ egress_revision: Number(e.target.value) })} /></Field>}
        {config.network !== "udp" && <Field label="最大 TCP 连接数"><Input aria-label="最大 TCP 连接数" type="number" min={1} max={4096} value={config.max_tcp_connections} onChange={(e) => patch({ max_tcp_connections: Number(e.target.value) })} /></Field>}
        {config.network !== "tcp" && <div className="grid gap-3 sm:grid-cols-2"><Field label="最大 UDP 会话数"><Input aria-label="最大 UDP 会话数" type="number" min={1} max={1024} value={config.max_udp_sessions} onChange={(e) => patch({ max_udp_sessions: Number(e.target.value) })} /></Field><Field label="UDP 空闲超时（秒）"><Input aria-label="UDP 空闲超时（秒）" type="number" min={2} max={600} value={config.udp_idle_seconds} onChange={(e) => patch({ udp_idle_seconds: Number(e.target.value) })} /></Field></div>}
        <Field label="转发引擎" hint={engine === "auto"
          ? "仅当目标是公网 IPv4 地址、监听全部地址、出口为默认路由或同一网卡的直连出口，且本机防火墙允许时使用内核转发；其余情况使用 sing-box。预览会说明实际选择及原因。"
          : engine === "nftables" ? "由内核直接转发，不经过 sing-box。无法承载时预览会拒绝并说明原因，不会改用其他引擎。" : "由 sing-box 进程转发，支持全部目标与出口类型。"}>
          <Select aria-label="转发引擎" value={engine} onChange={(e) => setEngine(e.target.value as ForwardEngine)}>
            <option value="auto">自动（推荐）</option><option value="singbox">sing-box</option><option value="nftables">nftables 内核转发</option>
          </Select>
        </Field>
        {initial && initial.effective_engine === "singbox" && initial.engine === "singbox" && engine === "singbox" && <p className="text-xs text-muted-foreground">此转发固定使用 sing-box。可改为“自动”并预览，查看是否适合内核转发；不会自动迁移。</p>}
        <p className="text-xs text-muted-foreground">私网目标须先在 VPS 本机配置对应授权，再启用转发。</p>
      </div></details>
      <ForwardLimitsFields draft={limits} onChange={setLimits} />
      <Switch checked={enabled} onChange={setEnabled} label="启用转发" />
    </fieldset>}
    {preview.isError && !review && <p role="alert" className="mt-3 text-sm text-destructive">{preview.error.message}</p>}
  </Dialog>;
}
