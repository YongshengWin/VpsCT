import * as React from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRightLeft, Copy, ExternalLink, Globe, Minimize2, Network, Plus, RotateCcw, Route, Server as ServerIcon, Waypoints, X, ZoomIn, ZoomOut } from "lucide-react";
import { api, get, post } from "@/lib/api";
import { RouteEditor, type AccessRoute } from "@/components/access-routes";
import { ManagedTransitDialog } from "@/components/managed-transits";
import type { EgressProfile, PortForward } from "@/lib/network";
import type { Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS, cn, copyText } from "@/lib/utils";
import { Badge, Button, Confirm, PageHeader, Select, Spinner, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";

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

type EdgeKind = "route" | "exit" | "forward";
type Tone = "ok" | "pending" | "error";

interface TopoNode {
  id: string;
  kind: "server" | "external_node" | "external_egress" | "target";
  title: string;
  subtitle: string;
  region?: string;
  online?: boolean;
  serverId?: number;
  nodes?: Node[];
}

interface TopoEdge {
  id: string;
  groupId: string;
  kind: EdgeKind;
  from: string;
  to: string;
  label: string;
  tone: Tone;
  route?: AccessRoute;
  transit?: TransitItem;
  egressNode?: Node;
  egressProfile?: EgressProfile;
  forward?: PortForward;
  forwardServer?: Server;
}

type Selection =
  | { type: "node"; node: TopoNode }
  | { type: "edge"; edge: TopoEdge }
  | null;

interface CurveGeometry {
  edge: TopoEdge;
  d: string;
  mx: number;
  my: number;
}

const ROUTE_STAGES: Record<string, string> = {
  pending_landing: "等待落地条件",
  pending_ix: "配置中转到落地",
  pending_entry: "配置入口转发",
  applied: "已生效",
  blocked: "已暂停",
  stopping_entry: "正在清理入口",
  stopping_ix: "正在清理中转",
  retired: "已停止",
};

const TRANSIT_STAGES: Record<string, string> = {
  pending_landing: "配置落地 VPS",
  pending_entry: "配置入口节点",
  applied: "两端已生效",
  stopping_entry: "正在停止入口",
  stopping_landing: "正在清理落地",
  retired: "已退役",
};

const EGRESS_KIND: Record<EgressProfile["kind"], string> = {
  direct: "指定网卡",
  socks5: "SOCKS5",
  ssh: "SSH",
  wireguard: "WireGuard",
  ss2022: "SS-2022",
  node: "节点落地",
};

function edgeStroke(kind: EdgeKind, tone: Tone): { stroke: string; dash?: string; pill: string } {
  if (tone === "error") {
    return { stroke: "#e11d48", dash: "5 4", pill: "border-rose-500/40 bg-rose-50 text-rose-700 dark:bg-rose-950/90 dark:text-rose-300" };
  }
  if (tone === "pending") {
    return { stroke: "#d97706", dash: "5 4", pill: "border-amber-500/40 bg-amber-50 text-amber-700 dark:bg-amber-950/90 dark:text-amber-300" };
  }
  if (kind === "route") {
    return { stroke: "#f97316", pill: "border-orange-500/35 bg-orange-50 text-orange-700 dark:bg-orange-950/90 dark:text-orange-300" };
  }
  if (kind === "exit") {
    return { stroke: "#10b981", pill: "border-emerald-500/35 bg-emerald-50 text-emerald-700 dark:bg-emerald-950/90 dark:text-emerald-300" };
  }
  return { stroke: "#64748b", pill: "border-border bg-card text-muted-foreground" };
}

const EMPTY_SERVERS: Server[] = [];
const EMPTY_NODES: Node[] = [];
const EMPTY_ROUTES: AccessRoute[] = [];

function sameCurves(a: CurveGeometry[], b: CurveGeometry[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i].edge.id !== b[i].edge.id || a[i].d !== b[i].d || a[i].mx !== b[i].mx || a[i].my !== b[i].my || a[i].edge.tone !== b[i].edge.tone || a[i].edge.label !== b[i].edge.label) {
      return false;
    }
  }
  return true;
}

export function TopologyPage() {
  const [params, setParams] = useSearchParams();
  const initialServerId = Number(params.get("server") || 0);
  return (
    <TopologyWorkspace
      initialServerId={initialServerId}
      onServerChange={(v) => {
        setParams((prev) => {
          const next = new URLSearchParams(prev);
          if (v > 0) next.set("server", String(v));
          else next.delete("server");
          return next;
        });
      }}
    />
  );
}

