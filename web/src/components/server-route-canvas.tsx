import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowRight, ChevronDown, ChevronRight, Globe, Laptop, Network, Route, Search, Server as ServerIcon } from "lucide-react";
import { get } from "@/lib/api";
import type { AccessRoute } from "@/components/access-routes";
import type { EgressProfile, PortForward } from "@/lib/network";
import type { Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Badge, Button, Input, Spinner } from "@/components/ui";

type TransitItem = {
  id: string;
  protocol: "wireguard" | "ss2022";
  entry_server_id: number;
  landing_server_id: number;
  entry_node_id: number;
  profile_id: number;
  stage: string;
  hidden: boolean;
  entry_status: string;
  landing_status: string;
};

type Tone = "ok" | "pending" | "error" | "muted";
type FlowFilter = "all" | "exit" | "route" | "direct" | "forward";

const DOT: Record<Tone, string> = {
  ok: "bg-emerald-500",
  pending: "bg-amber-500",
  error: "bg-rose-500",
  muted: "bg-muted-foreground/45",
};

const LINE: Record<Tone, string> = {
  ok: "stroke-emerald-500/75",
  pending: "stroke-amber-500/75",
  error: "stroke-rose-500/75",
  muted: "stroke-border",
};

const EGRESS_LABEL: Record<EgressProfile["kind"], string> = {
  direct: "指定网卡",
  socks5: "SOCKS5",
  ssh: "SSH 隧道",
  wireguard: "WireGuard",
  ss2022: "SS-2022",
  node: "节点落地",
};

const COLLAPSE_THRESHOLD = 5;
const GROUP_NODE_THRESHOLD = 4;

function summarizeProtocols(nodes: Node[]): string {
  const counts = new Map<string, number>();
  for (const n of nodes) {
    const label = PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase();
    counts.set(label, (counts.get(label) ?? 0) + 1);
  }
  return [...counts.entries()]
    .sort((a, b) => b[1] - a[1])
    .slice(0, 4)
    .map(([label, count]) => `${label} ×${count}`)
    .join(" · ");
}

function ArrowLine({ label, tone = "muted", dashed = false, compact = false }: { label?: string; tone?: Tone; dashed?: boolean; compact?: boolean }) {
  return (
    <div className={cn("flex shrink-0 flex-col items-center justify-center py-1 md:py-0", compact ? "md:w-14" : "md:w-24")} aria-hidden="true">
      {label && <span className="mb-0.5 whitespace-nowrap text-[11px] text-muted-foreground">{label}</span>}
      <svg className="hidden h-3.5 w-full overflow-visible md:block" viewBox="0 0 96 14" fill="none" preserveAspectRatio="none">
        <line x1="2" y1="7" x2="88" y2="7" strokeWidth="1.75" strokeLinecap="round" strokeDasharray={dashed ? "4 4" : undefined} className={LINE[tone]} />
        <path d="M84 3L91 7L84 11" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" className={LINE[tone]} />
      </svg>
      <ArrowRight className="h-4 w-4 rotate-90 text-muted-foreground/60 md:hidden" />
    </div>
  );
}

function ClientChip() {
  return (
    <div className="inline-flex shrink-0 items-center justify-center gap-1.5 rounded-full border bg-muted/60 px-3 py-1.5 text-xs font-medium text-muted-foreground md:w-22">
      <Laptop className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span>客户端</span>
    </div>
  );
}

type NodeExitGroup = {
  key: string;
  hasLanding: boolean;
  tone: Tone;
  exitTitle: string;
  exitSub: string;
  nodes: Node[];
};

