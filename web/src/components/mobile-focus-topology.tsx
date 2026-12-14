import * as React from "react";
import {
  ArrowLeft,
  ArrowRightLeft,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Globe,
  LayoutGrid,
  MoreHorizontal,
  Network,
  Plus,
  SlidersHorizontal,
  Waypoints,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { Button, Spinner } from "@/components/ui";
import {
  EGRESS_KIND,
  edgeStroke,
  portDestPillClass,
  portDotClass,
  type CanvasEdge,
  type CanvasNode,
  type EdgeKind,
  type PortSlot,
  type Selection,
  type Tone,
} from "@/components/infinite-topology-canvas";

interface FocusBranch {
  id: string;
  node: CanvasNode;
  kind: EdgeKind;
  tone: Tone;
  portCount: number;
  label: string;
  edge: CanvasEdge;
  ports: number[];
  nextHopPreview?: string;
}

interface FocusCurve {
  id: string;
  d: string;
  mx: number;
  my: number;
  stroke: string;
  dash?: string;
  badgeClass: string;
  strokeWidth: number;
  label: string;
  edge?: CanvasEdge;
  isClientEntry?: boolean;
}

function summarizeEdgeLabel(kind: EdgeKind, edges: CanvasEdge[], portCount: number): string {
  const first = edges[0];
  if (kind === "route") {
    const port = first?.route?.request.entry_port;
    if (edges.length > 1) return `${edges.length} 条组网`;
    if (first?.label?.includes("中转")) return "中转 → 落地";
    return port ? `:${port} 组网` : first?.label || "组网转发";
  }
  if (kind === "exit") {
    if (first?.egressProfile) {
      const k = EGRESS_KIND[first.egressProfile.kind];
      return portCount > 1 ? `${portCount}口 · ${k}` : `${k} 落地`;
    }
    if (first?.transit) {
      const p = first.transit.protocol === "ss2022" ? "SS-2022" : "WireGuard";
      return portCount > 1 ? `${portCount}口 · ${p}` : `${p} 落地`;
    }
    return portCount > 1 ? `${portCount}口接落地` : "接落地";
  }
  if (kind === "forward") {
    if (edges.length > 1) return `${edges.length} 条转发`;
    return first?.forward ? `:${first.forward.config.listen_port} 转发` : "端口转发";
  }
  return portCount > 1 ? `${portCount}口直连` : "本机直连";
}

function mergeTone(edges: CanvasEdge[]): Tone {
  if (edges.some((e) => e.tone === "error")) return "error";
  if (edges.some((e) => e.tone === "pending")) return "pending";
  return "ok";
}

// 手机端方案 2：焦点星图 / 逐跳钻取图（Ego-Centric Focus Graph）
// 一屏聚焦 1 台中心服务器，清晰展示「上游来源 → 中心焦点机 → 下游去向」三段零交叉弧线图；
// 支持顶部横向服务器条秒切焦点，点击任意上下游受管服务器逐跳钻取并记录面包屑轨迹，展开逐端口或点击连线原地改出口。
export function MobileFocusTopology({
  visibleNodes,
  visibleEdges,
  focusServerId,
  onChangeFocusServer,
  loading,
  selected,
  onSelect,
  onSwitchCanvas,
  onClose,
  onCreateRoute,
  onCreateTransit,
  hasEntryServer,
}: {
  visibleNodes: CanvasNode[];
  visibleEdges: CanvasEdge[];
  focusServerId: number;
  onChangeFocusServer: (serverId: number) => void;
  loading: boolean;
  selected: Selection;
  onSelect: (sel: Selection) => void;
  onSwitchCanvas: () => void;
  onClose: () => void;
  onCreateRoute: () => void;
  onCreateTransit: () => void;
  hasEntryServer: boolean;
}) {
  const [menuOpen, setMenuOpen] = React.useState(false);
  const [portsExpanded, setPortsExpanded] = React.useState(false);
  const [showAllPorts, setShowAllPorts] = React.useState(false);
  // 钻取路径栈（记录服务器 ID），用户从下游卡片下钻时累积，可随时一键点回上一跳
  const [trail, setTrail] = React.useState<number[]>(() => (focusServerId > 0 ? [focusServerId] : []));

  const stageRef = React.useRef<HTMLDivElement | null>(null);
  const centerRef = React.useRef<HTMLDivElement | null>(null);
  const clientRef = React.useRef<HTMLDivElement | null>(null);
  const upRefs = React.useRef<Record<string, HTMLButtonElement | null>>({});
  const downRefs = React.useRef<Record<string, HTMLButtonElement | null>>({});
  const chipRefs = React.useRef<Record<number, HTMLButtonElement | null>>({});

  const [curves, setCurves] = React.useState<FocusCurve[]>([]);
  const [stageSize, setStageSize] = React.useState<{ w: number; h: number }>({ w: 0, h: 0 });

  // 按 Esc 优先收起右上角菜单
  React.useEffect(() => {
    if (!menuOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        setMenuOpen(false);
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [menuOpen]);

  // 切换焦点服务器时收起逐端口列表，避免新卡片高度突变
  React.useEffect(() => {
    setPortsExpanded(false);
    setShowAllPorts(false);
    const chip = chipRefs.current[focusServerId];
    if (chip) {
      chip.scrollIntoView({ behavior: "smooth", inline: "center", block: "nearest" });
    }
  }, [focusServerId]);

  // 索引全网节点与边
  const nodeById = React.useMemo(() => new Map(visibleNodes.map((n) => [n.id, n])), [visibleNodes]);
  const edgeById = React.useMemo(() => new Map(visibleEdges.map((e) => [e.id, e])), [visibleEdges]);

  const serverNodes = React.useMemo(() => {
    const list = visibleNodes.filter((n) => n.kind === "server" && n.serverId);
    // 有跨机关系的服务器靠前，保持稳定排序不随点击抖动
    const hasCross = new Set<string>();
    for (const e of visibleEdges) {
      if (e.kind !== "direct") {
        hasCross.add(e.from);
        hasCross.add(e.to);
      }
    }
    return [...list].sort((a, b) => {
      const ac = hasCross.has(a.id) ? 0 : 1;
      const bc = hasCross.has(b.id) ? 0 : 1;
      return ac - bc || (a.serverId ?? 0) - (b.serverId ?? 0);
    });
  }, [visibleNodes, visibleEdges]);

  const activeServerNode = React.useMemo(() => {
    return nodeById.get(`srv-${focusServerId}`) ?? serverNodes[0] ?? null;
  }, [nodeById, focusServerId, serverNodes]);

  // 同步外部初始 focusServerId 变更到钻取栈
  React.useEffect(() => {
    if (!activeServerNode?.serverId) return;
    const sid = activeServerNode.serverId;
    setTrail((prev) => (prev.length === 0 ? [sid] : prev[prev.length - 1] === sid ? prev : [sid]));
  }, [activeServerNode?.serverId]);

  const jumpToServer = React.useCallback(
    (serverId: number, mode: "reset" | "drill" | "crumb") => {
      setMenuOpen(false);
      onSelect(null);
      if (mode === "drill") {
        setTrail((prev) => {
          const idx = prev.indexOf(serverId);
          if (idx >= 0) return prev.slice(0, idx + 1);
          return [...prev.slice(-4), serverId];
        });
      } else if (mode === "crumb") {
        setTrail((prev) => {
          const idx = prev.indexOf(serverId);
          return idx >= 0 ? prev.slice(0, idx + 1) : [serverId];
        });
      } else {
        setTrail([serverId]);
      }
      onChangeFocusServer(serverId);
    },
    [onChangeFocusServer, onSelect],
  );

  // 计算当前焦点机的直接上游分支与直接下游分支（零交叉星形拓扑）
  const { upstreams, downstreams, roleText, roleTone } = React.useMemo(() => {
    if (!activeServerNode) {
      return { upstreams: [] as FocusBranch[], downstreams: [] as FocusBranch[], roleText: "", roleTone: "" };
    }
    const cid = activeServerNode.id;

    // 1. 直接上游（谁把流量转发到本机）
    const inGroups = new Map<string, CanvasEdge[]>();
    for (const e of visibleEdges) {
      if (e.to !== cid || e.from === cid || e.kind === "direct") continue;
      const arr = inGroups.get(e.from) ?? [];
      arr.push(e);
      inGroups.set(e.from, arr);
    }
    const builtUp: FocusBranch[] = [];
    for (const [srcId, arr] of inGroups) {
      const srcNode = nodeById.get(srcId);
      if (!srcNode) continue;
      const kind = arr[0].kind;
      const portCount = arr.reduce((sum, e) => sum + (e.bundledNodes?.length ?? 1), 0);
      const ports = arr
        .map((e) => e.route?.request.entry_port || e.egressNode?.listen_port || e.egressNode?.port || e.forward?.config.listen_port || 0)
        .filter((p) => p > 0);
      builtUp.push({
        id: `up-${srcId}`,
        node: srcNode,
        kind,
        tone: mergeTone(arr),
        portCount,
        label: summarizeEdgeLabel(kind, arr, portCount),
        edge: arr[0],
        ports,
      });
    }

    // 2. 直接下游（本机把流量送到哪：跨机组网、外部/受管落地、端口转发、本机直连）
    const outGroups = new Map<string, CanvasEdge[]>();
    for (const e of visibleEdges) {
      if (e.from !== cid || e.to === cid) continue;
      const key = `${e.to}::${e.kind}`;
      const arr = outGroups.get(key) ?? [];
      arr.push(e);
      outGroups.set(key, arr);
    }

    // 预先统计每台受管服务器自己的跨机下游，便于展示「下一跳 → 🇺🇸 美国-测试04」提示
    const crossNextOf = new Map<string, string[]>();
    for (const e of visibleEdges) {
      if (e.kind === "direct") continue;
      const dst = nodeById.get(e.to);
      if (!dst) continue;
      const arr = crossNextOf.get(e.from) ?? [];
      if (!arr.includes(dst.title)) arr.push(dst.title);
      crossNextOf.set(e.from, arr);
    }

    const builtDown: FocusBranch[] = [];
    for (const [groupKey, arr] of outGroups) {
      const first = arr[0];
      const dstNode = nodeById.get(first.to);
      if (!dstNode) continue;
      const kind = first.kind;
      const allNodes = arr.flatMap((e) => (e.bundledNodes?.length ? e.bundledNodes : e.egressNode ? [e.egressNode] : []));
      const portCount =
        kind === "direct" || kind === "exit"
          ? Math.max(allNodes.length, arr.length)
          : arr.length;
      const ports =
        kind === "direct" || kind === "exit"
          ? allNodes.map((n) => n.listen_port || n.port).filter((p) => p > 0)
          : arr
              .map((e) => e.route?.request.entry_port || e.forward?.config.listen_port || 0)
              .filter((p) => p > 0);
      const syntheticEdge: CanvasEdge =
        arr.length === 1
          ? first
          : {
              ...first,
              id: `focus-down-${groupKey}`,
              groupId: `focus-down-${groupKey}`,
              label: summarizeEdgeLabel(kind, arr, portCount),
              bundledNodes: allNodes.length > 0 ? allNodes : first.bundledNodes,
            };
      const nextHops = dstNode.kind === "server" ? crossNextOf.get(dstNode.id) : undefined;
      const nextHopPreview =
        nextHops && nextHops.length > 0
          ? nextHops.length === 1
            ? `继续 → ${nextHops[0]}`
            : `继续 → ${nextHops[0]} 等 ${nextHops.length} 处`
          : undefined;

      builtDown.push({
        id: `down-${groupKey}`,
        node: dstNode,
        kind,
        tone: mergeTone(arr),
        portCount,
        label: summarizeEdgeLabel(kind, arr, portCount),
        edge: syntheticEdge,
        ports,
        nextHopPreview,
      });
    }

    const kindRank: Record<EdgeKind, number> = { route: 0, exit: 1, forward: 2, direct: 3 };
    builtDown.sort((a, b) => kindRank[a.kind] - kindRank[b.kind] || a.node.title.localeCompare(b.node.title));

    const hasCrossOut = builtDown.some((b) => b.kind !== "direct");
    const hasCrossIn = builtUp.length > 0;
    let role = "直连节点";
    let toneCls = "bg-muted text-muted-foreground";
    if (hasCrossIn && hasCrossOut) {
      role = "中转节点";
      toneCls = "bg-orange-500/12 text-orange-700 dark:text-orange-300";
    } else if (hasCrossOut) {
      role = "接入入口";
      toneCls = "bg-primary/12 text-primary";
    } else if (hasCrossIn) {
      role = "落地节点";
      toneCls = "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300";
    }

    return { upstreams: builtUp, downstreams: builtDown, roleText: role, roleTone: toneCls };
  }, [activeServerNode, visibleEdges, nodeById]);

  // 精确测量上游、中心、下游卡片相对画布的位置，计算零误差三次贝塞尔曲线
  const measureAndBuildCurves = React.useCallback(() => {
    const stage = stageRef.current;
    const center = centerRef.current;
    if (!stage || !center) return;
    const sr = stage.getBoundingClientRect();
    const cr = center.getBoundingClientRect();
    const w = Math.round(sr.width);
    const h = Math.round(sr.height);
    setStageSize((prev) => (prev.w === w && prev.h === h ? prev : { w, h }));

    const cx = cr.left - sr.left;
    const cy = cr.top - sr.top;
    const cw = cr.width;
    const ch = cr.height;

    const nextCurves: FocusCurve[] = [];

    // 上游汇聚曲线（或客户端接入引导线）
    if (upstreams.length === 0) {
      const cli = clientRef.current;
      if (cli) {
        const r = cli.getBoundingClientRect();
        const x1 = r.left - sr.left + r.width / 2;
        const y1 = r.top - sr.top + r.height;
        const x2 = cx + cw / 2;
        const y2 = cy;
        const d = `M ${x1} ${y1} L ${x2} ${y2}`;
        nextCurves.push({
          id: "client-entry",
          d,
          mx: Math.round((x1 + x2) / 2),
          my: Math.round((y1 + y2) / 2),
          stroke: "#94a3b8",
          dash: "4 4",
          badgeClass: "",
          strokeWidth: 2,
          label: "",
          isClientEntry: true,
        });
      }
    } else {
      const total = upstreams.length;
      upstreams.forEach((b, idx) => {
        const el = upRefs.current[b.id];
        if (!el) return;
        const r = el.getBoundingClientRect();
        const x1 = r.left - sr.left + r.width / 2;
        const y1 = r.top - sr.top + r.height;
        const spread = Math.min(cw * 0.45, Math.max(0, (total - 1) * 64));
        const x2 = cx + cw / 2 + (total > 1 ? ((idx / (total - 1)) - 0.5) * spread : 0);
        const y2 = cy;
        const dy = Math.max(24, Math.abs(y2 - y1) * 0.5);
        const cy1 = y1 + dy;
        const cy2 = y2 - dy;
        const d = `M ${x1} ${y1} C ${x1} ${cy1}, ${x2} ${cy2}, ${x2} ${y2}`;
        const mx = Math.round(0.125 * x1 + 0.375 * x1 + 0.375 * x2 + 0.125 * x2);
        const my = Math.round(0.125 * y1 + 0.375 * cy1 + 0.375 * cy2 + 0.125 * y2);
        const st = edgeStroke(b.kind, b.tone);
        nextCurves.push({
          id: b.id,
          d,
          mx,
          my,
          stroke: st.stroke,
          dash: st.dash,
          badgeClass: st.badge,
          strokeWidth: b.portCount >= 5 ? 3.8 : b.portCount >= 2 ? 3 : 2.4,
          label: b.label,
          edge: b.edge,
        });
      });
    }

    // 下游发散曲线
    const dTotal = downstreams.length;
    downstreams.forEach((b, idx) => {
      const el = downRefs.current[b.id];
      if (!el) return;
      const r = el.getBoundingClientRect();
      const spread = Math.min(cw * 0.52, Math.max(0, (dTotal - 1) * 68));
      const x1 = cx + cw / 2 + (dTotal > 1 ? ((idx / (dTotal - 1)) - 0.5) * spread : 0);
      const y1 = cy + ch;
      const x2 = r.left - sr.left + r.width / 2;
      const y2 = r.top - sr.top;
      const dy = Math.max(24, Math.abs(y2 - y1) * 0.5);
      const cy1 = y1 + dy;
      const cy2 = y2 - dy;
      const d = `M ${x1} ${y1} C ${x1} ${cy1}, ${x2} ${cy2}, ${x2} ${y2}`;
      const mx = Math.round(0.125 * x1 + 0.375 * x1 + 0.375 * x2 + 0.125 * x2);
      const my = Math.round(0.125 * y1 + 0.375 * cy1 + 0.375 * cy2 + 0.125 * y2);
      const st = edgeStroke(b.kind, b.tone);
      nextCurves.push({
        id: b.id,
        d,
        mx,
        my,
        stroke: st.stroke,
        dash: st.dash,
        badgeClass: st.badge,
        strokeWidth: b.portCount >= 5 ? 4 : b.portCount >= 2 ? 3 : 2.4,
        label: b.label,
        edge: b.edge,
      });
    });

    setCurves(nextCurves);
  }, [upstreams, downstreams]);

  React.useLayoutEffect(() => {
    measureAndBuildCurves();
    const stage = stageRef.current;
    const center = centerRef.current;
    if (!stage || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => measureAndBuildCurves());
    ro.observe(stage);
    if (center) ro.observe(center);
    return () => ro.disconnect();
  }, [measureAndBuildCurves, portsExpanded, showAllPorts, activeServerNode?.id]);

  // 中心卡的逐端口明细统计
  const centerSlots: PortSlot[] = activeServerNode?.portSlots ?? [];
  const routeSlotsCount = centerSlots.filter((s) => s.destKind === "route").length;
  const exitSlotsCount = centerSlots.filter((s) => s.destKind === "exit").length;
  const fwdSlotsCount = centerSlots.filter((s) => s.destKind === "forward").length;
  const directSlotsCount = centerSlots.filter((s) => s.destKind === "direct").length;
  const displayedSlots = showAllPorts ? centerSlots : centerSlots.slice(0, 6);

  const handleSelectPortSlot = (slot: PortSlot) => {
    setMenuOpen(false);
    const directEdge = edgeById.get(slot.edgeId);
    if (directEdge) {
      onSelect({ type: "edge", edge: directEdge });
      return;
    }
    // 被聚合的直连/落地端口，回退查找所属聚合边或直接打开服务器详情
    const bundled = visibleEdges.find(
      (e) =>
        e.from === activeServerNode?.id &&
        ((slot.node && (e.egressNode?.id === slot.node.id || e.bundledNodes?.some((bn) => bn.id === slot.node?.id))) ||
          e.groupId === slot.edgeGroupId),
    );
    if (bundled) {
      onSelect({ type: "edge", edge: bundled });
    } else if (activeServerNode) {
      onSelect({ type: "node", node: activeServerNode });
    }
  };

  return (
    <div
      className="relative flex h-full flex-col bg-background"
      style={{
        backgroundImage: "radial-gradient(color-mix(in oklab, var(--color-border) 75%, transparent) 1.25px, transparent 1.25px)",
        backgroundSize: "22px 22px",
      }}
      onClick={() => {
        setMenuOpen(false);
        if (selected) onSelect(null);
      }}
    >
      {/* 顶部紧凑双行导航：操作顶栏 + 横向服务器焦点条 */}
      <div
        className="relative z-30 shrink-0 border-b border-border/60 bg-background/92 px-3 pt-[calc(0.5rem+env(safe-area-inset-top))] pb-2 backdrop-blur-md"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2">
          <Button size="sm" variant="outline" className="h-9 w-9 shrink-0 rounded-xl p-0" aria-label="退出全屏" onClick={onClose}>
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
          </Button>

          {/* 钻取面包屑（有钻取时可一键点回上一跳；无钻取时展示精简标题） */}
          <div className="flex min-w-0 flex-1 items-center justify-center overflow-x-auto no-scrollbar">
            {trail.length > 1 ? (
              <nav aria-label="拓扑钻取路径" className="flex items-center gap-0.5 text-xs">
                {trail.map((sid, idx) => {
                  const n = nodeById.get(`srv-${sid}`);
                  if (!n) return null;
                  const isLast = idx === trail.length - 1;
                  return (
                    <React.Fragment key={`${sid}-${idx}`}>
                      {idx > 0 && <ChevronRight className="h-3 w-3 shrink-0 text-muted-foreground/70" aria-hidden="true" />}
                      <button
                        type="button"
                        onClick={() => !isLast && jumpToServer(sid, "crumb")}
                        className={cn(
                          "max-w-[92px] truncate rounded-md px-1.5 py-0.5 transition-colors",
                          isLast
                            ? "font-semibold text-foreground"
                            : "text-muted-foreground hover:bg-muted hover:text-foreground",
                        )}
                      >
                        {n.title}
                      </button>
                    </React.Fragment>
                  );
                })}
              </nav>
            ) : (
              <div className="flex items-center gap-1.5 text-sm font-semibold">
                <Waypoints className="h-4 w-4 text-primary" aria-hidden="true" />
                <span>焦点拓扑</span>
              </div>
            )}
          </div>

          <Button
            size="sm"
            variant={menuOpen ? "secondary" : "ghost"}
            className="h-9 w-9 shrink-0 rounded-xl p-0"
            aria-label="拓扑操作菜单"
            onClick={() => setMenuOpen((v) => !v)}
          >
            <MoreHorizontal className="h-4 w-4" />
          </Button>
        </div>

        {/* 横向可滑动服务器焦点切换条 */}
        {serverNodes.length > 1 && (
          <div className="mt-2 -mx-3 flex items-center gap-1.5 overflow-x-auto px-3 pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
            {serverNodes.map((sn) => {
              const sid = sn.serverId!;
              const active = sid === activeServerNode?.serverId;
              const pCount = sn.portSlots?.length ?? 0;
              return (
                <button
                  key={sn.id}
                  ref={(el) => {
                    chipRefs.current[sid] = el;
                  }}
                  type="button"
                  onClick={() => jumpToServer(sid, "reset")}
                  className={cn(
                    "inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium transition-all",
                    active
                      ? "border-primary bg-primary text-primary-foreground shadow-xs"
                      : "border-border/80 bg-card text-foreground hover:border-border",
                  )}
                >
                  <span
                    className={cn(
                      "h-1.5 w-1.5 shrink-0 rounded-full",
                      active
                        ? sn.online
                          ? "bg-emerald-300"
                          : "bg-primary-foreground/60"
                        : sn.online
                          ? "bg-emerald-500"
                          : "bg-muted-foreground/45",
                    )}
                  />
                  <span>{sn.title}</span>
                  {pCount > 0 && (
                    <span
                      className={cn(
                        "rounded-full px-1 text-[10px] tabular-nums",
                        active ? "bg-primary-foreground/20 text-primary-foreground" : "bg-muted text-muted-foreground",
                      )}
                    >
                      {pCount}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        )}

        {/* 右上角紧凑菜单 */}
        {menuOpen && (
          <div className="mt-2 grid grid-cols-2 gap-1.5 rounded-2xl border bg-card/98 p-2 shadow-lift">
            <Button
              size="sm"
              variant="outline"
              className="justify-start rounded-xl"
              disabled={!hasEntryServer}
              onClick={() => {
                setMenuOpen(false);
                onCreateTransit();
              }}
            >
              <ArrowRightLeft className="h-3.5 w-3.5" /> 节点接落地
            </Button>
            <Button
              size="sm"
              className="justify-start rounded-xl"
              disabled={!hasEntryServer}
              onClick={() => {
                setMenuOpen(false);
                onCreateRoute();
              }}
            >
              <Plus className="h-3.5 w-3.5" /> 创建组网
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="col-span-2 justify-center rounded-xl"
              onClick={() => {
                setMenuOpen(false);
                onSwitchCanvas();
              }}
            >
              <LayoutGrid className="h-3.5 w-3.5" /> 切换至自由缩放画布
            </Button>
          </div>
        )}
      </div>

      {/* 主体：三段式「上游 → 中心焦点机 → 下游去向」高清星图 */}
      <div
        className={cn(
          "min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pt-4",
          selected ? "pb-[calc(50dvh+env(safe-area-inset-bottom))]" : "pb-[calc(4.5rem+env(safe-area-inset-bottom))]",
        )}
      >
        {loading ? (
          <div className="flex h-64 items-center justify-center"><Spinner /></div>
        ) : !activeServerNode ? (
          <div className="flex h-64 items-center justify-center text-sm text-muted-foreground">暂无服务器拓扑</div>
        ) : (
          <div ref={stageRef} className="relative mx-auto flex min-h-[calc(100%-1rem)] max-w-md flex-col items-center justify-center gap-14 py-2">
            {/* SVG 弧线层（z-10，100% 锐利，无任何毛玻璃遮挡） */}
            {stageSize.w > 0 && stageSize.h > 0 && (
              <svg
                width={stageSize.w}
                height={stageSize.h}
                className="pointer-events-none absolute inset-0 z-10 overflow-visible"
                aria-hidden="true"
              >
                <defs>
                  {["#f97316", "#10b981", "#64748b", "#94a3b8", "#d97706", "#e11d48"].map((c) => (
                    <marker
                      key={c}
                      id={`focus-arrow-${c.slice(1)}`}
                      viewBox="0 0 10 10"
                      refX="8"
                      refY="5"
                      markerWidth="5.5"
                      markerHeight="5.5"
                      orient="auto-start-reverse"
                    >
                      <path d="M 0 1 L 9 5 L 0 9 z" fill={c} />
                    </marker>
                  ))}
                </defs>
                {curves.map((c) => {
                  const isSelEdge = selected?.type === "edge" && c.edge && selected.edge.id === c.edge.id;
                  return (
                    <g key={c.id}>
                      {c.edge && (
                        <path
                          d={c.d}
                          fill="none"
                          stroke="transparent"
                          strokeWidth={20}
                          className="pointer-events-auto cursor-pointer"
                          onClick={(ev) => {
                            ev.stopPropagation();
                            setMenuOpen(false);
                            onSelect({ type: "edge", edge: c.edge! });
                          }}
                        />
                      )}
                      <path
                        d={c.d}
                        fill="none"
                        stroke={c.stroke}
                        strokeWidth={isSelEdge ? c.strokeWidth + 1.2 : c.strokeWidth}
                        strokeDasharray={c.dash}
                        strokeLinecap="round"
                        opacity={c.isClientEntry ? 0.7 : 0.95}
                        markerEnd={`url(#focus-arrow-${c.stroke.slice(1)})`}
                      />
                    </g>
                  );
                })}
              </svg>
            )}

            {/* 弧线正中胶囊标签（z-30，可点击直接编辑组网或改出口） */}
            {curves.map((c) => {
              if (!c.label || !c.edge) return null;
              const isSelEdge = selected?.type === "edge" && selected.edge.id === c.edge.id;
              return (
                <button
                  key={`pill-${c.id}`}
                  type="button"
                  onClick={(ev) => {
                    ev.stopPropagation();
                    setMenuOpen(false);
                    onSelect({ type: "edge", edge: c.edge! });
                  }}
                  style={{ left: c.mx, top: c.my }}
                  className={cn(
                    "absolute z-30 -translate-x-1/2 -translate-y-1/2 whitespace-nowrap rounded-full border px-2 py-0.5 text-[11px] font-semibold shadow-xs transition-transform active:scale-95",
                    c.badgeClass,
                    isSelEdge && "ring-2 ring-primary/40",
                  )}
                >
                  {c.label}
                </button>
              );
            })}

            {/* ① 上游来源区 */}
            <div className="relative z-20 flex w-full flex-col items-center">
              {upstreams.length === 0 ? (
                <div
                  ref={clientRef}
                  className="inline-flex items-center gap-2 rounded-full border border-dashed border-border bg-card px-3.5 py-1.5 text-xs font-medium text-muted-foreground shadow-2xs"
                >
                  <span className="h-2 w-2 rounded-full bg-primary/70" />
                  <span>客户端接入</span>
                </div>
              ) : (
                <div
                  className={cn(
                    "w-full",
                    upstreams.length === 1 ? "flex justify-center" : "grid grid-cols-2 gap-2.5",
                  )}
                >
                  {upstreams.map((b) => (
                    <button
                      key={b.id}
                      ref={(el) => {
                        upRefs.current[b.id] = el;
                      }}
                      type="button"
                      onClick={(ev) => {
                        ev.stopPropagation();
                        setMenuOpen(false);
                        if (b.node.kind === "server" && b.node.serverId) {
                          jumpToServer(b.node.serverId, "drill");
                        } else {
                          onSelect({ type: "edge", edge: b.edge });
                        }
                      }}
                      className={cn(
                        "flex flex-col rounded-2xl border border-border/80 bg-card px-3 py-2.5 text-left shadow-xs transition-all active:scale-[0.98]",
                        upstreams.length === 1 && "w-[252px]",
                      )}
                    >
                      <div className="flex items-center justify-between gap-1.5">
                        <span className="inline-flex items-center gap-1.5 text-[10px] font-medium text-muted-foreground">
                          <span
                            className={cn(
                              "h-2 w-2 shrink-0 rounded-full",
                              b.node.online ? "bg-emerald-500" : "bg-muted-foreground/45",
                            )}
                          />
                          上游入口
                        </span>
                        {b.node.kind === "server" && (
                          <span className="inline-flex items-center gap-0.5 text-[10px] font-medium text-primary">
                            切焦点 <ArrowUpRight className="h-3 w-3" aria-hidden="true" />
                          </span>
                        )}
                      </div>
                      <p className="mt-1 truncate text-[13px] font-bold text-foreground">{b.node.title}</p>
                      <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{b.node.subtitle}</p>
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* ② 中心高清焦点机（全场绝对视觉中心） */}
            <div
              ref={centerRef}
              onClick={(ev) => ev.stopPropagation()}
              className="relative z-20 w-full max-w-[356px] rounded-2xl border-2 border-primary/70 bg-card p-3.5 shadow-md ring-4 ring-primary/10"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span
                      className={cn(
                        "h-2.5 w-2.5 shrink-0 rounded-full",
                        activeServerNode.online ? "bg-emerald-500" : "bg-muted-foreground/45",
                      )}
                    />
                    <h2 className="truncate text-[15px] font-bold tracking-tight text-foreground">
                      {activeServerNode.title}
                    </h2>
                    <span className={cn("shrink-0 rounded-full px-2 py-0.5 text-[10px] font-semibold", roleTone)}>
                      {roleText}
                    </span>
                  </div>
                  <p className="mt-1 truncate text-xs text-muted-foreground">
                    {activeServerNode.subtitle} · {centerSlots.length} 个监听端口
                  </p>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  className="h-8 shrink-0 rounded-xl px-2.5 text-xs"
                  onClick={() => {
                    setMenuOpen(false);
                    onSelect({ type: "node", node: activeServerNode });
                  }}
                >
                  <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 管理
                </Button>
              </div>

              {/* 端口去向构成 + 逐端口展开按钮 */}
              <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5">
                <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                  {routeSlotsCount > 0 && (
                    <span className="inline-flex items-center gap-1 rounded-full bg-orange-500/12 px-2 py-0.5 font-medium text-orange-700 dark:text-orange-300">
                      <span className="h-1.5 w-1.5 rounded-full bg-orange-500" />
                      {routeSlotsCount} 组网
                    </span>
                  )}
                  {exitSlotsCount > 0 && (
                    <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/12 px-2 py-0.5 font-medium text-emerald-700 dark:text-emerald-300">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
                      {exitSlotsCount} 落地
                    </span>
                  )}
                  {fwdSlotsCount > 0 && (
                    <span className="inline-flex items-center gap-1 rounded-full bg-slate-500/12 px-2 py-0.5 font-medium text-slate-700 dark:text-slate-300">
                      <span className="h-1.5 w-1.5 rounded-full bg-slate-500" />
                      {fwdSlotsCount} 转发
                    </span>
                  )}
                  {directSlotsCount > 0 && (
                    <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-0.5 font-medium text-muted-foreground">
                      <span className="h-1.5 w-1.5 rounded-full bg-slate-400" />
                      {directSlotsCount} 直连
                    </span>
                  )}
                  {centerSlots.length === 0 && (
                    <span className="text-muted-foreground">暂无已部署监听端口</span>
                  )}
                </div>

                {centerSlots.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setPortsExpanded((v) => !v)}
                    className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs font-medium text-primary hover:bg-primary/8"
                  >
                    {portsExpanded ? (
                      <>
                        收起端口 <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" />
                      </>
                    ) : (
                      <>
                        展开端口 <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
                      </>
                    )}
                  </button>
                )}
              </div>

              {/* 可展开的逐端口明细（点单端口原地换出口/看组网） */}
              {portsExpanded && centerSlots.length > 0 && (
                <div className="mt-2.5 space-y-1.5 border-t border-border/60 pt-2.5">
                  {displayedSlots.map((slot) => (
                    <button
                      key={slot.key}
                      type="button"
                      onClick={() => handleSelectPortSlot(slot)}
                      className="flex w-full items-center justify-between gap-2 rounded-xl border border-border/70 bg-muted/30 px-2.5 py-2 text-left transition-colors hover:bg-muted/60 active:scale-[0.99]"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <span className={cn("h-2 w-2 shrink-0 rounded-full", portDotClass(slot.destKind, slot.tone))} />
                        <span className="shrink-0 font-mono text-xs font-semibold tabular-nums text-foreground">
                          :{slot.port}
                        </span>
                        <span className="truncate text-xs text-muted-foreground">{slot.protocol}</span>
                      </div>
                      <span
                        className={cn(
                          "max-w-[54%] shrink-0 truncate rounded-full px-2 py-0.5 text-[11px] font-medium",
                          portDestPillClass(slot.destKind, slot.tone),
                        )}
                      >
                        → {slot.destLabel}
                      </span>
                    </button>
                  ))}
                  {centerSlots.length > 6 && (
                    <button
                      type="button"
                      onClick={() => setShowAllPorts((v) => !v)}
                      className="w-full rounded-lg py-1.5 text-center text-xs font-medium text-primary hover:bg-primary/8"
                    >
                      {showAllPorts ? "只看前 6 个端口" : `展开全部 ${centerSlots.length} 个端口`}
                    </button>
                  )}
                </div>
              )}
            </div>

            {/* ③ 下游去向区（每张卡宽敞清晰，受管机点选直接下钻） */}
            <div className="relative z-20 flex w-full flex-col items-center">
              {downstreams.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-border/80 bg-card/80 px-4 py-3 text-center text-xs text-muted-foreground">
                  当前服务器暂无出站流量去向
                </div>
              ) : (
                <div
                  className={cn(
                    "w-full",
                    downstreams.length === 1 ? "flex justify-center" : "grid grid-cols-2 gap-2.5",
                  )}
                >
                  {downstreams.map((b) => {
                    const isServer = b.node.kind === "server" && Boolean(b.node.serverId);
                    const isDirect = b.kind === "direct";
                    const isExit = b.kind === "exit" && !isServer;
                    const portText =
                      b.ports.length === 0
                        ? b.node.subtitle
                        : b.ports.length <= 2
                          ? b.ports.map((p) => `:${p}`).join(" · ")
                          : `:${b.ports[0]} 等 ${b.ports.length} 个端口`;

                    return (
                      <button
                        key={b.id}
                        ref={(el) => {
                          downRefs.current[b.id] = el;
                        }}
                        type="button"
                        onClick={(ev) => {
                          ev.stopPropagation();
                          setMenuOpen(false);
                          if (isServer && b.node.serverId) {
                            jumpToServer(b.node.serverId, "drill");
                          } else {
                            onSelect({ type: "edge", edge: b.edge });
                          }
                        }}
                        className={cn(
                          "flex flex-col justify-between rounded-2xl border bg-card px-3 py-2.5 text-left shadow-xs transition-all active:scale-[0.98]",
                          downstreams.length === 1 && "w-[268px]",
                          isDirect && "border-dashed border-slate-300 dark:border-slate-700",
                          isExit && "border-dashed border-emerald-500/60",
                          isServer && "border-border/85 hover:border-primary/50",
                        )}
                      >
                        <div>
                          <div className="flex items-center justify-between gap-1.5">
                            <span className="inline-flex items-center gap-1.5 text-[10px] font-medium text-muted-foreground">
                              {isServer ? (
                                <>
                                  <span
                                    className={cn(
                                      "h-2 w-2 shrink-0 rounded-full",
                                      b.node.online ? "bg-emerald-500" : "bg-muted-foreground/45",
                                    )}
                                  />
                                  下一跳服务器
                                </>
                              ) : isExit ? (
                                <>
                                  <Globe className="h-3 w-3 text-emerald-600" aria-hidden="true" />
                                  外部落地出口
                                </>
                              ) : isDirect ? (
                                <>
                                  <Globe className="h-3 w-3 text-slate-400" aria-hidden="true" />
                                  默认出网
                                </>
                              ) : (
                                <>
                                  <Network className="h-3 w-3 text-slate-500" aria-hidden="true" />
                                  转发目标
                                </>
                              )}
                            </span>
                            {isServer ? (
                              <span className="inline-flex items-center text-[10px] font-semibold text-primary">
                                下钻 <ChevronRight className="h-3 w-3" aria-hidden="true" />
                              </span>
                            ) : (
                              <span className="inline-flex items-center text-[10px] font-medium text-muted-foreground">
                                {isDirect ? "换落地" : "管理"} <ChevronRight className="h-3 w-3" aria-hidden="true" />
                              </span>
                            )}
                          </div>

                          <p className="mt-1.5 truncate text-[13px] font-bold text-foreground">
                            {isDirect ? "本机直接出网" : b.node.title}
                          </p>
                          <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{portText}</p>
                        </div>

                        {b.nextHopPreview && (
                          <div className="mt-2 truncate rounded-lg bg-orange-500/10 px-2 py-1 text-[10px] font-medium text-orange-700 dark:text-orange-300">
                            {b.nextHopPreview}
                          </div>
                        )}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      {/* 底部极简交互提示条（未打开底部抽屉时显示） */}
      {!selected && (
        <div className="pointer-events-none absolute inset-x-3 bottom-[calc(0.75rem+env(safe-area-inset-bottom))] z-20 flex justify-center">
          <div className="flex items-center gap-2 rounded-full border border-border/70 bg-card/92 px-3.5 py-1.5 text-[11px] text-muted-foreground shadow-sm backdrop-blur-md">
            <span>点服务器逐跳钻取</span>
            <span className="text-border">·</span>
            <span>点连线或端口换出口</span>
          </div>
        </div>
      )}
    </div>
  );
}
