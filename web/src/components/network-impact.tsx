import * as React from "react";
import type { NetworkImpact } from "@/lib/network";
import { Button } from "@/components/ui";

// 每行末尾说明这个对象会发生什么；重启是多数情况，用最短的词。
const effectLabels: Record<NetworkImpact["nodes"][number]["effect"] | "engine", string> = {
  port: "换端口", binding: "改网络", clear: "恢复默认网络", disable: "停用出口", resume: "恢复出口", pinned: "不变", restart: "重启", engine: "换引擎",
};
const PAGE = 8;

interface Row { key: string; kind: string; name: string; note: string; effect: string }

function Rows({ rows }: { rows: Row[] }) {
  const [page, setPage] = React.useState(0);
  const pages = Math.max(1, Math.ceil(rows.length / PAGE));
  const current = Math.min(page, pages - 1);
  return <>
    <ul className="divide-y rounded-lg border px-3">{rows.slice(current * PAGE, current * PAGE + PAGE).map((r) => <li key={r.key} className="flex items-baseline gap-3 py-2">
      <span className="w-8 shrink-0 text-xs text-muted-foreground">{r.kind}</span>
      <span className="min-w-0 flex-1"><span className="break-all font-medium">{r.name}</span>{r.note && <span className="ml-2 break-all text-xs text-muted-foreground">{r.note}</span>}</span>
      <span className="shrink-0 text-xs text-muted-foreground">{r.effect}</span>
    </li>)}</ul>
    {pages > 1 && <div className="flex flex-wrap items-center justify-end gap-2"><Button size="sm" variant="outline" disabled={current === 0} onClick={() => setPage(current - 1)}>上一页</Button><span className="text-xs">{current + 1} / {pages}</span><Button size="sm" variant="outline" disabled={current + 1 === pages} onClick={() => setPage(current + 1)}>下一页</Button></div>}
  </>;
}

// 一句话说后果，一张表列对象，原因只说一次；旧配置遗留的入口默认收起。
export function NetworkImpactPreview({ impact }: { impact: NetworkImpact }) {
  const rows: Row[] = [
    ...impact.nodes.map((n) => ({
      key: `n${n.node_id}`, kind: "节点", name: n.name, effect: effectLabels[n.effect],
      note: [`:${n.listen_port}`, n.revoked ? "已撤销" : n.blocked ? "已阻断" : "", n.share_id ? `分享 ${n.share_name || `#${n.share_id}`}` : ""].filter(Boolean).join(" · "),
    })),
    ...(impact.forwards ?? []).map((f) => ({
      key: `f${f.forward_id}`, kind: "转发", name: f.name, effect: effectLabels[f.effect],
      note: [`:${f.listen_port}`, f.engine === "nftables" ? "内核转发" : "", f.retired ? "正在清理" : !f.enabled ? "已停用" : ""].filter(Boolean).join(" · "),
    })),
  ];
  const sharedRestart = impact.restart_scope === "server_singbox" && impact.restart_count > 0;
  const headline = !impact.runtime_change ? "只修改出口模板，正在运行的节点和转发不受影响。"
    : sharedRestart ? `这台服务器的 sing-box 会重新加载，${impact.restart_count} 个节点或转发的连接会断开几秒，随后自动恢复。`
    : impact.restart_scope === "kernel_forward" ? "只更新内核转发规则，不重启 sing-box，其他连接不中断。"
    : "不会中断其他节点或转发。";
  const leftovers = impact.historical_nodes.length + (impact.historical_forwards?.length ?? 0);
  return <div className="space-y-3 text-sm">
    <p className={sharedRestart ? "text-amber-700 dark:text-amber-300" : undefined}>{headline}</p>
    {!impact.server_enabled && <p className="text-amber-700 dark:text-amber-300">这台服务器已停用，保存不会启用它。</p>}
    {impact.before_listen && <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1"><dt className="text-muted-foreground">监听地址</dt><dd className="break-all">{impact.before_listen} → {impact.after_listen}</dd><dt className="text-muted-foreground">访问地址</dt><dd className="break-all">{impact.before_host || "未配置"} → {impact.after_host || "未配置"}</dd></dl>}
    {rows.length > 0 && <Rows rows={rows} />}
    {sharedRestart && <p className="text-xs text-muted-foreground">原因：同一台服务器的 sing-box 节点和转发共用一个进程。内核转发不受影响。</p>}
    {impact.restart_scope === "kernel_forward" && <p className="text-xs text-muted-foreground">连接数上限会在规则更新后重新计数。</p>}
    {!impact.history_complete && <p role="alert" className="text-amber-700 dark:text-amber-300">运行记录不完整，上面的列表可能不全；请按这台服务器的全部 sing-box 节点和转发都可能中断来判断。</p>}
    {leftovers > 0 && <details className="text-xs text-muted-foreground">
      <summary className="cursor-pointer">还有 {leftovers} 个旧入口等待清理</summary>
      <p className="mt-2">它们来自之前发布的配置，可能还没清理完；列在这里不会让它们恢复。</p>
      <ul className="mt-1 space-y-1">
        {impact.historical_nodes.map((n) => <li className="break-all" key={JSON.stringify([n.node_id, n.listen_port, n.protocol, n.name, n.share_id ?? 0])}>节点 {n.name} · {n.protocol} · :{n.listen_port}{n.share_id ? ` · 分享 #${n.share_id}` : ""}</li>)}
        {impact.historical_forwards?.map((f) => <li key={`${f.forward_id}-${f.revision}-${f.listen_port}`}>转发 #{f.forward_id} · 版本 {f.revision} · :{f.listen_port}</li>)}
      </ul>
    </details>}
  </div>;
}
