import * as React from "react";
import { Search } from "lucide-react";
import type { Node } from "@/lib/types";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Input } from "@/components/ui";

// 抽屉内通用节点选择器：节点 ≤ 4 时平铺胶囊一键切选；节点 > 4 时自动切换为带搜索的限高滚动列表，防止几十个节点撑爆抽屉。
export function DrawerNodePicker({
  nodes,
  selectedId,
  onSelect,
  title,
}: {
  nodes: Node[];
  selectedId: number;
  onSelect: (id: number) => void;
  title: string;
}) {
  const [kw, setKw] = React.useState("");
  const q = kw.trim().toLowerCase();
  const filtered = q
    ? nodes.filter((n) => `${n.name} ${n.protocol} ${n.listen_port || n.port}`.toLowerCase().includes(q))
    : nodes;

  if (nodes.length <= 1) return null;

  if (nodes.length <= 4) {
    return (
      <div className="space-y-1">
        <p className="text-[11px] font-medium text-muted-foreground">{title}（共 {nodes.length} 个）</p>
        <div className="flex flex-wrap gap-1.5">
          {nodes.map((n) => (
            <button
              key={n.id}
              type="button"
              onClick={() => onSelect(n.id)}
              className={cn(
                "rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors",
                selectedId === n.id
                  ? "border-primary bg-primary/10 text-primary"
                  : "border-border bg-muted/40 text-muted-foreground hover:text-foreground",
              )}
            >
              {n.name}
            </button>
          ))}
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-1.5">
      <p className="text-[11px] font-medium text-muted-foreground">{title}（共 {nodes.length} 个）</p>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <Input
          className="h-8 pl-8 text-xs"
          placeholder="搜索节点名、协议或端口…"
          value={kw}
          onChange={(e) => setKw(e.target.value)}
        />
      </div>
      <div className="max-h-40 space-y-1 overflow-y-auto rounded-xl border bg-muted/20 p-1.5">
        {filtered.map((n) => (
          <button
            key={n.id}
            type="button"
            onClick={() => onSelect(n.id)}
            className={cn(
              "flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-[11px] transition-colors",
              selectedId === n.id
                ? "bg-primary/12 font-semibold text-primary"
                : "text-foreground/85 hover:bg-muted/60",
            )}
          >
            <span className="truncate">{n.name}</span>
            <span className="shrink-0 text-[10px] text-muted-foreground">
              {PROTOCOL_LABELS[n.protocol] ?? n.protocol} :{n.listen_port || n.port}
            </span>
          </button>
        ))}
        {filtered.length === 0 && <p className="py-2 text-center text-[11px] text-muted-foreground">没有匹配的节点</p>}
      </div>
    </div>
  );
}
