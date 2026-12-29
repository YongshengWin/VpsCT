import { nodeSelectFilters } from "@/lib/node-select-filters";
import * as React from "react";
import { ArrowRight, ChevronDown, Plus, Search } from "lucide-react";
import { Link, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, get, post, put } from "@/lib/api";
import type { Node, Server } from "@/lib/types";
import { networkEndpoint, networkOperationID, networkRequestUncertain, type EgressProfile, type NetworkReadiness } from "@/lib/network";
import { Badge, Button, Card, CardHeader, CardTitle, CardContent, Dialog, Field, Input, Select, Tabs, Textarea } from "@/components/ui";
import { NetworkChecks } from "@/components/network-operations";
import { NetworkImpactPreview } from "@/components/network-impact";
import { useToast } from "@/components/toast";
import { cn, copyText } from "@/lib/utils";
import { RouteReachability } from "@/components/reachability";

export type AccessRouteRequest = {
  operation_id: string; name: string; entry_server_id: number; ix_server_id: number; landing_node_id: number;
  landing_protocol?: string; landing_source_host?: string;
  entry_port: number; ix_port: number; advertise_host: string; ix_host: string; landing_host: string; landing_port: number;
  network: "tcp" | "both"; entry_egress_id: number; entry_egress_revision: number; ix_egress_id: number; ix_egress_revision: number;
  source_mode: "all" | "cidr"; source_cidrs: string[]; expected_impact?: string; expected_revision?: number;
};
export type AccessRoute = { landing_node_name?: string; landing_server_name?: string; id: string; name: string; request: AccessRouteRequest; entry_forward_id: number; ix_forward_id: number; subscription_id: number | null; stage: string; message: string; revision: number; entry_status: string; ix_status: string };
type Preview = { ready: boolean; token: string; candidate: AccessRouteRequest; entry: NetworkReadiness; ix: NetworkReadiness; waiting_authorization: boolean };
export const ACCESS_ROUTE_STAGES: Record<string, string> = { pending_landing: "等待落地条件", pending_ix: "配置中转到落地", pending_entry: "配置入口转发", applied: "配置已应用", blocked: "线路暂停", stopping_entry: "清理入口", stopping_ix: "清理中转", retired: "已停止并清理" };
export const ACCESS_ROUTE_STATUSES: Record<string, string> = { offline: "离线", applied: "已应用", waiting: "等待回执", publishing: "等待发布", publish_failed: "发布失败", apply_failed: "应用失败" };
const initial = (server: Server, rawMode: boolean): AccessRouteRequest => ({
  operation_id: networkOperationID(),
  name: "",
  entry_server_id: server.id,
  ix_server_id: 0,
  landing_node_id: 0,
  entry_port: 0,
  ix_port: 0,
  advertise_host: "",
  ix_host: "",
  landing_host: "",
  landing_port: rawMode ? 443 : 0,
  network: "tcp",
  entry_egress_id: 0,
  entry_egress_revision: 0,
  ix_egress_id: 0,
  ix_egress_revision: 0,
  source_mode: "all",
  source_cidrs: [],
});

type RuleTone = "success" | "secondary" | "warning" | "destructive";
const dotColors = {
  success: "bg-emerald-500", secondary: "bg-muted-foreground/50", warning: "bg-amber-500", destructive: "bg-rose-500",
};

export function RuleHeading({ name, protocol, hops, tone, status }: {
  name: string; protocol: "tcp" | "udp" | "both"; hops?: number; tone: RuleTone; status: string;
}) {
  return <div className="flex min-w-0 flex-wrap items-center gap-1.5 max-sm:[&>span]:px-2">
    <h3 className="mr-1 flex min-w-0 items-center gap-2 font-medium">
      <span aria-hidden="true" className={cn("h-2 w-2 shrink-0 rounded-full", dotColors[tone])} />
      <span className="wrap-anywhere">{name}</span>
    </h3>
    {hops && <Badge variant="secondary">{hops}跳</Badge>}
    <Badge variant="outline">{protocol === "both" ? "TCP+UDP" : protocol.toUpperCase()}</Badge>
    <Badge variant={tone}>{status}</Badge>
  </div>;
}

export function RuleSearch({ label, value, onChange, children }: {
  label: string; value: string; onChange: (value: string) => void; children?: React.ReactNode;
}) {
  return <div className={cn("flex min-w-0 flex-wrap items-center justify-between gap-2", children && "rounded-xl border bg-muted/25 px-3 py-2")}>
    {children}
    <div className="relative w-full sm:w-64">
      <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
      <Input type="search" className="h-8 pl-8 placeholder:text-xs sm:h-8 sm:text-xs" aria-label={label} placeholder={label} value={value} onChange={e => onChange(e.target.value)} />
    </div>
  </div>;
}

export function matchesRoute(r: AccessRoute, keyword: string, serverName: (id: number) => string) {
  if (!keyword) return true;
  const q = r.request;
  return [
    r.name, serverName(q.entry_server_id), networkEndpoint(q.advertise_host, q.entry_port),
    q.ix_server_id ? serverName(q.ix_server_id) : "", q.ix_server_id ? networkEndpoint(q.ix_host, q.ix_port) : "",
    r.landing_server_name, r.landing_node_name, networkEndpoint(q.landing_host, q.landing_port),
  ].join(" ").toLowerCase().includes(keyword);
}