// 单台服务器的实时流向拓扑条：
// 1. 节点数 ≤ 4 时逐行平铺，一眼看清每个节点的真实跳数；
// 2. 节点数 > 4 时自动按实际出网去向（同受管落地 / 同出口 / 默认直连）聚合成组，点击可局部展开并搜索单个节点；
// 3. 总流向行 > 5 时自动出现分类筛选与默认收起折叠，确保下方「组网 | 接落地 | 端口转发」主工作区始终在首屏可见。
export function ServerRouteCanvas({
  server,
  onSelectSection,
}: {
  server: Server;
  onSelectSection: (view: "forward" | "exit" | "ports", nodeId?: number) => void;
}) {
  const [filter, setFilter] = React.useState<FlowFilter>("all");
  const [query, setQuery] = React.useState("");
  const [expandedAll, setExpandedAll] = React.useState(false);
  const [expandedGroups, setExpandedGroups] = React.useState<Record<string, boolean>>({});
  const [groupSearch, setGroupSearch] = React.useState<Record<string, string>>({});

  const routes = useQuery({ queryKey: ["access-routes", server.id], queryFn: () => get<AccessRoute[]>(`/api/v1/servers/${server.id}/access-routes`), refetchInterval: 5000 });
  const transits = useQuery({ queryKey: ["managed-transits", server.id, false], queryFn: () => get<TransitItem[]>(`/api/v1/servers/${server.id}/transits`), refetchInterval: 5000 });
  const profiles = useQuery({ queryKey: ["egress-profiles", server.id], queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${server.id}/egress-profiles`), refetchInterval: 10000 });
  const forwards = useQuery({ queryKey: ["server-forwards", server.id], queryFn: () => get<PortForward[]>(`/api/v1/servers/${server.id}/forwards`), refetchInterval: 5000 });
  const nodes = useQuery({ queryKey: ["transit-entry-nodes", server.id], queryFn: () => get<Node[]>(`/api/v1/nodes?server_id=${server.id}`), refetchInterval: 10000 });
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers") });

  const serverName = React.useCallback(
    (id: number) => servers.data?.find((s) => s.id === id)?.name ?? `服务器 #${id}`,
    [servers.data],
  );
  const activeRoutes = React.useMemo(() => (routes.data ?? []).filter((r) => r.stage !== "retired"), [routes.data]);
  const activeTransits = React.useMemo(() => (transits.data ?? []).filter((t) => t.stage !== "retired" && !t.hidden), [transits.data]);
  const standaloneForwards = React.useMemo(() => (forwards.data ?? []).filter((f) => !f.route_id && !f.retired), [forwards.data]);
  const deployedNodes = React.useMemo(() => (nodes.data ?? []).filter((n) => n.source === "deployed" && !n.revoked), [nodes.data]);

  const profileById = React.useMemo(() => new Map((profiles.data ?? []).map((p) => [p.id, p])), [profiles.data]);
  const transitByNodeId = React.useMemo(() => new Map(activeTransits.map((t) => [t.entry_node_id, t])), [activeTransits]);
  const loading = routes.isPending && nodes.isPending && forwards.isPending;
  const isEmpty = deployedNodes.length === 0 && activeRoutes.length === 0 && standaloneForwards.length === 0;

  // 高密度（节点数 > 4）时按实际出网去向聚合，避免几十个直连或共享同一出口的节点占满几屏
  const groupedMode = deployedNodes.length > GROUP_NODE_THRESHOLD;

  const nodeGroups = React.useMemo<NodeExitGroup[]>(() => {
    const map = new Map<string, NodeExitGroup>();
    for (const n of deployedNodes) {
      const transit = transitByNodeId.get(n.id);
      const profileId = n.network?.egress_profile_id ?? 0;
      const profile = !transit && profileId > 0 ? profileById.get(profileId) : undefined;
      const hasLanding = Boolean(transit || profile);
      const tone: Tone = transit
        ? transit.stage === "applied"
          ? "ok"
          : (transit.entry_status ?? "").includes("failed") || (transit.landing_status ?? "").includes("failed")
            ? "error"
            : "pending"
        : profile
          ? profile.enabled ? "ok" : "error"
          : "muted";
      const key = transit
        ? `transit-${transit.landing_server_id}-${transit.protocol}`
        : profile
          ? `profile-${profile.id}`
          : "direct";
      const exitTitle = transit
        ? serverName(transit.landing_server_id)
        : profile
          ? profile.name
          : "本机直接出网";
      const exitSub = transit
        ? `受管 VPS 落地 · ${transit.protocol === "ss2022" ? "SS-2022" : "WireGuard"}`
        : profile
          ? `${EGRESS_LABEL[profile.kind]} 落地`
          : "默认直连";
      const existing = map.get(key);
      if (existing) {
        existing.nodes.push(n);
        if (tone === "error") existing.tone = "error";
        else if (tone === "pending" && existing.tone === "ok") existing.tone = "pending";
      } else {
        map.set(key, { key, hasLanding, tone, exitTitle, exitSub, nodes: [n] });
      }
    }
    // 已接落地的分组排前面，本机直连放最后
    return [...map.values()].sort((a, b) => Number(b.hasLanding) - Number(a.hasLanding) || b.nodes.length - a.nodes.length);
  }, [deployedNodes, transitByNodeId, profileById, serverName]);

  type RenderRow = { key: string; category: Exclude<FlowFilter, "all">; searchText: string; element: React.ReactNode };

  const allRows: RenderRow[] = [];
  if (!groupedMode) {
    for (const n of deployedNodes) {
      const transit = transitByNodeId.get(n.id);
      const profileId = n.network?.egress_profile_id ?? 0;
      const profile = !transit && profileId > 0 ? profileById.get(profileId) : undefined;
      const hasLanding = Boolean(transit || profile);
      const tone: Tone = transit
        ? transit.stage === "applied"
          ? "ok"
          : (transit.entry_status ?? "").includes("failed") || (transit.landing_status ?? "").includes("failed")
            ? "error"
            : "pending"
        : profile
          ? profile.enabled ? "ok" : "error"
          : "muted";
      const exitTitle = transit ? serverName(transit.landing_server_id) : profile ? profile.name : "本机直接出网";
      const exitSub = transit
        ? `受管 VPS 落地 · ${transit.protocol === "ss2022" ? "SS-2022" : "WireGuard"}`
        : profile
          ? `${EGRESS_LABEL[profile.kind]} 落地`
          : "默认直连";
      allRows.push({
        key: `node-${n.id}`,
        category: hasLanding ? "exit" : "direct",
        searchText: `${n.name} ${n.protocol} ${n.listen_port || n.port} ${exitTitle}`.toLowerCase(),
        element: (
          <div key={`node-${n.id}`}>
            {/* 移动端紧凑轨道流卡片 */}
            <div className={cn("rounded-xl border border-l-[3px] bg-card px-3 py-2.5 shadow-2xs md:hidden", hasLanding ? (tone === "error" ? "border-l-rose-500" : tone === "pending" ? "border-l-amber-500" : "border-l-emerald-500") : "border-l-slate-300 dark:border-l-slate-600")}>
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <span className={cn("h-2 w-2 shrink-0 rounded-full", DOT[n.enabled ? "ok" : "muted"])} />
                  <span className="mono shrink-0 rounded bg-muted px-1.5 py-0.5 text-[11px] font-semibold">:{n.listen_port || n.port}</span>
                  <span className="truncate text-sm font-semibold">{n.name}</span>
                </div>
                {n.core === "singbox" ? (
                  <Button size="sm" variant="ghost" className="h-7 shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection("exit", n.id)}>
                    {hasLanding ? "换落地" : "接落地"}
                  </Button>
                ) : (
                  <span className="shrink-0 text-[11px] text-muted-foreground">仅直连</span>
                )}
              </div>
              <div className="mt-1.5 flex flex-wrap items-center gap-1 text-[11px]">
                <span className="rounded-md bg-muted px-1.5 py-0.5 font-medium text-muted-foreground">{PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase()}</span>
                <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
                <span className={cn("truncate rounded-md px-2 py-0.5 font-medium", hasLanding ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300" : "bg-muted/70 text-muted-foreground")}>
                  {exitTitle}
                </span>
              </div>
            </div>
            {/* 桌面端横向拓扑条 */}
            <div className="hidden items-center md:flex">
              <ClientChip />
              <ArrowLine tone={n.enabled ? "ok" : "muted"} compact />

              <div className="min-w-0 flex-1 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5 shadow-2xs">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <ServerIcon className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                    <span className="truncate text-sm font-semibold">{n.name}</span>
                  </div>
                  <span className={cn("h-2 w-2 shrink-0 rounded-full", DOT[n.enabled ? "ok" : "muted"])} />
                </div>
                <p className="mt-0.5 truncate text-xs text-muted-foreground">
                  本机节点 · {PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase()} :{n.listen_port || n.port}
                </p>
              </div>

              <ArrowLine label={hasLanding ? "接落地" : "直连"} tone={tone} dashed={!hasLanding} />

              <div className={cn("flex min-w-0 flex-1 items-center justify-between gap-2 rounded-xl border bg-card px-3.5 py-2.5 shadow-2xs", !hasLanding && "border-dashed")}>
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5 text-sm font-semibold">
                    <Globe className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span className="truncate">{exitTitle}</span>
                  </div>
                  <p className="mt-0.5 truncate text-xs text-muted-foreground">{exitSub}</p>
                </div>
                {n.core === "singbox" ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="shrink-0 px-2 text-xs text-primary"
                    onClick={() => onSelectSection("exit", n.id)}
                  >
                    {hasLanding ? "换落地" : "接落地"}
                  </Button>
                ) : (
                  <span className="shrink-0 px-2 text-xs text-muted-foreground">仅直连</span>
                )}
              </div>
            </div>
          </div>
        ),
      });
    }
  } else {
    for (const g of nodeGroups) {
      const isOpen = Boolean(expandedGroups[g.key]);
      const localQuery = (groupSearch[g.key] ?? "").trim().toLowerCase();
      const filteredGroupNodes = localQuery
        ? g.nodes.filter((n) => `${n.name} ${n.protocol} ${n.listen_port || n.port}`.toLowerCase().includes(localQuery))
        : g.nodes;
      const protoSummary = summarizeProtocols(g.nodes);
      const searchCorpus = `${g.exitTitle} ${g.exitSub} ${g.nodes.map((n) => `${n.name} ${n.protocol} ${n.listen_port || n.port}`).join(" ")}`.toLowerCase();
      allRows.push({
        key: `grp-${g.key}`,
        category: g.hasLanding ? "exit" : "direct",
        searchText: searchCorpus,
        element: (
          <div key={`grp-${g.key}`} className="space-y-2">
            {/* 移动端紧凑聚合轨道卡片 */}
            <div className={cn("rounded-xl border border-l-[3px] bg-card px-3 py-2.5 shadow-2xs md:hidden", g.hasLanding ? "border-l-emerald-500" : "border-l-slate-300 dark:border-l-slate-600")}>
              <div className="flex items-center justify-between gap-2">
                <button
                  type="button"
                  onClick={() => setExpandedGroups((prev) => ({ ...prev, [g.key]: !prev[g.key] }))}
                  className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                >
                  {isOpen ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                  <span className="truncate text-sm font-semibold">
                    {g.nodes.length === 1 ? g.nodes[0].name : `${g.nodes.length} 个本机节点`}
                  </span>
                  <Badge variant="secondary" className="shrink-0 text-[10px]">{isOpen ? "收起" : "展开"}</Badge>
                </button>
                <Button size="sm" variant="ghost" className="h-7 shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection("exit")}>
                  管理落地
                </Button>
              </div>
              <div className="mt-1.5 flex flex-wrap items-center gap-1 pl-5 text-[11px]">
                <span className="truncate rounded-md bg-muted px-1.5 py-0.5 text-muted-foreground">{protoSummary}</span>
                <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
                <span className={cn("truncate rounded-md px-2 py-0.5 font-medium", g.hasLanding ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300" : "bg-muted/70 text-muted-foreground")}>
                  {g.exitTitle}
                </span>
              </div>
            </div>
            {/* 桌面端横向聚合拓扑条 */}
            <div className="hidden items-center md:flex">
              <ClientChip />
              <ArrowLine tone="ok" compact />

              <button
                type="button"
                onClick={() => setExpandedGroups((prev) => ({ ...prev, [g.key]: !prev[g.key] }))}
                className="min-w-0 flex-1 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5 text-left shadow-2xs transition-colors hover:border-primary/50"
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-1.5">
                    {isOpen ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                    <span className="truncate text-sm font-semibold">
                      {g.nodes.length === 1 ? g.nodes[0].name : `${g.nodes.length} 个本机节点`}
                    </span>
                  </div>
                  <Badge variant="secondary" className="shrink-0 text-[11px]">
                    {isOpen ? "收起" : `展开 ${g.nodes.length} 个`}
                  </Badge>
                </div>
                <p className="mt-0.5 truncate pl-5 text-xs text-muted-foreground">{protoSummary}</p>
              </button>

              <ArrowLine label={g.hasLanding ? "接落地" : "直连"} tone={g.tone} dashed={!g.hasLanding} />

              <div className={cn("flex min-w-0 flex-1 items-center justify-between gap-2 rounded-xl border bg-card px-3.5 py-2.5 shadow-2xs", !g.hasLanding && "border-dashed")}>
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5 text-sm font-semibold">
                    <Globe className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span className="truncate">{g.exitTitle}</span>
                  </div>
                  <p className="mt-0.5 truncate text-xs text-muted-foreground">{g.exitSub}</p>
                </div>
                <Button size="sm" variant="ghost" className="shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection("exit")}>
                  管理落地
                </Button>
              </div>
            </div>

            {isOpen && (
              <div className="rounded-xl border bg-card/90 p-3 md:ml-24">
                {g.nodes.length > 6 && (
                  <div className="mb-2 flex items-center gap-2">
                    <div className="relative flex-1">
                      <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                      <Input
                        className="h-8 pl-8 text-xs"
                        placeholder={`在 ${g.nodes.length} 个节点中搜索名称、协议或端口…`}
                        value={groupSearch[g.key] ?? ""}
                        onChange={(e) => setGroupSearch((prev) => ({ ...prev, [g.key]: e.target.value }))}
                      />
                    </div>
                  </div>
                )}
                <div className="grid max-h-56 gap-1.5 overflow-y-auto pr-0.5 sm:grid-cols-2">
                  {filteredGroupNodes.map((n) => (
                    <div key={n.id} className="flex items-center justify-between gap-2 rounded-lg border bg-muted/25 px-2.5 py-1.5 text-xs">
                      <div className="min-w-0">
                        <p className="truncate font-medium">{n.name}</p>
                        <p className="truncate text-[11px] text-muted-foreground">
                          {PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase()} :{n.listen_port || n.port}
                        </p>
                      </div>
                      {n.core === "singbox" ? (
                        <Button size="sm" variant="ghost" className="h-7 shrink-0 px-2 text-[11px] text-primary" onClick={() => onSelectSection("exit", n.id)}>
                          {g.hasLanding ? "换落地" : "接落地"}
                        </Button>
                      ) : (
                        <span className="shrink-0 text-[11px] text-muted-foreground">仅直连</span>
                      )}
                    </div>
                  ))}
                  {filteredGroupNodes.length === 0 && (
                    <p className="col-span-full py-2 text-center text-xs text-muted-foreground">没有匹配的节点</p>
                  )}
                </div>
              </div>
            )}
          </div>
        ),
      });
    }
  }

  for (const r of activeRoutes) {
    const isRawChain = r.request.landing_node_id === 0;
    const tone: Tone = r.stage === "applied" ? "ok" : r.stage === "blocked" || (r.entry_status ?? "").includes("failed") || (r.ix_status ?? "").includes("failed") ? "error" : "pending";
    const relayName = r.request.ix_server_id > 0 ? serverName(r.request.ix_server_id) : "";
    allRows.push({
      key: `route-${r.id}`,
      category: isRawChain ? "forward" : "route",
      searchText: `${r.name} ${relayName} ${r.landing_node_name ?? ""} ${r.landing_server_name ?? ""} ${r.request.entry_port} ${r.request.landing_host}`.toLowerCase(),
      element: (
        <div key={`route-${r.id}`}>
          {/* 移动端紧凑组网轨道卡片 */}
          <div className={cn("rounded-xl border border-l-[3px] bg-card px-3 py-2.5 shadow-2xs md:hidden", tone === "error" ? "border-l-rose-500" : tone === "pending" ? "border-l-amber-500" : isRawChain ? "border-l-slate-500" : "border-l-orange-500")}>
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className={cn("h-2 w-2 shrink-0 rounded-full", DOT[tone])} />
                <span className="mono shrink-0 rounded bg-muted px-1.5 py-0.5 text-[11px] font-semibold">:{r.request.entry_port}</span>
                <span className="truncate text-sm font-semibold">{r.name}</span>
              </div>
              <Button size="sm" variant="ghost" className="h-7 shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection(isRawChain ? "ports" : "forward")}>
                管理
              </Button>
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-1 text-[11px]">
              <span className="rounded-md bg-muted px-1.5 py-0.5 font-medium text-muted-foreground">{isRawChain ? "多跳转发" : "组网"}</span>
              {relayName && (
                <>
                  <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
                  <span className="truncate rounded-md bg-muted/70 px-1.5 py-0.5 font-medium text-foreground">{relayName}</span>
                </>
              )}
              <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
              <span className="truncate rounded-md bg-orange-500/12 px-2 py-0.5 font-medium text-orange-700 dark:text-orange-300">
                {isRawChain ? `${r.request.landing_host}:${r.request.landing_port}` : (r.landing_node_name ?? r.landing_server_name ?? `节点 #${r.request.landing_node_id}`)}
              </span>
            </div>
          </div>
          {/* 桌面端横向拓扑条 */}
          <div className="hidden items-center md:flex">
            <ClientChip />
            <ArrowLine tone={tone} dashed={tone !== "ok"} compact />

            <div className={cn("min-w-0 flex-1 rounded-xl border px-3.5 py-2.5 shadow-2xs", isRawChain ? "bg-muted/40" : "border-primary/30 bg-primary/5")}>
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  {isRawChain ? <Network className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" /> : <Route className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                  <span className="truncate text-sm font-semibold">{r.name}</span>
                </div>
                <Badge variant={isRawChain ? "outline" : "secondary"} className="shrink-0 text-[11px]">{isRawChain ? "多跳转发" : "组网"}</Badge>
              </div>
              <p className="mt-0.5 truncate text-xs text-muted-foreground">
                本机入口 :{r.request.entry_port} · {r.request.network === "both" ? "TCP+UDP" : "TCP"}
              </p>
            </div>

            {relayName && (
              <>
                <ArrowLine label="中转" tone={tone} dashed={tone !== "ok"} compact />
                <div className="min-w-0 flex-1 rounded-xl border bg-card px-3.5 py-2.5 shadow-2xs">
                  <p className="truncate text-sm font-semibold">{relayName}</p>
                  <p className="mt-0.5 text-xs text-muted-foreground">中转机 · :{r.request.ix_port || "自动"}</p>
                </div>
              </>
            )}

            <ArrowLine label={isRawChain ? "转发到" : "落地"} tone={tone} dashed={tone !== "ok"} />

            <div className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-xl border bg-card px-3.5 py-2.5 shadow-2xs">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5 text-sm font-semibold">
                  <span className={cn("h-2 w-2 shrink-0 rounded-full", DOT[tone])} />
                  <span className="truncate">{isRawChain ? `${r.request.landing_host}:${r.request.landing_port}` : (r.landing_node_name ?? `节点 #${r.request.landing_node_id}`)}</span>
                </div>
                <p className="mt-0.5 truncate text-xs text-muted-foreground">{isRawChain ? "纯转发目标" : (r.landing_server_name ?? "外部落地")}</p>
              </div>
              <Button size="sm" variant="ghost" className="shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection(isRawChain ? "ports" : "forward")}>
                管理
              </Button>
            </div>
          </div>
        </div>
      ),
    });
  }

  for (const f of standaloneForwards) {
    const tone: Tone = server.diagnostics?.network_forward_errors?.[f.id] ? "error" : f.enabled ? "ok" : "muted";
    allRows.push({
      key: `fwd-${f.id}`,
      category: "forward",
      searchText: `${f.name} ${f.config.listen_port} ${f.config.target_host} ${f.config.target_port}`.toLowerCase(),
      element: (
        <div key={`fwd-${f.id}`}>
          {/* 移动端紧凑端口转发卡片 */}
          <div className={cn("rounded-xl border border-l-[3px] bg-card px-3 py-2.5 shadow-2xs md:hidden", tone === "error" ? "border-l-rose-500" : "border-l-slate-500")}>
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="mono shrink-0 rounded bg-muted px-1.5 py-0.5 text-[11px] font-semibold">:{f.config.listen_port}</span>
                <span className="truncate text-sm font-semibold">{f.name}</span>
              </div>
              <Button size="sm" variant="ghost" className="h-7 shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection("ports")}>
                编辑
              </Button>
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-1 text-[11px]">
              <span className="rounded-md bg-muted px-1.5 py-0.5 text-muted-foreground">{f.config.network.toUpperCase()}</span>
              <ArrowRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />
              <span className="mono truncate rounded-md bg-slate-500/12 px-2 py-0.5 font-medium text-foreground">{f.config.target_host}:{f.config.target_port}</span>
            </div>
          </div>
          {/* 桌面端横向拓扑条 */}
          <div className="hidden items-center md:flex">
            <ClientChip />
            <ArrowLine tone={tone} dashed={!f.enabled} compact />

            <div className="min-w-0 flex-1 rounded-xl border bg-muted/40 px-3.5 py-2.5 shadow-2xs">
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <Network className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="truncate text-sm font-semibold">{f.name}</span>
                </div>
                <Badge variant="outline" className="shrink-0 text-[11px]">端口转发</Badge>
              </div>
              <p className="mt-0.5 text-xs text-muted-foreground">
                本机 :{f.config.listen_port} · {f.config.network.toUpperCase()}
              </p>
            </div>

            <ArrowLine label="转发到" tone={tone} dashed={!f.enabled} />

            <div className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-xl border bg-card px-3.5 py-2.5 shadow-2xs">
              <div className="min-w-0">
                <p className="truncate text-sm font-semibold">{f.config.target_host}:{f.config.target_port}</p>
                <p className="mt-0.5 text-xs text-muted-foreground">固定目标</p>
              </div>
              <Button size="sm" variant="ghost" className="shrink-0 px-2 text-xs text-primary" onClick={() => onSelectSection("ports")}>
                编辑
              </Button>
            </div>
          </div>
        </div>
      ),
    });
  }

  const showToolbar = allRows.length > COLLAPSE_THRESHOLD || groupedMode;
  const q = query.trim().toLowerCase();
  const filteredRows = allRows.filter((row) => (filter === "all" || row.category === filter) && (!q || row.searchText.includes(q)));
  const visibleRows = expandedAll ? filteredRows : filteredRows.slice(0, COLLAPSE_THRESHOLD);
  const hiddenCount = filteredRows.length - visibleRows.length;

  const counts = {
    all: allRows.length,
    exit: allRows.filter((r) => r.category === "exit").length,
    route: allRows.filter((r) => r.category === "route").length,
    direct: allRows.filter((r) => r.category === "direct").length,
    forward: allRows.filter((r) => r.category === "forward").length,
  };

  return (
    <div
      className="rounded-2xl border bg-muted/25 p-3.5 sm:p-4"
      style={{
        backgroundImage: "radial-gradient(color-mix(in oklab, var(--color-border) 70%, transparent) 1px, transparent 1px)",
        backgroundSize: "18px 18px",
      }}
      aria-label="当前服务器实时网络拓扑"
    >
      {loading ? (
        <div className="flex justify-center py-6"><Spinner /></div>
      ) : isEmpty ? (
        <p className="rounded-xl border border-dashed bg-card/90 py-6 text-center text-sm text-muted-foreground">
          这台服务器目前还没有节点或线路；可先去「节点与概览」部署节点，或在下方直接创建组网或端口转发。
        </p>
      ) : (
        <div className="space-y-2.5">
          {showToolbar && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border bg-card/90 px-3 py-2">
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                {(
                  [
                    { id: "all", label: `全部 (${counts.all})` },
                    ...(counts.exit > 0 ? [{ id: "exit", label: `已接落地 (${counts.exit})` }] : []),
                    ...(counts.route > 0 ? [{ id: "route", label: `组网 (${counts.route})` }] : []),
                    ...(counts.direct > 0 ? [{ id: "direct", label: `本机直连 (${counts.direct})` }] : []),
                    ...(counts.forward > 0 ? [{ id: "forward", label: `端口转发 (${counts.forward})` }] : []),
                  ] as { id: FlowFilter; label: string }[]
                ).map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => setFilter(item.id)}
                    className={cn(
                      "rounded-lg px-2.5 py-1 font-medium transition-colors",
                      filter === item.id ? "bg-primary text-primary-foreground" : "bg-muted/60 text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {item.label}
                  </button>
                ))}
                {groupedMode && (
                  <span className="ml-1 text-[11px] text-muted-foreground">
                    · 共 {deployedNodes.length} 个本机节点，已按出网去向自动聚合
                  </span>
                )}
              </div>
              <div className="relative w-full sm:w-56">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                <Input
                  className="h-8 pl-8 text-xs"
                  placeholder="筛选节点、落地或端口…"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </div>
            </div>
          )}

          {visibleRows.length === 0 ? (
            <p className="rounded-xl border border-dashed bg-card/90 py-5 text-center text-xs text-muted-foreground">
              当前筛选条件下没有匹配的流向
            </p>
          ) : (
            visibleRows.map((row) => row.element)
          )}

          {(hiddenCount > 0 || (expandedAll && filteredRows.length > COLLAPSE_THRESHOLD)) && (
            <div className="flex justify-center pt-1">
              <Button
                size="sm"
                variant="outline"
                className="h-8 rounded-full bg-card/95 px-4 text-xs"
                onClick={() => setExpandedAll((v) => !v)}
              >
                {expandedAll ? "收起流向列表" : `展开其余 ${hiddenCount} 条流向`}
              </Button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
