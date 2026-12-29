import * as React from "react";
import { createPortal } from "react-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Copy, Pencil, GripVertical, Link2, Unlink, AlertTriangle } from "lucide-react";
import { useSortable } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { put } from "@/lib/api";
import type { Node } from "@/lib/types";
import { copyText, fmtBytes, cn } from "@/lib/utils";
import { Badge, Button, Dialog, Field, Input, Td, Tr } from "@/components/ui";
import { useToast } from "@/components/toast";
import { trafficIO } from "@/lib/traffic-billing";
import { useIsAdmin } from "@/lib/auth";
import { ProtocolBadge, SourceBadge } from "@/pages/nodes/badges";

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

export function SortableRow({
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