export function RouteCard({ route: r, serverName, onEdit, onStop, onRetry, retryPending, children }: {
  route: AccessRoute; serverName: (id: number) => string;
  onEdit: () => void; onStop: () => void; onRetry: () => void; retryPending: boolean; children?: React.ReactNode;
}) {
  const q = r.request;
  const relay = q.ix_server_id > 0;
  const raw = q.landing_node_id === 0;
  const retired = r.stage === "retired";
  const stopping = r.stage.startsWith("stopping_");
  const failed = r.stage === "blocked" || [r.entry_status, r.ix_status].some(s => s?.endsWith("_failed"));
  const tone = retired ? "secondary" : failed ? "destructive" : r.stage === "applied" ? "success" : "warning";
  const message = r.message?.replaceAll("国内入口", "入口").replaceAll("国内", "入口").replaceAll("IX", "中转").replaceAll("专线", "线路");
  const segment = (label: string, serverId: number, forwardId: number, status: string) => (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span>{label}回执 {ACCESS_ROUTE_STATUSES[status] ?? "等待"}</span>
      {forwardId > 0 && <Link className="text-primary underline-offset-2 hover:underline" to={`/servers/${serverId}?tab=routes&route_view=ports`}>转发 #{forwardId}</Link>}
    </div>
  );
  return <article className="min-w-0 space-y-2.5 rounded-xl border bg-card p-3 sm:p-4">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <RuleHeading name={r.name} protocol={q.network} hops={relay ? 3 : 2} tone={tone} status={ACCESS_ROUTE_STAGES[r.stage] ?? r.stage} />
      {!retired && <div className="flex flex-wrap items-center gap-1.5 max-sm:[&>*]:px-2">
        {children}
        {!stopping && <>
          <Button size="sm" variant="outline" onClick={onEdit}>编辑</Button>
          <Button size="sm" variant="outline" onClick={onStop}>停止</Button>
        </>}
        {r.stage !== "applied" && <Button size="sm" variant="link" disabled={retryPending} onClick={onRetry}>重试</Button>}
      </div>}
    </div>
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-sm font-medium wrap-anywhere">
      <span>{serverName(q.entry_server_id)} <span className="font-mono text-primary">:{q.entry_port}</span></span>
      {relay && <>
        <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span>{serverName(q.ix_server_id)} <span className="font-mono text-primary">:{q.ix_port}</span></span>
      </>}
      <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      {raw ? <span className="font-mono">{networkEndpoint(q.landing_host, q.landing_port)}</span>
        : <span>{r.landing_server_name || "落地服务器"}（{r.landing_node_name || `节点 #${q.landing_node_id}`}）</span>}
    </div>
    {!retired && <RouteReachability serverID={q.entry_server_id} routeID={r.id} />}
    <details className="group text-xs text-muted-foreground">
      <summary className="flex cursor-pointer items-center justify-between gap-2">
        <span className={cn("truncate group-open:wrap-anywhere group-open:whitespace-normal", failed && "text-destructive")}>{message || "等待服务器回执"}</span>
        <span className="inline-flex shrink-0 items-center gap-1 font-medium text-foreground">
          分段详情<ChevronDown aria-hidden="true" className="h-3.5 w-3.5 group-open:rotate-180" />
        </span>
      </summary>
      <div className="mt-2 space-y-2 border-t pt-2 leading-relaxed wrap-anywhere">
        {segment("入口", q.entry_server_id, r.entry_forward_id, r.entry_status)}
        {relay && segment("中转", q.ix_server_id, r.ix_forward_id, r.ix_status)}
        <p>客户端接入 <span className="font-mono">{networkEndpoint(q.advertise_host, q.entry_port)}</span>{!raw && "，沿用落地节点的协议和认证参数"}。</p>
        <p>各段独立统计流量{!raw && "，不重复扣除分享配额"}。收到应用回执后，仍需从客户端验证连通性。</p>
        <p>转发到私网时，请由对应服务器的 root 为转发编号和固定目标地址、端口配置本机授权。agent 上报后会自动继续。</p>
      </div>
    </details>
  </article>;
}

export function AccessRoutes({ server }: { server: Server }) {
  const toast = useToast(), qc = useQueryClient(), navigate = useNavigate();
  const [open, setOpen] = React.useState(false), [editing, setEditing] = React.useState<AccessRoute | null>(null), [stop, setStop] = React.useState<AccessRoute | null>(null);
  const routes = useQuery({ queryKey: ["access-routes", server.id], queryFn: () => get<AccessRoute[]>(`/api/v1/servers/${server.id}/access-routes`), refetchInterval: 5000 });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers") });
  const name = (id: number) => servers.data?.find(s => s.id === id)?.name ?? `服务器 #${id}`;
  const nodeRoutes = React.useMemo(() => (routes.data ?? []).filter(r => r.request.landing_node_id > 0), [routes.data]);
  const [search, setSearch] = React.useState("");
  const keyword = nodeRoutes.length > 5 ? search.trim().toLowerCase() : "";
  const filteredRoutes = nodeRoutes.filter(r => matchesRoute(r, keyword, name));
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["access-routes"] }); void qc.invalidateQueries({ queryKey: ["server-forwards"] }); void qc.invalidateQueries({ queryKey: ["subscriptions"] }); };
  const remove = useMutation({ mutationFn: (r: AccessRoute) => api(`/api/v1/access-routes/${r.id}`, { method: "DELETE", json: { expected_revision: r.revision } }), onSuccess: () => { setStop(null); refresh(); toast.success("正在停止组网，按顺序清理转发"); }, onError: e => toast.fromError(e) });
  const retry = useMutation({ mutationFn: (r: AccessRoute) => post(`/api/v1/access-routes/${r.id}/retry`, { expected_revision: r.revision }), onSuccess: refresh, onError: e => toast.fromError(e) });
  const copy = useMutation({ mutationFn: async (r: AccessRoute) => { const n = await get<{ uri: string }>(`/api/v1/access-routes/${r.id}/node`); if (!n.uri) throw new Error("单节点链接无法保留此线路的连接参数，请点「查看订阅」选择兼容格式"); if (!await copyText(n.uri)) throw new Error("复制失败，请允许浏览器访问剪贴板后重试"); }, onSuccess: () => toast.success("已复制组网接入节点"), onError: e => toast.fromError(e) });
  return <Card className="[&_h2]:wrap-anywhere">
    <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
      <div>
        <CardTitle>跨机接入组网</CardTitle>
        <p className="mt-1 text-sm text-muted-foreground">通过入口和可选中转接入落地节点，自动生成订阅。</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {nodeRoutes.length > 5 && <RuleSearch label="搜索名称、服务器、端口或节点" value={search} onChange={setSearch} />}
        <Button size="sm" onClick={() => setOpen(true)}><Plus className="h-3.5 w-3.5" aria-hidden="true" />创建组网</Button>
      </div>
    </CardHeader>
    <CardContent className="space-y-2.5">
      {keyword && !filteredRoutes.length && <p role="status" className="py-3 text-center text-sm text-muted-foreground">没有匹配的组网</p>}
      {routes.isError && <p role="alert" className="text-sm text-destructive">组网加载失败：{routes.error.message}</p>}
      {routes.isPending && <p className="text-sm text-muted-foreground">正在加载组网…</p>}
      {routes.isSuccess && nodeRoutes.length === 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-dashed bg-muted/20 p-4 text-sm">
          <p className="text-xs leading-relaxed text-muted-foreground">
            暂无组网。选择入口服务器和落地节点即可开始。
          </p>
          <Button size="sm" variant="outline" onClick={() => setOpen(true)}>立即创建组网</Button>
        </div>
      )}
      {filteredRoutes.map(r => (
        <RouteCard key={r.id} route={r} serverName={name} onEdit={() => setEditing(r)} onStop={() => setStop(r)}
          onRetry={() => retry.mutate(r)} retryPending={retry.isPending}>
          <Button size="sm" disabled={r.stage !== "applied" || copy.isPending} onClick={() => copy.mutate(r)}>复制节点</Button>
          {r.subscription_id && <Link className="inline-flex h-9 items-center rounded-full border bg-card px-3.5 text-xs font-semibold hover:bg-accent sm:h-8" to={`/subscriptions/${r.subscription_id}/edit`}>查看订阅</Link>}
        </RouteCard>
      ))}
    </CardContent>
    {open && <RouteEditor key={server.id} server={server} servers={servers.data ?? []} mode="node" onClose={() => setOpen(false)} onSaved={r => { setOpen(false); refresh(); if (r.request.entry_server_id !== server.id) navigate(`/servers/${r.request.entry_server_id}?tab=routes`); }} />}
    {editing && <RouteEditor key={`edit-${editing.id}-${editing.revision}`} server={server} servers={servers.data ?? []} mode="node" editing={editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); refresh(); }} />}
    {stop && <Dialog open title={`停止组网 · ${stop.name}`} onClose={() => { if (!remove.isPending) setStop(null); }} footer={<><Button variant="outline" disabled={remove.isPending} onClick={() => setStop(null)}>取消</Button><Button variant="destructive" loading={remove.isPending} onClick={() => remove.mutate(stop)}>停止并清理</Button></>}><p className="text-sm">关闭入口并结算用量；有额外中转时，再按顺序清理中转段。离线端会等待恢复，清理回执确认前端口继续保留。落地节点和其他线路继续保留；本线路订阅将不再输出接入节点。</p></Dialog>}
  </Card>;
}

