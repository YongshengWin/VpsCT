import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post } from "@/lib/api";
import { failoverDraftProblem, failoverLine, switchCauseLabels, targetRoleLabels, type FailoverDraft, type ForwardFailover, type ForwardFailoverState, type ForwardTargetRole } from "@/lib/failover";
import { networkEndpoint, networkOperationID, type NetworkOperation } from "@/lib/network";
import { reachabilityView } from "@/lib/reachability";
import { Button, Dialog, Field, Input } from "@/components/ui";
import { useToast } from "@/components/toast";
import { cn, fmtAgo, fmtDate } from "@/lib/utils";

// ForwardFailoverLine is the one quiet line of a forward card with a backup
// target: which target carries traffic. Everything else is behind "详情".
export function ForwardFailoverLine({ forwardID, name, failover }: { forwardID: number; name: string; failover?: ForwardFailover | null }) {
  const [open, setOpen] = React.useState(false);
  const line = failoverLine(failover);
  if (!line) return null;
  return <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted-foreground">
    <span className={cn("wrap-anywhere", line.tone === "warning" && "font-medium text-amber-700 dark:text-amber-300")}>{line.text}</span>
    <button type="button" className="font-medium text-primary underline-offset-2 hover:underline" onClick={() => setOpen(true)}>故障切换</button>
    {open && <ForwardFailoverDialog forwardID={forwardID} name={name} onClose={() => setOpen(false)} />}
  </div>;
}

function ForwardFailoverDialog({ forwardID, name, onClose }: { forwardID: number; name: string; onClose: () => void }) {
  const qc = useQueryClient(), toast = useToast();
  const path = `/api/v1/forwards/${forwardID}/failover`;
  const q = useQuery({ queryKey: ["forward-failover", forwardID], queryFn: () => get<ForwardFailoverState>(path), refetchInterval: 10000 });
  const refresh = () => {
    for (const key of ["forward-failover", "server-forwards", "network-operations", "server-reachability"]) void qc.invalidateQueries({ queryKey: [key] });
  };
  // One operation id per intended switch: a retry after a lost response
  // returns the same switch instead of switching again.
  const pendingSwitch = React.useRef<{ target: ForwardTargetRole; id: string } | null>(null);
  const change = useMutation({
    mutationFn: (target: ForwardTargetRole) => {
      if (pendingSwitch.current?.target !== target) pendingSwitch.current = { target, id: networkOperationID() };
      return post<{ to: ForwardTargetRole; operation: NetworkOperation }>(`${path}/switch`, { target, operation_id: pendingSwitch.current.id });
    },
    onSuccess: done => {
      pendingSwitch.current = null;
      refresh();
      toast.success(`已提交切换到${targetRoleLabels[done.to]}，等待 agent 应用`);
    },
    onError: e => { refresh(); toast.fromError(e); },
  });
  const pause = useMutation({
    mutationFn: (paused: boolean) => post<ForwardFailoverState>(`${path}/pause`, { paused }),
    onSuccess: state => { qc.setQueryData(["forward-failover", forwardID], state); toast.success(state.paused ? "已暂停自动切换" : "已恢复自动切换"); },
    onError: e => toast.fromError(e),
  });
  const s = q.data;
  const busy = change.isPending || pause.isPending;
  const other: ForwardTargetRole = s?.active === "backup" ? "primary" : "backup";
  return <Dialog open size="md" title={`故障切换 · ${name}`} onClose={() => { if (!busy) onClose(); }}
    footer={<Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>}>
    {q.isPending ? <p className="text-sm text-muted-foreground">正在读取…</p>
      : q.isError || !s ? <p role="alert" className="text-sm text-destructive">{q.error?.message || "无法读取故障切换状态"}</p>
      : !s.configured ? <p className="text-sm">{s.message || "这条转发没有配置备用目标。"}</p>
      : <div className="space-y-4 text-sm">
        <div className="space-y-1 rounded-xl border bg-muted/20 p-3">
          <p className="font-medium wrap-anywhere">当前使用{targetRoleLabels[s.active ?? "primary"]} <span className="font-mono">{networkEndpoint(s.active_host ?? "", s.active_port ?? 0)}</span></p>
          <p className="text-xs text-muted-foreground wrap-anywhere">
            {s.active_since ? `${fmtDate(s.active_since)} 起 · ${switchCauseLabels[s.active_cause ?? "auto"]}${s.last_switch?.message ? ` · ${s.last_switch.message}` : ""}` : "尚未发生过切换"}
          </p>
        </div>
        <ul className="space-y-1.5">
          {(s.targets ?? []).map(t => {
            const view = reachabilityView(t.reachability);
            return <li key={t.role} className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
              <span className="w-16 shrink-0 text-muted-foreground">{targetRoleLabels[t.role]}</span>
              <span className="font-mono wrap-anywhere">{networkEndpoint(t.host, t.port)}</span>
              <span className={cn("text-xs font-medium", view.tone === "success" ? "text-emerald-700 dark:text-emerald-300" : view.tone === "destructive" ? "text-rose-700 dark:text-rose-300" : view.tone === "warning" ? "text-amber-700 dark:text-amber-300" : "text-muted-foreground")}>{view.label}</span>
              {t.active && <span className="text-xs text-muted-foreground">使用中</span>}
              {t.reachability.state !== "reachable" && view.detail && <span className="w-full text-xs text-muted-foreground wrap-anywhere">{view.detail}</span>}
            </li>;
          })}
        </ul>
        <div className="space-y-1 text-xs text-muted-foreground">
          <p className="wrap-anywhere"><span className="font-medium text-foreground">自动切换：</span>{s.automatic.message}{s.automatic.not_before ? `（最早 ${fmtDate(s.automatic.not_before)}）` : ""}</p>
          <p>最近一小时自动切换 {s.switches_last_hour} / {s.limits.max_switches_per_hour} 次{s.suspended_by_cap ? "，已达上限，自动切换暂停至窗口滑出" : ""}</p>
          {s.manual_hold && <p>已手动切到备用目标：主目标恢复后不会自动切回，备用目标不通时仍会切回。</p>}
          {!s.agent_online && <p className="text-amber-700 dark:text-amber-300">agent 离线，期间不会自动切换。</p>}
          {s.automatic.last_error && <p role="alert" className="text-destructive wrap-anywhere">最近一次自动切换被拒绝（{fmtAgo(s.automatic.last_error_at)}）：{s.automatic.last_error}</p>}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" disabled={busy || !s.enabled} loading={change.isPending} onClick={() => change.mutate(other)}>切到{targetRoleLabels[other]}</Button>
          <Button size="sm" variant="outline" disabled={busy} loading={pause.isPending} onClick={() => pause.mutate(!s.paused)}>{s.paused ? "恢复自动切换" : "暂停自动切换"}</Button>
        </div>
        <p className="text-xs text-muted-foreground">切换与修改转发目标相同：产生一个新版本并等待 agent 应用，已建立的连接可能中断。手动切换不受间隔和每小时上限限制。</p>
        {!!s.events?.length && <details>
          <summary className="cursor-pointer text-xs font-medium">切换记录（{s.events.length}）</summary>
          <ul className="mt-2 space-y-1 text-xs text-muted-foreground">
            {s.events.slice(0, 20).map(e => <li key={`${e.at}-${e.revision}`} className="wrap-anywhere">
              {fmtDate(e.at)} · {targetRoleLabels[e.from]} → {targetRoleLabels[e.to]} · {switchCauseLabels[e.cause]} · {e.message}
            </li>)}
          </ul>
        </details>}
      </div>}
  </Dialog>;
}

