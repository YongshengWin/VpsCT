import { Field, Input, Select } from "@/components/ui";
import { BILLING_OPTIONS, billingLabel, trafficPeriodDate, type BillingMode } from "@/lib/traffic-billing";
import { forwardLimitsError, forwardRateLabel, type ForwardLimits, type ForwardLimitsDraft, type ForwardLimitsPreview, type ForwardQuotaUsage } from "@/lib/forward-limits";
import { cn, fmtBytes } from "@/lib/utils";

/** List tags: quota usage and the bandwidth ceiling of one forward. */
export function ForwardLimitTags({ limits, quota, blocked, className }: { limits?: ForwardLimits; quota?: ForwardQuotaUsage; blocked?: string; className: string }) {
  const up = limits?.rate_up_bytes_per_second ?? 0;
  const down = limits?.rate_down_bytes_per_second ?? 0;
  return <>
    {quota && <span className={cn(className, (blocked === "quota" || quota.exhausted) && "bg-destructive/10 text-destructive")}
      title={`${billingLabel(quota.billing)} · 入站 ${fmtBytes(quota.inbound)} · 出站 ${fmtBytes(quota.outbound)} · 本期自 ${trafficPeriodDate(quota.period_start)}${quota.next_reset ? ` · ${trafficPeriodDate(quota.next_reset)} 重置` : " · 最近 30 天滚动"}`}>
      配额 {fmtBytes(quota.billed)} / {fmtBytes(quota.quota)}
    </span>}
    {(up > 0 || down > 0) && <span className={className} title="丢包实现的上限，不保证速率；该方向的全部连接共享">
      限速 ↑{forwardRateLabel(up)} ↓{forwardRateLabel(down)}
    </span>}
  </>;
}

export function ForwardQuotaBlocked({ quota }: { quota?: ForwardQuotaUsage }) {
  return <p className="text-destructive">
    本期流量已达配额，转发已被阻断（blocked: quota）。{quota?.next_reset ? `${trafficPeriodDate(quota.next_reset)} 账期重置后自动恢复；` : "用量滚出最近 30 天后自动恢复；"}也可编辑提高或移除配额。
  </p>;
}

export function ForwardLimitsFields({ draft, onChange }: { draft: ForwardLimitsDraft; onChange: (next: ForwardLimitsDraft) => void }) {
  const error = forwardLimitsError(draft);
  const set = (value: Partial<ForwardLimitsDraft>) => onChange({ ...draft, ...value });
  return <details className="rounded-lg border p-3" open={!!(draft.quota || draft.up || draft.down) || undefined}>
    <summary className="cursor-pointer text-sm font-medium">配额与限速</summary>
    <div className="mt-4 space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="本期流量配额（GiB）" hint="留空为不限。账期跟随服务器的重置日；达到配额后转发被阻断，账期重置或提高配额后自动恢复。">
          <Input aria-label="转发流量配额" inputMode="decimal" placeholder="不限" value={draft.quota} onChange={(e) => set({ quota: e.target.value })} />
        </Field>
        <Field label="配额计费方式" hint="与服务器、分享使用同一公式。">
          <Select aria-label="转发配额计费方式" value={draft.billing} onChange={(e) => set({ billing: e.target.value as BillingMode })}>
            {BILLING_OPTIONS.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
          </Select>
        </Field>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="上行限速（Mbps）" hint="客户端到目标，留空为不限。">
          <Input aria-label="转发上行限速" inputMode="decimal" placeholder="不限" value={draft.up} onChange={(e) => set({ up: e.target.value })} />
        </Field>
        <Field label="下行限速（Mbps）" hint="目标到客户端，留空为不限。">
          <Input aria-label="转发下行限速" inputMode="decimal" placeholder="不限" value={draft.down} onChange={(e) => set({ down: e.target.value })} />
        </Field>
      </div>
      <p className="text-xs text-muted-foreground">限速是上限而非保证：超出的数据包被直接丢弃，不整形；一个方向的全部连接共享同一上限。预览会列出完整说明。</p>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    </div>
  </details>;
}

export function ForwardLimitsReview({ preview }: { preview: ForwardLimitsPreview }) {
  const l = preview.limits;
  const rated = l.rate_up_bytes_per_second > 0 || l.rate_down_bytes_per_second > 0;
  return <div className="space-y-2 rounded-xl border p-3">
    <p className="font-medium">配额与限速</p>
    <p className="text-xs text-muted-foreground wrap-anywhere">
      配额 {l.quota_bytes > 0 ? `${fmtBytes(l.quota_bytes)}（${billingLabel(l.quota_billing)}）` : "不限"} · 上行 {forwardRateLabel(l.rate_up_bytes_per_second)} · 下行 {forwardRateLabel(l.rate_down_bytes_per_second)}
      {preview.previous && <span className="ml-2">原为 配额 {preview.previous.quota_bytes > 0 ? fmtBytes(preview.previous.quota_bytes) : "不限"} · ↑{forwardRateLabel(preview.previous.rate_up_bytes_per_second)} ↓{forwardRateLabel(preview.previous.rate_down_bytes_per_second)}</span>}
    </p>
    {preview.quota && <p className="text-xs text-muted-foreground">本期已用 {fmtBytes(preview.quota.billed)} / {fmtBytes(preview.quota.quota)}（入站 {fmtBytes(preview.quota.inbound)}，出站 {fmtBytes(preview.quota.outbound)}）{preview.quota.next_reset ? ` · ${trafficPeriodDate(preview.quota.next_reset)} 重置` : ""}</p>}
    {preview.blocks_now && <p role="alert" className="text-destructive">本期用量已达到此配额，保存后转发会立即被阻断。</p>}
    {preview.resumes_now && <p role="status" className="text-emerald-700 dark:text-emerald-300">此转发当前因配额被阻断，保存后恢复。</p>}
    {!!preview.consequences?.length && <details open={preview.blocks_now || (rated && !preview.previous)}>
      <summary className="cursor-pointer text-xs font-medium">保存前须知（{preview.consequences.length}）</summary>
      <ul className="mt-2 list-disc space-y-1 pl-5 text-xs text-muted-foreground">{preview.consequences.map(c => <li key={c}>{c}</li>)}</ul>
    </details>}
  </div>;
}
