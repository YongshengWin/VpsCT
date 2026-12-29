import * as React from "react";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, get, post } from "@/lib/api";
import type { AccessRoute } from "@/components/access-routes";
import type { EgressProfile, EgressView, PortForward } from "@/lib/network";
import type { NetworkView, Node, Server } from "@/lib/types";
import { cn, copyText } from "@/lib/utils";
import { Spinner } from "@/components/ui";
import { useToast } from "@/components/toast";
import { MobileFocusTopology } from "@/components/mobile-focus-topology";
import type { TransitItem, CanvasNode, CanvasEdge, Selection, Point, Viewport } from "@/components/topology-canvas/types";
import { NODE_W, EXPANDED_NODE_W, EMPTY_SERVERS, EMPTY_NODES, EMPTY_ROUTES } from "@/components/topology-canvas/constants";
import { estimateNodeHeight } from "@/components/topology-canvas/helpers";
import { useIsMobileViewport } from "@/components/topology-canvas/use-is-mobile-viewport";
import { buildTopologyGraph } from "@/components/topology-canvas/graph";
import { layoutTopology } from "@/components/topology-canvas/layout";
import { computeCurves } from "@/components/topology-canvas/curves";
import { useCanvasGestures } from "@/components/topology-canvas/use-canvas-gestures";
import { CanvasWorld } from "@/components/topology-canvas/canvas-world";
import { MobileCanvasHud, DesktopCanvasHud } from "@/components/topology-canvas/canvas-hud";
import { SelectionDrawer } from "@/components/topology-canvas/selection-drawer";
import { CanvasDialogs } from "@/components/topology-canvas/canvas-dialogs";

export type { EdgeKind, Tone, PortSlot, CanvasNode, CanvasEdge, Selection } from "@/components/topology-canvas/types";
export { EGRESS_KIND } from "@/components/topology-canvas/constants";
export { edgeStroke, portDotClass, portDestPillClass } from "@/components/topology-canvas/styles";

