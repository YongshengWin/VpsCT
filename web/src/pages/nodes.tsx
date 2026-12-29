import { SSHClientFields } from "@/components/ssh-client-fields";
import { TunnelClientFields } from "@/components/tunnel-client-fields";
import * as React from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, Plus, Upload, Trash2, Pencil, QrCode, RotateCcw, Search, GripVertical, Link2, Unlink, ArrowRightLeft, Shuffle, AlertTriangle, ArrowRight, ChevronDown, ChevronRight, ChevronsDownUp, ChevronsUpDown } from "lucide-react";
import { DndContext, closestCenter, type DragEndEvent, PointerSensor, useSensor, useSensors } from "@dnd-kit/core";
import { SortableContext, arrayMove, useSortable, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { del, get, post, put } from "@/lib/api";
import type { NetworkView, Node, ResolveStrategy, Series, Server } from "@/lib/types";
import { RESOLVE_STRATEGY_LABELS } from "@/lib/types";
import { nodeSelectFilters } from "@/lib/node-select-filters";
import { copyText, fmtBytes, fmtDate, PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Badge, Button, Confirm, Dialog, Empty, Field, Input, PageHeader, Select, Spinner, Switch, Table, Td, Th, Tr, Textarea, Pre, Tabs, Code } from "@/components/ui";
import { useToast } from "@/components/toast";
import { TrafficIO } from "@/components/traffic-ways";
import { TrafficBars } from "@/components/charts";
import { trafficIO } from "@/lib/traffic-billing";
import {
  NodeNetworkSummary,
  NodeNetworkPolicyFields,
  defaultNodeNetworkPolicy,
  isDefaultNetworkPolicy,
  resetNodeNetworkPolicy,
  validateNodeNetworkFields,
  type BindingRequest,
  type PortChangeResult,
} from "@/components/node-network";
import { UnavailablePortWarning } from "@/components/unavailable-ports";
import type { UnavailablePort } from "@/lib/unavailable-ports";
import { NetworkChecks } from "@/components/network-operations";
import { NetworkImpactPreview } from "@/components/network-impact";
import {
  canBindNodeNetwork,
  networkOperationID,
  networkRequestUncertain,
  type EgressProfile,
  type NetworkOperation,
  type NetworkReadiness,
  type NodeNetworkPolicy,
} from "@/lib/network";
import { useIsAdmin } from "@/lib/auth";

export function ProtocolBadge({ p }: { p: string }) {
  return <Badge variant="outline">{PROTOCOL_LABELS[p] ?? p}</Badge>;
}

export function SourceBadge({ n }: { n: Node }) {
  if (n.share_id) return <Badge variant="info">分享 · {n.share_name}</Badge>;
  if (n.source === "deployed") return <Badge variant="success">部署 · {n.server_name}</Badge>;
  if (n.source === "imported") return <Badge variant="secondary">导入 · {n.external_name}</Badge>;
  if (n.source === "chain") return <Badge variant="info">链式{n.chain_front_name ? ` · 经 ${n.chain_front_name}` : ""}</Badge>;
  return <Badge variant="secondary">手动</Badge>;
}

export type ChainDialogState =
  | { mode: "create"; frontId?: number; landingId?: number }
  | { mode: "batch"; batchIds: number[] }
  | { mode: "edit"; chainNode: Node };

function nodeSourceTag(n: Node): string {
  if (n.source === "deployed") return n.server_name ? `[${n.server_name}]` : "[已部署]";
  if (n.source === "imported") return n.external_name ? `[导入·${n.external_name}]` : "[导入]";
  if (n.source === "chain") return "[链式]";
  return "[手动]";
}

function nodeOptionLabel(n: Node): string {
  const proto = PROTOCOL_LABELS[n.protocol] ?? n.protocol;
  return `${nodeSourceTag(n)} ${n.name} · ${proto} :${n.port}`;
}

function chainFrontWarningText(n: Node, lookup: Map<number, Node> | null): string | undefined {
  if (n.source !== "chain" || n.revoked || !lookup) return undefined;
  if (!n.chain_front_node_id) return "前置已移除";
  const front = lookup.get(n.chain_front_node_id);
  if (!front || front.revoked) return "前置已移除";
  if (!front.enabled) return "前置已停用";
  return undefined;
}

export function NodeRow({
  n,
  onOpen,
  selectable,
  selected,
  onSelect,
  dragHandle,
  rowRef,
  style,
  configurationHint,
  chainFrontWarning,
  onQuickChain,
  onEditChain,
  onUnchain,
}: {
  configurationHint?: string;
  chainFrontWarning?: string;
  n: Node;
  onOpen: () => void;
  selectable?: boolean;
  selected?: boolean;
  onSelect?: (v: boolean) => void;
  dragHandle?: React.ReactNode;
  rowRef?: (el: HTMLTableRowElement | null) => void;
  style?: React.CSSProperties;
  onQuickChain?: (n: Node) => void;
  onEditChain?: (n: Node) => void;
  onUnchain?: (n: Node) => void;
}) {
  const io = trafficIO(n.traffic?.inbound, n.traffic?.outbound);
  const isAdmin = useIsAdmin();
  const [renaming, setRenaming] = React.useState(false);
  return (
    <Tr ref={rowRef} style={style} className={cn(n.revoked && "opacity-50", "cursor-pointer")} onClick={onOpen}>
      {selectable && (
        <Td className="w-8" onClick={(e) => e.stopPropagation()}>
          <input type="checkbox" checked={!!selected} onChange={(e) => onSelect?.(e.target.checked)} className="h-4 w-4 accent-primary" />
        </Td>
      )}
      {dragHandle !== undefined && <Td className="w-8" onClick={(e) => e.stopPropagation()}>{dragHandle}</Td>}
      <Td>
        <p className="max-w-[20rem] wrap-break-word font-medium">{n.name}</p>
        {n.source === "chain" && n.chain_front_name && (
          <p className="mt-0.5 flex items-center gap-1 text-[11px] text-muted-foreground">
            <Link2 className="h-3 w-3 shrink-0" />
            <span>经 {n.chain_front_name} 前置</span>
          </p>
        )}
        {n.tags?.length ? <p className="mt-0.5 flex flex-wrap gap-1">{n.tags.map((t) => <span key={t} className="rounded bg-muted px-1 text-[10px] text-muted-foreground">{t}</span>)}</p> : null}
      </Td>
      <Td><ProtocolBadge p={n.protocol} /></Td>
      <Td className="mono text-xs text-muted-foreground">{n.server || "—"}:{n.port}</Td>
      <Td><SourceBadge n={n} /></Td>
      <Td>{n.source !== "deployed" ? <span className="text-xs text-muted-foreground">不可采集</span> : !n.traffic ? <span className="text-xs text-muted-foreground">暂不可用</span> : !n.traffic.has_data ? <span className="text-xs text-muted-foreground">暂无采集记录</span> : <div><p className="tabular-nums font-medium">{fmtBytes(io.total)}</p><p className="text-xs text-muted-foreground">入站 {fmtBytes(io.inbound)} · 出站 {fmtBytes(io.outbound)}</p></div>}</Td>
      <Td>
        {configurationHint && <p className="mb-1 max-w-48 text-xs text-amber-600">{configurationHint} · 见服务器提示</p>}
        {chainFrontWarning && (
          <div className="mb-1">
            <Badge variant="warning" className="gap-1">
              <AlertTriangle className="h-3 w-3" />
              {chainFrontWarning}
            </Badge>
          </div>
        )}
        {n.revoked ? <Badge variant="destructive">已撤销</Badge> : n.enabled ? <Badge variant="success">启用</Badge> : <Badge variant="secondary">禁用</Badge>}
      </Td>
      <Td className="whitespace-nowrap text-right" onClick={(e) => e.stopPropagation()}>
        {!n.revoked && n.source !== "chain" && onQuickChain && (
          <Button size="icon" variant="ghost" title="以此节点创建链式" aria-label={`以此节点创建链式 ${n.name}`} onClick={() => onQuickChain(n)}>
            <Link2 className="h-4 w-4" />
          </Button>
        )}
        {!n.revoked && n.source === "chain" && onEditChain && (
          <Button size="icon" variant="ghost" title="修改链式前置" aria-label={`修改链式前置 ${n.name}`} onClick={() => onEditChain(n)}>
            <Link2 className="h-4 w-4" />
          </Button>
        )}
        {!n.revoked && n.source === "chain" && onUnchain && (
          <Button size="icon" variant="ghost" className="text-red-500 hover:text-red-600" title="解除链式" aria-label={`解除链式 ${n.name}`} onClick={() => onUnchain(n)}>
            <Unlink className="h-4 w-4" />
          </Button>
        )}
        {isAdmin && n.source === "imported" && <>
          <Button size="icon" variant="ghost" title="重命名" aria-label={`重命名 ${n.name}`} onClick={() => setRenaming(true)}><Pencil className="h-4 w-4" /></Button>
          {renaming && <NodeRenameDialog node={n} onClose={() => setRenaming(false)} />}
        </>}
        {n.uri && (
          <Button size="icon" variant="ghost" title="复制链接" onClick={async () => { await copyText(n.uri!); }}>
            <Copy className="h-4 w-4" />
          </Button>
        )}
      </Td>
    </Tr>
  );
}

export function NodeCard({
  n,
  onOpen,
  selectable,
  selected,
  onSelect,
  configurationHint,
  chainFrontWarning,
  onQuickChain,
  onEditChain,
  onUnchain,
}: {
  configurationHint?: string;
  chainFrontWarning?: string;
  n: Node;
  onOpen: () => void;
  selectable?: boolean;
  selected?: boolean;
  onSelect?: (v: boolean) => void;
  onQuickChain?: (n: Node) => void;
  onEditChain?: (n: Node) => void;
  onUnchain?: (n: Node) => void;
}) {
  const io = trafficIO(n.traffic?.inbound, n.traffic?.outbound);
  const isAdmin = useIsAdmin();
  const [renaming, setRenaming] = React.useState(false);
  return (
    <div
      onClick={onOpen}
      className={cn(
        "cursor-pointer rounded-2xl border border-border/60 bg-card p-3.5 shadow-card transition-colors active:bg-muted/40 dark:border-border",
        n.revoked && "opacity-55",
        selected && "border-primary/60 bg-primary/4",
      )}
    >
      <div className="flex items-start gap-2.5">
        {selectable && (
          <label
            className="-ml-1 -mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <input
              type="checkbox"
              checked={!!selected}
              aria-label={`选择节点 ${n.name}`}
              onChange={(e) => onSelect?.(e.target.checked)}
              className="h-4 w-4 accent-primary"
            />
          </label>
        )}
        <div className="min-w-0 flex-1">
          <div className="flex items-start justify-between gap-2">
            <p className="min-w-0 flex-1 wrap-break-word text-sm font-semibold leading-snug">{n.name}</p>
            <div className="flex shrink-0 items-center gap-1">
              {n.revoked ? <Badge variant="destructive">已撤销</Badge> : n.enabled ? <Badge variant="success">启用</Badge> : <Badge variant="secondary">禁用</Badge>}
            </div>
          </div>
          {n.source === "chain" && n.chain_front_name && (
            <p className="mt-1 flex items-center gap-1 text-xs text-muted-foreground">
              <Link2 className="h-3 w-3 shrink-0" />
              <span>经 {n.chain_front_name} 前置</span>
            </p>
          )}
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            <ProtocolBadge p={n.protocol} />
            <SourceBadge n={n} />
            {chainFrontWarning && (
              <Badge variant="warning" className="gap-1">
                <AlertTriangle className="h-3 w-3" />
                {chainFrontWarning}
              </Badge>
            )}
          </div>
          <p className="mono mt-2 truncate text-xs text-muted-foreground">{n.server || "—"}:{n.port}</p>
          {configurationHint && <p className="mt-1 text-xs text-amber-600">{configurationHint} · 见服务器提示</p>}
          {n.tags?.length ? (
            <div className="mt-1.5 flex flex-wrap gap-1">
              {n.tags.map((t) => (
                <span key={t} className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                  {t}
                </span>
              ))}
            </div>
          ) : null}
        </div>
      </div>

      <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-border/60 pt-2" onClick={(e) => e.stopPropagation()}>
        <div className="min-w-0 text-xs text-muted-foreground">
          {n.source === "deployed" && n.traffic?.has_data ? (
            <span className="tabular-nums font-medium text-foreground">
              近 30 天 {fmtBytes(io.total)}
              <span className="ml-1.5 font-normal text-muted-foreground">↑{fmtBytes(io.outbound)} ↓{fmtBytes(io.inbound)}</span>
            </span>
          ) : (
            <span>{n.source !== "deployed" ? "外部/链式节点" : "暂无采集记录"}</span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          {!n.revoked && n.source !== "chain" && onQuickChain && (
            <Button size="icon" variant="ghost" title="以此节点创建链式" aria-label={`以此节点创建链式 ${n.name}`} onClick={() => onQuickChain(n)}>
              <Link2 className="h-4 w-4" />
            </Button>
          )}
          {!n.revoked && n.source === "chain" && onEditChain && (
            <Button size="icon" variant="ghost" title="修改链式前置" aria-label={`修改链式前置 ${n.name}`} onClick={() => onEditChain(n)}>
              <Link2 className="h-4 w-4" />
            </Button>
          )}
          {!n.revoked && n.source === "chain" && onUnchain && (
            <Button size="icon" variant="ghost" className="text-red-500 hover:text-red-600" title="解除链式" aria-label={`解除链式 ${n.name}`} onClick={() => onUnchain(n)}>
              <Unlink className="h-4 w-4" />
            </Button>
          )}
          {isAdmin && n.source === "imported" && (
            <>
              <Button size="icon" variant="ghost" title="重命名" aria-label={`重命名 ${n.name}`} onClick={() => setRenaming(true)}>
                <Pencil className="h-4 w-4" />
              </Button>
              {renaming && <NodeRenameDialog node={n} onClose={() => setRenaming(false)} />}
            </>
          )}
          {n.uri && (
            <Button size="icon" variant="ghost" title="复制链接" aria-label={`复制链接 ${n.name}`} onClick={async () => { await copyText(n.uri!); }}>
              <Copy className="h-4 w-4" />
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}

function NodeRenameDialog({ node, onClose }: { node: Node; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = React.useState(node.name);
  const rename = useMutation({
    mutationFn: () => put<Node>(`/api/v1/nodes/${node.id}`, { name: name.trim() }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      toast.success("已重命名");
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });
  return createPortal(<div className="text-left"><Dialog open onClose={() => { if (!rename.isPending) onClose(); }} title="重命名节点" description="自定义名称会用于订阅输出，刷新上游订阅后仍会保留。"
    footer={<><Button variant="outline" disabled={rename.isPending} onClick={onClose}>取消</Button><Button loading={rename.isPending} disabled={!name.trim() || name.trim() === node.name} onClick={() => rename.mutate()}>保存</Button></>}>
    <form onSubmit={(e) => { e.preventDefault(); if (name.trim() && name.trim() !== node.name && !rename.isPending) rename.mutate(); }}>
      <Field label="节点名称" hint={`上游名称：${node.original_name || node.name}`}><Input autoFocus aria-label="节点名称" value={name} onChange={(e) => setName(e.target.value)} /></Field>
    </form>
  </Dialog></div>, document.body);
}

function SortableRow({
  n,
  onOpen,
  selected,
  onSelect,
  chainFrontWarning,
  onQuickChain,
  onEditChain,
  onUnchain,
}: {
  n: Node;
  onOpen: () => void;
  selected: boolean;
  onSelect: (v: boolean) => void;
  chainFrontWarning?: string;
  onQuickChain?: (n: Node) => void;
  onEditChain?: (n: Node) => void;
  onUnchain?: (n: Node) => void;
}) {
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id: n.id });
  const style = { transform: CSS.Transform.toString(transform), transition, opacity: isDragging ? 0.6 : 1 } as React.CSSProperties;
  return (
    <NodeRow
      n={n}
      onOpen={onOpen}
      selectable
      selected={selected}
      onSelect={onSelect}
      chainFrontWarning={chainFrontWarning}
      onQuickChain={onQuickChain}
      onEditChain={onEditChain}
      onUnchain={onUnchain}
      rowRef={setNodeRef}
      style={style}
      dragHandle={<button {...attributes} {...listeners} className="cursor-grab touch-none text-muted-foreground hover:text-foreground"><GripVertical className="h-4 w-4" /></button>}
    />
  );
}

type NodeSortMode = "source" | "newest" | "name" | "usage" | "custom";

const NODE_SORT_STORAGE_KEY = "ctlvps-nodes-sort";

function readInitialNodeSort(): NodeSortMode {
  if (typeof window === "undefined") return "source";
  const v = window.localStorage.getItem(NODE_SORT_STORAGE_KEY);
  if (v === "source" || v === "newest" || v === "name" || v === "usage" || v === "custom") return v;
  return "source";
}

function nodeSourceGroupMeta(n: Node): { rank: number; key: string; label: string } {
  if (n.source === "deployed") {
    const label = n.server_name ? `已部署 · ${n.server_name}` : "已部署";
    return { rank: 0, key: `deployed:${n.server_id ?? 0}:${n.server_name ?? ""}`, label };
  }
  if (n.source === "chain") {
    return { rank: 1, key: "chain", label: "链式节点" };
  }
  if (n.source === "manual") {
    return { rank: 2, key: "manual", label: "手动节点" };
  }
  const extLabel = n.external_name ? `订阅导入 · ${n.external_name}` : "订阅导入";
  return { rank: 3, key: `imported:${n.external_sub_id ?? 0}:${n.external_name ?? ""}`, label: extLabel };
}

function groupAccentBarClass(key: string): string {
  if (key.startsWith("deployed:")) return "bg-emerald-500";
  if (key === "chain") return "bg-primary";
  if (key.startsWith("imported:")) return "bg-sky-500";
  return "bg-slate-400";
}

function compareNewest(a: Node, b: Node): number {
  const ta = Date.parse(a.created_at || "") || 0;
  const tb = Date.parse(b.created_at || "") || 0;
  if (tb !== ta) return tb - ta;
  return b.id - a.id;
}

export function NodesPage() {
  const qc = useQueryClient();
  const toast = useToast();
  const [source, setSource] = React.useState<"" | Node["source"]>("");
  const [q, setQ] = React.useState("");
  const [serverFilter, setServerFilter] = React.useState("");
  const [externalFilter, setExternalFilter] = React.useState("");
  const [protocolFilter, setProtocolFilter] = React.useState("");
  const [statusFilter, setStatusFilter] = React.useState<"" | "enabled" | "disabled">("");
  const [sortMode, setSortMode] = React.useState<NodeSortMode>(readInitialNodeSort);
  const [collapsedGroups, setCollapsedGroups] = React.useState<Set<string>>(() => new Set());
  const [showRevoked, setShowRevoked] = React.useState(false);
  const handleSortChange = (next: NodeSortMode) => {
    setSortMode(next);
    try {
      window.localStorage.setItem(NODE_SORT_STORAGE_KEY, next);
    } catch {
      // 忽略受限环境下的本地存储异常
    }
  };
  const nodes = useQuery({ queryKey: ["nodes", { source, showRevoked }], queryFn: () => get<Node[]>(`/api/v1/nodes?source=${source}${showRevoked ? "&include_revoked=1" : ""}`) });
  const [order, setOrder] = React.useState<Node[]>([]);
  React.useEffect(() => setOrder(nodes.data ?? []), [nodes.data]);
  const hasChainRows = source === "chain" || order.some((n) => n.source === "chain");
  // 切换至“链式”等子页签时，需要一份全量节点索引以校验前置节点是否被停用或移除。
  const allNodesLookupQuery = useQuery({
    queryKey: ["nodes", "chain-front-lookup"],
    queryFn: () => get<Node[]>("/api/v1/nodes"),
    enabled: hasChainRows && source !== "",
  });
  const frontLookupMap = React.useMemo(() => {
    const list = source === "" ? nodes.data : allNodesLookupQuery.data;
    if (!list) return null;
    return new Map(list.map((n) => [n.id, n]));
  }, [source, nodes.data, allNodesLookupQuery.data]);

  const [selected, setSelected] = React.useState<Set<number>>(new Set());
  const [importOpen, setImportOpen] = React.useState(false);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [detail, setDetail] = React.useState<Node | null>(null);
  const [confirmBulk, setConfirmBulk] = React.useState(false);
  const [chainState, setChainState] = React.useState<ChainDialogState | null>(null);
  const [unchainTarget, setUnchainTarget] = React.useState<Node | null>(null);
  const [resetNodes, setResetNodes] = React.useState<Node[] | null>(null);
  const resettable = order.filter((n) => selected.has(n.id) && n.source === "deployed" && n.server_id && !n.revoked);

  const selectedNodes = React.useMemo(
    () => [...selected].map((id) => order.find((n) => n.id === id)).filter((n): n is Node => !!n),
    [selected, order],
  );
  const selectedNormal = React.useMemo(
    () => selectedNodes.filter((n) => !n.revoked && n.source !== "chain"),
    [selectedNodes],
  );
  const selectedSingleChain = selectedNodes.length === 1 && selectedNodes[0].source === "chain" && !selectedNodes[0].revoked ? selectedNodes[0] : null;

  const sensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 6 } }));
  const reorder = useMutation({
    mutationFn: (ids: number[]) => post("/api/v1/nodes/reorder", { ids }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
    },
    onError: (e) => toast.fromError(e),
  });
  const onDragEnd = (e: DragEndEvent) => {
    const { active, over } = e;
    if (!over || active.id === over.id) return;
    const from = order.findIndex((n) => n.id === active.id);
    const to = order.findIndex((n) => n.id === over.id);
    const next = arrayMove(order, from, to);
    setOrder(next);
    reorder.mutate(next.map((n) => n.id));
  };
  const bulkDel = useMutation({
    mutationFn: () => post<{ deleted: number }>("/api/v1/nodes/bulk-delete", { ids: [...selected] }),
    onSuccess: (r) => { toast.success(`已删除 ${r.deleted} 个节点`); setSelected(new Set()); setConfirmBulk(false); qc.invalidateQueries({ queryKey: ["nodes"] }); },
    onError: (e) => toast.fromError(e),
  });
  const unchainM = useMutation({
    mutationFn: (target: Node) => post("/api/v1/nodes/chain", { front_id: 0, landing_id: target.id }),
    onSuccess: (_data, target) => {
      toast.success(`已解除链式节点 ${target.name}`);
      setUnchainTarget(null);
      setDetail((cur) => (cur?.id === target.id ? null : cur));
      setSelected((cur) => {
        if (!cur.has(target.id)) return cur;
        const next = new Set(cur);
        next.delete(target.id);
        return next;
      });
      qc.removeQueries({ queryKey: ["nodes", target.id] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
    },
    onError: (e) => toast.fromError(e),
  });

  const serverOptions = React.useMemo(() => {
    const counts = new Map<number, { name: string; count: number }>();
    for (const n of order) {
      if (!n.server_id) continue;
      const cur = counts.get(n.server_id);
      if (cur) cur.count++;
      else counts.set(n.server_id, { name: n.server_name || `服务器 #${n.server_id}`, count: 1 });
    }
    return [...counts.entries()].sort((a, b) => a[1].name.localeCompare(b[1].name));
  }, [order]);

  const externalOptions = React.useMemo(() => {
    const counts = new Map<number, { name: string; count: number }>();
    for (const n of order) {
      if (!n.external_sub_id) continue;
      const cur = counts.get(n.external_sub_id);
      if (cur) cur.count++;
      else counts.set(n.external_sub_id, { name: n.external_name || `外部订阅 #${n.external_sub_id}`, count: 1 });
    }
    return [...counts.entries()].sort((a, b) => a[1].name.localeCompare(b[1].name));
  }, [order]);

  const protocolOptions = React.useMemo(() => {
    const counts = new Map<string, number>();
    for (const n of order) {
      counts.set(n.protocol, (counts.get(n.protocol) ?? 0) + 1);
    }
    return [...counts.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  }, [order]);

  const kw = q.trim().toLowerCase();
  const filtered = React.useMemo(() => {
    const list = order.filter((n) => {
      if (serverFilter && String(n.server_id ?? "") !== serverFilter) return false;
      if (externalFilter && String(n.external_sub_id ?? "") !== externalFilter) return false;
      if (protocolFilter && n.protocol !== protocolFilter) return false;
      if (statusFilter === "enabled" && (!n.enabled || n.revoked)) return false;
      if (statusFilter === "disabled" && (n.enabled || n.revoked)) return false;
      if (!kw) return true;
      const protoLabel = (PROTOCOL_LABELS[n.protocol] ?? n.protocol).toLowerCase();
      return (
        n.name.toLowerCase().includes(kw) ||
        n.server.toLowerCase().includes(kw) ||
        String(n.port).includes(kw) ||
        n.protocol.toLowerCase().includes(kw) ||
        protoLabel.includes(kw) ||
        (n.server_name ?? "").toLowerCase().includes(kw) ||
        (n.external_name ?? "").toLowerCase().includes(kw) ||
        (n.chain_front_name ?? "").toLowerCase().includes(kw) ||
        (n.tags ?? []).some((t) => t.toLowerCase().includes(kw))
      );
    });

    if (sortMode === "custom") return list;
    const sorted = [...list];
    if (sortMode === "newest") {
      sorted.sort(compareNewest);
    } else if (sortMode === "name") {
      sorted.sort((a, b) => a.name.localeCompare(b.name) || a.id - b.id);
    } else if (sortMode === "usage") {
      sorted.sort((a, b) => (b.traffic?.total ?? -1) - (a.traffic?.total ?? -1) || compareNewest(a, b));
    } else {
      // 默认「按来源聚拢」：已部署(按服务器) → 链式 → 手动 → 订阅导入(按外部订阅)；
      // 自建/部署/链式组内按最新创建在前，方便穿插新增后一眼定位；外部订阅组内保持上游顺序。
      sorted.sort((a, b) => {
        const ga = nodeSourceGroupMeta(a);
        const gb = nodeSourceGroupMeta(b);
        if (ga.rank !== gb.rank) return ga.rank - gb.rank;
        if (ga.key !== gb.key) return ga.label.localeCompare(gb.label);
        if (a.source === "imported") return (a.sort_order - b.sort_order) || (a.id - b.id);
        return compareNewest(a, b);
      });
    }
    return sorted;
  }, [order, serverFilter, externalFilter, protocolFilter, statusFilter, kw, sortMode]);

  const groupedList = React.useMemo(() => {
    if (sortMode !== "source") return null;
    const groups: { key: string; label: string; items: Node[] }[] = [];
    for (const n of filtered) {
      const meta = nodeSourceGroupMeta(n);
      const last = groups[groups.length - 1];
      if (last && last.key === meta.key) last.items.push(n);
      else groups.push({ key: meta.key, label: meta.label, items: [n] });
    }
    return groups;
  }, [filtered, sortMode]);

  const showGroupHeaders = Boolean(groupedList && groupedList.length > 1);
  const allGroupsCollapsed = Boolean(
    showGroupHeaders && groupedList && groupedList.every((g) => collapsedGroups.has(g.key)),
  );
  const toggleGroupCollapsed = (key: string) => {
    setCollapsedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };
  const toggleAllGroups = () => {
    if (!groupedList) return;
    setCollapsedGroups(allGroupsCollapsed ? new Set() : new Set(groupedList.map((g) => g.key)));
  };
  const hasFilters = Boolean(kw || serverFilter || externalFilter || protocolFilter || statusFilter);
  const clearFilters = () => {
    setQ("");
    setServerFilter("");
    setExternalFilter("");
    setProtocolFilter("");
    setStatusFilter("");
  };
  const showServerSelect = (source === "" || source === "deployed") && serverOptions.length > 0;
  const showExternalSelect = (source === "imported" || source === "") && externalOptions.length > 0;
  const canDrag = sortMode === "custom" && !hasFilters;

  const handleQuickChain = (n: Node) => setChainState({ mode: "create", frontId: n.id });
  const handleEditChain = (n: Node) => setChainState({ mode: "edit", chainNode: n });
  const handleUnchain = (n: Node) => setUnchainTarget(n);

  return (
    <div>
      <PageHeader
        title="节点"
        description="手动导入的个人/机场节点，以及各服务器上部署的节点"
        actions={
          <>
            <Button variant="outline" onClick={() => setChainState({ mode: "create" })}><Link2 className="h-4 w-4" /> 创建链式</Button>
            <Button variant="outline" onClick={() => setImportOpen(true)}><Upload className="h-4 w-4" /> 批量导入</Button>
            <Button onClick={() => setCreateOpen(true)}><Plus className="h-4 w-4" /> 添加节点</Button>
          </>
        }
      />
      <div className="mb-3 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Tabs
            className="shrink-0"
            value={source}
            onChange={(v) => {
              setSource(v);
              setSelected(new Set());
              setServerFilter("");
              setExternalFilter("");
            }}
            items={[
              { value: "", label: "全部" },
              { value: "manual", label: "手动" },
              { value: "imported", label: "订阅导入" },
              { value: "deployed", label: "已部署" },
              { value: "chain", label: "链式" },
            ]}
          />
          <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
            <div className="w-full sm:w-44">
              <Select
                aria-label="排序方式"
                value={sortMode}
                onChange={(e) => handleSortChange(e.target.value as NodeSortMode)}
              >
                <option value="source">按来源聚拢（默认）</option>
                <option value="newest">最新创建在前</option>
                <option value="name">按名称（A→Z）</option>
                <option value="usage">按近 30 天用量</option>
                <option value="custom">自定义订阅顺序（可拖拽）</option>
              </Select>
            </div>
            {showGroupHeaders && (
              <Button size="sm" variant="outline" className="hidden shrink-0 md:inline-flex" onClick={toggleAllGroups}>
                {allGroupsCollapsed ? (
                  <>
                    <ChevronsUpDown className="h-3.5 w-3.5" aria-hidden="true" /> 全部展开
                  </>
                ) : (
                  <>
                    <ChevronsDownUp className="h-3.5 w-3.5" aria-hidden="true" /> 全部折叠
                  </>
                )}
              </Button>
            )}
            <div className="shrink-0 whitespace-nowrap pl-1">
              <Switch checked={showRevoked} onChange={setShowRevoked} label="含已撤销" />
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-0 flex-1 basis-full sm:basis-56">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="w-full pl-9"
              placeholder="搜索名称 / 地址 / 端口 / 订阅源 / 标签"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
          </div>
          {showServerSelect && (
            <div className="w-[calc(50%-0.25rem)] sm:w-44">
              <Select
                aria-label="按服务器筛选"
                value={serverFilter}
                onChange={(e) => {
                  setServerFilter(e.target.value);
                  if (e.target.value) setExternalFilter("");
                }}
              >
                <option value="">全部服务器</option>
                {serverOptions.map(([id, item]) => (
                  <option key={id} value={String(id)}>
                    {item.name}（{item.count}）
                  </option>
                ))}
              </Select>
            </div>
          )}
          {showExternalSelect && (
            <div className="w-[calc(50%-0.25rem)] sm:w-44">
              <Select
                aria-label="按外部订阅筛选"
                value={externalFilter}
                onChange={(e) => {
                  setExternalFilter(e.target.value);
                  if (e.target.value) setServerFilter("");
                }}
              >
                <option value="">全部外部订阅</option>
                {externalOptions.map(([id, item]) => (
                  <option key={id} value={String(id)}>
                    {item.name}（{item.count}）
                  </option>
                ))}
              </Select>
            </div>
          )}
          {protocolOptions.length > 1 && (
            <div className="w-[calc(50%-0.25rem)] sm:w-36">
              <Select
                aria-label="按协议筛选"
                value={protocolFilter}
                onChange={(e) => setProtocolFilter(e.target.value)}
              >
                <option value="">全部协议</option>
                {protocolOptions.map(([proto, count]) => (
                  <option key={proto} value={proto}>
                    {PROTOCOL_LABELS[proto] ?? proto}（{count}）
                  </option>
                ))}
              </Select>
            </div>
          )}
          <div className="w-[calc(50%-0.25rem)] sm:w-32">
            <Select
              aria-label="按状态筛选"
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value as "" | "enabled" | "disabled")}
            >
              <option value="">全部状态</option>
              <option value="enabled">仅启用</option>
              <option value="disabled">仅禁用</option>
            </Select>
          </div>
          {hasFilters && (
            <Button size="sm" variant="ghost" onClick={clearFilters}>
              清除筛选
            </Button>
          )}
        </div>

        {hasFilters && (
          <p className="text-xs text-muted-foreground">
            已筛选出 <span className="font-semibold text-foreground">{filtered.length}</span> / {order.length} 个节点
          </p>
        )}
      </div>
      {selected.size > 0 && (
        <div className="fixed inset-x-3 bottom-[calc(4.25rem+env(safe-area-inset-bottom))] z-30 flex flex-wrap items-center gap-2 rounded-2xl border border-border/80 bg-card/95 px-3 py-2.5 text-sm shadow-lift backdrop-blur-md lg:static lg:inset-auto lg:mb-3 lg:gap-3 lg:rounded-md lg:bg-muted/40 lg:py-2 lg:shadow-none">
          <span className="font-medium">已选 {selected.size} 个</span>
          {selectedSingleChain && (
            <>
              <Button size="sm" variant="outline" onClick={() => setChainState({ mode: "edit", chainNode: selectedSingleChain })}>
                <Link2 className="h-4 w-4" /> 改前置
              </Button>
              <Button size="sm" variant="outline" className="text-red-500 hover:text-red-600" onClick={() => setUnchainTarget(selectedSingleChain)}>
                <Unlink className="h-4 w-4" /> 解除链式
              </Button>
            </>
          )}
          {!selectedSingleChain && selectedNodes.length === 1 && selectedNormal.length === 1 && (
            <Button size="sm" variant="outline" onClick={() => setChainState({ mode: "create", frontId: selectedNormal[0].id })}>
              <Link2 className="h-4 w-4" /> 设为前置 / 接落地
            </Button>
          )}
          {selectedNodes.length === 2 && selectedNormal.length === 2 && (
            <Button size="sm" variant="outline" onClick={() => setChainState({ mode: "create", frontId: selectedNormal[0].id, landingId: selectedNormal[1].id })}>
              <Link2 className="h-4 w-4" /> 设为链式
            </Button>
          )}
          {selectedNormal.length >= 3 && (
            <Button size="sm" variant="outline" onClick={() => setChainState({ mode: "batch", batchIds: selectedNormal.map((n) => n.id) })}>
              <Link2 className="h-4 w-4" /> 批量设为链式（{selectedNormal.length} 个）
            </Button>
          )}
          <Button size="sm" variant="outline" disabled={resettable.length === 0 || selected.size > 500} onClick={() => setResetNodes(order.filter((n) => selected.has(n.id)))}><RotateCcw className="h-4 w-4" /> 批量重置凭据{resettable.length > 0 ? `（${resettable.length}）` : ""}</Button>
          {resettable.length < selected.size && <span className="hidden text-muted-foreground sm:inline">仅支持未撤销的已部署节点</span>}
          {selected.size > 500 && <span className="text-muted-foreground">每次最多选择 500 个节点</span>}
          <Button size="sm" variant="destructive" onClick={() => setConfirmBulk(true)}><Trash2 className="h-4 w-4" /> 删除</Button>
          <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>取消</Button>
        </div>
      )}
      {nodes.isLoading ? (
        <Spinner />
      ) : filtered.length === 0 ? (
        hasFilters ? (
          <Empty title="没有匹配的节点" description="当前筛选条件下没有找到节点，请调整关键词或过滤条件。" action={<Button variant="outline" onClick={clearFilters}>清除筛选</Button>} />
        ) : (
          <Empty title="没有节点" description="粘贴 ss:// vless:// hysteria2:// 等链接、base64 订阅或 Clash YAML 批量导入。" action={<Button onClick={() => setImportOpen(true)}>批量导入</Button>} />
        )
      ) : (
        <>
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
        </>
      )}
      {canDrag && <p className="mt-2 hidden text-xs text-muted-foreground md:block">当前为「自定义订阅顺序」模式，拖动左侧手柄可调整订阅中的节点输出顺序</p>}
      <ImportDialog open={importOpen} onClose={() => setImportOpen(false)} />
      <NodeEditDialog open={createOpen} onClose={() => setCreateOpen(false)} />
      <NodeDetailDialog
        node={detail}
        onClose={() => setDetail(null)}
        onQuickChain={handleQuickChain}
        onEditChain={handleEditChain}
        onUnchain={handleUnchain}
      />
      <Confirm open={confirmBulk} onClose={() => setConfirmBulk(false)} onConfirm={() => bulkDel.mutate()} loading={bulkDel.isPending} destructive title={`删除 ${selected.size} 个节点？`} description="分享节点不会被删除；已部署节点会从服务器上撤下。" />
      <Confirm
        open={!!unchainTarget}
        onClose={() => { if (!unchainM.isPending) setUnchainTarget(null); }}
        onConfirm={() => { if (unchainTarget) unchainM.mutate(unchainTarget); }}
        loading={unchainM.isPending}
        destructive
        title="解除链式节点？"
        description={unchainTarget ? `将删除链式节点「${unchainTarget.name}」，其前置与落地原始节点不会受影响。` : ""}
      />
      {resetNodes && <BulkResetDialog nodes={resetNodes} onClose={() => setResetNodes(null)} onDone={() => setSelected(new Set())} />}
      <ChainDialog
        state={chainState}
        onClose={() => setChainState(null)}
        onDone={() => setSelected(new Set())}
      />
    </div>
  );
}

type BulkResetResponse = {
  rotated: number;
  results: { id: number; name: string; status: "rotated" | "skipped" | "failed"; message: string }[];
  servers: { id: number; name: string; published: boolean; revision: number }[];
};

function BulkResetDialog({ nodes, onClose, onDone }: { nodes: Node[]; onClose: () => void; onDone: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [result, setResult] = React.useState<BulkResetResponse | null>(null);
  const eligible = nodes.filter((n) => n.source === "deployed" && n.server_id && !n.revoked);
  const reset = useMutation({
    mutationFn: () => post<BulkResetResponse>("/api/v1/nodes/bulk-regenerate", { ids: nodes.map((n) => n.id) }),
    onSuccess: (data) => {
      setResult(data);
      qc.invalidateQueries({ queryKey: ["nodes"] });
      qc.invalidateQueries({ queryKey: ["subscriptions"] });
      qc.invalidateQueries({ queryKey: ["servers"] });
      qc.invalidateQueries({ queryKey: ["shares"] });
      onDone();
    },
    onError: (e) => toast.fromError(e),
  });
  const retry = useMutation({
    mutationFn: (id: number) => post(`/api/v1/servers/${id}/republish`),
    onSuccess: (_data, id) => {
      setResult((current) => current && ({ ...current, servers: current.servers.map((s) => s.id === id ? { ...s, published: true } : s) }));
      qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });
  return <Dialog open onClose={() => { if (!reset.isPending && !retry.isPending) onClose(); }} size="md"
    title={result ? "批量重置结果" : `重置 ${eligible.length} 个节点的凭据？`}
    footer={result ? <Button onClick={onClose} disabled={retry.isPending}>完成</Button> : <>
      <Button variant="outline" onClick={onClose} disabled={reset.isPending}>取消</Button>
      <Button variant="destructive" loading={reset.isPending} disabled={eligible.length === 0} onClick={() => reset.mutate()}>确认重置</Button>
    </>}>
    {result ? <div className="space-y-4 text-sm">
      <p>已更新 {result.rotated} 个，跳过 {result.results.filter((n) => n.status === "skipped").length} 个，失败 {result.results.filter((n) => n.status === "failed").length} 个。</p>
      <p className="text-muted-foreground">订阅链接不变，请客户端更新订阅。旧凭据要等服务器应用配置后才失效；离线服务器恢复连接后才能应用。可进入服务器详情查看应用状态。</p>
      {result.servers.map((server) => <div key={server.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3">
        <div><Link className="font-medium underline" to={`/servers/${server.id}`}>{server.name}</Link><p className={server.published ? "text-muted-foreground" : "text-destructive"}>{server.published ? "配置已提交，待确认应用" : "配置提交失败，新凭据已保存；请重试下发"}</p></div>
        {!server.published && <Button size="sm" variant="outline" loading={retry.isPending && retry.variables === server.id} disabled={retry.isPending} onClick={() => retry.mutate(server.id)}>重试下发</Button>}
      </div>)}
      <ul className="space-y-2">{result.results.map((node) => <li key={node.id}><span className="font-medium">{node.name || `节点 #${node.id}`}</span>：{node.message}</li>)}</ul>
    </div> : <div className="space-y-3 text-sm">
      <p>重新生成所选节点的 UUID、密码等凭据，保留节点名称、端口和订阅链接。所有使用这些节点的客户端都需要更新订阅。</p>
      <p className="text-muted-foreground">服务器应用配置后旧凭据才会失效。如果订阅链接也已泄露，还需要更换订阅链接。</p>
      {eligible.length < nodes.length && <p>将跳过 {nodes.length - eligible.length} 个不支持的节点。链式节点请重置其前置或落地原始节点。</p>}
      <ul className="list-inside list-disc">{eligible.map((node) => <li key={node.id}>{node.name}</li>)}</ul>
    </div>}
  </Dialog>;
}

function ChainDialog({
  state,
  onClose,
  onDone,
}: {
  state: ChainDialogState | null;
  onClose: () => void;
  onDone: () => void;
}) {
  const open = !!state;
  const isEdit = state?.mode === "edit";
  const editChainNode = state?.mode === "edit" ? state.chainNode : null;
  const qc = useQueryClient();
  const toast = useToast();

  // 弹窗内部独立拉取全量节点与服务器列表，不受当前页面来源筛选 Tab 限制。
  const poolQuery = useQuery({
    queryKey: ["nodes", "chain-pool"],
    queryFn: () => get<Node[]>("/api/v1/nodes"),
    enabled: open,
  });
  const serversQuery = useQuery({
    queryKey: ["servers"],
    queryFn: () => get<Server[]>("/api/v1/servers"),
    enabled: open,
  });

  const allNodes = poolQuery.data ?? [];
  const servers = serversQuery.data ?? [];
  const candidates = React.useMemo(
    () => allNodes.filter((n) => !n.revoked && n.source !== "chain"),
    [allNodes],
  );
  const existingChains = React.useMemo(
    () => allNodes.filter((n) => !n.revoked && n.source === "chain"),
    [allNodes],
  );

  const [tab, setTab] = React.useState<"single" | "batch">("single");
  const [frontId, setFrontId] = React.useState(0);
  const [landingId, setLandingId] = React.useState(0);
  const [customName, setCustomName] = React.useState<string | null>(null);
  const [keepOpen, setKeepOpen] = React.useState(false);

  // 编辑已有链式模式的状态
  const [editFrontId, setEditFrontId] = React.useState(0);
  const [editName, setEditName] = React.useState("");
  const [editNameTouched, setEditNameTouched] = React.useState(false);
  const [confirmUnchain, setConfirmUnchain] = React.useState(false);

  // 批量串联（1 对多）模式的状态
  const [batchDir, setBatchDir] = React.useState<"front-to-many" | "many-to-landing">("front-to-many");
  const [batchFixedId, setBatchFixedId] = React.useState(0);
  const [batchMultiIds, setBatchMultiIds] = React.useState<Set<number>>(new Set());
  const [batchSearch, setBatchSearch] = React.useState("");
  const [batchSource, setBatchSource] = React.useState<"" | "deployed" | "imported" | "manual">("");

  React.useEffect(() => {
    if (!state) return;
    setConfirmUnchain(false);
    if (state.mode === "edit") {
      setEditFrontId(state.chainNode.chain_front_node_id ?? 0);
      setEditName(state.chainNode.name);
      setEditNameTouched(false);
      return;
    }
    if (state.mode === "batch") {
      setTab("batch");
      setBatchDir("front-to-many");
      setBatchFixedId(0);
      setBatchMultiIds(new Set(state.batchIds));
      setBatchSearch("");
      setBatchSource("");
      setFrontId(0);
      setLandingId(0);
      setCustomName(null);
      setKeepOpen(false);
      return;
    }
    setTab("single");
    setFrontId(state.frontId ?? 0);
    setLandingId(state.landingId ?? 0);
    setCustomName(null);
    setKeepOpen(false);
    setBatchDir("front-to-many");
    setBatchFixedId(state.frontId ?? 0);
    setBatchMultiIds(new Set());
    setBatchSearch("");
    setBatchSource("");
  }, [state]);

  // 单条模式衍生数据
  const frontCandidates = React.useMemo(
    () => candidates.filter((n) => n.id !== landingId),
    [candidates, landingId],
  );
  const landingCandidates = React.useMemo(
    () => candidates.filter((n) => n.id !== frontId),
    [candidates, frontId],
  );
  const front = candidates.find((n) => n.id === frontId);
  const landing = candidates.find((n) => n.id === landingId);
  const autoSingleName = front && landing ? `${front.name} → ${landing.name}` : "";
  const singleName = customName ?? autoSingleName;
  const singleExisting = React.useMemo(() => {
    if (!front || !landing) return null;
    return existingChains.find(
      (ch) => ch.chain_front_node_id === front.id && ch.server === landing.server && ch.port === landing.port,
    ) ?? null;
  }, [existingChains, front, landing]);

  // 编辑模式衍生数据
  const editFrontCandidates = React.useMemo(() => {
    if (!editChainNode) return [];
    return candidates.filter((n) => !(n.server === editChainNode.server && n.port === editChainNode.port));
  }, [candidates, editChainNode]);
  const editFront = candidates.find((n) => n.id === editFrontId);
  const editLandingMatch = React.useMemo(() => {
    if (!editChainNode) return null;
    return candidates.find(
      (n) => n.server === editChainNode.server && n.port === editChainNode.port && n.protocol === editChainNode.protocol,
    ) ?? null;
  }, [candidates, editChainNode]);
  const editLandingSuffix = React.useMemo(() => {
    if (!editChainNode) return "";
    if (editChainNode.chain_front_name && editChainNode.name.startsWith(`${editChainNode.chain_front_name} → `)) {
      return editChainNode.name.slice(`${editChainNode.chain_front_name} → `.length);
    }
    return editLandingMatch?.name ?? `${editChainNode.server}:${editChainNode.port}`;
  }, [editChainNode, editLandingMatch]);
  const editDuplicate = React.useMemo(() => {
    if (!editChainNode || !editFront) return false;
    return existingChains.some(
      (ch) =>
        ch.id !== editChainNode.id &&
        ch.chain_front_node_id === editFront.id &&
        ch.server === editChainNode.server &&
        ch.port === editChainNode.port,
    );
  }, [editChainNode, editFront, existingChains]);

  const handleEditFrontChange = (nextFrontId: number) => {
    setEditFrontId(nextFrontId);
    if (!editNameTouched && editChainNode && editChainNode.chain_front_name && editChainNode.name.startsWith(`${editChainNode.chain_front_name} → `)) {
      const nextFront = candidates.find((n) => n.id === nextFrontId);
      if (nextFront) {
        setEditName(`${nextFront.name} → ${editLandingSuffix}`);
      }
    }
  };

  // 批量模式衍生数据
  const batchFixed = candidates.find((n) => n.id === batchFixedId);
  const batchMultiPool = React.useMemo(() => {
    const kw = batchSearch.trim().toLowerCase();
    return candidates.filter((n) => {
      if (n.id === batchFixedId) return false;
      if (batchSource && n.source !== batchSource) return false;
      if (!kw) return true;
      return (
        n.name.toLowerCase().includes(kw) ||
        n.server.toLowerCase().includes(kw) ||
        n.protocol.toLowerCase().includes(kw) ||
        (n.server_name ?? "").toLowerCase().includes(kw) ||
        (n.external_name ?? "").toLowerCase().includes(kw)
      );
    });
  }, [candidates, batchFixedId, batchSearch, batchSource]);

  const batchPairs = React.useMemo(() => {
    if (!batchFixed) return [];
    const list: { front: Node; landing: Node; name: string; exists: boolean }[] = [];
    for (const item of candidates) {
      if (item.id === batchFixed.id || !batchMultiIds.has(item.id)) continue;
      const f = batchDir === "front-to-many" ? batchFixed : item;
      const l = batchDir === "front-to-many" ? item : batchFixed;
      const exists = existingChains.some(
        (ch) => ch.chain_front_node_id === f.id && ch.server === l.server && ch.port === l.port,
      );
      list.push({ front: f, landing: l, name: `${f.name} → ${l.name}`, exists });
    }
    return list;
  }, [batchFixed, candidates, batchMultiIds, batchDir, existingChains]);
  const batchNewPairs = React.useMemo(() => batchPairs.filter((p) => !p.exists), [batchPairs]);
  const batchSkippedCount = batchPairs.length - batchNewPairs.length;

  const saveSingle = useMutation({
    mutationFn: () =>
      post<Node>("/api/v1/nodes/chain", {
        front_id: frontId,
        landing_id: landingId,
        name: singleName.trim(),
      }),
    onSuccess: (node) => {
      toast.success(`已保存链式节点 ${node.name}`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      if (keepOpen) {
        setLandingId(0);
        setCustomName(null);
      } else {
        onDone();
        onClose();
      }
    },
    onError: (e) => toast.fromError(e),
  });

  const saveEdit = useMutation({
    mutationFn: () =>
      post<Node>("/api/v1/nodes/chain", {
        front_id: editFrontId,
        landing_id: editChainNode!.id,
        name: editName.trim(),
      }),
    onSuccess: (node) => {
      toast.success(`已更新链式节点 ${node.name}`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const clearEdit = useMutation({
    mutationFn: () => post("/api/v1/nodes/chain", { front_id: 0, landing_id: editChainNode!.id }),
    onSuccess: () => {
      const removedId = editChainNode!.id;
      toast.success(`已解除链式节点 ${editChainNode!.name}`);
      setConfirmUnchain(false);
      qc.removeQueries({ queryKey: ["nodes", removedId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const saveBatch = useMutation({
    mutationFn: async () => {
      let created = 0;
      const failed: string[] = [];
      for (const pair of batchNewPairs) {
        try {
          await post<Node>("/api/v1/nodes/chain", {
            front_id: pair.front.id,
            landing_id: pair.landing.id,
            name: pair.name,
          });
          created++;
        } catch {
          failed.push(pair.name);
        }
      }
      return { created, failed, skipped: batchSkippedCount };
    },
    onSuccess: ({ created, failed, skipped }) => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      if (failed.length === 0) {
        toast.success(
          skipped > 0
            ? `已创建 ${created} 条链式节点（跳过 ${skipped} 条已存在）`
            : `已创建 ${created} 条链式节点`,
        );
      } else {
        toast.error(`已创建 ${created} 条，${failed.length} 条失败`, failed.slice(0, 3).join("、"));
      }
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const swapSingle = () => {
    setFrontId(landingId);
    setLandingId(frontId);
    setCustomName(null);
  };

  const busy = saveSingle.isPending || saveEdit.isPending || clearEdit.isPending || saveBatch.isPending;

  if (isEdit && editChainNode) {
    return (
      <>
        <Dialog
          open={open}
          onClose={() => { if (!busy) onClose(); }}
          size="md"
          title={`修改链式前置 · ${editChainNode.name}`}
          description="原地更换前置节点或修改名称，保留原节点 ID，已有订阅无需重新勾选。"
          footer={
            <>
              <Button
                variant="ghost"
                className="mr-auto text-red-500 hover:text-red-600"
                disabled={busy}
                onClick={() => setConfirmUnchain(true)}
              >
                <Unlink className="h-4 w-4" /> 解除链式
              </Button>
              <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
              <Button
                loading={saveEdit.isPending}
                disabled={!editFrontId || !editName.trim() || editDuplicate}
                onClick={() => saveEdit.mutate()}
              >
                保存修改
              </Button>
            </>
          }
        >
          {poolQuery.isLoading ? (
            <Spinner />
          ) : (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center gap-2 rounded-2xl border bg-muted/30 px-4 py-3 text-xs">
                <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">客户端</span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className={cn("rounded-full px-2.5 py-1 font-semibold", editFront ? "bg-sky-500/15 text-sky-700 dark:text-sky-300" : "border border-dashed border-muted-foreground/40 text-muted-foreground")}>
                  {editFront ? `前置 · ${editFront.name}` : "请选择前置节点"}
                </span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="rounded-full bg-emerald-500/15 px-2.5 py-1 font-semibold text-emerald-700 dark:text-emerald-300">
                  落地（固定）· {editLandingSuffix} · {PROTOCOL_LABELS[editChainNode.protocol] ?? editChainNode.protocol} :{editChainNode.port}
                </span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">目标网站</span>
              </div>

              <Field label="前置节点（支持跨全部来源搜索）">
                <Select
                  searchable
                  aria-label="选择新前置节点"
                  quickFilters={nodeSelectFilters(editFrontCandidates, servers)}
                  value={String(editFrontId)}
                  onChange={(e) => handleEditFrontChange(Number(e.target.value))}
                >
                  <option value="0">请选择前置节点…</option>
                  {editFrontCandidates.map((n) => (
                    <option key={n.id} value={n.id}>
                      {nodeOptionLabel(n)}
                    </option>
                  ))}
                </Select>
              </Field>

              <Field label="链式节点名称">
                <Input
                  aria-label="链式节点名称"
                  value={editName}
                  onChange={(e) => {
                    setEditName(e.target.value);
                    setEditNameTouched(true);
                  }}
                />
              </Field>

              {editDuplicate && (
                <p className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                  已存在相同前置与落地的链式节点，请更换前置节点。
                </p>
              )}
            </div>
          )}
        </Dialog>
        <Confirm
          open={confirmUnchain}
          onClose={() => { if (!clearEdit.isPending) setConfirmUnchain(false); }}
          onConfirm={() => clearEdit.mutate()}
          loading={clearEdit.isPending}
          destructive
          title="解除链式节点？"
          description={`将删除链式节点「${editChainNode.name}」，其前置与落地原始节点不会受影响。`}
        />
      </>
    );
  }

  return (
    <Dialog
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      size="md"
      title="链式节点编排"
      description="从全部节点池中自由组合前置与落地，生成独立链式节点，原始节点不受影响。"
      footer={
        tab === "single" ? (
          <>
            <label className="mr-auto flex cursor-pointer items-center gap-2 text-xs text-muted-foreground select-none">
              <input
                type="checkbox"
                checked={keepOpen}
                onChange={(e) => setKeepOpen(e.target.checked)}
                className="h-4 w-4 accent-primary"
              />
              保存后继续创建下一条
            </label>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            <Button
              loading={saveSingle.isPending}
              disabled={!frontId || !landingId || frontId === landingId || !singleName.trim()}
              onClick={() => saveSingle.mutate()}
            >
              {singleExisting ? "更新已有链式" : "创建链式节点"}
            </Button>
          </>
        ) : (
          <>
            <span className="mr-auto text-xs text-muted-foreground">
              {batchPairs.length > 0
                ? `待创建 ${batchNewPairs.length} 条${batchSkippedCount > 0 ? `，将跳过 ${batchSkippedCount} 条重复` : ""}`
                : "请选择固定端与目标节点"}
            </span>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            <Button
              loading={saveBatch.isPending}
              disabled={batchNewPairs.length === 0}
              onClick={() => saveBatch.mutate()}
            >
              批量创建（{batchNewPairs.length} 条）
            </Button>
          </>
        )
      }
    >
      <div className="mb-4">
        <Tabs
          variant="pill"
          value={tab}
          onChange={(v) => setTab(v as "single" | "batch")}
          items={[
            { value: "single", label: "单条链式" },
            { value: "batch", label: "批量串联（1 对多）" },
          ]}
        />
      </div>

      {poolQuery.isLoading ? (
        <Spinner />
      ) : tab === "single" ? (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2 rounded-2xl border bg-muted/30 px-4 py-3 text-xs">
            <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">客户端</span>
            <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
            <span className={cn("rounded-full px-2.5 py-1 font-semibold", front ? "bg-sky-500/15 text-sky-700 dark:text-sky-300" : "border border-dashed border-muted-foreground/40 text-muted-foreground")}>
              {front ? `${front.name} · ${PROTOCOL_LABELS[front.protocol] ?? front.protocol}` : "待选前置"}
            </span>
            <button
              type="button"
              onClick={swapSingle}
              disabled={!frontId && !landingId}
              title="对调前置与落地"
              className="inline-flex items-center gap-1 rounded-full border bg-card px-2 py-0.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-primary/40 hover:text-foreground disabled:opacity-40"
            >
              <ArrowRightLeft className="h-3 w-3" /> 对调
            </button>
            <span className={cn("rounded-full px-2.5 py-1 font-semibold", landing ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300" : "border border-dashed border-muted-foreground/40 text-muted-foreground")}>
              {landing ? `${landing.name} · ${PROTOCOL_LABELS[landing.protocol] ?? landing.protocol}` : "待选落地"}
            </span>
            <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
            <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">目标网站</span>
          </div>

          <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] sm:items-end">
            <Field label="前置节点（入口中转）" className="min-w-0">
              <Select
                searchable
                aria-label="前置节点"
                quickFilters={nodeSelectFilters(frontCandidates, servers)}
                value={String(frontId)}
                onChange={(e) => setFrontId(Number(e.target.value))}
              >
                <option value="0">搜索或选择前置节点…</option>
                {frontCandidates.map((n) => (
                  <option key={n.id} value={n.id}>
                    {nodeOptionLabel(n)}
                  </option>
                ))}
              </Select>
            </Field>
            <Button
              type="button"
              variant="outline"
              size="icon"
              className="mb-0.5 shrink-0"
              title="对调前置与落地"
              aria-label="对调前置与落地"
              onClick={swapSingle}
              disabled={!frontId && !landingId}
            >
              <ArrowRightLeft className="h-4 w-4" />
            </Button>
            <Field label="落地节点（最终出口）" className="min-w-0">
              <Select
                searchable
                aria-label="落地节点"
                quickFilters={nodeSelectFilters(landingCandidates, servers)}
                value={String(landingId)}
                onChange={(e) => setLandingId(Number(e.target.value))}
              >
                <option value="0">搜索或选择落地节点…</option>
                {landingCandidates.map((n) => (
                  <option key={n.id} value={n.id}>
                    {nodeOptionLabel(n)}
                  </option>
                ))}
              </Select>
            </Field>
          </div>

          <Field label="链式节点名称" hint="默认自动拼接为「前置 → 落地」，也可手动自定义">
            <Input
              aria-label="链式节点名称"
              placeholder="选好前置与落地后自动生成"
              value={singleName}
              onChange={(e) => setCustomName(e.target.value)}
            />
          </Field>

          {singleExisting && (
            <p className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
              已存在相同前置与落地的链式节点「{singleExisting.name}」，保存将直接更新其名称。
            </p>
          )}

          <p className="rounded-xl bg-muted/40 px-3 py-2 text-xs leading-relaxed text-muted-foreground">
            说明：链式节点在订阅导出时以 <code className="rounded bg-muted px-1">dialer-proxy</code> / <code className="rounded bg-muted px-1">detour</code> 方式串联，需客户端支持链式代理（Clash/mihomo、sing-box、Surge、Shadowrocket 等）。
          </p>
        </div>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => setBatchDir("front-to-many")}
              className={cn(
                "rounded-full border px-3 py-1.5 text-xs font-semibold transition-colors",
                batchDir === "front-to-many"
                  ? "border-primary bg-primary/10 text-primary"
                  : "border-border bg-card text-muted-foreground hover:text-foreground",
              )}
            >
              1 个前置 → 多个落地
            </button>
            <button
              type="button"
              onClick={() => setBatchDir("many-to-landing")}
              className={cn(
                "rounded-full border px-3 py-1.5 text-xs font-semibold transition-colors",
                batchDir === "many-to-landing"
                  ? "border-primary bg-primary/10 text-primary"
                  : "border-border bg-card text-muted-foreground hover:text-foreground",
              )}
            >
              多个前置 → 1 个落地
            </button>
          </div>

          <Field label={batchDir === "front-to-many" ? "固定前置节点（入口中转）" : "固定落地节点（最终出口）"}>
            <Select
              searchable
              aria-label={batchDir === "front-to-many" ? "固定前置节点" : "固定落地节点"}
              quickFilters={nodeSelectFilters(candidates, servers)}
              value={String(batchFixedId)}
              onChange={(e) => {
                const nextId = Number(e.target.value);
                setBatchFixedId(nextId);
                if (nextId > 0) {
                  setBatchMultiIds((cur) => {
                    if (!cur.has(nextId)) return cur;
                    const copy = new Set(cur);
                    copy.delete(nextId);
                    return copy;
                  });
                }
              }}
            >
              <option value="0">{batchDir === "front-to-many" ? "请选择 1 个前置节点…" : "请选择 1 个落地节点…"}</option>
              {candidates.map((n) => (
                <option key={n.id} value={n.id}>
                  {nodeOptionLabel(n)}
                </option>
              ))}
            </Select>
          </Field>

          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span className="text-sm font-medium">
                  {batchDir === "front-to-many" ? "选择多个落地节点" : "选择多个前置节点"}
                </span>
                <Badge variant="secondary">已选 {batchMultiIds.size} 个</Badge>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={batchMultiPool.length === 0}
                  onClick={() =>
                    setBatchMultiIds((cur) => {
                      const next = new Set(cur);
                      for (const item of batchMultiPool) next.add(item.id);
                      return next;
                    })
                  }
                >
                  全选当前（{batchMultiPool.length}）
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={batchMultiIds.size === 0}
                  onClick={() => setBatchMultiIds(new Set())}
                >
                  清空
                </Button>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="relative min-w-[12rem] flex-1">
                <Search className="absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
                <Input
                  className="h-9 pl-8 text-xs"
                  placeholder="搜索节点名 / 服务器 / 协议"
                  value={batchSearch}
                  onChange={(e) => setBatchSearch(e.target.value)}
                />
              </div>
              <div className="flex flex-wrap items-center gap-1">
                {(
                  [
                    ["", "全部"],
                    ["deployed", "已部署"],
                    ["imported", "导入"],
                    ["manual", "手动"],
                  ] as const
                ).map(([val, label]) => (
                  <button
                    key={val || "all"}
                    type="button"
                    onClick={() => setBatchSource(val)}
                    className={cn(
                      "rounded-full px-2.5 py-1 text-xs font-medium transition-colors",
                      batchSource === val
                        ? "bg-primary/12 text-primary"
                        : "bg-muted text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            <div className="max-h-44 space-y-1 overflow-y-auto rounded-xl border bg-muted/20 p-2">
              {batchMultiPool.length === 0 ? (
                <p className="py-4 text-center text-xs text-muted-foreground">没有匹配的候选节点</p>
              ) : (
                batchMultiPool.map((item) => {
                  const checked = batchMultiIds.has(item.id);
                  return (
                    <label
                      key={item.id}
                      className={cn(
                        "flex cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-xs transition-colors",
                        checked ? "bg-primary/8 text-foreground" : "hover:bg-muted/60",
                      )}
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={(e) =>
                            setBatchMultiIds((cur) => {
                              const next = new Set(cur);
                              if (e.target.checked) next.add(item.id);
                              else next.delete(item.id);
                              return next;
                            })
                          }
                          className="h-4 w-4 shrink-0 accent-primary"
                        />
                        <span className="truncate font-medium">{item.name}</span>
                        <span className="shrink-0 text-[11px] text-muted-foreground">{nodeSourceTag(item)}</span>
                      </span>
                      <span className="shrink-0 text-[11px] text-muted-foreground">
                        {PROTOCOL_LABELS[item.protocol] ?? item.protocol} :{item.port}
                      </span>
                    </label>
                  );
                })
              )}
            </div>
          </div>

          {batchPairs.length > 0 && (
            <div className="space-y-1.5 rounded-xl border bg-muted/20 p-3">
              <div className="flex items-center justify-between text-xs">
                <span className="font-semibold">生成预览（共 {batchPairs.length} 条）</span>
                {batchSkippedCount > 0 && (
                  <span className="text-amber-600 dark:text-amber-400">已存在 {batchSkippedCount} 条将自动跳过</span>
                )}
              </div>
              <div className="max-h-28 space-y-1 overflow-y-auto pr-1 text-xs">
                {batchPairs.map((pair) => (
                  <div key={`${pair.front.id}-${pair.landing.id}`} className="flex items-center justify-between gap-2">
                    <span className={cn("truncate", pair.exists && "text-muted-foreground line-through")}>{pair.name}</span>
                    {pair.exists ? (
                      <Badge variant="warning">已存在 · 跳过</Badge>
                    ) : (
                      <Badge variant="success">新建</Badge>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}

function ImportDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = React.useState("");
  const [tags, setTags] = React.useState("");
  const [preview, setPreview] = React.useState<{ format: string; proxies: Record<string, unknown>[]; errors: string[] } | null>(null);
  const parse = useMutation({ mutationFn: () => post<{ format: string; proxies: Record<string, unknown>[]; errors: string[] }>("/api/v1/nodes/parse", { text }), onSuccess: setPreview, onError: (e) => toast.fromError(e) });
  const imp = useMutation({
    mutationFn: () => post<{ created: Node[]; errors: string[] }>("/api/v1/nodes/import", { text, tags: tags.split(",").map((t) => t.trim()).filter(Boolean) }),
    onSuccess: (r) => {
      toast.success(`已导入 ${r.created.length} 个节点`, r.errors.length ? `${r.errors.length} 条解析失败` : undefined);
      qc.invalidateQueries({ queryKey: ["nodes"] });
      setText(""); setPreview(null); onClose();
    },
    onError: (e) => toast.fromError(e),
  });
  return (
    <Dialog open={open} onClose={onClose} title="批量导入节点" description="支持分享链接（每行一个）、base64 订阅内容、Clash/mihomo YAML 的 proxies。" size="md"
      footer={<><Button variant="outline" onClick={() => parse.mutate()} loading={parse.isPending} disabled={!text.trim()}>预览解析</Button><Button onClick={() => imp.mutate()} loading={imp.isPending} disabled={!text.trim()}>导入</Button></>}>
      <div className="space-y-3">
        <Textarea rows={preview ? 6 : 10} className="mono" placeholder={"vless://uuid@host:443?security=reality&sni=...#HK-1\nss://...\n🇯🇵JP = snell, host, 11831, psk = xxx, version = 5, reuse = true\n或 Clash YAML / base64"} value={text} onChange={(e) => { setText(e.target.value); setPreview(null); }} />
        <Field label="标签" hint="逗号分隔，可用于订阅按标签选节点"><Input value={tags} onChange={(e) => setTags(e.target.value)} placeholder="机场A, 家宽" /></Field>
        {preview && (
          <div>
            <p className="mb-2 text-sm">识别格式：<Code>{preview.format}</Code> · {preview.proxies.length} 个节点</p>
            <div className="max-h-64 overflow-auto rounded-xl border">
              {preview.proxies.map((p, i) => (
                <div key={i} className="flex items-center justify-between border-b px-3 py-1.5 text-sm last:border-0">
                  <span className="wrap-break-word">{String(p.name)}</span>
                  <span className="ml-2 shrink-0 text-xs text-muted-foreground">{String(p.type)} · {String(p.server)}:{String(p.port)}</span>
                </div>
              ))}
              {preview.proxies.length === 0 && <p className="p-3 text-sm text-muted-foreground">没有识别到节点</p>}
            </div>
            {preview.errors.length > 0 && <Pre className="mt-2 max-h-32 text-red-500">{preview.errors.join("\n")}</Pre>}
          </div>
        )}
      </div>
    </Dialog>
  );
}

function normalizeComparablePolicy(policy: NodeNetworkPolicy | null, node: Node, revision: string): NodeNetworkPolicy | null {
  if (!policy) return null;
  if (isDefaultNetworkPolicy(policy, node)) return null;
  const out: NodeNetworkPolicy = {
    ...(policy.ingress_family === "ipv6" ? { ingress_family: "ipv6" } : {}),
    listen_mode: policy.listen_mode,
    ...(policy.listen_mode === "address" && policy.listen_address
      ? { listen_address: policy.listen_address, listen_interface_id: policy.listen_interface_id }
      : {}),
    advertise_mode: policy.advertise_mode,
    ...(policy.egress_profile_id ? { egress_profile_id: policy.egress_profile_id, egress_revision: Number(revision) || policy.egress_revision } : {}),
    on_unavailable: "block",
  };
  if (policy.ingress?.mode === "relay_only") {
    out.ingress = { mode: "relay_only", source_cidrs: policy.ingress.source_cidrs ?? [] };
  } else if (policy.ingress?.mode === "deny_countries") {
    out.ingress = {
      mode: "deny_countries",
      countries: policy.ingress.countries ?? [],
      ...(policy.ingress.source_cidrs?.length ? { source_cidrs: policy.ingress.source_cidrs } : {}),
      ...(policy.ingress.geo_provider ? { geo_provider: policy.ingress.geo_provider, geo_version: policy.ingress.geo_version } : {}),
    };
  }
  return out;
}

export function NodeEditDialog({
  open,
  onClose,
  node,
  onOperationCreated,
}: {
  open: boolean;
  onClose: () => void;
  node?: Node;
  onOperationCreated?: (operationId: string) => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const isAdmin = useIsAdmin();
  const markCheckboxId = React.useId();
  const [mode, setMode] = React.useState<"uri" | "fields">("uri");
  const [f, setF] = React.useState({ uri: "", name: "", protocol: "vless", server: "", port: "", params: "{}", tags: "", enabled: true });
  const [markUnavailable, setMarkUnavailable] = React.useState(true);
  const [portOpId, setPortOpId] = React.useState(() => networkOperationID());
  const [resetNetwork, setResetNetwork] = React.useState(false);
  const [policy, setPolicy] = React.useState<NodeNetworkPolicy>({ listen_mode: "all", advertise_mode: "inherit", on_unavailable: "block" });
  const [advertiseHost, setAdvertiseHost] = React.useState("");
  const [egressRevision, setEgressRevision] = React.useState("");
  const [review, setReview] = React.useState<{ request: BindingRequest; result: NetworkReadiness } | null>(null);

  const isDeployed = node?.source === "deployed" && !!node.server_id;
  const serverID = node?.server_id ?? 0;

  React.useEffect(() => {
    if (!open) {
      setReview(null);
      return;
    }
    setReview(null);
    setResetNetwork(false);
    setMarkUnavailable(true);
    setPortOpId(networkOperationID());
    if (node) {
      setMode("fields");
      const listenPort = node.listen_port || node.port;
      setF({
        uri: "",
        name: node.name,
        protocol: node.protocol,
        server: node.server,
        port: String(listenPort),
        params: JSON.stringify(node.params ?? {}, null, 2),
        tags: node.tags.join(","),
        enabled: node.enabled,
      });
      setPolicy(defaultNodeNetworkPolicy(node));
      setAdvertiseHost(node.server);
      setEgressRevision(String(node.network?.egress_revision ?? ""));
    } else {
      setMode("uri");
      setF({ uri: "", name: "", protocol: "vless", server: "", port: "", params: "{}", tags: "", enabled: true });
    }
  }, [node, open]);

  const set = (k: string, v: unknown) => setF((p) => ({ ...p, [k]: v }));

  const inventory = useQuery({
    queryKey: ["server-network", serverID],
    queryFn: () => get<NetworkView>(`/api/v1/servers/${serverID}/network`),
    enabled: open && isAdmin && isDeployed,
  });
  const profiles = useQuery({
    queryKey: ["egress-profiles", serverID],
    queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${serverID}/egress-profiles`),
    enabled: open && isAdmin && isDeployed,
  });
  const unavailable = useQuery({
    queryKey: ["unavailable-ports", serverID],
    queryFn: () => get<UnavailablePort[]>(`/api/v1/servers/${serverID}/unavailable-ports`),
    enabled: open && isAdmin && isDeployed,
  });

  const pickCandidate = useMutation({
    mutationFn: () => get<{ port: number; transport: string }>(`/api/v1/nodes/${node!.id}/port-candidate`),
    onSuccess: (res) => {
      set("port", String(res.port));
      setPortOpId(networkOperationID());
      setReview(null);
    },
    onError: (e) => toast.fromError(e, "暂时无法自动分配可用端口，可手动填写"),
  });

  const currentListenPort = node ? node.listen_port || node.port : 0;
  const parsedPort = Number(f.port);
  const portChanged = Boolean(isDeployed && isAdmin && !node?.revoked && f.port.trim() !== "" && parsedPort !== currentListenPort);
  const portValid =
    !isDeployed ||
    (/^\d+$/.test(f.port.trim()) && parsedPort >= (node?.protocol === "mieru" ? 1025 : 1) && parsedPort <= 65535);

  const canEditPolicy = Boolean(node && isDeployed && isAdmin && !node.revoked && (canBindNodeNetwork(node) || !!node.network));
  const desiredPolicy = node && canEditPolicy ? (resetNetwork ? resetNodeNetworkPolicy(node) : normalizeComparablePolicy(policy, node, egressRevision)) : node?.network ?? null;
  const initialPolicy = node ? normalizeComparablePolicy(node.network ?? null, node, String(node.network?.egress_revision ?? "")) : null;
  const hostChanged = Boolean(
    node &&
      canEditPolicy &&
      !resetNetwork &&
      desiredPolicy?.advertise_mode === "override" &&
      advertiseHost.trim() !== node.server,
  );
  const policyChanged = Boolean(
    node &&
      canEditPolicy &&
      (resetNetwork || JSON.stringify(desiredPolicy) !== JSON.stringify(initialPolicy) || hostChanged),
  );

  const tagsArray = f.tags.split(",").map((t) => t.trim()).filter(Boolean);
  const metaChanged = !node
    ? true
    : f.name.trim() !== node.name || f.enabled !== node.enabled || tagsArray.join(",") !== node.tags.join(",");

  const networkFieldsValid =
    !policyChanged || resetNetwork || (!!node && validateNodeNetworkFields(policy, advertiseHost, egressRevision, profiles.data ?? []));

  const previewMutation = useMutation({
    mutationFn: async () => {
      if (!node) throw new Error("节点不存在");
      const candidate: BindingRequest = {
        operation_id: networkOperationID(),
        expected_revision: node.network_revision ?? 0,
        network: desiredPolicy,
        ...(portChanged ? { listen_port: parsedPort } : {}),
        ...(!resetNetwork && desiredPolicy?.advertise_mode === "override" ? { advertise_host: advertiseHost.trim() } : {}),
      };
      const result = await post<NetworkReadiness>(`/api/v1/nodes/${node.id}/network/preview`, {
        network: candidate.network,
        ...(candidate.listen_port !== undefined ? { listen_port: candidate.listen_port } : {}),
        ...(candidate.advertise_host !== undefined ? { advertise_host: candidate.advertise_host } : {}),
      });
      if (!result.impact) throw new Error("控制端未返回影响范围，请更新控制端后重新预览");
      return { request: { ...candidate, network: result.network ?? candidate.network, expected_impact: result.impact.token }, result };
    },
    onSuccess: setReview,
    onError: (e) => toast.fromError(e, "无法预览网络变更"),
  });

  const saveMutation = useMutation({
    mutationFn: async () => {
      const payload: Record<string, unknown> = { name: f.name.trim(), tags: tagsArray, enabled: f.enabled };
      if (!node) {
        if (mode === "uri") payload.uri = f.uri;
        else {
          payload.protocol = f.protocol;
          payload.server = f.server;
          payload.port = Number(f.port);
          try {
            payload.params = JSON.parse(f.params || "{}");
          } catch {
            throw new Error("参数不是合法 JSON");
          }
        }
        await post<Node>("/api/v1/nodes", payload);
        return { kind: "created" as const };
      }

      const locked = node.source === "deployed" || node.source === "chain";
      if (!locked) {
        payload.protocol = f.protocol;
        payload.server = f.server;
        payload.port = Number(f.port);
        try {
          payload.params = JSON.parse(f.params || "{}");
        } catch {
          throw new Error("参数不是合法 JSON");
        }
        await put<Node>(`/api/v1/nodes/${node.id}`, payload);
        return { kind: "updated" as const };
      }

      if (metaChanged) {
        await put<Node>(`/api/v1/nodes/${node.id}`, payload);
      }

      if (policyChanged && review) {
        if (portChanged && markUnavailable && node.server_id) {
          const transport =
            ["hysteria2", "tuic", "wireguard"].includes(node.protocol) || (node.protocol === "mieru" && node.params?.transport === "UDP")
              ? "udp"
              : node.protocol === "ss" && node.params?.udp !== false
                ? "both"
                : "tcp";
          await put(`/api/v1/servers/${node.server_id}/unavailable-ports/${currentListenPort}`, {
            transport,
            reason: "更换节点端口时标记原端口不可用",
          });
        }
        const op = await put<NetworkOperation>(`/api/v1/nodes/${node.id}/network`, review.request);
        return { kind: "network" as const, opId: op.id };
      }

      if (portChanged) {
        const res = await post<PortChangeResult>(`/api/v1/nodes/${node.id}/port`, {
          operation_id: portOpId,
          expected_revision: node.network_revision ?? 0,
          port: parsedPort,
          mark_old_unavailable: markUnavailable,
        });
        return { kind: "port" as const, opId: res.operation.id, newPort: res.new_port, marked: res.marked_unavailable };
      }

      return { kind: "updated" as const };
    },
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      if (serverID) {
        void qc.invalidateQueries({ queryKey: ["servers"] });
        void qc.invalidateQueries({ queryKey: ["unavailable-ports", serverID] });
        void qc.invalidateQueries({ queryKey: ["network-operations", serverID] });
      }
      if (res.kind === "created") {
        toast.success("已添加");
      } else if (res.kind === "port") {
        onOperationCreated?.(res.opId);
        toast.success(`已保存并提交换端口至 ${res.newPort}，等待服务器应用`);
      } else if (res.kind === "network") {
        onOperationCreated?.(res.opId);
        toast.success("节点设置与网络变更已提交，等待服务器应用");
      } else {
        toast.success("已保存");
      }
      onClose();
    },
    onError: (e) => {
      if (!networkRequestUncertain(e)) setPortOpId(networkOperationID());
      toast.fromError(e);
    },
  });

  const locked = node?.source === "deployed" || node?.source === "chain";
  const busy = previewMutation.isPending || saveMutation.isPending;
  const nothingChanged = Boolean(node && locked && !metaChanged && !portChanged && !policyChanged);
  const canSaveOrPreview = Boolean(f.name.trim() || (!node && mode === "uri" && f.uri.trim())) && portValid && networkFieldsValid && !nothingChanged;
  const candidateWarning = portChanged ? unavailable.data?.find((item) => item.port === parsedPort) : undefined;

  return (
    <Dialog
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      size={isDeployed ? "md" : "sm"}
      title={review ? "核对节点网络变更" : node ? "编辑节点" : "添加节点"}
      description={isDeployed && !review ? "集中修改名称、监听端口、客户端访问地址与访问控制策略。" : undefined}
      footer={
        review ? (
          <>
            <Button variant="outline" disabled={busy || networkRequestUncertain(saveMutation.error)} onClick={() => { setReview(null); saveMutation.reset(); }}>
              返回编辑
            </Button>
            <Button disabled={!review.result.ready} loading={saveMutation.isPending} onClick={() => saveMutation.mutate()}>
              {saveMutation.isError ? "重试同一请求" : "确认保存"}
            </Button>
          </>
        ) : (
          <>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            {policyChanged ? (
              <Button disabled={!canSaveOrPreview} loading={previewMutation.isPending} onClick={() => previewMutation.mutate()}>
                预览网络影响
              </Button>
            ) : (
              <Button disabled={!canSaveOrPreview} loading={saveMutation.isPending} onClick={() => saveMutation.mutate()}>
                保存
              </Button>
            )}
          </>
        )
      }
    >
      {review && node ? (
        <div className="space-y-3 text-sm">
          <NetworkChecks view={review.result} />
          {review.result.impact && <NetworkImpactPreview impact={review.result.impact} />}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-xl border bg-muted/20 p-3.5">
            <dt className="text-muted-foreground">节点</dt>
            <dd>{f.name.trim() || node.name} · #{node.id}</dd>
            <dt className="text-muted-foreground">监听端口</dt>
            <dd>{currentListenPort}{portChanged ? ` → ${parsedPort}${markUnavailable ? "（原端口将记入黑名单）" : ""}` : "（保持不变）"}</dd>
            <dt className="text-muted-foreground">监听方式</dt>
            <dd>{review.request.network ? review.request.network.listen_address || (review.request.network.listen_mode === "public_ipv6" ? "跟随本机公网 IPv6" : "全部本机地址") : "恢复默认监听"}</dd>
            <dt className="text-muted-foreground">访问地址</dt>
            <dd className="break-all">{review.request.advertise_host ?? "继承服务器访问地址"}</dd>
          </dl>
          <p className="text-xs text-muted-foreground">应用新网络策略可能短暂重启同机的共享代理进程；节点凭据和历史流量会完整保留。</p>
        </div>
      ) : (
        <>
          {!node && <Tabs className="mb-4" value={mode} onChange={setMode} items={[{ value: "uri", label: "粘贴链接" }, { value: "fields", label: "手动填写" }]} />}
          <fieldset disabled={busy} className="grid gap-4">
            {mode === "uri" && !node ? (
              <>
                <Field label="节点链接">
                  <Textarea className="mono" rows={3} value={f.uri} onChange={(e) => set("uri", e.target.value)} placeholder={"vless://... / snell://...\n或 Surge 行：🇯🇵JP = snell, host, 11831, psk = xxx, version = 5"} />
                </Field>
                <Field label="名称" hint="可选，覆盖链接中的名称">
                  <Input value={f.name} onChange={(e) => set("name", e.target.value)} />
                </Field>
                <Field label="标签" hint="逗号分隔">
                  <Input value={f.tags} onChange={(e) => set("tags", e.target.value)} />
                </Field>
                <Switch checked={f.enabled} onChange={(v) => set("enabled", v)} label="启用" />
              </>
            ) : (
              <>
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="名称">
                    <Input aria-label="节点名称" value={f.name} onChange={(e) => set("name", e.target.value)} />
                  </Field>
                  <Field label="标签" hint="逗号分隔">
                    <Input aria-label="节点标签" value={f.tags} onChange={(e) => set("tags", e.target.value)} />
                  </Field>
                </div>
                <Switch checked={f.enabled} onChange={(v) => set("enabled", v)} label="启用节点" />

                {!locked && (
                  <>
                    <div className="grid grid-cols-3 gap-3">
                      <Field label="协议">
                        <Select
                          value={f.protocol}
                          onChange={(e) => {
                            set("protocol", e.target.value);
                            if (e.target.value === "ssh") {
                              set("port", "22");
                              set("params", JSON.stringify({ username: "", password: "", "host-key": [] }));
                            } else if (e.target.value === "wireguard") {
                              set("port", "51820");
                              set("params", JSON.stringify({ ip: "", "private-key": "", "public-key": "", udp: true, mtu: 1408, "persistent-keepalive": 25 }));
                            } else if (e.target.value === "mieru") {
                              set("port", "2999");
                              set("params", JSON.stringify({ username: "", password: "", transport: "TCP", udp: true }));
                            }
                          }}
                        >
                          {["vless", "vmess", "trojan", "ss", "hysteria2", "tuic", "anytls", "snell", "socks5", "http", "ssh", "wireguard", "mieru"].map((p) => (
                            <option key={p} value={p}>{PROTOCOL_LABELS[p] ?? p}</option>
                          ))}
                        </Select>
                      </Field>
                      <Field label="地址"><Input value={f.server} onChange={(e) => set("server", e.target.value)} /></Field>
                      <Field label="端口"><Input type="number" value={f.port} onChange={(e) => set("port", e.target.value)} /></Field>
                    </div>
                    {f.protocol === "ssh" ? (
                      <SSHClientFields value={f.params} onChange={(value) => set("params", value)} />
                    ) : f.protocol === "wireguard" || f.protocol === "mieru" ? (
                      <TunnelClientFields protocol={f.protocol} value={f.params} onChange={(value) => set("params", value)} />
                    ) : (
                      <Field label="参数 (Clash 字段 JSON)" hint="uuid / password / sni / tls / network 等">
                        <Textarea className="mono" rows={6} value={f.params} onChange={(e) => set("params", e.target.value)} />
                      </Field>
                    )}
                  </>
                )}

                {node && isDeployed && isAdmin && !node.revoked && (
                  <>
                    <div className="space-y-3 rounded-xl border bg-muted/20 p-4">
                      <Field label="接入端口" hint="更换端口保留凭据和流量记录；云安全组需放行对应端口。">
                        <div className="flex flex-wrap items-center gap-2">
                          <Input
                            aria-label="监听端口"
                            className="min-w-44 flex-1"
                            type="number"
                            min={node.protocol === "mieru" ? 1025 : 1}
                            max={65535}
                            value={f.port}
                            onChange={(e) => {
                              set("port", e.target.value);
                              setPortOpId(networkOperationID());
                            }}
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-10 shrink-0"
                            loading={pickCandidate.isPending}
                            onClick={() => pickCandidate.mutate()}
                          >
                            <Shuffle className="h-3.5 w-3.5" aria-hidden="true" /> 随机可用端口
                          </Button>
                        </div>
                      </Field>
                      <UnavailablePortWarning record={candidateWarning} />
                      {portChanged && (
                        <label htmlFor={markCheckboxId} className="flex cursor-pointer items-center gap-2 text-sm">
                          <input
                            id={markCheckboxId}
                            type="checkbox"
                            className="h-4 w-4 accent-primary"
                            checked={markUnavailable}
                            onChange={(e) => {
                              setMarkUnavailable(e.target.checked);
                              setPortOpId(networkOperationID());
                            }}
                          />
                          <span>将原端口 {currentListenPort} 记入不可用黑名单（今后部署和随机换端口自动跳过）</span>
                        </label>
                      )}
                    </div>

                    {canEditPolicy ? (
                      <div className="space-y-3 rounded-xl border bg-muted/20 p-4">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div>
                            <p className="text-sm font-semibold">访问地址与访问控制</p>
                            <p className="text-xs text-muted-foreground">设置节点监听、独立访问地址、入口来源限制与业务出口。</p>
                          </div>
                          {node.network && (
                            <Button
                              type="button"
                              size="sm"
                              variant={resetNetwork ? "secondary" : "ghost"}
                              onClick={() => setResetNetwork((v) => !v)}
                            >
                              {resetNetwork ? "取消恢复默认" : "恢复默认网络"}
                            </Button>
                          )}
                        </div>
                        {resetNetwork ? (
                          <p className="text-sm text-amber-700 dark:text-amber-300">
                            保存后将申请撤销此节点的自定义监听、来源限制与出口绑定，恢复服务器默认网络与继承访问地址。
                          </p>
                        ) : canBindNodeNetwork(node) ? (
                          <NodeNetworkPolicyFields
                            node={node}
                            policy={policy}
                            setPolicy={setPolicy}
                            host={advertiseHost}
                            setHost={setAdvertiseHost}
                            revision={egressRevision}
                            setRevision={setEgressRevision}
                            inventory={inventory.data}
                            profiles={profiles.data ?? []}
                          />
                        ) : (
                          <p className="text-xs text-muted-foreground">当前协议组合仅支持默认网络；您可点击右上角「恢复默认网络」清理历史绑定。</p>
                        )}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">
                        当前协议组合固定使用服务器默认监听与宿主机默认出口；名称、标签与接入端口可直接保存修改。
                      </p>
                    )}
                  </>
                )}
              </>
            )}
          </fieldset>
        </>
      )}
    </Dialog>
  );
}

// 受管部署节点对服务器出口解析策略的覆盖；留空继承服务器。
function NodeResolveStrategy({ node }: { node: Node }) {
  const qc = useQueryClient();
  const toast = useToast();
  const own = node.resolve_strategy ?? "";
  const effective = node.effective_resolve_strategy;
  const snell = node.core === "snell";
  // 服务器的仅 IPv4 是硬限制，覆盖节点自己的设置。
  const restricted = effective === "ipv4_only" && own !== "ipv4_only";
  const m = useMutation({
    mutationFn: (value: string) => put<Node>(`/api/v1/nodes/${node.id}/resolve-strategy`, { resolve_strategy: value }),
    onSuccess: (_, value) => {
      toast.success(value ? "已保存，等待服务器应用配置" : "已恢复为跟随服务器，等待服务器应用配置");
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });
  // 一行内的状态说明：跟随时显示服务器当前值，其余只在需要提醒时出现。
  const hint = restricted
    ? own
      ? "服务器已限制为仅 IPv4，此设置暂不生效"
      : "服务器已限制为仅 IPv4，不能单独设置"
    : !own
      ? effective
        ? `当前：${RESOLVE_STRATEGY_LABELS[effective]}`
        : snell
          ? "Snell 只能关闭 IPv6"
          : ""
      : own === "ipv6_only"
        ? "没有 IPv6 记录的网站会打不开"
        : "";
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <span className="font-medium text-muted-foreground" title="只影响这个节点访问域名时用 IPv4 还是 IPv6，不改变入口和订阅；整台服务器的默认值在「编辑服务器」里设置。">域名解析</span>
      {/* 与同卡片「快捷换端口」一致的描边小按钮。 */}
      <Select className="h-8 w-auto gap-1.5 rounded-full border-border bg-card px-3 py-0 text-xs font-medium text-foreground hover:bg-accent sm:h-8 sm:text-xs [&>svg]:h-3.5 [&>svg]:w-3.5 [&>svg]:text-foreground" aria-label="本节点域名解析" value={own} disabled={m.isPending || (restricted && !own)} onChange={(e) => m.mutate(e.target.value)}>
        <option value="">跟随服务器</option>
        {(Object.keys(RESOLVE_STRATEGY_LABELS) as ResolveStrategy[]).map((v) => (
          <option key={v} value={v} disabled={v !== own && (restricted || (snell && (v === "prefer_ipv6" || v === "ipv6_only")))}>{RESOLVE_STRATEGY_LABELS[v]}</option>
        ))}
      </Select>
      {hint && <span className="text-muted-foreground">{hint}</span>}
    </div>
  );
}

export function NodeDetailDialog({
  node: initialNode,
  onClose,
  onQuickChain,
  onEditChain,
  onUnchain,
}: {
  node: Node | null;
  onClose: () => void;
  onQuickChain?: (n: Node) => void;
  onEditChain?: (n: Node) => void;
  onUnchain?: (n: Node) => void;
}) {
  const qc = useQueryClient();
  const isAdmin = useIsAdmin();
  const detail = useQuery({ queryKey: ["nodes", initialNode?.id, "detail"], queryFn: () => get<Node>(`/api/v1/nodes/${initialNode!.id}`), enabled: isAdmin && !!initialNode && initialNode.source === "deployed" });
  const node = detail.data ?? initialNode;
  const toast = useToast();
  const [edit, setEdit] = React.useState(false);
  const [pendingReceipt, setPendingReceipt] = React.useState("");
  const [confirmDel, setConfirmDel] = React.useState(false);
  const [confirmRegen, setConfirmRegen] = React.useState(false);
  const [showQR, setShowQR] = React.useState(true);
  const [configTab, setConfigTab] = React.useState("uri");
  const [trafficDays, setTrafficDays] = React.useState(30);
  React.useEffect(() => {
    setPendingReceipt("");
    setEdit(false);
    setConfigTab("uri");
  }, [initialNode?.id]);
  const uri = useQuery({ queryKey: ["nodes", node?.id, "uri"], queryFn: () => get<{ uri: string; clash?: Record<string, unknown>; surge: string; wireguard?: string; singbox?: Record<string, unknown>; singbox_endpoint?: Record<string, unknown> }>(`/api/v1/nodes/${node!.id}/uri`), enabled: !!node && node.ipv6_ingress_ready !== false && node.source !== "chain" });
  const traffic = useQuery({ queryKey: ["nodes", node?.id, "traffic", trafficDays], queryFn: () => get<Series>(`/api/v1/nodes/${node!.id}/traffic?days=${trafficDays}`), refetchInterval: 30000, enabled: !!node && node.source === "deployed" });
  const delM = useMutation({
    mutationFn: () => del(`/api/v1/nodes/${node!.id}`),
    onSuccess: () => {
      const deletedId = node!.id;
      toast.success("已删除");
      onClose();
      qc.removeQueries({ queryKey: ["nodes", deletedId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });
  const regen = useMutation({ mutationFn: () => post(`/api/v1/nodes/${node!.id}/regenerate`), onSuccess: () => { toast.success("凭据已重置，订阅将自动更新"); setConfirmRegen(false); qc.invalidateQueries({ queryKey: ["nodes"] }); }, onError: (e) => toast.fromError(e) });
  const toggle = useMutation({ mutationFn: (enabled: boolean) => put(`/api/v1/nodes/${node!.id}`, { enabled }), onSuccess: () => { qc.invalidateQueries({ queryKey: ["nodes"] }); }, onError: (e) => toast.fromError(e) });
  if (!node) return null;

  // 按当前协议实际返回的配置项组装格式标签页，避免出现空白分栏。
  const configTabs: { value: string; label: string; text: string; wrap: boolean }[] = [];
  if (uri.data) {
    if (uri.data.uri) configTabs.push({ value: "uri", label: "分享链接", text: uri.data.uri, wrap: true });
    if (uri.data.clash) {
      configTabs.push({
        value: "clash",
        label: ["ssh", "wireguard", "mieru"].includes(node.protocol) ? "mihomo" : "Clash / mihomo",
        text: JSON.stringify(uri.data.clash, null, 2),
        wrap: false,
      });
    }
    if (uri.data.surge) configTabs.push({ value: "surge", label: "Surge", text: uri.data.surge, wrap: true });
    if (uri.data.singbox || uri.data.singbox_endpoint) {
      configTabs.push({
        value: "singbox",
        label: uri.data.singbox_endpoint ? "sing-box 1.11+" : "sing-box",
        text: JSON.stringify(uri.data.singbox_endpoint ?? uri.data.singbox, null, 2),
        wrap: false,
      });
    }
    if (uri.data.wireguard) configTabs.push({ value: "wireguard", label: "WireGuard", text: uri.data.wireguard, wrap: false });
  }
  const activeTab = configTabs.find((t) => t.value === configTab) ?? configTabs[0];

  return (
    <>
      <Dialog open={!!node && !edit} onClose={onClose} title={node.name} description={`${PROTOCOL_LABELS[node.protocol] ?? node.protocol} · ${node.server}:${node.port}`} wide
        footer={
          <>
            {!node.share_id && <Button variant="ghost" className="text-red-500" onClick={() => setConfirmDel(true)}><Trash2 className="h-4 w-4" /> 删除</Button>}
            {!node.revoked && node.source !== "chain" && onQuickChain && (
              <Button variant="outline" onClick={() => { onClose(); onQuickChain(node); }}>
                <Link2 className="h-4 w-4" /> 设为链式
              </Button>
            )}
            {!node.revoked && node.source === "chain" && onEditChain && (
              <Button variant="outline" onClick={() => { onClose(); onEditChain(node); }}>
                <Link2 className="h-4 w-4" /> 改前置
              </Button>
            )}
            {!node.revoked && node.source === "chain" && onUnchain && (
              <Button variant="outline" className="text-red-500 hover:text-red-600" onClick={() => { onClose(); onUnchain(node); }}>
                <Unlink className="h-4 w-4" /> 解除链式
              </Button>
            )}
            {node.source === "deployed" && <Button variant="outline" onClick={() => setConfirmRegen(true)}><RotateCcw className="h-4 w-4" /> 重置凭据</Button>}
            <Button variant="outline" onClick={() => toggle.mutate(!node.enabled)} loading={toggle.isPending}>{node.enabled ? "禁用" : "启用"}</Button>
            <Button onClick={() => setEdit(true)}><Pencil className="h-4 w-4" /> 编辑</Button>
          </>
        }>
        <div className="mb-4 space-y-2">
          <div className="flex flex-wrap gap-2"><SourceBadge n={node} /><ProtocolBadge p={node.protocol} />{node.core && node.source === "deployed" && <Badge variant="outline">内核 {node.core}</Badge>}{node.chain_front_name && <Badge variant="info">经 {node.chain_front_name}</Badge>}{node.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}</div>
          <p className="text-xs text-muted-foreground">创建于 {fmtDate(node.created_at)}</p>
        </div>
        {node.ipv6_ingress_ready !== undefined && <p className="mb-3 text-sm text-muted-foreground">
          {node.ipv6_ingress_ready ? "仅 IPv6 入口已应用" : "仅 IPv6 入口尚未就绪，应用确认后可导出连接"}
        </p>}
        {isAdmin && node.source === "deployed" && node.server_id && (
          <NodeNetworkSummary key={node.id} nodeID={node.id} serverID={node.server_id} onNavigate={onClose} externalReceipt={pendingReceipt} extra={!node.revoked && <NodeResolveStrategy node={node} />} />
        )}
        <div className="space-y-4">
          {node.source === "chain" && (
            <section className="rounded-xl border bg-muted/20 p-4 text-sm text-muted-foreground">
              此节点为链式代理节点{node.chain_front_name ? `（经 ${node.chain_front_name} 前置）` : ""}，依赖前置节点一起通过订阅导出（Clash / mihomo、sing-box、Surge 等），不支持单独生成分享链接。
            </section>
          )}
          {uri.data && (
            <section className="space-y-3 rounded-xl border bg-muted/20 p-4" aria-label="节点连接配置">
              <div className="flex flex-wrap items-center justify-between gap-2">
                {activeTab ? (
                  <Tabs
                    variant="pill"
                    value={activeTab.value}
                    onChange={setConfigTab}
                    items={configTabs.map((t) => ({ value: t.value, label: t.label }))}
                  />
                ) : (
                  <span className="text-sm font-semibold">连接配置</span>
                )}
                {activeTab && (
                  <div className="flex items-center gap-1.5">
                    {activeTab.value === "uri" && (
                      <Button size="sm" variant={showQR ? "secondary" : "outline"} onClick={() => setShowQR((v) => !v)}>
                        <QrCode className="h-3.5 w-3.5" aria-hidden="true" /> 二维码
                      </Button>
                    )}
                    <Button size="sm" variant="outline" onClick={async () => { await copyText(activeTab.text); toast.success("已复制"); }}>
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" /> 复制
                    </Button>
                  </div>
                )}
              </div>

              {!uri.data.uri && (
                <p className="text-xs text-muted-foreground">此协议使用客户端配置，不提供通用分享链接。</p>
              )}

              {activeTab && (
                activeTab.value === "uri" && showQR ? (
                  <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-stretch">
                    <div className="flex min-w-0 flex-col justify-between gap-2.5">
                      <Pre className="whitespace-pre-wrap break-all border border-border/50 bg-card px-3.5 py-3">{activeTab.text}</Pre>
                      <p className="text-xs leading-relaxed text-muted-foreground">
                        使用 Shadowrocket、v2rayN 等客户端扫描右侧二维码，或点击右上角复制链接导入。
                      </p>
                    </div>
                    <div className="flex items-center justify-center self-center rounded-xl border border-border/60 bg-white p-2 sm:h-32 sm:w-32">
                      <QR text={activeTab.text} className="mt-0 w-28 p-0" />
                    </div>
                  </div>
                ) : (
                  <Pre className={cn("border border-border/50 bg-card", activeTab.wrap ? "whitespace-pre-wrap break-all" : "max-h-64")}>
                    {activeTab.text}
                  </Pre>
                )
              )}
            </section>
          )}

          {node.source === "deployed" && (
            <section className="space-y-3 rounded-xl border bg-muted/20 p-4" aria-label="节点流量统计">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-semibold">流量统计</span>
                <Select className="w-36" aria-label="节点流量时间范围" value={trafficDays} onChange={(e) => setTrafficDays(Number(e.target.value))}>
                  {[7, 30, 90].map((d) => <option key={d} value={d}>近 {d} 天流量</option>)}
                </Select>
              </div>
              {traffic.isError ? (
                <p className="text-sm text-destructive">流量加载失败，请稍后重试</p>
              ) : traffic.isLoading ? (
                <Spinner />
              ) : traffic.data?.has_data ? (
                <>
                  <TrafficIO inbound={traffic.data.total_up} outbound={traffic.data.total_down} />
                  <TrafficBars points={traffic.data.points} height={176} />
                  <p className="text-xs text-muted-foreground">仅汇总已采集数据；无记录的日期不代表实际未使用。</p>
                </>
              ) : (
                <p className="text-sm text-muted-foreground">该时间范围暂无用量记录</p>
              )}
            </section>
          )}
        </div>
      </Dialog>
      <NodeEditDialog open={edit} onClose={() => setEdit(false)} node={node} onOperationCreated={(id) => setPendingReceipt(id)} />
      <Confirm open={confirmDel} onClose={() => setConfirmDel(false)} onConfirm={() => delM.mutate()} loading={delM.isPending} destructive title="删除节点？" description={node.source === "deployed" ? "该节点会从服务器上撤下，使用它的订阅将不再包含它。" : "使用它的订阅将不再包含它。"} />
      <Confirm open={confirmRegen} onClose={() => setConfirmRegen(false)} onConfirm={() => regen.mutate()} loading={regen.isPending} title="重置凭据？" description="将重新生成 UUID/密码/Reality 密钥，服务器应用配置后旧凭据失效；订阅链接不变，请客户端更新订阅。" />
    </>
  );
}

export function QR({ text, className }: { text: string; className?: string }) {
  const [svg, setSvg] = React.useState<string>("");
  React.useEffect(() => {
    let alive = true;
    import("@/lib/qr").then((m) => m.toSVG(text)).then((s) => alive && setSvg(s)).catch(() => alive && setSvg(""));
    return () => { alive = false; };
  }, [text]);
  if (!svg) return null;
  return <div className={cn("mx-auto mt-2 w-48 rounded-md bg-white p-2", className)}><img className="h-full w-full" alt="节点二维码" src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`} /></div>;
}