// ForwardFailoverFields are the two inputs of the forward form. Whether the
// forward can fail over at all is decided by the preview, with its reason.
export function ForwardFailoverFields({ draft, onChange, primaryHost, primaryPort, active }: {
  draft: FailoverDraft; onChange: (next: FailoverDraft) => void; primaryHost: string; primaryPort: number; active?: ForwardTargetRole;
}) {
  const problem = failoverDraftProblem(draft, primaryHost, primaryPort);
  // Open when a backup target is already stored; typing must not move it.
  const [startOpen] = React.useState(!!draft.host || !!draft.port);
  return <details className="rounded-lg border p-3" open={startOpen || undefined}>
    <summary className="cursor-pointer text-sm font-medium">备用目标与自动故障切换（可选）</summary>
    <div className="mt-4 space-y-3">
      <div className="grid gap-3 sm:grid-cols-[2fr_1fr]">
        <Field label="备用目标 IP"><Input aria-label="备用目标 IP" placeholder="例如 203.0.113.20" value={draft.host} aria-invalid={!!problem} onChange={e => onChange({ ...draft, host: e.target.value })} /></Field>
        <Field label="备用目标端口"><Input aria-label="备用目标端口" type="number" min={1} max={65535} value={draft.port} aria-invalid={!!problem} onChange={e => onChange({ ...draft, port: e.target.value })} /></Field>
      </div>
      {problem && <p role="alert" className="text-xs text-amber-700 dark:text-amber-300">{problem}</p>}
      <p className="text-xs text-muted-foreground">
        当前目标连续 3 次 TCP 握手失败时切到另一个目标，主目标持续可达 5 分钟后切回；两次切换至少间隔 3 分钟，每小时最多自动切换 4 次。
        主目标和备用目标都须为 IP；仅 UDP、隧道或代理出口的转发无法探测，预览会拒绝。两栏留空表示不配置。
        {active === "backup" && " 此转发当前正在使用备用目标：修改备用目标会立即改变流量去向，清空则回到主目标。"}
      </p>
    </div>
  </details>;
}
