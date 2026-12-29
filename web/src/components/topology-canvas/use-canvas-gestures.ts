import * as React from "react";
import type { CanvasNode, Selection, Point, Viewport, PanState, DragState, PinchState } from "@/components/topology-canvas/types";
import { MIN_ZOOM, MAX_ZOOM } from "@/components/topology-canvas/constants";
import { estimateNodeHeight } from "@/components/topology-canvas/helpers";

export function useCanvasGestures({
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
}: {
  scope: "focused" | "all";
  setViewport: React.Dispatch<React.SetStateAction<Viewport>>;
  manualPos: Record<string, Point>;
  setManualPos: React.Dispatch<React.SetStateAction<Record<string, Point>>>;
  measuredH: Record<string, number>;
  expandedServerIds: Set<number>;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  setIsPanning: React.Dispatch<React.SetStateAction<boolean>>;
  setDraggingNodeId: React.Dispatch<React.SetStateAction<string | null>>;
  setMobileMenuOpen: React.Dispatch<React.SetStateAction<boolean>>;
  mobileDragUnlocked: boolean;
  portraitCanvas: boolean;
  showMobileFlow: boolean;
  stageRef: React.MutableRefObject<HTMLDivElement | null>;
  viewportRef: React.MutableRefObject<Viewport>;
  panState: React.MutableRefObject<PanState>;
  dragState: React.MutableRefObject<DragState | null>;
  activePointersRef: React.MutableRefObject<Map<number, Point>>;
  pinchStateRef: React.MutableRefObject<PinchState | null>;
  didAutoFit: React.MutableRefObject<string>;
  visibleNodes: CanvasNode[];
  autoPositions: Record<string, Point>;
  isNodeExpanded: (n: CanvasNode) => boolean;
  getPos: (id: string) => Point;
  getWidth: (n: CanvasNode) => number;
}) {
  // 自动居中适配整个视口（Fit View）
  const fitToView = React.useCallback(
    (overridePos?: Record<string, Point>) => {
      const el = stageRef.current;
      if (!el || visibleNodes.length === 0) return;
      const rect = el.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) return;
      const posSource = overridePos ?? manualPos;

      let minX = Infinity;
      let minY = Infinity;
      let maxX = -Infinity;
      let maxY = -Infinity;
      for (const n of visibleNodes) {
        const p = posSource[n.id] ?? autoPositions[n.id] ?? { x: 0, y: 0 };
        const w = getWidth(n);
        const h = measuredH[n.id] ?? estimateNodeHeight(n, isNodeExpanded(n));
        if (p.x < minX) minX = p.x;
        if (p.y < minY) minY = p.y;
        if (p.x + w > maxX) maxX = p.x + w;
        if (p.y + h > maxY) maxY = p.y + h;
      }
      const contentW = Math.max(1, maxX - minX);
      const contentH = Math.max(1, maxY - minY);
      const isNarrow = rect.width < 640;
      const padX = isNarrow ? 28 : 110;
      const padY = isNarrow ? 84 : 110;
      const scaleX = (rect.width - padX * 2) / contentW;
      const scaleY = (rect.height - padY * 2) / contentH;
      const nextZoom = Number(Math.max(MIN_ZOOM, Math.min(1.08, Math.min(scaleX, scaleY))).toFixed(2));
      const cx = (minX + maxX) / 2;
      const cy = (minY + maxY) / 2;
      setViewport({
        x: Math.round(rect.width / 2 - cx * nextZoom),
        y: Math.round(rect.height / 2 - cy * nextZoom),
        zoom: nextZoom,
      });
    },
    [visibleNodes, manualPos, autoPositions, measuredH, getWidth, isNodeExpanded],
  );

  // 首次加载、切换视图作用域、切换竖向画布或展开/收起端口时自动居中适配
  const expandedKey = [...expandedServerIds].sort((a, b) => a - b).join(",");
  const layoutKey = `${scope}-${portraitCanvas ? "v" : "h"}-${expandedKey}-${visibleNodes.map((n) => n.id).join("|")}`;
  React.useEffect(() => {
    if (showMobileFlow || visibleNodes.length === 0) return;
    if (didAutoFit.current === layoutKey) return;
    const raf = requestAnimationFrame(() => {
      didAutoFit.current = layoutKey;
      fitToView();
    });
    return () => cancelAnimationFrame(raf);
  }, [layoutKey, visibleNodes.length, fitToView, showMobileFlow]);

  // 鼠标滚轮以光标位置为锚点平滑缩放
  React.useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const rect = el.getBoundingClientRect();
      const cursorX = e.clientX - rect.left;
      const cursorY = e.clientY - rect.top;
      const cur = viewportRef.current;
      const factor = e.deltaY < 0 ? 1.1 : 1 / 1.1;
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((cur.zoom * factor).toFixed(3))));
      if (nextZoom === cur.zoom) return;
      const worldX = (cursorX - cur.x) / cur.zoom;
      const worldY = (cursorY - cur.y) / cur.zoom;
      setViewport({
        x: Math.round(cursorX - worldX * nextZoom),
        y: Math.round(cursorY - worldY * nextZoom),
        zoom: nextZoom,
      });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  // 按钮缩放（以视口中心为锚点）
  const zoomBy = (delta: number) => {
    const el = stageRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const cx = rect.width / 2;
    const cy = rect.height / 2;
    setViewport((cur) => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((cur.zoom + delta).toFixed(2))));
      const wx = (cx - cur.x) / cur.zoom;
      const wy = (cy - cur.y) / cur.zoom;
      return { x: Math.round(cx - wx * nextZoom), y: Math.round(cy - wy * nextZoom), zoom: nextZoom };
    });
  };

  // 启动双指捏合缩放（支持触屏双指实时缩放 + 同步平移）
  const beginPinchIfReady = () => {
    if (activePointersRef.current.size !== 2) return false;
    const pts = [...activePointersRef.current.values()];
    const dist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
    if (dist < 10) return false;
    const rect = stageRef.current?.getBoundingClientRect();
    const midX = (pts[0].x + pts[1].x) / 2 - (rect?.left ?? 0);
    const midY = (pts[0].y + pts[1].y) / 2 - (rect?.top ?? 0);
    const cur = viewportRef.current;
    pinchStateRef.current = { dist, midX, midY, zoom: cur.zoom, vx: cur.x, vy: cur.y };
    dragState.current = null;
    setDraggingNodeId(null);
    panState.current.active = false;
    setIsPanning(false);
    return true;
  };

  // 画布平移与双指缩放事件
  const handleStagePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType !== "touch" && e.button !== 0 && e.button !== 1) return;
    if (e.pointerType === "touch") {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (beginPinchIfReady()) {
        e.currentTarget.setPointerCapture(e.pointerId);
        return;
      }
    }
    if ((e.target as HTMLElement).closest("[data-topo-interactive='true']")) return;
    setMobileMenuOpen(false);
    e.currentTarget.setPointerCapture(e.pointerId);
    panState.current = {
      active: true,
      startX: e.clientX,
      startY: e.clientY,
      originX: viewportRef.current.x,
      originY: viewportRef.current.y,
      moved: false,
    };
    setIsPanning(true);
  };

  const handleStagePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch" && activePointersRef.current.has(e.pointerId)) {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (pinchStateRef.current && activePointersRef.current.size >= 2) {
        const pts = [...activePointersRef.current.values()];
        const curDist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
        const rect = stageRef.current?.getBoundingClientRect();
        const curMidX = (pts[0].x + pts[1].x) / 2 - (rect?.left ?? 0);
        const curMidY = (pts[0].y + pts[1].y) / 2 - (rect?.top ?? 0);
        const init = pinchStateRef.current;
        const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((init.zoom * (curDist / init.dist)).toFixed(3))));
        const worldX = (init.midX - init.vx) / init.zoom;
        const worldY = (init.midY - init.vy) / init.zoom;
        setViewport({
          x: Math.round(curMidX - worldX * nextZoom),
          y: Math.round(curMidY - worldY * nextZoom),
          zoom: nextZoom,
        });
        return;
      }
    }
    if (dragState.current) {
      const d = dragState.current;
      const dx = e.clientX - d.startX;
      const dy = e.clientY - d.startY;
      if (!d.moved && Math.hypot(dx, dy) >= 4) d.moved = true;
      if (d.moved) {
        const z = viewportRef.current.zoom;
        setManualPos((prev) => ({
          ...prev,
          [d.id]: { x: Math.round(d.originX + dx / z), y: Math.round(d.originY + dy / z) },
        }));
      }
      return;
    }
    if (!panState.current.active) return;
    const dx = e.clientX - panState.current.startX;
    const dy = e.clientY - panState.current.startY;
    if (!panState.current.moved && Math.hypot(dx, dy) >= 4) panState.current.moved = true;
    setViewport((cur) => ({
      ...cur,
      x: Math.round(panState.current.originX + dx),
      y: Math.round(panState.current.originY + dy),
    }));
  };

  const handleStagePointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch") {
      activePointersRef.current.delete(e.pointerId);
      if (activePointersRef.current.size < 2 && pinchStateRef.current) {
        pinchStateRef.current = null;
        return;
      }
    }
    if (dragState.current) {
      const finished = dragState.current;
      dragState.current = null;
      setDraggingNodeId(null);
      if (!finished.moved) {
        const node = visibleNodes.find((n) => n.id === finished.id);
        if (node) setSelected({ type: "node", node });
      }
      return;
    }
    if (panState.current.active) {
      const wasClick = !panState.current.moved;
      const tapNodeId = panState.current.tapNodeId;
      panState.current.active = false;
      panState.current.tapNodeId = undefined;
      setIsPanning(false);
      if (wasClick) {
        if (tapNodeId) {
          const node = visibleNodes.find((n) => n.id === tapNodeId);
          if (node) setSelected({ type: "node", node });
        } else {
          setSelected(null);
        }
      }
    }
  };

  const handleNodePointerDown = (e: React.PointerEvent<HTMLDivElement>, node: CanvasNode) => {
    if (e.pointerType !== "touch" && e.button !== 0) return;
    e.stopPropagation();
    if (e.pointerType === "touch") {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (beginPinchIfReady()) {
        stageRef.current?.setPointerCapture(e.pointerId);
        return;
      }
      // 触屏默认锁定卡片拖拽，单指在卡片上滑动直接平滑平移画布、轻点打开卡片详情，防止误拖散布局
      if (!mobileDragUnlocked) {
        stageRef.current?.setPointerCapture(e.pointerId);
        panState.current = {
          active: true,
          startX: e.clientX,
          startY: e.clientY,
          originX: viewportRef.current.x,
          originY: viewportRef.current.y,
          moved: false,
          tapNodeId: node.id,
        };
        setIsPanning(true);
        return;
      }
    }
    stageRef.current?.setPointerCapture(e.pointerId);
    const pos = getPos(node.id);
    dragState.current = {
      id: node.id,
      startX: e.clientX,
      startY: e.clientY,
      originX: pos.x,
      originY: pos.y,
      moved: false,
    };
    setDraggingNodeId(node.id);
  };
  return { fitToView, zoomBy, handleStagePointerDown, handleStagePointerMove, handleStagePointerUp, handleNodePointerDown };
}
