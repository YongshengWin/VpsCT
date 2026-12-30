import * as React from "react";
import { GripVertical, ChevronDown, ChevronRight, ChevronsDownUp, ChevronsUpDown } from "lucide-react";
import { DndContext, closestCenter, type DragEndEvent, useSensors } from "@dnd-kit/core";
import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";
import type { Node } from "@/lib/types";
import { cn } from "@/lib/utils";
import { Table, Th } from "@/components/ui";
import { chainFrontWarningText, groupAccentBarClass } from "@/pages/nodes/helpers";
import { NodeRow, NodeCard, SortableRow } from "@/pages/nodes/node-row";

export type NodeGroup = { key: string; label: string; items: Node[] };

export function NodesCardList({
  selected,
  setSelected,
  filtered,
  showGroupHeaders,
  groupedList,
  collapsedGroups,
  toggleGroupCollapsed,
  setDetail,
  frontLookupMap,
  handleQuickChain,
  handleEditChain,
  handleUnchain,
  toggleAllGroups,
  allGroupsCollapsed,
}: {
  selected: Set<number>;
  setSelected: React.Dispatch<React.SetStateAction<Set<number>>>;
  filtered: Node[];
  showGroupHeaders: boolean;
  groupedList: NodeGroup[] | null;
  collapsedGroups: Set<string>;
  toggleGroupCollapsed: (key: string) => void;
  setDetail: React.Dispatch<React.SetStateAction<Node | null>>;
  frontLookupMap: Map<number, Node> | null;
  handleQuickChain: (n: Node) => void;
  handleEditChain: (n: Node) => void;
  handleUnchain: (n: Node) => void;
  toggleAllGroups: () => void;
  allGroupsCollapsed: boolean;
}) {
  return (
    <div className="space-y-3 md:hidden">
      <div className="flex items-center justify-between px-1 text-xs text-muted-foreground">
        <label className="inline-flex items-center gap-2 py-1">
          <input
            type="checkbox"
            className="h-4 w-4 accent-primary"
            checked={selected.size > 0 && selected.size === filtered.length}
            onChange={(e) => setSelected(e.target.checked ? new Set(filtered.map((n) => n.id)) : new Set())}
          />
          全选当前（{filtered.length}）
        </label>
        {showGroupHeaders ? (
          <button
            type="button"
            onClick={toggleAllGroups}
            className="inline-flex items-center gap-1 rounded-lg px-2 py-1 font-medium text-primary active:bg-primary/10"
          >
            {allGroupsCollapsed ? (
              <>
                <ChevronsUpDown className="h-3.5 w-3.5" aria-hidden="true" /> 全部展开
              </>
            ) : (
              <>
                <ChevronsDownUp className="h-3.5 w-3.5" aria-hidden="true" /> 全部折叠
              </>
            )}
          </button>
        ) : (
          <span>点击卡片查看详情</span>
        )}
      </div>
      {showGroupHeaders && groupedList
        ? groupedList.map((g) => {
            const collapsed = collapsedGroups.has(g.key);
            const groupAllSel = g.items.length > 0 && g.items.every((item) => selected.has(item.id));
            const groupSelCount = g.items.reduce((sum, item) => sum + (selected.has(item.id) ? 1 : 0), 0);
            return (
              <div key={g.key} className="space-y-2">
                <div
                  role="button"
                  tabIndex={0}
                  aria-expanded={!collapsed}
                  onClick={() => toggleGroupCollapsed(g.key)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      toggleGroupCollapsed(g.key);
                    }
                  }}
                  className="flex cursor-pointer select-none items-center justify-between gap-2 rounded-xl border border-border bg-secondary/85 px-3 py-2.5 shadow-2xs transition-colors active:bg-secondary dark:bg-muted/70"
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <input
                      type="checkbox"
                      aria-label={`选择分组 ${g.label}`}
                      className="h-4 w-4 shrink-0 accent-primary"
                      checked={groupAllSel}
                      onClick={(e) => e.stopPropagation()}
                      onChange={(e) =>
                        setSelected((prev) => {
                          const next = new Set(prev);
                          for (const item of g.items) {
                            if (e.target.checked) next.add(item.id);
                            else next.delete(item.id);
                          }
                          return next;
                        })
                      }
                    />
                    {collapsed ? (
                      <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    ) : (
                      <ChevronDown className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    )}
                    <span className={cn("h-4 w-1 shrink-0 rounded-full", groupAccentBarClass(g.key))} aria-hidden="true" />
                    <span className="truncate text-[13px] font-semibold text-foreground">{g.label}</span>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {collapsed && groupSelCount > 0 && (
                      <span className="rounded-full bg-primary/15 px-2 py-0.5 text-[11px] font-semibold text-primary">
                        已选 {groupSelCount}
                      </span>
                    )}
                    <span className="rounded-full border border-border/80 bg-background px-2 py-0.5 text-[11px] font-semibold tabular-nums text-foreground">
                      {g.items.length} 个
                    </span>
                  </div>
                </div>
                {!collapsed &&
                  g.items.map((n) => (
                    <NodeCard
                      key={n.id}
                      n={n}
                      onOpen={() => setDetail(n)}
                      selectable
                      selected={selected.has(n.id)}
                      onSelect={(v) => setSelected((s) => { const c = new Set(s); v ? c.add(n.id) : c.delete(n.id); return c; })}
                      chainFrontWarning={chainFrontWarningText(n, frontLookupMap)}
                      onQuickChain={handleQuickChain}
                      onEditChain={handleEditChain}
                      onUnchain={handleUnchain}
                    />
                  ))}
              </div>
            );
          })
        : filtered.map((n) => (
            <NodeCard
              key={n.id}
              n={n}
              onOpen={() => setDetail(n)}
              selectable
              selected={selected.has(n.id)}
              onSelect={(v) => setSelected((s) => { const c = new Set(s); v ? c.add(n.id) : c.delete(n.id); return c; })}
              chainFrontWarning={chainFrontWarningText(n, frontLookupMap)}
              onQuickChain={handleQuickChain}
              onEditChain={handleEditChain}
              onUnchain={handleUnchain}
            />
          ))}
    </div>
  );
}

