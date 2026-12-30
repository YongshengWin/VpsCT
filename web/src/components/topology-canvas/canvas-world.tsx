import * as React from "react";
import { ChevronDown, ChevronUp, Globe, Move, Network, Server as ServerIcon } from "lucide-react";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import type { CanvasNode, CanvasEdge, Selection, Point, Viewport } from "@/components/topology-canvas/types";
import { edgeStroke, portDotClass, portDestPillClass } from "@/components/topology-canvas/styles";
import { summarizeCardProtocols } from "@/components/topology-canvas/helpers";
import type { CanvasCurve } from "@/components/topology-canvas/curves";

export function CanvasWorld({
  initialServerId,
  viewport,
  selected,
  setSelected,
  hoveredId,
  setHoveredId,
  draggingNodeId,
  portraitCanvas,
  cardElRefs,
  toggleServerExpanded,
  visibleNodes,
  isNodeExpanded,
  getPos,
  getWidth,
  handleNodePointerDown,
  curves,
  isEdgeHi,
  isNodeHi,
  hasOut,
  hasIn,
  edgeById,
}: {
  initialServerId: number;
  viewport: Viewport;
  selected: Selection;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  hoveredId: string | null;
  setHoveredId: React.Dispatch<React.SetStateAction<string | null>>;
  draggingNodeId: string | null;
  portraitCanvas: boolean;
  cardElRefs: React.MutableRefObject<Record<string, HTMLDivElement | null>>;
  toggleServerExpanded: (serverId: number) => void;
  visibleNodes: CanvasNode[];
  isNodeExpanded: (n: CanvasNode) => boolean;
  getPos: (id: string) => Point;
  getWidth: (n: CanvasNode) => number;
  handleNodePointerDown: (e: React.PointerEvent<HTMLDivElement>, node: CanvasNode) => void;
  curves: CanvasCurve[];
  isEdgeHi: (e: CanvasEdge) => boolean;
  isNodeHi: (n: CanvasNode) => boolean;
  hasOut: Set<string>;
  hasIn: Set<string>;
  edgeById: Map<string, CanvasEdge>;
}) {
  return (
    <div
      className="absolute left-0 top-0 origin-top-left"
      style={{ transform: `translate3d(${viewport.x}px, ${viewport.y}px, 0) scale(${viewport.zoom})` }}
    >
      {/* SVG 贝塞尔曲线层（无边界裁切） */}
      <svg
        className="pointer-events-none absolute left-0 top-0 h-1 w-1 overflow-visible"
        aria-hidden="true"
      >
        <defs>
          {["#f97316", "#10b981", "#64748b", "#94a3b8", "#d97706", "#e11d48"].map((c) => (
            <marker
              key={c}
              id={`inf-arrow-${c.slice(1)}`}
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
          const hi = isEdgeHi(edge);
          return (
            <path
              key={edge.id}
              d={d}
              fill="none"
              stroke={st.stroke}
              strokeWidth={hi ? (edge.bundledNodes ? 3.2 : 2.4) : 1.5}
              strokeDasharray={st.dash}
              opacity={hi ? 0.95 : 0.22}
              markerEnd={`url(#inf-arrow-${st.stroke.slice(1)})`}
            />
          );
        })}
      </svg>

      {/* 可点击连线胶囊标签层 */}
      {curves.map(({ edge, mx, my, compactLabel }) => {
        const st = edgeStroke(edge.kind, edge.tone);
        const hi = isEdgeHi(edge);
        const isSel = selected?.type === "edge" && selected.edge.id === edge.id;
        const isFocused = isSel || hoveredId === edge.groupId;
        if (compactLabel && !isFocused) return null;
        return (
          <button
            key={`lbl-${edge.id}`}
            type="button"
            data-topo-interactive="true"
            onClick={(ev) => {
              ev.stopPropagation();
              setSelected({ type: "edge", edge });
            }}
            onMouseEnter={() => setHoveredId(edge.groupId)}
            onMouseLeave={() => setHoveredId(null)}
            style={{ left: mx, top: my }}
            className={cn(
              "absolute z-10 -translate-x-1/2 -translate-y-1/2 cursor-pointer whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium shadow-xs transition-opacity",
              st.badge,
              hi ? "opacity-100" : "opacity-25",
              isSel && "ring-2 ring-primary/45",
            )}
          >
            {edge.label}
          </button>
        );
      })}

      {/* 可自由拖拽的节点卡片层 */}
      {visibleNodes.map((n) => {
        const pos = getPos(n.id);
        const hi = isNodeHi(n);
        const isSel = selected?.type === "node" && selected.node.id === n.id;
        const isDragging = draggingNodeId === n.id;
        const isFocus = n.serverId === initialServerId;
        const expanded = isNodeExpanded(n);
        const slotCount = n.portSlots?.length ?? 0;
        const cardWidth = getWidth(n);
        return (
          <div
            key={n.id}
            data-topo-interactive="true"
            ref={(el) => {
              cardElRefs.current[n.id] = el;
            }}
            onPointerDown={(e) => handleNodePointerDown(e, n)}
            onMouseEnter={() => setHoveredId(n.id)}
            onMouseLeave={() => setHoveredId(null)}
            style={{ left: pos.x, top: pos.y, width: cardWidth }}
            className={cn(
              "group absolute z-20 rounded-2xl border bg-card/95 p-3.5 text-left shadow-sm backdrop-blur-xs transition-shadow",
              isDragging ? "z-30 cursor-grabbing shadow-xl ring-2 ring-primary/50" : "cursor-grab hover:border-primary/45 hover:shadow-md",
              isSel && "border-primary ring-2 ring-primary/30",
              isFocus && !isSel && "border-primary/40",
              n.kind !== "server" && "border-dashed",
              hi ? "opacity-100" : "opacity-30",
            )}
          >
            {/* 锚点圆点（桌面横向在左右边；手机竖向画布在上下边；展开态由每个端口插槽独立提供出点） */}
            {hasIn.has(n.id) && (
              <span
                aria-hidden="true"
                className={cn(
                  "pointer-events-none absolute h-3 w-3 rounded-full border-2 border-card bg-primary/80 shadow-2xs",
                  portraitCanvas ? "-top-1.5 left-1/2 -translate-x-1/2" : "-left-1.5 top-1/2 -translate-y-1/2",
                )}
              />
            )}
            {hasOut.has(n.id) && (!expanded || portraitCanvas) && (
              <span
                aria-hidden="true"
                className={cn(
                  "pointer-events-none absolute h-3 w-3 rounded-full border-2 border-card bg-primary/80 shadow-2xs",
                  portraitCanvas ? "-bottom-1.5 left-1/2 -translate-x-1/2" : "-right-1.5 top-1/2 -translate-y-1/2",
                )}
              />
            )}

            <div className="flex items-start justify-between gap-2">
              <div className="flex min-w-0 items-center gap-2">
                {n.kind === "server" ? (
                  <ServerIcon className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
                ) : n.kind === "external_egress" ? (
                  <Globe className="h-4 w-4 shrink-0 text-emerald-600" aria-hidden="true" />
                ) : n.kind === "direct_egress" ? (
                  <Globe className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                ) : (
                  <Network className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                )}
                <span className="truncate text-sm font-semibold">{n.title}</span>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                {n.online !== undefined && (
                  <span
                    className={cn("h-2 w-2 rounded-full", n.online ? "bg-emerald-500" : "bg-muted-foreground/45")}
                    title={n.online ? "在线" : "离线"}
                  />
                )}
                <Move className="h-3.5 w-3.5 text-muted-foreground/40 opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
              </div>
            </div>
            <p className="mt-1 truncate text-xs text-muted-foreground">{n.subtitle}</p>

            {expanded && n.portSlots && n.portSlots.length > 0 ? (
              <div className="mt-2.5 space-y-1.5 border-t pt-2.5">
                {n.portSlots.map((slot) => {
                  const slotEdge = edgeById.get(slot.edgeId);
                  const isSlotSel =
                    selected?.type === "edge" &&
                    (selected.edge.id === slot.edgeId || selected.edge.groupId === slot.edgeGroupId);
                  const isSlotHover = hoveredId === slot.edgeGroupId;
                  return (
                    <button
                      key={slot.key}
                      type="button"
                      data-port-key={slot.key}
                      data-topo-interactive="true"
                      onPointerDown={(ev) => ev.stopPropagation()}
                      onClick={(ev) => {
                        ev.stopPropagation();
                        if (slotEdge) {
                          setSelected({ type: "edge", edge: slotEdge });
                        } else {
                          setSelected({ type: "node", node: n });
                        }
                      }}
                      onMouseEnter={(ev) => {
                        ev.stopPropagation();
                        setHoveredId(slot.edgeGroupId);
                      }}
                      onMouseLeave={(ev) => {
                        ev.stopPropagation();
                        setHoveredId(n.id);
                      }}
                      className={cn(
                        "relative flex w-full cursor-pointer items-center justify-between gap-2 rounded-xl border px-2.5 py-1.5 text-left transition-colors",
                        isSlotSel
                          ? "border-primary bg-primary/10 ring-1 ring-primary/30"
                          : isSlotHover
                            ? "border-primary/45 bg-muted/70"
                            : "border-border/70 bg-muted/35 hover:border-primary/35 hover:bg-muted/60",
                      )}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className="mono shrink-0 rounded bg-card px-1.5 py-0.5 text-[10px] font-semibold text-foreground shadow-2xs">
                            :{slot.port}
                          </span>
                          <span className="truncate text-[11px] font-medium text-foreground">{slot.title}</span>
                        </div>
                        <p className="mt-0.5 truncate text-[10px] text-muted-foreground">{slot.protocol}</p>
                      </div>
                      <span
                        className={cn(
                          "max-w-[7.2rem] shrink-0 truncate rounded-full px-2 py-0.5 text-[10px] font-semibold",
                          portDestPillClass(slot.destKind, slot.tone),
                        )}
                        title={slot.destLabel}
                      >
                        {slot.destLabel}
                      </span>
                      {/* 端口行独立右侧连线圆点（紧贴卡片右边框，与曲线起点像素级对齐） */}
                      {slotEdge && (
                        <span
                          aria-hidden="true"
                          className={cn(
                            "pointer-events-none absolute -right-[20px] top-1/2 h-2.5 w-2.5 -translate-y-1/2 rounded-full border-2 border-card shadow-2xs transition-transform",
                            portDotClass(slot.destKind, slot.tone),
                            (isSlotSel || isSlotHover) && "scale-125",
                          )}
                        />
                      )}
                    </button>
                  );
                })}
              </div>
            ) : (
              n.nodes &&
              n.nodes.length > 0 && (
                <div className="mt-2.5 flex flex-wrap gap-1">
                  {n.nodes.length <= 4 ? (
                    n.nodes.map((nd) => (
                      <span key={nd.id} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                        {PROTOCOL_LABELS[nd.protocol] ?? nd.protocol} :{nd.listen_port || nd.port}
                      </span>
                    ))
                  ) : (
                    <>
                      {summarizeCardProtocols(n.nodes).map((item) => (
                        <span key={item.label} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">
                          {item.label} ×{item.count}
                        </span>
                      ))}
                      <span className="rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary">
                        共 {n.nodes.length} 个
                      </span>
                    </>
                  )}
                </div>
              )
            )}

            {n.kind === "server" && n.serverId && slotCount > 0 && (
              <div className="mt-2.5 flex items-center justify-between border-t border-border/60 pt-2">
                <span className="text-[11px] text-muted-foreground">
                  {expanded ? `已展开 ${slotCount} 个监听端口` : `${slotCount} 个监听端口`}
                </span>
                <button
                  type="button"
                  data-topo-interactive="true"
                  onPointerDown={(ev) => ev.stopPropagation()}
                  onClick={(ev) => {
                    ev.stopPropagation();
                    toggleServerExpanded(n.serverId!);
                  }}
                  className={cn(
                    "inline-flex cursor-pointer items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-semibold transition-colors",
                    expanded
                      ? "bg-primary/12 text-primary hover:bg-primary/20"
                      : "bg-muted text-foreground/80 hover:bg-accent hover:text-foreground",
                  )}
                >
                  {expanded ? (
                    <>
                      收起端口 <ChevronUp className="h-3 w-3" aria-hidden="true" />
                    </>
                  ) : (
                    <>
                      展开端口 <ChevronDown className="h-3 w-3" aria-hidden="true" />
                    </>
                  )}
                </button>
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}