// 统一的 2~3 跳线路编辑器：mode="node" 用于「组网」（必选落地节点、必出可用节点与订阅）；mode="raw" 用于「端口转发」中的多跳纯转发链（对标 ForwardX，不生成订阅）。
export function RouteEditor({
  server,
  servers,
  mode = "node",
  editing,
  onClose,
  onSaved,
}: {
  server: Server;
  servers: Server[];
  mode?: "node" | "raw";
  editing?: AccessRoute;
  onClose: () => void;
  onSaved: (route: AccessRoute) => void;
}) {
  const isRaw = editing ? editing.request.landing_node_id === 0 : mode === "raw";
  const isEdit = Boolean(editing);
  const toast = useToast();
  const qc = useQueryClient();
  const [routeKind, setRouteKind] = React.useState<"server" | "chain">("server");
  const [chainFrontId, setChainFrontId] = React.useState(0);
  const [chainLandingId, setChainLandingId] = React.useState(0);
  const [chainName, setChainName] = React.useState("");
  const [draft, setDraft] = React.useState<AccessRouteRequest>(() =>
    editing
      ? { ...editing.request, name: editing.name || editing.request.name }
      : initial(server, isRaw),
  );
  const [withRelay, setWithRelay] = React.useState(() => (editing ? editing.request.ix_server_id > 0 : false));
  const [cidrs, setCIDRs] = React.useState(() => (editing ? (editing.request.source_cidrs ?? []).join("\n") : ""));
  const [review, setReview] = React.useState<Preview | null>(null);
  const patch = (value: Partial<AccessRouteRequest>) => setDraft(d => ({ ...d, ...value }));
  const nodes = useQuery({ queryKey: ["route-landing-nodes"], enabled: !isRaw, queryFn: () => get<Node[]>("/api/v1/nodes") });
  const chainCandidates = React.useMemo(
    () => (nodes.data ?? []).filter(n => n.enabled && !n.revoked && n.source !== "chain"),
    [nodes.data],
  );
  const chainFrontNode = chainCandidates.find(n => n.id === chainFrontId);
  const chainLandingNode = chainCandidates.find(n => n.id === chainLandingId);
  const chainSuggested = chainFrontNode && chainLandingNode ? `${chainFrontNode.name} → ${chainLandingNode.name}` : "选择后自动命名";
  const saveChain = useMutation({
    mutationFn: () => post<Node>("/api/v1/nodes/chain", { front_id: chainFrontId, landing_id: chainLandingId, name: (chainName.trim() || chainSuggested).slice(0, 100) }),
    onSuccess: (created) => {
      toast.success(`已创建节点链式组网：${created.name}，可在「节点」或订阅中使用`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      onClose();
    },
    onError: e => toast.fromError(e),
  });
  const entryEgress = useQuery({ queryKey: ["egress-profiles", draft.entry_server_id], enabled: draft.entry_server_id > 0, queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${draft.entry_server_id}/egress-profiles`) });
  const relayEgress = useQuery({ queryKey: ["egress-profiles", draft.ix_server_id], enabled: draft.ix_server_id > 0, queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${draft.ix_server_id}/egress-profiles`) });
  const enabled = servers.filter(s => s.enabled);
  const serverName = (id: number) => servers.find(s => s.id === id)?.name ?? `服务器 #${id}`;
  const selectedNode = !isRaw ? nodes.data?.find(n => n.id === draft.landing_node_id) : undefined;
  const landingServerID = selectedNode?.source === "deployed" ? selectedNode.server_id : undefined;
  const needsUDP = (n: Node) => ["hysteria2", "tuic", "wireguard"].includes(n.protocol) || (n.protocol === "mieru" && n.params.transport === "UDP");
  const tcpOnly = (n?: Node) => !!n && n.protocol === "ss" && (n.params.udp === false || n.params.network === "tcp");
  const landingLabel = (n: Node) => `${n.source === "deployed" ? serverName(n.server_id!) : n.source === "imported" ? "导入节点" : "手动节点"} / ${n.name} · ${n.protocol.toUpperCase()}${n.network?.egress_profile_id ? "（已接出口）" : ""}`;
  const landingNodes = nodes.data?.filter(n => n.enabled && !n.revoked && ["ss", "vmess", "vless", "trojan", "anytls", "snell", "mieru", "hysteria2", "tuic", "wireguard", "socks5", "http"].includes(n.protocol) && (n.source === "deployed" ? n.server_id && enabled.some(s => s.id === n.server_id) && n.server_id !== draft.entry_server_id && n.server_id !== draft.ix_server_id : ["imported", "manual"].includes(n.source) && !n.server_id)) ?? [];
  const rawTargetReady = isRaw && draft.landing_host.trim() !== "" && Number.isInteger(draft.landing_port) && draft.landing_port >= 1 && draft.landing_port <= 65535;
  const landingSummary = !isRaw ? (selectedNode?.name ?? "") : rawTargetReady ? `${draft.landing_host.trim()}:${draft.landing_port}` : "";
  const suggestedName = draft.entry_server_id && (!withRelay || draft.ix_server_id) && landingSummary ? `${serverName(draft.entry_server_id)} → ${withRelay ? `${serverName(draft.ix_server_id)} → ` : ""}${landingSummary}`.slice(0, 100) : "选择后自动命名";
  const preview = useMutation({
    mutationFn: () => {
      const payload = {
        ...draft,
        landing_node_id: isRaw ? 0 : draft.landing_node_id,
        landing_host: draft.landing_host.trim(),
        name: draft.name.trim() || suggestedName,
        source_cidrs: draft.source_mode === "all" ? [] : cidrs.split(/[\s,]+/).filter(Boolean),
        ...(editing ? { expected_revision: editing.revision } : {}),
      };
      return editing
        ? post<Preview>(`/api/v1/access-routes/${editing.id}/preview`, payload)
        : post<Preview>("/api/v1/access-routes/preview", payload);
    },
    onSuccess: setReview,
    onError: e => toast.fromError(e, isRaw ? "转发链检查失败" : "组网检查失败"),
  });
  const save = useMutation({
    mutationFn: () =>
      editing
        ? put<AccessRoute>(`/api/v1/access-routes/${editing.id}`, {
            ...review!.candidate,
            expected_revision: editing.revision,
            expected_impact: review!.token,
          })
        : post<AccessRoute>("/api/v1/access-routes", { ...review!.candidate, expected_impact: review!.token }),
    onSuccess: r => {
      toast.success(
        editing
          ? isRaw ? "多跳转发链已更新，正在同步配置" : "组网已更新，正在同步配置"
          : isRaw ? "多跳转发链已创建，正在依次配置" : "组网已创建，正在依次配置；订阅已生成",
      );
      onSaved(r);
    },
    onError: e => toast.fromError(e),
  });
  const busy = preview.isPending || save.isPending || saveChain.isPending;
  const uncertain = networkRequestUncertain(save.error);
  const canPreview = Boolean(draft.entry_server_id && (!withRelay || draft.ix_server_id) && (isRaw ? rawTargetReady : landingNodes.some(n => n.id === draft.landing_node_id)) && (draft.source_mode !== "cidr" || cidrs.trim()));
  const egressField = (relay: boolean) => {
    const query = relay ? relayEgress : entryEgress;
    const label = relay ? "中转到目标的出站路径" : withRelay ? "入口到中转的出站路径" : "入口到目标的出站路径";
    return <Field label={label} hint="默认使用服务器路由；需要指定网卡时，选择已有直连出口。"><Select aria-label={label} value={relay ? draft.ix_egress_id : draft.entry_egress_id} onChange={e => { const p = query.data?.find(p => p.id === Number(e.target.value)); patch(relay ? { ix_egress_id: p?.id ?? 0, ix_egress_revision: p?.current_revision ?? 0 } : { entry_egress_id: p?.id ?? 0, entry_egress_revision: p?.current_revision ?? 0 }); }}><option value={0}>使用服务器默认路由</option>{query.data?.filter(p => p.enabled && p.kind === "direct").map(p => <option key={p.id} value={p.id}>{p.name}</option>)}</Select>{query.isError && <p role="alert" className="text-sm text-destructive">出站路径加载失败，请重新打开后重试。</p>}</Field>;
  };

  return <Dialog
    open
    title={isEdit ? (isRaw ? "编辑多跳转发链" : "编辑组网") : isRaw ? "添加多跳转发链" : "创建组网"}
    size="lg"
    onClose={() => { if (!busy && !uncertain) onClose(); }}
    footer={<>
      <Button variant="outline" disabled={busy || uncertain} onClick={() => { if (review) { setReview(null); save.reset(); } else onClose(); }}>
        {review ? "返回修改" : "取消"}
      </Button>
      {routeKind === "chain" && !isRaw && !isEdit ? (
        <Button loading={saveChain.isPending} disabled={!chainFrontId || !chainLandingId || chainFrontId === chainLandingId} onClick={() => saveChain.mutate()}>
          创建链式节点
        </Button>
      ) : review ? (
        <Button loading={save.isPending} disabled={!review.ready} onClick={() => save.mutate()}>
          {save.isError ? "重试同一请求" : isEdit ? "保存修改" : review.waiting_authorization ? "创建并等待私网授权" : isRaw ? "创建多跳转发链" : "创建组网与订阅"}
        </Button>
      ) : (
        <Button loading={preview.isPending} disabled={!canPreview} onClick={() => preview.mutate()}>检查配置</Button>
      )}
    </>}
  >
    {!isRaw && !isEdit && !review && (
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <Tabs
          variant="pill"
          value={routeKind}
          onChange={v => setRouteKind(v as "server" | "chain")}
          items={[
            { value: "server", label: "服务器专线组网（2～3 台 VPS）" },
            { value: "chain", label: "节点链式组网（前置节点 → 落地节点）" },
          ]}
        />
      </div>
    )}
    {routeKind === "chain" && !isRaw ? (
      <fieldset disabled={busy} className="min-w-0 space-y-4">
        <div className="space-y-2.5 rounded-xl border bg-muted/25 p-3.5 text-xs">
          <p className="text-muted-foreground">用任意已有节点（含外部机场节点）当前置去拉另一个落地节点，自动生成链式订阅节点（Clash / Mihomo / Surge / sing-box 自动拼接 dialer-proxy）。</p>
          <div className="flex flex-wrap items-center gap-2">
            <span className="rounded-lg border bg-card px-2.5 py-1 text-muted-foreground">客户端</span>
            <span className="text-muted-foreground">→</span>
            <span className={`rounded-lg border px-2.5 py-1 font-medium ${chainFrontNode ? "border-primary/40 bg-primary/10 text-primary" : "border-dashed bg-card text-muted-foreground"}`}>
              {chainFrontNode ? chainFrontNode.name : "1. 选前置节点"}
            </span>
            <span className="text-muted-foreground">→</span>
            <span className={`rounded-lg border px-2.5 py-1 font-medium ${chainLandingNode ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300" : "border-dashed bg-card text-muted-foreground"}`}>
              {chainLandingNode ? chainLandingNode.name : "2. 选落地节点"}
            </span>
            <span className="text-muted-foreground">→</span>
            <span className="text-muted-foreground">网站</span>
          </div>
        </div>
        <div className="space-y-3.5 rounded-xl border bg-card p-4">
          <Field label="1. 前置节点" hint="支持面板部署的节点或导入的外部节点。">
            <Select searchable quickFilters={nodeSelectFilters(chainCandidates, servers)} searchPlaceholder="搜索前置节点…" aria-label="链式前置节点" value={chainFrontId} onChange={e => setChainFrontId(Number(e.target.value))}>
              <option value={0}>选择前置节点</option>
              {chainCandidates.filter(n => n.id !== chainLandingId).map(n => <option key={n.id} value={n.id}>{landingLabel(n)}</option>)}
            </Select>
          </Field>
          <Field label="2. 落地节点" hint="客户端通过前置节点再连此落地节点出网；原两个节点保持不变。">
            <Select searchable quickFilters={nodeSelectFilters(chainCandidates, servers)} searchPlaceholder="搜索落地节点…" aria-label="链式落地节点" value={chainLandingId} onChange={e => setChainLandingId(Number(e.target.value))}>
              <option value={0}>选择落地节点</option>
              {chainCandidates.filter(n => n.id !== chainFrontId).map(n => <option key={n.id} value={n.id}>{landingLabel(n)}</option>)}
            </Select>
          </Field>
          <Field label="新节点名称（可选）" hint="留空按「前置 → 落地」自动命名。">
            <Input aria-label="链式节点名称" maxLength={100} placeholder={chainSuggested} value={chainName} onChange={e => setChainName(e.target.value)} />
          </Field>
        </div>
      </fieldset>
    ) : review ? <div className="space-y-4 text-sm">
      <h3 className="font-medium wrap-anywhere">{review.candidate.name}</h3>
      <div className="space-y-2 rounded-lg border p-3">
        <p className="break-all">客户端 → 入口：{review.candidate.advertise_host}:{review.candidate.entry_port}</p>
        {review.candidate.ix_server_id > 0 && <p className="break-all">入口 → 中转：{review.candidate.ix_host}:{review.candidate.ix_port}</p>}
        <p className="break-all">{review.candidate.ix_server_id ? "中转" : "入口"} → 目标：{review.candidate.landing_host}:{review.candidate.landing_port}</p>
        <p>{isRaw ? "纯端口多跳转发链（不绑定代理节点、不生成订阅）" : "保留落地节点的协议、认证与出口落地策略"} · {review.candidate.network === "both" ? "TCP + UDP" : "仅 TCP"}</p>
      </div>
      <p>{review.candidate.ix_server_id ? "系统先配置中转段，再开放入口" : "系统确认条件后配置入口直达目标"}{isRaw ? "。客户端直接连接入口地址与端口即可。" : "，并自动生成接入订阅。"}{selectedNode && selectedNode.source !== "deployed" ? "外部落地不由本面板管理，其可用性需客户端验证；上游端点变化后线路会暂停，需重新配置。" : ""}</p>
      {review.waiting_authorization && <p role="status" className="rounded-lg border p-3">私网目标需要本机授权。创建后会显示对应转发 ID；由 root 配置对应授权并等待 agent 上报后自动继续，期间不开放客户端入口。</p>}
      <details open={!review.ready || !review.entry.installed_core_version}><summary className="cursor-pointer font-medium">入口 → {review.candidate.ix_server_id ? "中转" : "目标"}：检查结果</summary><NetworkChecks view={review.entry} /></details>
      {review.candidate.ix_server_id > 0 && <details open={!review.ready || !review.ix.installed_core_version}><summary className="cursor-pointer font-medium">中转 → 目标：检查结果</summary><NetworkChecks view={review.ix} /></details>}
      {review.entry.impact && <NetworkImpactPreview impact={review.entry.impact} />}{review.candidate.ix_server_id > 0 && review.ix.impact && <NetworkImpactPreview impact={review.ix.impact} />}
      <p className="text-muted-foreground">参与转发的服务器共享代理进程可能重启，影响其中现有连接。配置应用后，还需通过客户端验证连通性。</p>
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}{uncertain ? "。结果尚未确认，请重试同一请求，避免重复创建。" : "。请返回修改并重新检查。"}</p>}
    </div> : <fieldset disabled={busy} className="min-w-0 space-y-4 wrap-anywhere">
      {/* 顶部：两台 / 三台二选一 + 实时链路预览条 */}
      <div className="space-y-3 rounded-xl border bg-muted/25 p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">
            {isEdit
              ? "编辑模式：入口/中转服务器与跳数不可原地更改（如需更换请停止后新建），其余名称、落地、端口和来源均可直接修改"
              : isRaw
                ? "选择转发跳数（入口与中转端口默认自动分配，不生成订阅）"
                : "入口与中转无需装节点，自动纯转发并生成订阅"}
          </span>
          {!isEdit && (
            <Tabs
              variant="pill"
              value={withRelay ? "relay" : "direct"}
              onChange={v => {
                const relay = v === "relay";
                setWithRelay(relay);
                if (!relay) patch({ ix_server_id: 0, ix_host: "", ix_port: 0, ix_egress_id: 0, ix_egress_revision: 0 });
              }}
              items={[
                { value: "direct", label: isRaw ? "单段：入口 → 目标" : "两台：入口 → 落地" },
                { value: "relay", label: isRaw ? "两段：加中转机" : "三台：加中转机" },
              ]}
            />
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="rounded-lg border bg-card px-2.5 py-1 text-muted-foreground">客户端</span>
          <span className="text-muted-foreground">→</span>
          <span className={`rounded-lg border px-2.5 py-1 font-medium ${draft.entry_server_id ? "border-primary/40 bg-primary/10 text-primary" : "border-dashed bg-card text-muted-foreground"}`}>
            {draft.entry_server_id ? serverName(draft.entry_server_id) : "1. 选入口服务器"}
          </span>
          {withRelay && <>
            <span className="text-muted-foreground">→</span>
            <span className={`rounded-lg border px-2.5 py-1 font-medium ${draft.ix_server_id ? "border-primary/40 bg-primary/10 text-primary" : "border-dashed bg-card text-muted-foreground"}`}>
              {draft.ix_server_id ? serverName(draft.ix_server_id) : "2. 选中转服务器"}
            </span>
          </>}
          <span className="text-muted-foreground">→</span>
          <span className={`rounded-lg border px-2.5 py-1 font-medium ${landingSummary ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300" : "border-dashed bg-card text-muted-foreground"}`}>
            {landingSummary || (withRelay ? (isRaw ? "3. 填目标 IP:端口" : "3. 选落地节点") : (isRaw ? "2. 填目标 IP:端口" : "2. 选落地节点"))}
          </span>
          {!isRaw && <>
            <span className="text-muted-foreground">→</span>
            <span className="text-muted-foreground">{selectedNode?.network?.egress_profile_id ? "节点出口 → 网站" : "网站"}</span>
          </>}
        </div>
      </div>

      {/* 核心必填步骤 */}
      <div className="space-y-3.5 rounded-xl border bg-card p-4">
        <Field label="1. 入口服务器" hint={isEdit ? "编辑时入口服务器保持不变；如需更换请停止当前组网后新建。" : "客户端连接这台服务器，它只负责纯端口转发，不需要部署节点。"}>
          <Select searchable disabled={isEdit} aria-label="入口服务器" value={draft.entry_server_id} onChange={e => patch({ entry_server_id: Number(e.target.value), entry_port: 0, advertise_host: "", entry_egress_id: 0, entry_egress_revision: 0 })}>
            <option value={0}>选择入口服务器</option>
            {enabled.filter(s => s.id !== draft.ix_server_id && s.id !== landingServerID).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
          </Select>
        </Field>

        {withRelay && (
          <Field label="2. 中转服务器" hint={isEdit ? "编辑时中转服务器保持不变；如需更换或增减中转请停止当前组网后新建。" : "适用于 IX 等两段纯转发专线（前两台均免装节点）；若第 2 台是带家宽 SOCKS5 的落地节点，切回「两台」直接选它即可自动叠加。"}>
            <Select searchable disabled={isEdit} aria-label="中转服务器" value={draft.ix_server_id} onChange={e => patch({ ix_server_id: Number(e.target.value), ix_port: 0, ix_host: "", ix_egress_id: 0, ix_egress_revision: 0 })}>
              <option value={0}>选择中转服务器</option>
              {enabled.filter(s => s.id !== draft.entry_server_id && s.id !== landingServerID).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
            </Select>
          </Field>
        )}

        {!isRaw ? (
          <Field label={withRelay ? "3. 落地节点" : "2. 落地节点"} hint="最终在此解密上网并自动生成订阅；如果该节点已绑定家宽 SOCKS5 或其他出口，将自动叠加生效。">
            <Select searchable quickFilters={nodeSelectFilters(landingNodes, servers)} searchPlaceholder="搜索名称、服务器、协议或来源…" aria-label="落地节点" value={draft.landing_node_id} onChange={e => { const n = nodes.data?.find(n => n.id === Number(e.target.value)); patch({ landing_node_id: Number(e.target.value), landing_port: 0, landing_host: "", network: n && needsUDP(n) ? "both" : "tcp" }); }}>
              <option value={0}>{nodes.isPending ? "正在加载节点…" : "选择落地节点"}</option>
              {landingNodes.map(n => <option key={n.id} value={n.id}>{landingLabel(n)}</option>)}
            </Select>
            {nodes.isError && <p role="alert" className="mt-1.5 text-sm text-destructive">节点加载失败：{nodes.error.message}<button type="button" className="ml-2 underline" onClick={() => void nodes.refetch()}>重试</button></p>}
            <div className="mt-1.5 flex flex-wrap items-center justify-between gap-2 text-xs">
              <span className="text-muted-foreground">
                {selectedNode
                  ? `${landingLabel(selectedNode)} · 端口 ${selectedNode.port}${selectedNode.network?.egress_profile_id ? " · 解密后自动经节点已绑出口出网" : ""}${selectedNode.source !== "deployed" ? " · 外部落地需客户端验证" : ""}${needsUDP(selectedNode) ? " · 自动启用 TCP+UDP" : ""}`
                  : nodes.isSuccess && !landingNodes.length
                    ? "暂无可用落地节点，请先在落地机部署节点或导入外部节点"
                    : "支持受管 VPS 节点（含已接 SOCKS5/VPS 出口的节点）及导入的外部节点"}
              </span>
              <span className="shrink-0 space-x-3">
                <Link className="text-primary underline" to={landingServerID ? `/servers/${landingServerID}?tab=nodes` : "/servers"}>去部署节点</Link>
                <Link className="text-primary underline" to="/externals">导入外部节点</Link>
              </span>
            </div>
          </Field>
        ) : (
          <div className="space-y-3">
            <span className="block text-sm font-medium">{withRelay ? "3. 最终目标地址" : "2. 最终目标地址"}</span>
            <Field label="快速从受管服务器填入地址（可选）">
              <Select
                aria-label="快速选择目标服务器"
                value=""
                onChange={e => {
                  const srv = enabled.find(s => s.id === Number(e.target.value));
                  if (!srv) return;
                  const host = srv.public_host || srv.agent?.public_ipv4 || "";
                  if (host) patch({ landing_host: host });
                }}
              >
                <option value="">手写任意 IP / 域名，或从此处点选受管服务器填入…</option>
                {enabled.filter(s => s.id !== draft.entry_server_id && s.id !== draft.ix_server_id).map(s => (
                  <option key={s.id} value={s.id}>{s.name}（{s.public_host || s.agent?.public_ipv4 || "未设置公网地址"}）</option>
                ))}
              </Select>
            </Field>
            <div className="grid gap-3 sm:grid-cols-[2fr_1fr_1fr]">
              <Field label="目标 IP 或域名">
                <Input aria-label="纯转发目标地址" value={draft.landing_host} placeholder="例如 203.0.113.10 或 node.example.com" onChange={e => patch({ landing_host: e.target.value })} />
              </Field>
              <Field label="目标端口">
                <Input aria-label="纯转发目标端口" type="number" min={1} max={65535} value={draft.landing_port || ""} placeholder="443" onChange={e => patch({ landing_port: Number(e.target.value) })} />
              </Field>
              <Field label="传输类型">
                <Select aria-label="纯转发传输类型" value={draft.network} onChange={e => patch({ network: e.target.value as AccessRouteRequest["network"] })}>
                  <option value="tcp">仅 TCP</option>
                  <option value="both">TCP + UDP</option>
                </Select>
              </Field>
            </div>
          </div>
        )}
      </div>

      {/* 所有可选高级设置统一收拢，编辑模式默认展开方便改名称与端口 */}
      <details open={isEdit} className="rounded-xl border bg-muted/15 p-3.5 text-sm">
        <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">高级设置（自定义名称、端口、内网/专线地址与来源限制，默认全自动）</summary>
        <div className="mt-4 space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={isRaw ? "转发链名称" : "组网名称"} hint="留空按所选机器自动命名。"><Input aria-label="线路名称" value={draft.name} maxLength={100} placeholder={suggestedName} onChange={e => patch({ name: e.target.value })} /></Field>
            {!isRaw && (
              <Field label="连接类型"><Select aria-label="连接类型" value={draft.network} onChange={e => patch({ network: e.target.value as AccessRouteRequest["network"] })}><option value="tcp" disabled={!!selectedNode && needsUDP(selectedNode)}>仅 TCP（默认；支持 VLESS 等）</option><option value="both" disabled={tcpOnly(selectedNode)}>TCP + UDP</option></Select></Field>
            )}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="客户端接入地址" hint="留空自动使用入口服务器地址。"><Input aria-label="客户端接入地址" value={draft.advertise_host} placeholder="自动读取" onChange={e => patch({ advertise_host: e.target.value })} /></Field>
            <Field label="入口监听端口" hint="留空自动分配可用端口。"><Input aria-label="入口监听端口" type="number" min={0} max={65535} value={draft.entry_port || ""} placeholder="自动分配" onChange={e => patch({ entry_port: Number(e.target.value) })} /></Field>
          </div>
          {withRelay && (
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="中转连接地址" hint="走专线或内网时填写该段地址。"><Input aria-label="中转连接地址" value={draft.ix_host} placeholder="自动读取" onChange={e => patch({ ix_host: e.target.value })} /></Field>
              <Field label="中转监听端口" hint="留空自动分配。"><Input aria-label="中转监听端口" type="number" min={0} max={65535} value={draft.ix_port || ""} placeholder="自动分配" onChange={e => patch({ ix_port: Number(e.target.value) })} /></Field>
            </div>
          )}
          {!isRaw && (
            <Field label="落地连接地址" hint="走专线或内网时填写该段地址，留空自动读取落地节点地址。"><Input aria-label="落地连接地址" value={draft.landing_host} placeholder="自动读取" onChange={e => patch({ landing_host: e.target.value })} /></Field>
          )}
          {withRelay && egressField(false)}
          {egressField(withRelay)}
          <Field label="允许连接入口的客户端"><Select aria-label="客户端来源" value={draft.source_mode} onChange={e => patch({ source_mode: e.target.value as "all" | "cidr" })}><option value="all">任何来源（仍须通过目标服务认证）</option><option value="cidr">仅指定地址段（CIDR）</option></Select></Field>
          {draft.source_mode === "cidr" && <Field label="允许来源 CIDR"><Textarea aria-label="来源 CIDR" rows={3} value={cidrs} onChange={e => setCIDRs(e.target.value)} /></Field>}
          <p className="text-xs text-muted-foreground">使用专线或私网地址时，机器之间路由需事先接通；私网 TCP 需对应机器的 root 授权。</p>
        </div>
      </details>
    </fieldset>}
  </Dialog>;
}