// 真正的全屏无限拓扑画布（类似 Figma / React Flow）：
// 铺满整个视口、动态点阵无限背景、拖空白平移、滚轮按光标缩放、节点自由拖拽实时连线、自动 Fit View 居中、悬浮玻璃 HUD。
export function InfiniteTopologyCanvas({
  initialServerId,
  onClose,
}: {
  initialServerId: number;
  onClose: () => void;
}) {
  const toast = useToast();
  const qc = useQueryClient();

  const [scope, setScope] = React.useState<"focused" | "all">("focused");
  const [mobileFocusServerId, setMobileFocusServerId] = React.useState<number>(initialServerId);

  const [viewport, setViewport] = React.useState<Viewport>({ x: 160, y: 140, zoom: 1 });
  const [manualPos, setManualPos] = React.useState<Record<string, Point>>({});
  const [measuredH, setMeasuredH] = React.useState<Record<string, number>>({});
  const [measuredPortY, setMeasuredPortY] = React.useState<Record<string, number>>({});
  const [expandedServerIds, setExpandedServerIds] = React.useState<Set<number>>(() => new Set());
  const [selected, setSelected] = React.useState<Selection>(null);
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const [isPanning, setIsPanning] = React.useState(false);
  const [draggingNodeId, setDraggingNodeId] = React.useState<string | null>(null);

  const [createForServer, setCreateForServer] = React.useState<{ server: Server; mode: "node" | "raw" } | null>(null);
  const [editingRoute, setEditingRoute] = React.useState<AccessRoute | null>(null);
  const [transitForServer, setTransitForServer] = React.useState<{ server: Server; nodeId?: number } | null>(null);
  const [stoppingRoute, setStoppingRoute] = React.useState<AccessRoute | null>(null);
  const [egressSwitchTarget, setEgressSwitchTarget] = React.useState<{ server: Server; node: Node } | null>(null);
  const [egressLibServer, setEgressLibServer] = React.useState<Server | null>(null);
  const [egressEditorTarget, setEgressEditorTarget] = React.useState<{ serverId: number; initial: EgressView | null } | null>(null);
  const [loadingProfileId, setLoadingProfileId] = React.useState<number | null>(null);
  const [activeEgressNodeId, setActiveEgressNodeId] = React.useState<number>(0);
  const [canvasQuery, setCanvasQuery] = React.useState("");
  const [serverNodeQuery, setServerNodeQuery] = React.useState("");
  const [mobileSearchOpen, setMobileSearchOpen] = React.useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = React.useState(false);
  const [mobileDragUnlocked, setMobileDragUnlocked] = React.useState(false);
  const isMobileViewport = useIsMobileViewport();
  // 手机端默认进入专为竖屏设计的「焦点星图 / 逐跳钻取图」，可随时切换至「竖向自由画布」
  const [mobileViewMode, setMobileViewMode] = React.useState<"flow" | "canvas">("flow");
  const portraitCanvas = isMobileViewport && mobileViewMode === "canvas";
  const showMobileFlow = isMobileViewport && mobileViewMode === "flow";
  // 焦点星图模式加载全网图数据，确保任意横条切换或逐跳钻取都能即时看到上下游完整关系
  const filterServerId = showMobileFlow ? 0 : scope === "focused" ? initialServerId : 0;

  const stageRef = React.useRef<HTMLDivElement | null>(null);
  const viewportRef = React.useRef(viewport);
  viewportRef.current = viewport;

  const panState = React.useRef<{ active: boolean; startX: number; startY: number; originX: number; originY: number; moved: boolean; tapNodeId?: string }>({
    active: false,
    startX: 0,
    startY: 0,
    originX: 0,
    originY: 0,
    moved: false,
  });
  const dragState = React.useRef<{ id: string; startX: number; startY: number; originX: number; originY: number; moved: boolean } | null>(null);
  const activePointersRef = React.useRef<Map<number, Point>>(new Map());
  const pinchStateRef = React.useRef<{ dist: number; midX: number; midY: number; zoom: number; vx: number; vy: number } | null>(null);
  const didAutoFit = React.useRef<string>("");

  const hasOpenSubDialog = Boolean(
    createForServer || editingRoute || transitForServer || stoppingRoute || egressSwitchTarget || egressLibServer || egressEditorTarget,
  );

  // 锁定底层页面滚动 & 监听 Esc 关闭（当内部没有打开子弹窗时；子弹窗关闭后重新锁回 hidden）
  React.useEffect(() => {
    const prev = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented && !hasOpenSubDialog) {
        if (mobileMenuOpen) {
          setMobileMenuOpen(false);
          return;
        }
        if (selected) {
          setSelected(null);
          return;
        }
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = prev;
      window.removeEventListener("keydown", onKey);
    };
  }, [onClose, hasOpenSubDialog, mobileMenuOpen, selected]);

  const serversQ = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers"), refetchInterval: 10000 });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: () => get<Node[]>("/api/v1/nodes"), refetchInterval: 10000 });
  const routesQ = useQuery({ queryKey: ["access-routes", "all"], queryFn: () => get<AccessRoute[]>("/api/v1/access-routes"), refetchInterval: 5000 });

  const servers = serversQ.data ?? EMPTY_SERVERS;
  const allNodes = nodesQ.data ?? EMPTY_NODES;
  const rawRoutes = routesQ.data ?? EMPTY_ROUTES;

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

  const perServerStamp = perServerQueries.map((q) => q.dataUpdatedAt).join(",");
  const serverExtras = React.useMemo(
    () => perServerQueries.map((q) => q.data).filter((d): d is NonNullable<typeof d> => Boolean(d)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [perServerStamp],
  );

  const serverById = React.useMemo(() => new Map(servers.map((s) => [s.id, s])), [servers]);
  const nodeById = React.useMemo(() => new Map(allNodes.map((n) => [n.id, n])), [allNodes]);
  const profilesByServerId = React.useMemo(
    () => new Map(serverExtras.map((e) => [e.serverId, e.profiles])),
    [serverExtras],
  );

  // 编辑当前出口时按需拉取网卡清单，确保「本机指定网卡 / 外层路径」字段完整
  const editorInventoryQ = useQuery({
    queryKey: ["server-network", egressEditorTarget?.serverId],
    enabled: Boolean(egressEditorTarget),
    queryFn: () => get<NetworkView>(`/api/v1/servers/${egressEditorTarget!.serverId}/network`),
  });

  const openEditProfile = React.useCallback(async (profile: EgressProfile) => {
    setLoadingProfileId(profile.id);
    try {
      const detail = await get<EgressView>(`/api/v1/egress-profiles/${profile.id}?limit=10&offset=0`);
      setEgressEditorTarget({ serverId: profile.server_id, initial: detail });
    } catch (e) {
      toast.fromError(e, "读取出口详情失败");
    } finally {
      setLoadingProfileId(null);
    }
  }, [toast]);

  const toggleServerExpanded = React.useCallback((serverId: number) => {
    setExpandedServerIds((prev) => {
      const next = new Set(prev);
      if (next.has(serverId)) next.delete(serverId);
      else next.add(serverId);
      return next;
    });
  }, []);

  // 组装图节点与边（含每台服务器真实开放的监听端口插槽清单；展开服务器时逐端口直连出边并取消聚合）
  const { visibleNodes, visibleEdges, autoPositions } = React.useMemo(() => {
    const { activeNodes, filteredEdges } = buildTopologyGraph({
      servers,
      allNodes,
      rawRoutes,
      serverExtras,
      serverById,
      nodeById,
      filterServerId,
      expandedServerIds,
      showMobileFlow,
    });
    const positions = layoutTopology({
      activeNodes,
      filteredEdges,
      expandedServerIds,
      portraitCanvas,
    });
    return { visibleNodes: activeNodes, visibleEdges: filteredEdges, autoPositions: positions };
  }, [servers, allNodes, rawRoutes, serverExtras, serverById, nodeById, filterServerId, expandedServerIds, portraitCanvas, showMobileFlow]);

  const cardElRefs = React.useRef<Record<string, HTMLDivElement | null>>({});

  const isNodeExpanded = React.useCallback(
    (n: CanvasNode): boolean =>
      n.kind === "server" && Boolean(n.serverId && expandedServerIds.has(n.serverId) && (n.portSlots?.length ?? 0) > 0),
    [expandedServerIds],
  );
  const getPos = React.useCallback(
    (id: string): Point => manualPos[id] ?? autoPositions[id] ?? { x: 0, y: 0 },
    [manualPos, autoPositions],
  );
  const getWidth = React.useCallback(
    (n: CanvasNode): number => (isNodeExpanded(n) ? EXPANDED_NODE_W : NODE_W),
    [isNodeExpanded],
  );
  const getHeight = React.useCallback(
    (n: CanvasNode): number => measuredH[n.id] ?? estimateNodeHeight(n, isNodeExpanded(n)),
    [measuredH, isNodeExpanded],
  );

  // 测量每张卡片实际高度以及展开态每个端口插槽相对卡片顶部的纵向中点，确保曲线起点像素级对齐插槽圆点
  React.useLayoutEffect(() => {
    const nextH: Record<string, number> = {};
    const nextPortY: Record<string, number> = {};
    const scale = viewportRef.current.zoom || 1;
    for (const n of visibleNodes) {
      const el = cardElRefs.current[n.id];
      if (!el) continue;
      const h = Math.round(el.offsetHeight);
      if (h > 0) nextH[n.id] = h;
      if (isNodeExpanded(n)) {
        const cardRect = el.getBoundingClientRect();
        el.querySelectorAll<HTMLElement>("[data-port-key]").forEach((slotEl) => {
          const key = slotEl.dataset.portKey;
          if (!key) return;
          const sr = slotEl.getBoundingClientRect();
          nextPortY[`${n.id}::${key}`] = Math.round((sr.top - cardRect.top + sr.height / 2) / scale);
        });
      }
    }
    setMeasuredH((prev) => {
      for (const k of Object.keys(nextH)) {
        if (prev[k] !== nextH[k]) return { ...prev, ...nextH };
      }
      return prev;
    });
    setMeasuredPortY((prev) => {
      for (const k of Object.keys(nextPortY)) {
        if (prev[k] !== nextPortY[k]) return { ...prev, ...nextPortY };
      }
      return prev;
    });
  }, [visibleNodes, expandedServerIds, isNodeExpanded]);

  const { fitToView, zoomBy, handleStagePointerDown, handleStagePointerMove, handleStagePointerUp, handleNodePointerDown } = useCanvasGestures({
    scope,
    setViewport,
    manualPos,
    setManualPos,
    measuredH,
    expandedServerIds,
    setSelected,
    setIsPanning,
    setDraggingNodeId,
    setMobileMenuOpen,
    mobileDragUnlocked,
    portraitCanvas,
    showMobileFlow,
    stageRef,
    viewportRef,
    panState,
    dragState,
    activePointersRef,
    pinchStateRef,
    didAutoFit,
    visibleNodes,
    autoPositions,
    isNodeExpanded,
    getPos,
    getWidth,
  });

  // 实时计算贝塞尔曲线几何（展开态按每个端口插槽精确锚定起点，终点均匀收束在目标卡片左边缘内）
  const nodeByMap = React.useMemo(() => new Map(visibleNodes.map((n) => [n.id, n])), [visibleNodes]);
  const curves = React.useMemo(() => computeCurves({
    visibleEdges,
    nodeByMap,
    getPos,
    getWidth,
    getHeight,
    isNodeExpanded,
    measuredPortY,
    portraitCanvas,
  }), [visibleEdges, nodeByMap, getPos, getWidth, getHeight, isNodeExpanded, measuredPortY, portraitCanvas]);

  // 快捷操作 mutations
  const refreshAll = () => {
    void qc.invalidateQueries({ queryKey: ["access-routes"] });
    void qc.invalidateQueries({ queryKey: ["topology-server-extra"] });
    void qc.invalidateQueries({ queryKey: ["egress-profiles"] });
    void qc.invalidateQueries({ queryKey: ["egress-profile"] });
    void qc.invalidateQueries({ queryKey: ["managed-transits"] });
    void qc.invalidateQueries({ queryKey: ["transit-entry-nodes"] });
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
    onSuccess: () => { refreshAll(); toast.success("已重新下发线路配置"); },
    onError: (e) => toast.fromError(e),
  });
  const stopRoute = useMutation({
    mutationFn: (r: AccessRoute) => api(`/api/v1/access-routes/${r.id}`, { method: "DELETE", json: { expected_revision: r.revision } }),
    onSuccess: () => { setStoppingRoute(null); setSelected(null); refreshAll(); toast.success("正在停止线路并按顺序清理转发"); },
    onError: (e) => toast.fromError(e),
  });

  const normalizedQuery = canvasQuery.trim().toLowerCase();
  const queryMatchedNodeIds = React.useMemo(() => {
    if (!normalizedQuery) return null;
    const set = new Set<string>();
    for (const n of visibleNodes) {
      const nodeText = `${n.title} ${n.subtitle} ${(n.nodes ?? []).map((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`).join(" ")}`.toLowerCase();
      if (nodeText.includes(normalizedQuery)) set.add(n.id);
    }
    for (const e of visibleEdges) {
      const edgeNodes = e.bundledNodes ?? (e.egressNode ? [e.egressNode] : []);
      const edgeText = `${e.label} ${e.route?.name ?? ""} ${e.egressProfile?.name ?? ""} ${edgeNodes.map((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`).join(" ")}`.toLowerCase();
      if (edgeText.includes(normalizedQuery)) {
        set.add(e.from);
        set.add(e.to);
      }
    }
    return set;
  }, [normalizedQuery, visibleNodes, visibleEdges]);

  const activeKey = hoveredId ?? (selected?.type === "edge" ? selected.edge.groupId : selected?.type === "node" ? selected.node.id : null);
  const isEdgeHi = (e: CanvasEdge) => {
    if (queryMatchedNodeIds) return queryMatchedNodeIds.has(e.from) && queryMatchedNodeIds.has(e.to);
    return !activeKey || e.groupId === activeKey || e.from === activeKey || e.to === activeKey;
  };
  const isNodeHi = (n: CanvasNode) => {
    if (queryMatchedNodeIds) return queryMatchedNodeIds.has(n.id);
    return !activeKey || n.id === activeKey || visibleEdges.some((e) => (e.groupId === activeKey || e.from === activeKey || e.to === activeKey) && (e.from === n.id || e.to === n.id));
  };

  const focusServer = serverById.get(initialServerId);
  const mobileActiveServer = serverById.get(mobileFocusServerId) ?? focusServer ?? servers.find((s) => s.enabled) ?? servers[0];
  const defaultEntryServer = focusServer ?? servers.find((s) => s.enabled) ?? servers[0];
  const loading = serversQ.isPending || nodesQ.isPending || routesQ.isPending;

  const hasOut = React.useMemo(() => new Set(visibleEdges.map((e) => e.from)), [visibleEdges]);
  const hasIn = React.useMemo(() => new Set(visibleEdges.map((e) => e.to)), [visibleEdges]);
  const edgeById = React.useMemo(() => new Map(visibleEdges.map((e) => [e.id, e])), [visibleEdges]);
  const expandableServerIds = React.useMemo(
    () =>
      visibleNodes
        .filter((n) => n.kind === "server" && n.serverId && (n.portSlots?.length ?? 0) > 0)
        .map((n) => n.serverId!),
    [visibleNodes],
  );
  const allPortsExpanded =
    expandableServerIds.length > 0 && expandableServerIds.every((id) => expandedServerIds.has(id));
  const toggleAllPorts = () => {
    setExpandedServerIds((prev) => {
      if (expandableServerIds.length > 0 && expandableServerIds.every((id) => prev.has(id))) {
        const next = new Set(prev);
        for (const id of expandableServerIds) next.delete(id);
        return next;
      }
      const next = new Set(prev);
      for (const id of expandableServerIds) next.add(id);
      return next;
    });
  };

  return (
    <>
    <div
      role="dialog"
      aria-modal="true"
      aria-label="全屏网络拓扑"
      className="fixed inset-0 z-40 overflow-hidden bg-background"
    >
      {showMobileFlow ? (
        <MobileFocusTopology
          visibleNodes={visibleNodes}
          visibleEdges={visibleEdges}
          focusServerId={mobileFocusServerId}
          onChangeFocusServer={setMobileFocusServerId}
          loading={loading}
          selected={selected}
          onSelect={setSelected}
          onSwitchCanvas={() => {
            setMobileViewMode("canvas");
            setSelected(null);
            setManualPos({});
          }}
          onClose={onClose}
          onCreateRoute={() => mobileActiveServer && setCreateForServer({ server: mobileActiveServer, mode: "node" })}
          onCreateTransit={() => mobileActiveServer && setTransitForServer({ server: mobileActiveServer })}
          hasEntryServer={Boolean(mobileActiveServer)}
        />
      ) : (
      <div
        ref={stageRef}
        onPointerDown={handleStagePointerDown}
        onPointerMove={handleStagePointerMove}
        onPointerUp={handleStagePointerUp}
        onPointerCancel={handleStagePointerUp}
        className={cn(
          "relative h-full w-full touch-none overscroll-none overflow-hidden select-none bg-background",
          isPanning ? "cursor-grabbing" : "cursor-grab",
        )}
        style={{
          backgroundImage: "radial-gradient(color-mix(in oklab, var(--color-border) 85%, transparent) 1.25px, transparent 1.25px)",
          backgroundPosition: `${viewport.x}px ${viewport.y}px`,
          backgroundSize: `${24 * viewport.zoom}px ${24 * viewport.zoom}px`,
        }}
      >
      {/* 无限画布世界图层 */}
      {loading ? (
        <div className="flex h-full w-full items-center justify-center"><Spinner /></div>
      ) : (
        <CanvasWorld
          initialServerId={initialServerId}
          viewport={viewport}
          selected={selected}
          setSelected={setSelected}
          hoveredId={hoveredId}
          setHoveredId={setHoveredId}
          draggingNodeId={draggingNodeId}
          portraitCanvas={portraitCanvas}
          cardElRefs={cardElRefs}
          toggleServerExpanded={toggleServerExpanded}
          visibleNodes={visibleNodes}
          isNodeExpanded={isNodeExpanded}
          getPos={getPos}
          getWidth={getWidth}
          handleNodePointerDown={handleNodePointerDown}
          curves={curves}
          isEdgeHi={isEdgeHi}
          isNodeHi={isNodeHi}
          hasOut={hasOut}
          hasIn={hasIn}
          edgeById={edgeById}
        />
      )}

      {/* 移动端画布模式单行极简顶部 HUD（零重叠，支持一键切回「轨道视图」） */}
      <MobileCanvasHud
        onClose={onClose}
        scope={scope}
        setScope={setScope}
        setManualPos={setManualPos}
        setSelected={setSelected}
        setCreateForServer={setCreateForServer}
        setTransitForServer={setTransitForServer}
        canvasQuery={canvasQuery}
        setCanvasQuery={setCanvasQuery}
        mobileSearchOpen={mobileSearchOpen}
        setMobileSearchOpen={setMobileSearchOpen}
        mobileMenuOpen={mobileMenuOpen}
        setMobileMenuOpen={setMobileMenuOpen}
        mobileDragUnlocked={mobileDragUnlocked}
        setMobileDragUnlocked={setMobileDragUnlocked}
        setMobileViewMode={setMobileViewMode}
        servers={servers}
        fitToView={fitToView}
        defaultEntryServer={defaultEntryServer}
        expandableServerIds={expandableServerIds}
        allPortsExpanded={allPortsExpanded}
        toggleAllPorts={toggleAllPorts}
      />

      <DesktopCanvasHud
        onClose={onClose}
        scope={scope}
        setScope={setScope}
        viewport={viewport}
        setManualPos={setManualPos}
        selected={selected}
        setSelected={setSelected}
        setCreateForServer={setCreateForServer}
        setTransitForServer={setTransitForServer}
        canvasQuery={canvasQuery}
        setCanvasQuery={setCanvasQuery}
        servers={servers}
        allNodes={allNodes}
        visibleNodes={visibleNodes}
        fitToView={fitToView}
        zoomBy={zoomBy}
        focusServer={focusServer}
        defaultEntryServer={defaultEntryServer}
        expandableServerIds={expandableServerIds}
        allPortsExpanded={allPortsExpanded}
        toggleAllPorts={toggleAllPorts}
      />

      {/* 结束自由画布 stageRef 分支；详情抽屉由轨道视图与自由画布共用 */}
      </div>
      )}

      {/* 悬浮详情抽屉：桌面端右侧悬浮，手机端为地图式无遮罩浮起半高 Bottom Sheet（不遮暗上方高亮链路） */}
      {selected && (
        <SelectionDrawer
          onClose={onClose}
          selected={selected}
          setSelected={setSelected}
          setCreateForServer={setCreateForServer}
          setEditingRoute={setEditingRoute}
          setTransitForServer={setTransitForServer}
          setStoppingRoute={setStoppingRoute}
          setEgressSwitchTarget={setEgressSwitchTarget}
          setEgressLibServer={setEgressLibServer}
          setEgressEditorTarget={setEgressEditorTarget}
          loadingProfileId={loadingProfileId}
          activeEgressNodeId={activeEgressNodeId}
          setActiveEgressNodeId={setActiveEgressNodeId}
          serverNodeQuery={serverNodeQuery}
          setServerNodeQuery={setServerNodeQuery}
          serverById={serverById}
          nodeById={nodeById}
          profilesByServerId={profilesByServerId}
          openEditProfile={openEditProfile}
          visibleEdges={visibleEdges}
          refreshAll={refreshAll}
          copyRouteNode={copyRouteNode}
          retryRoute={retryRoute}
        />
      )}
    </div>

      <CanvasDialogs
        toast={toast}
        setSelected={setSelected}
        createForServer={createForServer}
        setCreateForServer={setCreateForServer}
        editingRoute={editingRoute}
        setEditingRoute={setEditingRoute}
        transitForServer={transitForServer}
        setTransitForServer={setTransitForServer}
        stoppingRoute={stoppingRoute}
        setStoppingRoute={setStoppingRoute}
        egressSwitchTarget={egressSwitchTarget}
        setEgressSwitchTarget={setEgressSwitchTarget}
        egressLibServer={egressLibServer}
        setEgressLibServer={setEgressLibServer}
        egressEditorTarget={egressEditorTarget}
        setEgressEditorTarget={setEgressEditorTarget}
        servers={servers}
        serverById={serverById}
        editorInventoryQ={editorInventoryQ}
        refreshAll={refreshAll}
        stopRoute={stopRoute}
        defaultEntryServer={defaultEntryServer}
      />
    </>
  );
}