// 交互式拓扑画布：支持独立页面或服务器内的全屏画布浮层（默认只看当前服务器相关拓扑，可缩放与切换全网）。
export function TopologyWorkspace({
  initialServerId = 0,
  fullscreen = false,
  onClose,
  onServerChange,
}: {
  initialServerId?: number;
  fullscreen?: boolean;
  onClose?: () => void;
  onServerChange?: (serverId: number) => void;
}) {
  const toast = useToast();
  const qc = useQueryClient();
  const [filterServerId, setFilterServerId] = React.useState(initialServerId);
  const [zoom, setZoom] = React.useState(1);

  React.useEffect(() => {
    setFilterServerId(initialServerId);
  }, [initialServerId]);

  React.useEffect(() => {
    if (!fullscreen || !onClose) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener("keydown", onKey);
    };
  }, [fullscreen, onClose]);

  const updateFilterServer = (v: number) => {
    setFilterServerId(v);
    setSelected(null);
    onServerChange?.(v);
  };

  const [selected, setSelected] = React.useState<Selection>(null);
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const [createForServer, setCreateForServer] = React.useState<{ server: Server; mode: "node" | "raw" } | null>(null);
  const [transitForServer, setTransitForServer] = React.useState<Server | null>(null);
  const [stoppingRoute, setStoppingRoute] = React.useState<AccessRoute | null>(null);

  const serversQ = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers"), refetchInterval: 10000 });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: () => get<Node[]>("/api/v1/nodes"), refetchInterval: 10000 });
  const routesQ = useQuery({ queryKey: ["access-routes", "all"], queryFn: () => get<AccessRoute[]>("/api/v1/access-routes"), refetchInterval: 5000 });

  const servers = serversQ.data ?? EMPTY_SERVERS;
  const allNodes = nodesQ.data ?? EMPTY_NODES;
  const rawRoutes = routesQ.data ?? EMPTY_ROUTES;
  const activeRoutes = React.useMemo(() => rawRoutes.filter((r) => r.stage !== "retired"), [rawRoutes]);

  // 并发拉取各台服务器的托管出口、自定义出口与独立裸端口转发，保持后端零改动
  const perServerQueries = useQueries({
    queries: servers.map((s) => ({
      queryKey: ["topology-server-extra", s.id],
      queryFn: async () => {
        const [transits, profiles, forwards] = await Promise.all([
          get<TransitItem[]>(`/api/v1/servers/${s.id}/transits`).catch(() => [] as TransitItem[]),
          get<EgressProfile[]>(`/api/v1/servers/${s.id}/egress-profiles`).catch(() => [] as EgressProfile[]),
          get<PortForward[]>(`/api/v1/servers/${s.id}/forwards`).catch(() => [] as PortForward[]),
        ]);
        return { serverId: s.id, transits, profiles, forwards };
      },
      refetchInterval: 10000,
    })),
  });

  // 仅当任意单机查询的 dataUpdatedAt 变化时更新引用，避免 useQueries 新数组引用引发重复重算。
  const perServerStamp = perServerQueries.map((q) => `${q.data?.serverId ?? 0}:${q.dataUpdatedAt}`).join("|");
  const serverExtras = React.useMemo(
    () => perServerQueries.map((q) => q.data).filter((d): d is NonNullable<typeof d> => Boolean(d)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [perServerStamp],
  );

  const serverById = React.useMemo(() => new Map(servers.map((s) => [s.id, s])), [servers]);
  const nodeById = React.useMemo(() => new Map(allNodes.map((n) => [n.id, n])), [allNodes]);

  // 汇总构建全网拓扑节点与有向边
  const { columns, connectedEdges, standaloneServers } = React.useMemo(() => {
    const deployedByServer = new Map<number, Node[]>();
    for (const n of allNodes) {
      if (n.source === "deployed" && !n.revoked && n.server_id) {
        const list = deployedByServer.get(n.server_id) ?? [];
        list.push(n);
        deployedByServer.set(n.server_id, list);
      }
    }

    const nodeMap = new Map<string, TopoNode>();
    for (const s of servers) {
      nodeMap.set(`srv-${s.id}`, {
        id: `srv-${s.id}`,
        kind: "server",
        title: s.name,
        subtitle: s.public_host || s.agent?.public_ipv4 || "待注册",
        region: s.region,
        online: s.agent_status === "online",
        serverId: s.id,
        nodes: deployedByServer.get(s.id) ?? [],
      });
    }

    const edges: TopoEdge[] = [];

    // 1. 转发线路（2 跳或 3 跳）
    for (const r of activeRoutes) {
      const tone: Tone =
        r.stage === "applied"
          ? "ok"
          : r.stage === "blocked" || (r.entry_status ?? "").includes("failed") || (r.ix_status ?? "").includes("failed")
            ? "error"
            : "pending";
      const entryId = `srv-${r.request.entry_server_id}`;
      const landingNode = r.request.landing_node_id > 0 ? nodeById.get(r.request.landing_node_id) : undefined;
      let landingId: string;
      if (r.request.landing_node_id === 0) {
        landingId = `raw-route-${r.id}`;
        if (!nodeMap.has(landingId)) {
          nodeMap.set(landingId, {
            id: landingId,
            kind: "target",
            title: `${r.request.landing_host}:${r.request.landing_port}`,
            subtitle: "纯转发组网目标",
          });
        }
      } else if (landingNode?.source === "deployed" && landingNode.server_id) {
        landingId = `srv-${landingNode.server_id}`;
      } else {
        landingId = `ext-node-${r.request.landing_node_id}`;
        if (!nodeMap.has(landingId)) {
          nodeMap.set(landingId, {
            id: landingId,
            kind: "external_node",
            title: r.landing_node_name || landingNode?.name || `外部节点 #${r.request.landing_node_id}`,
            subtitle: `${r.request.landing_host || landingNode?.server || "外部落地"}:${r.request.landing_port || landingNode?.port || ""}`,
          });
        }
      }

      const routeEdgeKind: TopoEdge["kind"] = r.request.landing_node_id === 0 ? "forward" : "route";
      if (r.request.ix_server_id > 0) {
        const ixId = `srv-${r.request.ix_server_id}`;
        edges.push({
          id: `route-${r.id}-1`,
          groupId: `route-${r.id}`,
          kind: routeEdgeKind,
          from: entryId,
          to: ixId,
          label: `入口 :${r.request.entry_port}`,
          tone,
          route: r,
        });
        edges.push({
          id: `route-${r.id}-2`,
          groupId: `route-${r.id}`,
          kind: routeEdgeKind,
          from: ixId,
          to: landingId,
          label: r.request.landing_node_id === 0 ? "中转 → 目标" : "中转 → 落地",
          tone,
          route: r,
        });
      } else {
        edges.push({
          id: `route-${r.id}-1`,
          groupId: `route-${r.id}`,
          kind: routeEdgeKind,
          from: entryId,
          to: landingId,
          label: `转发 :${r.request.entry_port}`,
          tone,
          route: r,
        });
      }
    }

    // 2. 各台服务器的托管出口、自定义出口、独立裸端口转发
    for (const extra of serverExtras) {
      const srv = serverById.get(extra.serverId);
      if (!srv) continue;
      const srcId = `srv-${srv.id}`;

      const transitNodeIds = new Set<number>();
      for (const t of extra.transits) {
        if (t.stage === "retired" || t.hidden) continue;
        transitNodeIds.add(t.entry_node_id);
        const tone: Tone =
          t.stage === "applied"
            ? "ok"
            : (t.entry_status ?? "").includes("failed") || (t.landing_status ?? "").includes("failed")
              ? "error"
              : "pending";
        const entryNode = nodeById.get(t.entry_node_id);
        edges.push({
          id: `transit-${t.id}`,
          groupId: `transit-${t.id}`,
          kind: "exit",
          from: srcId,
          to: `srv-${t.landing_server_id}`,
          label: t.protocol === "ss2022" ? "SS-2022 出口" : "WG 出口",
          tone,
          transit: t,
          egressNode: entryNode,
        });
      }

      const profileById = new Map(extra.profiles.map((p) => [p.id, p]));
      for (const n of deployedByServer.get(srv.id) ?? []) {
        if (transitNodeIds.has(n.id)) continue;
        const pid = n.network?.egress_profile_id ?? 0;
        if (!pid) continue;
        const prof = profileById.get(pid);
        if (!prof || prof.managed_stage) continue;
        const extId = `ext-egress-${prof.id}`;
        if (!nodeMap.has(extId)) {
          nodeMap.set(extId, {
            id: extId,
            kind: "external_egress",
            title: prof.name,
            subtitle: `${EGRESS_KIND[prof.kind]}出口 · v${prof.current_revision}`,
            online: prof.enabled,
          });
        }
        edges.push({
          id: `egress-${n.id}-${prof.id}`,
          groupId: `egress-${n.id}-${prof.id}`,
          kind: "exit",
          from: srcId,
          to: extId,
          label: `${EGRESS_KIND[prof.kind]} 出口`,
          tone: prof.enabled ? "ok" : "error",
          egressNode: n,
          egressProfile: prof,
        });
      }

      for (const f of extra.forwards) {
        if (f.route_id || f.retired) continue;
        const targetId = `target-${f.id}`;
        nodeMap.set(targetId, {
          id: targetId,
          kind: "target",
          title: `${f.config.target_host}:${f.config.target_port}`,
          subtitle: `${f.name} · 裸端口目标`,
        });
        const hasErr = Boolean(srv.diagnostics?.network_forward_errors?.[f.id]);
        edges.push({
          id: `fwd-${f.id}`,
          groupId: `fwd-${f.id}`,
          kind: "forward",
          from: srcId,
          to: targetId,
          label: `${f.config.network.toUpperCase()} :${f.config.listen_port}`,
          tone: hasErr ? "error" : f.enabled ? "ok" : "pending",
          forward: f,
          forwardServer: srv,
        });
      }
    }

    // 过滤：如果选中了某台服务器，只保留和该服务器相连的边与节点
    const filteredEdges = filterServerId
      ? edges.filter((e) => {
          const targetKey = `srv-${filterServerId}`;
          if (e.from === targetKey || e.to === targetKey) return true;
          if (e.route && (e.route.request.entry_server_id === filterServerId || e.route.request.ix_server_id === filterServerId)) return true;
          return false;
        })
      : edges;

    const connectedNodeIds = new Set<string>();
    for (const e of filteredEdges) {
      if (nodeMap.has(e.from) && nodeMap.has(e.to)) {
        connectedNodeIds.add(e.from);
        connectedNodeIds.add(e.to);
      }
    }

    // 计算有向无环分层（最长入边距离），让左→右流向自然铺开
    const depth = new Map<string, number>();
    for (const id of connectedNodeIds) depth.set(id, 0);
    for (let iter = 0; iter < connectedNodeIds.size; iter++) {
      let changed = false;
      for (const e of filteredEdges) {
        if (!connectedNodeIds.has(e.from) || !connectedNodeIds.has(e.to)) continue;
        const next = Math.min((depth.get(e.from) ?? 0) + 1, 3);
        if (next > (depth.get(e.to) ?? 0)) {
          depth.set(e.to, next);
          changed = true;
        }
      }
      if (!changed) break;
    }

    const maxDepth = Math.max(0, ...Array.from(depth.values()));
    // 纯终点（有入边但无出边）统一对齐到最右列「落地 / 出口目标」，避免两跳终点错落到中转列。
    if (maxDepth >= 2) {
      const hasOutgoing = new Set(filteredEdges.map((e) => e.from));
      for (const id of connectedNodeIds) {
        if ((depth.get(id) ?? 0) > 0 && !hasOutgoing.has(id)) {
          depth.set(id, maxDepth);
        }
      }
    }
    const cols: TopoNode[][] = Array.from({ length: connectedNodeIds.size > 0 ? maxDepth + 1 : 0 }, () => []);
    for (const id of connectedNodeIds) {
      const node = nodeMap.get(id);
      if (node) cols[depth.get(id) ?? 0].push(node);
    }
    // 三列时按关联关系排序：将跨中转列的链路放在上下对称位，减少跨列线条穿过中转卡片。
    if (cols.length >= 3) {
      const midSet = new Set(cols[1].map((n) => n.id));
      const touchesMid = (id: string) => filteredEdges.some((e) => (e.from === id && midSet.has(e.to)) || (e.to === id && midSet.has(e.from)));
      const orderCol = (list: TopoNode[]) => {
        const direct = list.filter((n) => !touchesMid(n.id));
        const viaMid = list.filter((n) => touchesMid(n.id));
        const half = Math.ceil(direct.length / 2);
        return [...direct.slice(0, half), ...viaMid, ...direct.slice(half)];
      };
      cols[0] = orderCol(cols[0]);
      // 最右列按源节点在首列的顺序对齐，避免交叉线。
      const srcRank = new Map(cols[0].map((n, i) => [n.id, i]));
      const midRank = new Map(cols[1].map((n, i) => [n.id, i + 0.5]));
      cols[cols.length - 1].sort((a, b) => {
        const rankOf = (id: string) => {
          const inc = filteredEdges.find((e) => e.to === id);
          if (!inc) return 999;
          if (srcRank.has(inc.from)) return srcRank.get(inc.from)!;
          if (midRank.has(inc.from)) return midRank.get(inc.from)!;
          return 999;
        };
        return rankOf(a.id) - rankOf(b.id);
      });
    }

    const standalone = servers.filter((s) => {
      if (filterServerId && s.id !== filterServerId) return false;
      return !connectedNodeIds.has(`srv-${s.id}`);
    });

    return {
      columns: cols,
      connectedEdges: filteredEdges.filter((e) => connectedNodeIds.has(e.from) && connectedNodeIds.has(e.to)),
      standaloneServers: standalone,
    };
  }, [servers, allNodes, activeRoutes, serverExtras, serverById, nodeById, filterServerId]);

  // 动态测量 DOM 锚点坐标，生成平滑 SVG 贝塞尔连线
  const canvasRef = React.useRef<HTMLDivElement>(null);
  const cardRefs = React.useRef<Map<string, HTMLButtonElement>>(new Map());
  const [curves, setCurves] = React.useState<CurveGeometry[]>([]);
  const [svgSize, setSvgSize] = React.useState({ w: 0, h: 0 });

  const recomputeCurves = React.useCallback(() => {
    const container = canvasRef.current;
    if (!container) return;
    const base = container.getBoundingClientRect();
    const nextW = Math.round(container.clientWidth);
    const nextH = Math.round(container.clientHeight);
    setSvgSize((prev) => (prev.w === nextW && prev.h === nextH ? prev : { w: nextW, h: nextH }));

    // 对同一对起点/终点的多条边做轻微垂直错位，避免线条重叠
    const pairCount = new Map<string, number>();
    const pairSeen = new Map<string, number>();
    for (const e of connectedEdges) {
      const key = `${e.from}->${e.to}`;
      pairCount.set(key, (pairCount.get(key) ?? 0) + 1);
    }

    const next: CurveGeometry[] = [];
    for (const e of connectedEdges) {
      const fromEl = cardRefs.current.get(e.from);
      const toEl = cardRefs.current.get(e.to);
      if (!fromEl || !toEl) continue;
      const fr = fromEl.getBoundingClientRect();
      const tr = toEl.getBoundingClientRect();
      const key = `${e.from}->${e.to}`;
      const total = pairCount.get(key) ?? 1;
      const idx = pairSeen.get(key) ?? 0;
      pairSeen.set(key, idx + 1);
      const offset = (idx - (total - 1) / 2) * 20;

      const x1 = Math.round((fr.right - base.left) / zoom);
      const y1 = Math.round((fr.top - base.top + fr.height / 2) / zoom + offset);
      const x2 = Math.round((tr.left - base.left) / zoom);
      const y2 = Math.round((tr.top - base.top + tr.height / 2) / zoom + offset);
      const dx = Math.round(Math.max(48, Math.abs(x2 - x1) * 0.45));
      const cx1 = x1 + dx;
      const cx2 = x2 - dx;
      const d = `M ${x1} ${y1} C ${cx1} ${y1}, ${cx2} ${y2}, ${x2} ${y2}`;
      // 跨过中间列的长连线（>240px）将胶囊精确放到第一段列间隙（144px）的正中 x1 + 72，避免压在中间列卡片上
      let t = 0.5;
      if (x2 - x1 > 240) {
        const targetX = x1 + 72;
        let lo = 0;
        let hi = 0.5;
        for (let iter = 0; iter < 10; iter++) {
          const mid = (lo + hi) / 2;
          const mu = 1 - mid;
          const bx = mu * mu * mu * x1 + 3 * mu * mu * mid * cx1 + 3 * mu * mid * mid * cx2 + mid * mid * mid * x2;
          if (bx < targetX) lo = mid; else hi = mid;
        }
        t = (lo + hi) / 2;
      }
      const u = 1 - t;
      const mx = Math.round(u * u * u * x1 + 3 * u * u * t * cx1 + 3 * u * t * t * cx2 + t * t * t * x2);
      const my = Math.round(u * u * u * y1 + 3 * u * u * t * y1 + 3 * u * t * t * y2 + t * t * t * y2 + offset * 0.35);
      next.push({ edge: e, d, mx, my });
    }
    setCurves((prev) => (sameCurves(prev, next) ? prev : next));
  }, [connectedEdges, zoom]);

  React.useLayoutEffect(() => {
    recomputeCurves();
    const el = canvasRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => recomputeCurves());
    ro.observe(el);
    window.addEventListener("resize", recomputeCurves);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", recomputeCurves);
    };
  }, [recomputeCurves, columns]);

  // 快捷操作：复制转发线路节点、停止线路、重试
  const refreshAll = () => {
    void qc.invalidateQueries({ queryKey: ["access-routes"] });
    void qc.invalidateQueries({ queryKey: ["topology-server-extra"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
    void qc.invalidateQueries({ queryKey: ["servers"] });
  };

  const copyRouteNode = useMutation({
    mutationFn: async (r: AccessRoute) => {
      const n = await get<{ uri: string }>(`/api/v1/access-routes/${r.id}/node`);
      if (!n.uri) throw new Error("单节点链接无法保留该线路参数，请通过订阅导入");
      if (!(await copyText(n.uri))) throw new Error("复制失败，请检查浏览器剪贴板权限");
    },
    onSuccess: () => toast.success("已复制线路接入节点"),
    onError: (e) => toast.fromError(e),
  });

  const retryRoute = useMutation({
    mutationFn: (r: AccessRoute) => post(`/api/v1/access-routes/${r.id}/retry`, { expected_revision: r.revision }),
    onSuccess: () => {
      refreshAll();
      toast.success("已重新下发线路配置");
    },
    onError: (e) => toast.fromError(e),
  });

  const stopRoute = useMutation({
    mutationFn: (r: AccessRoute) => api(`/api/v1/access-routes/${r.id}`, { method: "DELETE", json: { expected_revision: r.revision } }),
    onSuccess: () => {
      setStoppingRoute(null);
      setSelected(null);
      refreshAll();
      toast.success("正在停止线路并按顺序清理转发");
    },
    onError: (e) => toast.fromError(e),
  });

  // 高亮判定：悬停或选中某节点/连线时，突出关联链路
  const activeKey = hoveredId ?? (selected?.type === "edge" ? selected.edge.groupId : selected?.type === "node" ? selected.node.id : null);
  const isEdgeHighlighted = (e: TopoEdge) => !activeKey || e.groupId === activeKey || e.from === activeKey || e.to === activeKey;
  const isNodeHighlighted = (n: TopoNode) => {
    if (!activeKey) return true;
    if (n.id === activeKey) return true;
    return connectedEdges.some((e) => (e.groupId === activeKey || e.from === activeKey || e.to === activeKey) && (e.from === n.id || e.to === n.id));
  };

  const defaultEntryServer = (filterServerId ? serverById.get(filterServerId) : undefined) ?? servers.find((s) => s.enabled) ?? servers[0];
  const loading = serversQ.isPending || nodesQ.isPending || routesQ.isPending;

  const colTitle = (colIdx: number, total: number) => {
    if (total === 2) return colIdx === 0 ? "入口 / 发起端" : "落地 / 出口目标";
    if (colIdx === 0) return "① 入口服务器";
    if (colIdx === total - 1) return "③ 落地 / 出口目标";
    return "② 中转服务器";
  };

  const focusServer = initialServerId > 0 ? serverById.get(initialServerId) : undefined;
  const headerBar = fullscreen ? (
    <header className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b bg-card/95 px-5 py-3 backdrop-blur-sm">
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex items-center gap-2">
          <Waypoints className="h-4 w-4 text-primary" aria-hidden="true" />
          <h2 className="text-sm font-semibold">
            {focusServer ? `${focusServer.name} · 网络拓扑画布` : "网络拓扑画布"}
          </h2>
        </div>
        {initialServerId > 0 && (
          <Tabs
            variant="pill"
            value={filterServerId === initialServerId ? "focused" : "all"}
            onChange={(v) => updateFilterServer(v === "focused" ? initialServerId : 0)}
            items={[
              { value: "focused", label: "仅看本机相关" },
              { value: "all", label: `全部服务器 (${servers.length})` },
            ]}
          />
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <div className="inline-flex items-center rounded-full border bg-muted/40 p-0.5 text-xs">
          <Button size="sm" variant="ghost" className="h-7 w-7 rounded-full p-0" aria-label="缩小画布" disabled={zoom <= 0.7} onClick={() => setZoom((z) => Math.max(0.7, Number((z - 0.15).toFixed(2))))}>
            <ZoomOut className="h-3.5 w-3.5" />
          </Button>
          <span className="min-w-11 text-center font-medium tabular-nums">{Math.round(zoom * 100)}%</span>
          <Button size="sm" variant="ghost" className="h-7 w-7 rounded-full p-0" aria-label="放大画布" disabled={zoom >= 1.45} onClick={() => setZoom((z) => Math.min(1.45, Number((z + 0.15).toFixed(2))))}>
            <ZoomIn className="h-3.5 w-3.5" />
          </Button>
          {zoom !== 1 && (
            <Button size="sm" variant="ghost" className="h-7 w-7 rounded-full p-0" aria-label="重置缩放" onClick={() => setZoom(1)}>
              <RotateCcw className="h-3.5 w-3.5" />
            </Button>
          )}
        </div>
        <Button size="sm" variant="outline" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setTransitForServer(defaultEntryServer)}>
          <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 节点接落地
        </Button>
        <Button size="sm" variant="outline" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "raw" })}>
          <Network className="h-3.5 w-3.5" aria-hidden="true" /> 多跳转发链
        </Button>
        <Button size="sm" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "node" })}>
          <Plus className="h-3.5 w-3.5" aria-hidden="true" /> 创建组网
        </Button>
        {onClose && (
          <Button size="sm" variant="outline" onClick={onClose}>
            <Minimize2 className="h-3.5 w-3.5" aria-hidden="true" /> 退出全屏
          </Button>
        )}
      </div>
    </header>
  ) : (
    <PageHeader
      title="网络拓扑"
      description="一张图看清服务器之间的组网线路、节点出口与端口转发状态，点击卡片或连线即可管理。"
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <Select
            aria-label="按服务器筛选拓扑"
            className="w-44"
            value={filterServerId}
            onChange={(e) => updateFilterServer(Number(e.target.value))}
          >
            <option value={0}>全部服务器（{servers.length}）</option>
            {servers.map((s) => (
              <option key={s.id} value={s.id}>{s.name}</option>
            ))}
          </Select>
          <Button
            variant="outline"
            disabled={!defaultEntryServer}
            onClick={() => defaultEntryServer && setTransitForServer(defaultEntryServer)}
          >
            <ArrowRightLeft className="h-4 w-4" aria-hidden="true" /> 节点接落地
          </Button>
          <Button
            variant="outline"
            disabled={!defaultEntryServer}
            onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "raw" })}
          >
            <Network className="h-4 w-4" aria-hidden="true" /> 多跳转发链
          </Button>
          <Button
            disabled={!defaultEntryServer}
            onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "node" })}
          >
            <Plus className="h-4 w-4" aria-hidden="true" /> 创建组网
          </Button>
        </div>
      }
    />
  );

  return (
    <div className={fullscreen ? "fixed inset-0 z-40 flex flex-col bg-background" : "space-y-5"}>
      {headerBar}
      <div className={fullscreen ? "flex-1 overflow-auto p-5" : undefined}>

      {loading ? (
        <div className="flex justify-center py-16"><Spinner /></div>
      ) : servers.length === 0 ? (
        <div className="rounded-2xl border border-dashed bg-card p-10 text-center text-sm text-muted-foreground">
          还没有服务器，请先前往 <Link to="/servers" className="text-primary underline">服务器</Link> 页面添加并接入节点。
        </div>
      ) : (
        <div className="space-y-5">
          <div className="min-w-0 space-y-5">
            {/* 主画布：跨机连线拓扑区 */}
            <div
              className="rounded-2xl border bg-card p-5"
              style={{
                backgroundImage: "radial-gradient(color-mix(in oklab, var(--color-border) 55%, transparent) 1px, transparent 1px)",
                backgroundSize: "20px 20px",
              }}
            >
              {/* 轻量图例 */}
              <div className="mb-4 flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
                <div className="flex flex-wrap items-center gap-4">
                  <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
                    <Waypoints className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                    跨机链路拓扑（{connectedEdges.length} 段连线）
                  </span>
                  <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-orange-500" />组网（代理接入）</span>
                  <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-emerald-500" />节点出口（换落地 IP）</span>
                  <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-slate-500" />端口转发（单跳 / 多跳）</span>
                </div>
                {filterServerId > 0 && !fullscreen && (
                  <button
                    type="button"
                    className="text-primary hover:underline"
                    onClick={() => updateFilterServer(0)}
                  >
                    显示全网全部服务器
                  </button>
                )}
              </div>

              {columns.length === 0 ? (
                <div className="rounded-xl border border-dashed bg-card/90 px-5 py-8 text-center">
                  <p className="text-sm font-medium text-foreground">
                    {filterServerId > 0 ? "当前服务器暂无拓扑连线" : "暂无拓扑连线"}
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    通过「多跳转发链」直接转发到目标地址，或为已有节点创建组网、接落地。
                  </p>
                </div>
              ) : (
                <div className="overflow-auto pb-2">
                  <div
                    ref={canvasRef}
                    className="relative origin-top-left transition-transform duration-150"
                    style={zoom !== 1 ? { transform: `scale(${zoom})`, width: `${100 / zoom}%` } : undefined}
                  >
                  {/* 动态 SVG 贝塞尔曲线层 */}
                  <svg
                    className="pointer-events-none absolute inset-0 z-0"
                    width={svgSize.w}
                    height={svgSize.h}
                    aria-hidden="true"
                  >
                    <defs>
                      {["#f97316", "#10b981", "#64748b", "#d97706", "#e11d48"].map((c) => (
                        <marker
                          key={c}
                          id={`arrow-${c.slice(1)}`}
                          viewBox="0 0 10 10"
                          refX="8"
                          refY="5"
                          markerWidth="6"
                          markerHeight="6"
                          orient="auto-start-reverse"
                        >
                          <path d="M 0 1 L 9 5 L 0 9 z" fill={c} />
                        </marker>
                      ))}
                    </defs>
                    {curves.map(({ edge, d }) => {
                      const st = edgeStroke(edge.kind, edge.tone);
                      const hi = isEdgeHighlighted(edge);
                      return (
                        <path
                          key={edge.id}
                          d={d}
                          fill="none"
                          stroke={st.stroke}
                          strokeWidth={hi ? 2.25 : 1.5}
                          strokeDasharray={st.dash}
                          opacity={hi ? 0.95 : 0.22}
                          markerEnd={`url(#arrow-${st.stroke.slice(1)})`}
                          className="transition-opacity duration-150"
                        />
                      );
                    })}
                  </svg>

                  {/* 可点击的曲线中点胶囊标签 */}
                  {curves.map(({ edge, mx, my }) => {
                    const st = edgeStroke(edge.kind, edge.tone);
                    const hi = isEdgeHighlighted(edge);
                    const isSel = selected?.type === "edge" && selected.edge.id === edge.id;
                    return (
                      <button
                        key={`lbl-${edge.id}`}
                        type="button"
                        style={{ left: mx, top: my }}
                        onMouseEnter={() => setHoveredId(edge.groupId)}
                        onMouseLeave={() => setHoveredId(null)}
                        onClick={() => setSelected({ type: "edge", edge })}
                        className={cn(
                          "absolute z-20 -translate-x-1/2 -translate-y-1/2 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium shadow-2xs transition-all",
                          st.pill,
                          hi ? "opacity-100" : "opacity-30",
                          isSel && "ring-2 ring-primary/40",
                        )}
                      >
                        {edge.label}
                      </button>
                    );
                  })}

                  {/* 分列泳道卡片：顶部对齐列标题，留足列间距避免中点标签压边 */}
                  <div
                    className={cn("relative z-10 grid items-start gap-x-36", columns.length >= 3 ? "min-w-[720px]" : "min-w-[520px]")}
                    style={{ gridTemplateColumns: `repeat(${columns.length}, minmax(180px, 1fr))` }}
                  >
                    {columns.map((col, ci) => (
                      <div key={ci} className="space-y-4">
                        <p className="px-1 text-xs font-medium text-muted-foreground">{colTitle(ci, columns.length)}</p>
                        <div className="space-y-4">
                          {col.map((node) => {
                            const hi = isNodeHighlighted(node);
                            const isSel = selected?.type === "node" && selected.node.id === node.id;
                            const Icon = node.kind === "server" ? ServerIcon : node.kind === "target" ? Network : Globe;
                            return (
                              <button
                                key={node.id}
                                ref={(el) => {
                                  if (el) cardRefs.current.set(node.id, el);
                                  else cardRefs.current.delete(node.id);
                                }}
                                type="button"
                                onMouseEnter={() => setHoveredId(node.id)}
                                onMouseLeave={() => setHoveredId(null)}
                                onClick={() => setSelected({ type: "node", node })}
                                className={cn(
                                  "w-full rounded-xl border bg-card p-3.5 text-left shadow-xs transition-all",
                                  hi ? "opacity-100" : "opacity-35",
                                  isSel ? "border-primary ring-2 ring-primary/25" : "border-border/80 hover:border-primary/45",
                                )}
                              >
                                <div className="flex items-center justify-between gap-2">
                                  <span className="inline-flex min-w-0 items-center gap-1.5 text-sm font-semibold">
                                    <Icon className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
                                    <span className="truncate">{node.title}</span>
                                  </span>
                                  {node.kind === "server" && (
                                    <span
                                      className={cn("h-2 w-2 shrink-0 rounded-full", node.online ? "bg-emerald-500" : "bg-muted-foreground/40")}
                                      title={node.online ? "在线" : "离线"}
                                    />
                                  )}
                                </div>
                                <p className="mt-1 truncate text-xs text-muted-foreground">{node.subtitle}</p>
                                {node.nodes && node.nodes.length > 0 && (
                                  <div className="mt-2 flex flex-wrap gap-1">
                                    {node.nodes.map((n) => (
                                      <span key={n.id} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                                        {PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase()} :{n.listen_port || n.port}
                                      </span>
                                    ))}
                                  </div>
                                )}
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    ))}
                  </div>
                  </div>
                </div>
              )}
            </div>

            {/* 下方：其余本机直连服务器网格，不拉多余连线 */}
            {standaloneServers.length > 0 && (
              <section className="space-y-2.5" aria-label="本机直连服务器">
                <div className="flex items-center justify-between">
                  <h2 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                    本机直接出网的服务器（{standaloneServers.length} 台 · 点击可配置中转或出口）
                  </h2>
                </div>
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {standaloneServers.map((s) => {
                    const snodes = allNodes.filter((n) => n.source === "deployed" && !n.revoked && n.server_id === s.id);
                    const tnode: TopoNode = {
                      id: `srv-${s.id}`,
                      kind: "server",
                      title: s.name,
                      subtitle: s.public_host || s.agent?.public_ipv4 || "待注册",
                      region: s.region,
                      online: s.agent_status === "online",
                      serverId: s.id,
                      nodes: snodes,
                    };
                    const isSel = selected?.type === "node" && selected.node.id === tnode.id;
                    return (
                      <button
                        key={s.id}
                        type="button"
                        onClick={() => setSelected({ type: "node", node: tnode })}
                        className={cn(
                          "rounded-xl border bg-card p-3.5 text-left transition-all hover:border-primary/45",
                          isSel ? "border-primary ring-2 ring-primary/20" : "border-border/75",
                        )}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate text-sm font-semibold">{s.name}</span>
                          <span className="inline-flex shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                            <span className={cn("h-2 w-2 rounded-full", s.agent_status === "online" ? "bg-emerald-500" : "bg-muted-foreground/40")} />
                            直连
                          </span>
                        </div>
                        <p className="mt-1 truncate text-xs text-muted-foreground">{tnode.subtitle}</p>
                        <div className="mt-2 flex flex-wrap gap-1">
                          {snodes.length > 0 ? (
                            snodes.map((n) => (
                              <span key={n.id} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                                {n.name} · :{n.listen_port || n.port}
                              </span>
                            ))
                          ) : (
                            <span className="text-[11px] text-muted-foreground">暂无部署节点</span>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              </section>
            )}
          </div>

          {/* 选中详情卡：置底不挤压拓扑画布宽度 */}
          {selected && (
            <aside className="rounded-2xl border bg-card p-4 shadow-xs" aria-label="拓扑选中详情">
              <div className="flex items-start justify-between gap-2 border-b pb-3">
                <div className="min-w-0">
                  <p className="text-xs font-medium text-muted-foreground">
                    {selected.type === "node"
                      ? selected.node.kind === "server"
                        ? "服务器"
                        : selected.node.kind === "external_egress"
                          ? "自定义出口"
                          : "外部目标"
                      : selected.edge.kind === "route"
                        ? "组网"
                        : selected.edge.kind === "exit"
                          ? "接落地"
                          : "端口转发"}
                  </p>
                  <h3 className="mt-0.5 truncate text-base font-semibold">
                    {selected.type === "node"
                      ? selected.node.title
                      : selected.edge.route?.name ?? selected.edge.egressProfile?.name ?? selected.edge.forward?.name ?? selected.edge.label}
                  </h3>
                </div>
                <Button size="sm" variant="ghost" className="h-8 w-8 p-0" aria-label="关闭详情" onClick={() => setSelected(null)}>
                  <X className="h-4 w-4" />
                </Button>
              </div>

              {selected.type === "node" && selected.node.kind === "server" && selected.node.serverId && (() => {
                const srv = serverById.get(selected.node.serverId!);
                if (!srv) return null;
                return (
                  <div className="mt-3 space-y-3 text-sm">
                    <div className="space-y-1 text-xs text-muted-foreground">
                      <p>地址：{srv.public_host || srv.agent?.public_ipv4 || "未设置"}</p>
                      <p>状态：{srv.agent_status === "online" ? "在线" : "离线"} · 已部署 {selected.node.nodes?.length ?? 0} 个节点</p>
                    </div>
                    {selected.node.nodes && selected.node.nodes.length > 0 && (
                      <div className="space-y-1.5">
                        <p className="text-xs font-medium text-muted-foreground">本机节点</p>
                        {selected.node.nodes.map((n) => (
                          <div key={n.id} className="flex items-center justify-between rounded-lg border bg-muted/30 px-2.5 py-1.5 text-xs">
                            <span className="truncate font-medium">{n.name}</span>
                            <span className="shrink-0 text-muted-foreground">{PROTOCOL_LABELS[n.protocol] ?? n.protocol} :{n.listen_port || n.port}</span>
                          </div>
                        ))}
                      </div>
                    )}
                    <div className="flex flex-wrap gap-2 pt-1">
                      <Button size="sm" onClick={() => setCreateForServer({ server: srv, mode: "node" })}>
                        <Route className="h-3.5 w-3.5" aria-hidden="true" /> 以此机为入口创建组网
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => setCreateForServer({ server: srv, mode: "raw" })}>
                        <Network className="h-3.5 w-3.5" aria-hidden="true" /> 以此机添加端口转发
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => setTransitForServer(srv)}>
                        <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 接另一台受管 VPS 落地
                      </Button>
                      <Link to={`/servers/${srv.id}?tab=routes&route_view=exit`} onClick={onClose}>
                        <Button size="sm" variant="outline">
                          前往接落地（SOCKS5 / 网卡）
                        </Button>
                      </Link>
                      <Link to={`/servers/${srv.id}?tab=routes`} onClick={onClose}>
                        <Button size="sm" variant="ghost">
                          <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" /> 进入该机节点线路
                        </Button>
                      </Link>
                    </div>
                  </div>
                );
              })()}

              {selected.type === "node" && selected.node.kind !== "server" && (
                <div className="mt-3 space-y-2 text-xs text-muted-foreground">
                  <p>{selected.node.subtitle}</p>
                </div>
              )}

              {selected.type === "edge" && selected.edge.route && (() => {
                const r = selected.edge.route!;
                return (
                  <div className="mt-3 space-y-3 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="text-muted-foreground">状态</span>
                      <Badge variant={r.stage === "applied" ? "outline" : "secondary"}>{ROUTE_STAGES[r.stage] ?? r.stage}</Badge>
                    </div>
                    <div className="space-y-1 rounded-lg bg-muted/40 p-2.5">
                      <p className="font-medium text-foreground">
                        {serverById.get(r.request.entry_server_id)?.name ?? `#${r.request.entry_server_id}`}
                        {r.request.ix_server_id > 0 && ` → ${serverById.get(r.request.ix_server_id)?.name ?? `#${r.request.ix_server_id}`}`}
                        {` → ${r.request.landing_node_id === 0 ? `${r.request.landing_host}:${r.request.landing_port}` : (r.landing_node_name ?? `节点 #${r.request.landing_node_id}`)}`}
                      </p>
                      <p className="break-all text-muted-foreground">
                        客户端接入：{r.request.advertise_host}:{r.request.entry_port}（{r.request.network === "both" ? "TCP + UDP" : "仅 TCP"}{r.request.landing_node_id === 0 ? " · 纯转发" : ""}）
                      </p>
                    </div>
                    {r.message && <p className="text-muted-foreground">{r.message}</p>}
                    <div className="flex flex-col gap-2 pt-1">
                      {r.request.landing_node_id > 0 && (
                        <Button size="sm" disabled={r.stage !== "applied" || copyRouteNode.isPending} onClick={() => copyRouteNode.mutate(r)}>
                          <Copy className="h-3.5 w-3.5" aria-hidden="true" /> 复制接入节点
                        </Button>
                      )}
                      {r.subscription_id && (
                        <Link to={`/subscriptions/${r.subscription_id}/edit`}>
                          <Button size="sm" variant="outline" className="w-full">查看线路订阅</Button>
                        </Link>
                      )}
                      {r.stage !== "applied" && (
                        <Button size="sm" variant="outline" disabled={retryRoute.isPending} onClick={() => retryRoute.mutate(r)}>
                          重试下发配置
                        </Button>
                      )}
                      <Button size="sm" variant="ghost" className="text-rose-600 hover:text-rose-700" onClick={() => setStoppingRoute(r)}>
                        停止并清理线路
                      </Button>
                    </div>
                  </div>
                );
              })()}

              {selected.type === "edge" && selected.edge.transit && (() => {
                const t = selected.edge.transit!;
                return (
                  <div className="mt-3 space-y-3 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="text-muted-foreground">状态</span>
                      <Badge variant="outline">{TRANSIT_STAGES[t.stage] ?? t.stage}</Badge>
                    </div>
                    <p className="text-muted-foreground">
                      客户端继续连接原节点「{selected.edge.egressNode?.name ?? `#${t.entry_node_id}`}」，出网经「{serverById.get(t.landing_server_id)?.name ?? `#${t.landing_server_id}`}」（{t.protocol === "ss2022" ? "SS-2022" : "WireGuard"}）。
                    </p>
                    <Link to={`/servers/${t.entry_server_id}?tab=routes&route_view=exit`} onClick={onClose}>
                      <Button size="sm" variant="outline" className="w-full">前往管理接落地</Button>
                    </Link>
                  </div>
                );
              })()}

              {selected.type === "edge" && selected.edge.egressProfile && selected.edge.egressNode && (
                <div className="mt-3 space-y-3 text-xs">
                  <p className="text-muted-foreground">
                    原节点「{selected.edge.egressNode.name}」已接落地「{selected.edge.egressProfile.name}」（{EGRESS_KIND[selected.edge.egressProfile.kind]} · v{selected.edge.egressProfile.current_revision}），客户端配置不变。
                  </p>
                  <Link to={`/servers/${selected.edge.egressProfile.server_id}?tab=routes&route_view=exit`} onClick={onClose}>
                    <Button size="sm" variant="outline" className="w-full">前往管理接落地</Button>
                  </Link>
                </div>
              )}

              {selected.type === "edge" && selected.edge.forward && selected.edge.forwardServer && (
                <div className="mt-3 space-y-3 text-xs">
                  <p className="text-muted-foreground">
                    端口转发：{selected.edge.forward.config.network.toUpperCase()} :{selected.edge.forward.config.listen_port} → {selected.edge.forward.config.target_host}:{selected.edge.forward.config.target_port}
                  </p>
                  <Link to={`/servers/${selected.edge.forwardServer.id}?tab=routes&route_view=ports`}>
                    <Button size="sm" variant="outline" className="w-full">前往管理端口转发</Button>
                  </Link>
                </div>
              )}
            </aside>
          )}
        </div>
      )}

      {createForServer && (
        <RouteEditor
          key={createForServer.server.id}
          server={createForServer.server}
          servers={servers}
          mode={createForServer.mode}
          onClose={() => setCreateForServer(null)}
          onSaved={() => {
            setCreateForServer(null);
            refreshAll();
          }}
        />
      )}

      {transitForServer && (
        <ManagedTransitDialog
          key={transitForServer.id}
          server={transitForServer}
          onClose={() => setTransitForServer(null)}
          onSaved={() => {
            setTransitForServer(null);
            refreshAll();
          }}
        />
      )}

      <Confirm
        open={Boolean(stoppingRoute)}
        onClose={() => setStoppingRoute(null)}
        onConfirm={() => stoppingRoute && stopRoute.mutate(stoppingRoute)}
        loading={stopRoute.isPending}
        destructive
        title={`停止线路 · ${stoppingRoute?.name ?? ""}`}
        description="关闭入口转发并按顺序清理中转段；落地节点继续保留，本线路订阅将不再输出接入节点。"
      />
      </div>
    </div>
  );
}
