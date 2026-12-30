import * as React from "react";
import { Link } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { post } from "@/lib/api";
import type { Node } from "@/lib/types";
import { Button, Dialog } from "@/components/ui";
import { useToast } from "@/components/toast";

type BulkResetResponse = {
  rotated: number;
  results: { id: number; name: string; status: "rotated" | "skipped" | "failed"; message: string }[];
  servers: { id: number; name: string; published: boolean; revision: number }[];
};

export function BulkResetDialog({ nodes, onClose, onDone }: { nodes: Node[]; onClose: () => void; onDone: () => void }) {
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
