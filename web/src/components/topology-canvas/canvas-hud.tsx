import * as React from "react";
import { ArrowLeft, ArrowRightLeft, ChevronDown, ChevronUp, LayoutGrid, Lock, Maximize2, MoreHorizontal, Network, Plus, Search, Unlock, Waypoints, X, ZoomIn, ZoomOut } from "lucide-react";
import type { Node, Server } from "@/lib/types";
import { cn } from "@/lib/utils";
import { Button, Input, Tabs } from "@/components/ui";
import type { CanvasNode, Selection, Point, Viewport } from "@/components/topology-canvas/types";
import { MIN_ZOOM, MAX_ZOOM } from "@/components/topology-canvas/constants";

export function MobileCanvasHud({
  onClose,
  scope,
  setScope,
  setManualPos,
  setSelected,
  setCreateForServer,
  setTransitForServer,
  canvasQuery,
  setCanvasQuery,
  mobileSearchOpen,
  setMobileSearchOpen,
  mobileMenuOpen,
  setMobileMenuOpen,
  mobileDragUnlocked,
  setMobileDragUnlocked,
  setMobileViewMode,
  servers,
  fitToView,
  defaultEntryServer,
  expandableServerIds,
  allPortsExpanded,
  toggleAllPorts,
}: {
  onClose: () => void;
  scope: "focused" | "all";
  setScope: React.Dispatch<React.SetStateAction<"focused" | "all">>;
  setManualPos: React.Dispatch<React.SetStateAction<Record<string, Point>>>;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  setCreateForServer: React.Dispatch<React.SetStateAction<{ server: Server; mode: "node" | "raw" } | null>>;
  setTransitForServer: React.Dispatch<React.SetStateAction<{ server: Server; nodeId?: number } | null>>;
  canvasQuery: string;
  setCanvasQuery: React.Dispatch<React.SetStateAction<string>>;
  mobileSearchOpen: boolean;
  setMobileSearchOpen: React.Dispatch<React.SetStateAction<boolean>>;
  mobileMenuOpen: boolean;
  setMobileMenuOpen: React.Dispatch<React.SetStateAction<boolean>>;
  mobileDragUnlocked: boolean;
  setMobileDragUnlocked: React.Dispatch<React.SetStateAction<boolean>>;
  setMobileViewMode: React.Dispatch<React.SetStateAction<"flow" | "canvas">>;
  servers: Server[];
  fitToView: (overridePos?: Record<string, Point>) => void;
  defaultEntryServer: Server | undefined;
  expandableServerIds: number[];
  allPortsExpanded: boolean;
  toggleAllPorts: () => void;
}) {
  return (
    <div
      data-topo-interactive="true"
      className="pointer-events-auto absolute inset-x-3 top-[calc(0.75rem+env(safe-area-inset-top))] z-30 flex flex-col gap-2 md:hidden"
    >
      <div className="flex items-center gap-1.5 rounded-2xl border bg-card/92 p-1.5 shadow-md backdrop-blur-md">
        <Button size="sm" variant="outline" className="h-9 w-9 shrink-0 rounded-xl p-0" aria-label="退出全屏" onClick={onClose}>
          <ArrowLeft className="h-4 w-4" aria-hidden="true" />
        </Button>
        <div className="min-w-0 flex-1">
          <Tabs
            variant="pill"
            className="w-full"
            value={scope}
            onChange={(v) => {
              setScope(v as "focused" | "all");
              setSelected(null);
            }}
            items={[
              { value: "focused", label: "本机" },
              { value: "all", label: `全部 (${servers.length})` },
            ]}
          />
        </div>
        <Button
          size="sm"
          variant="outline"
          className="h-9 shrink-0 rounded-xl px-2.5 text-xs"
          onClick={() => {
            setMobileViewMode("flow");
            setSelected(null);
          }}
        >
          焦点
        </Button>
        <Button
          size="sm"
          variant={mobileMenuOpen ? "secondary" : "ghost"}
          className="h-9 w-9 shrink-0 rounded-xl p-0"
          aria-label="更多画布操作"
          onClick={() => {
            setMobileMenuOpen((v) => !v);
            setMobileSearchOpen(false);
          }}
        >
          <MoreHorizontal className="h-4 w-4" />
        </Button>
      </div>

      {mobileSearchOpen && (
        <div className="relative rounded-2xl border bg-card/95 p-1.5 shadow-md backdrop-blur-md">
          <Search className="pointer-events-none absolute left-4 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
          <Input
            className="h-10 rounded-xl pl-9 pr-8"
            placeholder="定位节点、端口或服务器…"
            aria-label="在画布中搜索节点或服务器"
            value={canvasQuery}
            onChange={(e) => setCanvasQuery(e.target.value)}
          />
          {canvasQuery && (
            <button
              type="button"
              aria-label="清空画布搜索"
              onClick={() => setCanvasQuery("")}
              className="absolute right-3 top-1/2 inline-flex h-7 w-7 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground hover:bg-accent"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      )}

      {mobileMenuOpen && (
        <div className="grid grid-cols-2 gap-1.5 rounded-2xl border bg-card/95 p-2 shadow-lift backdrop-blur-md">
          {expandableServerIds.length > 0 && (
            <Button
              size="sm"
              variant={allPortsExpanded ? "secondary" : "outline"}
              className="justify-start rounded-xl"
              onClick={() => {
                toggleAllPorts();
                setMobileMenuOpen(false);
              }}
            >
              {allPortsExpanded ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
              {allPortsExpanded ? "收起端口" : "展开全部端口"}
            </Button>
          )}
          <Button
            size="sm"
            variant={mobileDragUnlocked ? "secondary" : "outline"}
            className="justify-start rounded-xl"
            onClick={() => {
              setMobileDragUnlocked((v) => !v);
              setMobileMenuOpen(false);
            }}
          >
            {mobileDragUnlocked ? <Unlock className="h-3.5 w-3.5" /> : <Lock className="h-3.5 w-3.5" />}
            {mobileDragUnlocked ? "锁定卡片位置" : "解锁拖拽排布"}
          </Button>
          <Button
            size="sm"
            variant="outline"
            className="justify-start rounded-xl"
            disabled={!defaultEntryServer}
            onClick={() => {
              setMobileMenuOpen(false);
              if (defaultEntryServer) setTransitForServer({ server: defaultEntryServer });
            }}
          >
            <ArrowRightLeft className="h-3.5 w-3.5" /> 节点接落地
          </Button>
          <Button
            size="sm"
            variant="outline"
            className="justify-start rounded-xl"
            disabled={!defaultEntryServer}
            onClick={() => {
              setMobileMenuOpen(false);
              if (defaultEntryServer) setCreateForServer({ server: defaultEntryServer, mode: "raw" });
            }}
          >
            <Network className="h-3.5 w-3.5" aria-hidden="true" /> 多跳转发链
          </Button>
          <Button
            size="sm"
            className="justify-start rounded-xl"
            disabled={!defaultEntryServer}
            onClick={() => {
              setMobileMenuOpen(false);
              if (defaultEntryServer) setCreateForServer({ server: defaultEntryServer, mode: "node" });
            }}
          >
            <Plus className="h-3.5 w-3.5" /> 创建组网
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="col-span-2 justify-center rounded-xl"
            onClick={() => {
              setManualPos({});
              setMobileMenuOpen(false);
              requestAnimationFrame(() => fitToView({}));
            }}
          >
            <LayoutGrid className="h-3.5 w-3.5" /> 整理自动布局
          </Button>
        </div>
      )}
    </div>
  );
}

export function DesktopCanvasHud({
  onClose,
  scope,
  setScope,
  viewport,
  setManualPos,
  selected,
  setSelected,
  setCreateForServer,
  setTransitForServer,
  canvasQuery,
  setCanvasQuery,
  servers,
  allNodes,
  visibleNodes,
  fitToView,
  zoomBy,
  focusServer,
  defaultEntryServer,
  expandableServerIds,
  allPortsExpanded,
  toggleAllPorts,
}: {
  onClose: () => void;
  scope: "focused" | "all";
  setScope: React.Dispatch<React.SetStateAction<"focused" | "all">>;
  viewport: Viewport;
  setManualPos: React.Dispatch<React.SetStateAction<Record<string, Point>>>;
  selected: Selection;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  setCreateForServer: React.Dispatch<React.SetStateAction<{ server: Server; mode: "node" | "raw" } | null>>;
  setTransitForServer: React.Dispatch<React.SetStateAction<{ server: Server; nodeId?: number } | null>>;
  canvasQuery: string;
  setCanvasQuery: React.Dispatch<React.SetStateAction<string>>;
  servers: Server[];
  allNodes: Node[];
  visibleNodes: CanvasNode[];
  fitToView: (overridePos?: Record<string, Point>) => void;
  zoomBy: (delta: number) => void;
  focusServer: Server | undefined;
  defaultEntryServer: Server | undefined;
  expandableServerIds: number[];
  allPortsExpanded: boolean;
  toggleAllPorts: () => void;
}) {
  return (
    <>
      {/* 桌面端左上角悬浮 HUD：退出 + 标题 + 范围切换 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute left-4 top-4 z-30 hidden max-w-[calc(100%-26rem)] flex-wrap items-center gap-2 rounded-2xl border bg-card/88 p-1.5 shadow-md backdrop-blur-md md:flex"
      >
        <Button size="sm" variant="outline" className="rounded-xl" onClick={onClose}>
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" /> 退出全屏
        </Button>
        <div className="hidden min-w-0 items-center gap-1.5 px-2 text-xs font-semibold xl:flex">
          <Waypoints className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
          <span className="max-w-44 truncate">{focusServer ? `${focusServer.name} · 拓扑画布` : "网络拓扑画布"}</span>
        </div>
        <Tabs
          variant="pill"
          value={scope}
          onChange={(v) => {
            setScope(v as "focused" | "all");
            setSelected(null);
          }}
          items={[
            { value: "focused", label: "仅看本机相关" },
            { value: "all", label: `全部服务器 (${servers.length})` },
          ]}
        />
        {expandableServerIds.length > 0 && (
          <Button
            size="sm"
            variant={allPortsExpanded ? "secondary" : "outline"}
            className={cn("rounded-xl", allPortsExpanded && "border border-primary/35 text-primary")}
            onClick={toggleAllPorts}
          >
            {allPortsExpanded ? (
              <>
                <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" /> 收起端口
              </>
            ) : (
              <>
                <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" /> 展开全部端口
              </>
            )}
          </Button>
        )}
        {(visibleNodes.length >= 4 || allNodes.length > 6) && (
          <div className="relative hidden w-44 lg:block">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input
              className="h-8 rounded-xl pl-8 pr-6 text-xs"
              placeholder="定位节点 / 服务器…"
              aria-label="在画布中搜索节点或服务器"
              value={canvasQuery}
              onChange={(e) => setCanvasQuery(e.target.value)}
            />
            {canvasQuery && (
              <button
                type="button"
                aria-label="清空画布搜索"
                onClick={() => setCanvasQuery("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
        )}
      </div>

      {/* 桌面端右上角悬浮 HUD：原地操作按钮 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute right-4 top-4 z-30 hidden flex-wrap items-center gap-2 rounded-2xl border bg-card/88 p-1.5 shadow-md backdrop-blur-md md:flex"
      >
        <Button size="sm" variant="outline" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setTransitForServer({ server: defaultEntryServer })}>
          <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 节点接落地
        </Button>
        <Button size="sm" variant="outline" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "raw" })}>
          <Network className="h-3.5 w-3.5" aria-hidden="true" /> 多跳转发链
        </Button>
        <Button size="sm" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "node" })}>
          <Plus className="h-3.5 w-3.5" aria-hidden="true" /> 创建组网
        </Button>
      </div>

      {/* 左下角悬浮 HUD：图例 + 手势提示 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute bottom-4 left-4 z-30 hidden flex-wrap items-center gap-3.5 rounded-2xl border bg-card/88 px-3.5 py-2 text-xs text-muted-foreground shadow-md backdrop-blur-md md:flex"
      >
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-orange-500" />组网</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-emerald-500" />接落地</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-0 w-4 border-t-2 border-dashed border-slate-400" />本机直连</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-slate-500" />端口转发</span>
        <span className="h-3 w-px bg-border" aria-hidden="true" />
        <span>拖拽空白平移 · 拖动卡片排布 · 滚轮缩放</span>
      </div>

      {/* 右下角悬浮 HUD：缩放 + 居中适配 + 一键整理布局（手机端弹出底部抽屉时自动让位） */}
      <div
        data-topo-interactive="true"
        className={cn(
          "pointer-events-auto absolute right-3 bottom-[calc(0.75rem+env(safe-area-inset-bottom))] z-30 flex items-center gap-1 rounded-2xl border bg-card/90 p-1.5 shadow-md backdrop-blur-md md:right-4 md:bottom-4",
          selected && "max-md:hidden",
        )}
      >
        <Button size="sm" variant="ghost" className="h-9 w-9 rounded-xl p-0 md:h-8 md:w-8" aria-label="缩小画布" disabled={viewport.zoom <= MIN_ZOOM} onClick={() => zoomBy(-0.15)}>
          <ZoomOut className="h-4 w-4" />
        </Button>
        <span className="min-w-11 text-center text-xs font-medium tabular-nums md:min-w-12">{Math.round(viewport.zoom * 100)}%</span>
        <Button size="sm" variant="ghost" className="h-9 w-9 rounded-xl p-0 md:h-8 md:w-8" aria-label="放大画布" disabled={viewport.zoom >= MAX_ZOOM} onClick={() => zoomBy(0.15)}>
          <ZoomIn className="h-4 w-4" />
        </Button>
        <span className="mx-0.5 h-4 w-px bg-border" aria-hidden="true" />
        <Button size="sm" variant="ghost" className="h-9 rounded-xl px-2.5 text-xs md:h-8" title="居中适配视口" onClick={() => fitToView()}>
          <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" /> 居中
        </Button>
        <Button
          size="sm"
          variant="ghost"
          className="hidden h-8 rounded-xl px-2.5 text-xs md:inline-flex"
          title="恢复自动分列布局"
          onClick={() => {
            setManualPos({});
            requestAnimationFrame(() => fitToView({}));
          }}
        >
          <LayoutGrid className="h-3.5 w-3.5" aria-hidden="true" /> 整理布局
        </Button>
      </div>
    </>
  );
}