export function NodesTable({
  selected,
  setSelected,
  filtered,
  showGroupHeaders,
  groupedList,
  collapsedGroups,
  toggleGroupCollapsed,
  setDetail,
  frontLookupMap,
  handleQuickChain,
  handleEditChain,
  handleUnchain,
  sensors,
  onDragEnd,
  canDrag,
}: {
  selected: Set<number>;
  setSelected: React.Dispatch<React.SetStateAction<Set<number>>>;
  filtered: Node[];
  showGroupHeaders: boolean;
  groupedList: NodeGroup[] | null;
  collapsedGroups: Set<string>;
  toggleGroupCollapsed: (key: string) => void;
  setDetail: React.Dispatch<React.SetStateAction<Node | null>>;
  frontLookupMap: Map<number, Node> | null;
  handleQuickChain: (n: Node) => void;
  handleEditChain: (n: Node) => void;
  handleUnchain: (n: Node) => void;
  sensors: ReturnType<typeof useSensors>;
  onDragEnd: (e: DragEndEvent) => void;
  canDrag: boolean;
}) {
  return (
    <div className="hidden md:block">
      <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={onDragEnd}>
        <SortableContext items={filtered.map((n) => n.id)} strategy={verticalListSortingStrategy}>
          <Table>
            <thead>
              <tr className="border-b">
                <Th className="w-8"><input type="checkbox" className="h-4 w-4 accent-primary" checked={selected.size > 0 && selected.size === filtered.length} onChange={(e) => setSelected(e.target.checked ? new Set(filtered.map((n) => n.id)) : new Set())} /></Th>
                <Th className="w-8"></Th>
                <Th>名称</Th><Th>协议</Th><Th>地址</Th><Th>来源</Th><Th>近 30 天用量</Th><Th>状态</Th><Th></Th>
              </tr>
            </thead>
            <tbody>
              {showGroupHeaders && groupedList
                ? groupedList.map((g, gIdx) => {
                    const collapsed = collapsedGroups.has(g.key);
                    const prevCollapsed = gIdx > 0 && collapsedGroups.has(groupedList[gIdx - 1].key);
                    const groupAllSel = g.items.length > 0 && g.items.every((item) => selected.has(item.id));
                    const groupSelCount = g.items.reduce((sum, item) => sum + (selected.has(item.id) ? 1 : 0), 0);
                    return (
                      <React.Fragment key={g.key}>
                        {gIdx > 0 && !prevCollapsed && (
                          <tr aria-hidden="true" className="h-2.5 bg-background">
                            <td colSpan={9} className="p-0" />
                          </tr>
                        )}
                        <tr
                          role="button"
                          tabIndex={0}
                          aria-expanded={!collapsed}
                          onClick={() => toggleGroupCollapsed(g.key)}
                          onKeyDown={(e) => {
                            if (e.key === "Enter" || e.key === " ") {
                              e.preventDefault();
                              toggleGroupCollapsed(g.key);
                            }
                          }}
                          className={cn(
                            "cursor-pointer select-none border-b border-border bg-secondary/90 transition-colors hover:bg-secondary dark:bg-muted/75 dark:hover:bg-muted",
                            gIdx > 0 && "border-t-2 border-t-border",
                          )}
                        >
                          <td className="px-4 py-2.5" colSpan={9}>
                            <div className="flex items-center justify-between gap-3">
                              <div className="flex min-w-0 items-center gap-2.5">
                                <input
                                  type="checkbox"
                                  aria-label={`选择分组 ${g.label}`}
                                  className="h-4 w-4 shrink-0 accent-primary"
                                  checked={groupAllSel}
                                  onClick={(e) => e.stopPropagation()}
                                  onChange={(e) =>
                                    setSelected((prev) => {
                                      const next = new Set(prev);
                                      for (const item of g.items) {
                                        if (e.target.checked) next.add(item.id);
                                        else next.delete(item.id);
                                      }
                                      return next;
                                    })
                                  }
                                />
                                <span className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-muted-foreground">
                                  {collapsed ? (
                                    <ChevronRight className="h-4 w-4" aria-hidden="true" />
                                  ) : (
                                    <ChevronDown className="h-4 w-4" aria-hidden="true" />
                                  )}
                                </span>
                                <span className={cn("h-4 w-1 shrink-0 rounded-full", groupAccentBarClass(g.key))} aria-hidden="true" />
                                <span className="truncate text-[13px] font-semibold text-foreground">{g.label}</span>
                              </div>
                              <div className="flex shrink-0 items-center gap-2">
                                {collapsed && groupSelCount > 0 && (
                                  <span className="rounded-full bg-primary/15 px-2 py-0.5 text-[11px] font-semibold text-primary">
                                    已选 {groupSelCount}
                                  </span>
                                )}
                                <span className="rounded-full border border-border/80 bg-background px-2.5 py-0.5 text-[11px] font-semibold tabular-nums text-foreground shadow-2xs">
                                  {g.items.length} 个{collapsed ? " · 已折叠" : ""}
                                </span>
                              </div>
                            </div>
                          </td>
                        </tr>
                        {!collapsed &&
                          g.items.map((n) => (
                            <NodeRow
                              key={n.id}
                              n={n}
                              onOpen={() => setDetail(n)}
                              selectable
                              selected={selected.has(n.id)}
                              onSelect={(v) => setSelected((s) => { const c = new Set(s); v ? c.add(n.id) : c.delete(n.id); return c; })}
                              chainFrontWarning={chainFrontWarningText(n, frontLookupMap)}
                              onQuickChain={handleQuickChain}
                              onEditChain={handleEditChain}
                              onUnchain={handleUnchain}
                              dragHandle={<span className="text-muted-foreground/30"><GripVertical className="h-4 w-4" /></span>}
                            />
                          ))}
                      </React.Fragment>
                    );
                  })
                : filtered.map((n) => {
                    const frontWarning = chainFrontWarningText(n, frontLookupMap);
                    return canDrag ? (
                      <SortableRow
                        key={n.id}
                        n={n}
                        onOpen={() => setDetail(n)}
                        selected={selected.has(n.id)}
                        onSelect={(v) => setSelected((s) => { const c = new Set(s); v ? c.add(n.id) : c.delete(n.id); return c; })}
                        chainFrontWarning={frontWarning}
                        onQuickChain={handleQuickChain}
                        onEditChain={handleEditChain}
                        onUnchain={handleUnchain}
                      />
                    ) : (
                      <NodeRow
                        key={n.id}
                        n={n}
                        onOpen={() => setDetail(n)}
                        selectable
                        selected={selected.has(n.id)}
                        onSelect={(v) => setSelected((s) => { const c = new Set(s); v ? c.add(n.id) : c.delete(n.id); return c; })}
                        chainFrontWarning={frontWarning}
                        onQuickChain={handleQuickChain}
                        onEditChain={handleEditChain}
                        onUnchain={handleUnchain}
                        dragHandle={<span className="text-muted-foreground/30"><GripVertical className="h-4 w-4" /></span>}
                      />
                    );
                  })}
            </tbody>
          </Table>
        </SortableContext>
      </DndContext>
    </div>
  );
}
