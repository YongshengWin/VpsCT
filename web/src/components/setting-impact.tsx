import * as React from "react";
import { Button, Dialog } from "@/components/ui";
import { post } from "@/lib/api";
import { restartSummary, type SettingImpactPreview } from "@/lib/setting-impact";

// 保存前先预览；只有其他节点或转发会随进程重启时才要求确认。
// 预览失败（包括字段校验错误）不拦截：直接保存，由保存接口给出准确错误。
export function useSettingImpactGuard<T>(save: (draft: T) => void) {
  const [pending, setPending] = React.useState<{ draft: T; preview: SettingImpactPreview } | null>(null);
  const [checking, setChecking] = React.useState(false);
  const request = React.useCallback(async (path: string, body: unknown, draft: T) => {
    setChecking(true);
    try {
      const preview = await post<SettingImpactPreview>(path, body);
      if (restartSummary(preview).needsConfirm) {
        setPending({ draft, preview });
        return;
      }
    } catch {
      // 交给保存接口处理。
    } finally {
      setChecking(false);
    }
    save(draft);
  }, [save]);
  return {
    checking,
    request,
    preview: pending?.preview ?? null,
    cancel: () => setPending(null),
    confirm: () => {
      if (!pending) return;
      setPending(null);
      save(pending.draft);
    },
  };
}

const coreLabels: Record<string, string> = { singbox: "sing-box", snell: "Snell", xray: "Xray", mita: "mieru", mieru: "mieru" };
const PAGE = 8;

// 一行一个受影响的对象：类型、名称、端口。原因只在弹窗里说一次，不逐行重复。
function ImpactRow({ kind, name, detail }: { kind: string; name: string; detail: string }) {
  return <li className="flex items-baseline gap-3 py-2">
    <span className="w-8 shrink-0 text-xs text-muted-foreground">{kind}</span>
    <span className="min-w-0 flex-1 break-all font-medium">{name}</span>
    <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{detail}</span>
  </li>;
}

export function SettingImpactConfirm({ preview, subject, onClose, onConfirm }: { preview: SettingImpactPreview | null; subject: string; onClose: () => void; onConfirm: () => void }) {
  const [page, setPage] = React.useState(0);
  React.useEffect(() => setPage(0), [preview]);
  const summary = restartSummary(preview);
  const rows = [
    ...summary.nodes.map((n) => ({ key: `n${n.node_id}`, kind: "节点", name: n.name, detail: `${coreLabels[n.core] ?? n.core} · :${n.listen_port}` })),
    ...summary.forwards.map((f) => ({ key: `f${f.forward_id}`, kind: "转发", name: f.name, detail: `:${f.listen_port}` })),
  ];
  const pages = Math.max(1, Math.ceil(rows.length / PAGE));
  const current = Math.min(page, pages - 1);
  return <Dialog open={!!preview && summary.needsConfirm} onClose={onClose} title="保存会影响其他节点或转发" description={subject}
    footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button onClick={onConfirm}>确认保存</Button></>}>
    <div className="space-y-3 text-sm">
      <p>{summary.headline}</p>
      <ul className="divide-y rounded-lg border px-3">{rows.slice(current * PAGE, current * PAGE + PAGE).map((r) => <ImpactRow key={r.key} kind={r.kind} name={r.name} detail={r.detail} />)}</ul>
      {pages > 1 && <div className="flex flex-wrap items-center justify-end gap-2"><Button size="sm" variant="outline" disabled={current === 0} onClick={() => setPage(current - 1)}>上一页</Button><span className="text-xs">{current + 1} / {pages}</span><Button size="sm" variant="outline" disabled={current + 1 === pages} onClick={() => setPage(current + 1)}>下一页</Button></div>}
      <p className="text-xs text-muted-foreground">{summary.shared ? "原因：它们和被修改的对象共用同一个 sing-box 进程，改动需要重新加载它。" : "原因：改动需要重启它们各自的服务。"}其他节点和转发不受影响。</p>
    </div>
  </Dialog>;
}
