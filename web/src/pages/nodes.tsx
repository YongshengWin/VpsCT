import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Upload, Trash2, RotateCcw, Search, Link2, Unlink, ChevronsDownUp, ChevronsUpDown } from "lucide-react";
import { type DragEndEvent, PointerSensor, useSensor, useSensors } from "@dnd-kit/core";
import { arrayMove } from "@dnd-kit/sortable";
import { get, post } from "@/lib/api";
import type { Node } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Button, Confirm, Empty, Input, PageHeader, Select, Spinner, Switch, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { type ChainDialogState, type NodeSortMode, NODE_SORT_STORAGE_KEY, readInitialNodeSort, nodeSourceGroupMeta, compareNewest } from "@/pages/nodes/helpers";
import { NodesCardList, NodesTable } from "@/pages/nodes/node-lists";
import { BulkResetDialog } from "@/pages/nodes/bulk-reset-dialog";
import { ChainDialog } from "@/pages/nodes/chain-dialog";
import { ImportDialog } from "@/pages/nodes/import-dialog";
import { NodeEditDialog } from "@/pages/nodes/node-edit-dialog";
import { NodeDetailDialog } from "@/pages/nodes/node-detail-dialog";

export { ProtocolBadge, SourceBadge } from "@/pages/nodes/badges";
export type { ChainDialogState } from "@/pages/nodes/helpers";
export { NodeRow, NodeCard } from "@/pages/nodes/node-row";
export { NodeEditDialog } from "@/pages/nodes/node-edit-dialog";
export { NodeDetailDialog } from "@/pages/nodes/node-detail-dialog";
export { QR } from "@/pages/nodes/qr";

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
          <NodesCardList
            selected={selected}
            setSelected={setSelected}
            filtered={filtered}
            showGroupHeaders={showGroupHeaders}
            groupedList={groupedList}
            collapsedGroups={collapsedGroups}
            toggleGroupCollapsed={toggleGroupCollapsed}
            setDetail={setDetail}
            frontLookupMap={frontLookupMap}
            handleQuickChain={handleQuickChain}
            handleEditChain={handleEditChain}
            handleUnchain={handleUnchain}
            toggleAllGroups={toggleAllGroups}
            allGroupsCollapsed={allGroupsCollapsed}
          />
          <NodesTable
            selected={selected}
            setSelected={setSelected}
            filtered={filtered}
            showGroupHeaders={showGroupHeaders}
            groupedList={groupedList}
            collapsedGroups={collapsedGroups}
            toggleGroupCollapsed={toggleGroupCollapsed}
            setDetail={setDetail}
            frontLookupMap={frontLookupMap}
            handleQuickChain={handleQuickChain}
            handleEditChain={handleEditChain}
            handleUnchain={handleUnchain}
            sensors={sensors}
            onDragEnd={onDragEnd}
            canDrag={canDrag}
          />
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
