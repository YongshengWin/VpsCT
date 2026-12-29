import * as React from "react";
import { Search, ArrowRightLeft, AlertTriangle, ArrowRight } from "lucide-react";
import type { Node, Server } from "@/lib/types";
import { nodeSelectFilters } from "@/lib/node-select-filters";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Badge, Button, Field, Input, Select } from "@/components/ui";
import { nodeSourceTag, nodeOptionLabel } from "@/pages/nodes/helpers";

export type ChainBatchDirection = "front-to-many" | "many-to-landing";
export type ChainBatchSource = "" | "deployed" | "imported" | "manual";
export type ChainBatchPair = { front: Node; landing: Node; name: string; exists: boolean };

export function ChainSinglePanel({
  front,
  landing,
  swapSingle,
  frontId,
  landingId,
  frontCandidates,
  landingCandidates,
  servers,
  setFrontId,
  setLandingId,
  singleName,
  setCustomName,
  singleExisting,
}: {
  front: Node | undefined;
  landing: Node | undefined;
  swapSingle: () => void;
  frontId: number;
  landingId: number;
  frontCandidates: Node[];
  landingCandidates: Node[];
  servers: Server[];
  setFrontId: React.Dispatch<React.SetStateAction<number>>;
  setLandingId: React.Dispatch<React.SetStateAction<number>>;
  singleName: string;
  setCustomName: React.Dispatch<React.SetStateAction<string | null>>;
  singleExisting: Node | null;
}) {
  return (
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
  );
}

export function ChainBatchPanel({
  batchDir,
  setBatchDir,
  candidates,
  servers,
  batchFixedId,
  setBatchFixedId,
  batchMultiIds,
  setBatchMultiIds,
  batchMultiPool,
  batchSearch,
  setBatchSearch,
  batchSource,
  setBatchSource,
  batchPairs,
  batchSkippedCount,
}: {
  batchDir: ChainBatchDirection;
  setBatchDir: React.Dispatch<React.SetStateAction<ChainBatchDirection>>;
  candidates: Node[];
  servers: Server[];
  batchFixedId: number;
  setBatchFixedId: React.Dispatch<React.SetStateAction<number>>;
  batchMultiIds: Set<number>;
  setBatchMultiIds: React.Dispatch<React.SetStateAction<Set<number>>>;
  batchMultiPool: Node[];
  batchSearch: string;
  setBatchSearch: React.Dispatch<React.SetStateAction<string>>;
  batchSource: ChainBatchSource;
  setBatchSource: React.Dispatch<React.SetStateAction<ChainBatchSource>>;
  batchPairs: ChainBatchPair[];
  batchSkippedCount: number;
}) {
  return (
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
  );
}
