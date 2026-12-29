import * as React from "react";
import { Badge, Button, Dialog } from "@/components/ui";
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

export function SettingImpactConfirm({ preview, subject, onClose, onConfirm }: { preview: SettingImpactPreview | null; subject: string; onClose: () => void; onConfirm: () => void }) {
  const [page, setPage] = React.useState(0);
  React.useEffect(() => setPage(0), [preview]);
  const summary = restartSummary(preview);
  const pages = Math.max(1, Math.ceil(summary.nodes.length / 10));
  const current = Math.min(page, pages - 1);
  return <Dialog open={!!preview && summary.needsConfirm} onClose={onClose} title="保存会中断其他节点或转发" description={subject}
    footer={<><Button variant="outline" onClick={onClose}>取消</Button><Button onClick={onConfirm}>确认保存</Button></>}>
    <div className="space-y-3 rounded-lg border p-3 text-sm">
      <p className="font-medium">影响范围</p>
      <p className="text-amber-700 dark:text-amber-300">{summary.headline}</p>
      {summary.shared && <p>同一台服务器的 sing-box 节点和由 sing-box 承载的转发共用一个进程，本次变更会让它重新加载。</p>}
      {summary.nodes.length > 0 && <ul className="divide-y">{summary.nodes.slice(current * 10, current * 10 + 10).map((n) => <li key={n.node_id} className="space-y-1 py-2">
        <div className="flex flex-wrap items-center gap-2"><span className="break-all font-medium">{n.name} · #{n.node_id}</span><Badge variant="outline">{n.core === "singbox" ? "随 sing-box 进程重启" : "自身服务重启"}</Badge></div>
        <p className="text-xs text-muted-foreground">{n.protocol} · {coreLabels[n.core] ?? n.core} · 监听端口 {n.listen_port}</p>
      </li>)}</ul>}
      {pages > 1 && <div className="flex flex-wrap items-center justify-end gap-2"><Button size="sm" variant="outline" disabled={current === 0} onClick={() => setPage(current - 1)}>上一页</Button><span className="text-xs">{current + 1} / {pages}</span><Button size="sm" variant="outline" disabled={current + 1 === pages} onClick={() => setPage(current + 1)}>下一页</Button></div>}
      {summary.forwards.length > 0 && <div className="max-h-64 space-y-2 overflow-auto border-t pt-3"><p className="font-medium">受影响的转发（{summary.forwards.length}）</p>{summary.forwards.map((f) => <div key={f.forward_id}><p>{f.name} · #{f.forward_id} <Badge variant="outline">{f.engine === "nftables" ? "内核规则更新" : "随 sing-box 进程重启"}</Badge></p><p className="text-xs text-muted-foreground">监听端口 {f.listen_port}</p></div>)}</div>}
      <p className="text-xs text-muted-foreground">未列出的节点和转发不受本次变更影响；内核（nftables）转发不随 sing-box 重新加载而中断。列表依据当前已保存的配置，不代表实时运行状态。</p>
    </div>
  </Dialog>;
}
