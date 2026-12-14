import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, Plus } from "lucide-react";
import { get, put, del } from "@/lib/api";
import { fmtDate, cn } from "@/lib/utils";
import { portTransportLabels, type UnavailablePort } from "@/lib/unavailable-ports";
import { Badge, Button, Confirm, Field, Input, Select, Spinner, Textarea } from "@/components/ui";
import { useToast } from "@/components/toast";

export function UnavailablePortWarning({ record }: { record?: UnavailablePort }) {
  if (!record) return null;
  return (
    <div role="note" className="space-y-1 rounded-lg border border-amber-500/40 bg-amber-500/5 p-3 text-sm text-amber-800 dark:text-amber-300">
      <p className="font-medium">端口 {record.port} 已在不可用黑名单中 · {portTransportLabels[record.transport]}</p>
      {record.network && <p>适用网络／地区：{record.network}</p>}
      {record.reason && <p className="whitespace-pre-wrap break-words">原因：{record.reason}</p>}
      <p className="text-xs">系统随机分配端口时会自动跳过此端口；若确认当前可用，仍可手动使用。</p>
    </div>
  );
}

function recordSourceBadge(reason?: string) {
  if (!reason) return null;
  if (reason.includes("agent 自动")) return <Badge variant="destructive">本机冲突自动记录</Badge>;
  if (reason.includes("更换节点端口")) return <Badge variant="secondary">换端口标记</Badge>;
  return null;
}

export function UnavailablePorts({ serverID, currentPort }: { serverID: number; currentPort?: number }) {
  const qc = useQueryClient();
  const toast = useToast();
  const panelId = React.useId();
  const [expanded, setExpanded] = React.useState(false);
  const [editing, setEditing] = React.useState(false);
  const [port, setPort] = React.useState(String(currentPort ?? ""));
  const [transport, setTransport] = React.useState<UnavailablePort["transport"]>("both");
  const [network, setNetwork] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [removing, setRemoving] = React.useState<UnavailablePort | null>(null);

  const records = useQuery({
    queryKey: ["unavailable-ports", serverID],
    queryFn: () => get<UnavailablePort[]>(`/api/v1/servers/${serverID}/unavailable-ports`),
    refetchInterval: expanded ? 10000 : 30000,
  });
  const refresh = () => qc.invalidateQueries({ queryKey: ["unavailable-ports", serverID] });

  const save = useMutation({
    mutationFn: () => put<UnavailablePort>(`/api/v1/servers/${serverID}/unavailable-ports/${Number(port)}`, { transport, network, reason }),
    onSuccess: () => {
      void refresh();
      setEditing(false);
      toast.success("已加入不可用端口黑名单");
    },
    onError: (e) => toast.fromError(e),
  });
  const remove = useMutation({
    mutationFn: (p: UnavailablePort) => del(`/api/v1/servers/${serverID}/unavailable-ports/${p.port}`),
    onSuccess: () => {
      void refresh();
      setRemoving(null);
      toast.success("已从黑名单移除，后续可重新分配");
    },
    onError: (e) => toast.fromError(e),
  });

  const edit = (p?: UnavailablePort) => {
    setPort(String(p?.port ?? currentPort ?? ""));
    setTransport(p?.transport ?? "both");
    setNetwork(p?.network ?? "");
    setReason(p?.reason ?? "");
    setExpanded(true);
    setEditing(true);
  };

  const list = records.data ?? [];
  const existing = list.some((p) => p.port === Number(port));
  const valid =
    /^\d+$/.test(port) &&
    Number(port) >= 1 &&
    Number(port) <= 65535 &&
    new TextEncoder().encode(network.trim()).length <= 120 &&
    new TextEncoder().encode(reason.trim()).length <= 500;

  return (
    <section className="mt-4 rounded-xl border bg-card px-4 py-3" aria-label="不可用端口黑名单">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold">不可用端口黑名单</h3>
          {!records.isPending && !records.isError && (
            <Badge variant={list.length > 0 ? "warning" : "secondary"}>{list.length} 个</Badge>
          )}
          <span className="text-xs text-muted-foreground">
            {list.length > 0
              ? "部署新节点、创建分享与随机换端口时自动跳过"
              : "换端口顺手标记或检测到本机端口冲突时自动记录"}
          </span>
        </div>
        <Button
          size="sm"
          variant="ghost"
          aria-expanded={expanded}
          aria-controls={panelId}
          onClick={() => {
            setExpanded((v) => !v);
            if (expanded) setEditing(false);
          }}
        >
          {expanded ? "收起" : "展开管理"}
          <ChevronDown className={cn("h-4 w-4 transition-transform", expanded && "rotate-180")} aria-hidden="true" />
        </Button>
      </div>

      {expanded && (
        <div id={panelId} className="mt-3 space-y-3 border-t border-border/60 pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">
              换端口时可自动将原端口加入此处，agent 检测到本机外部进程占用端口也会自动记录；若端口恢复可用可随时移除。
            </p>
            {!editing && (
              <Button size="sm" variant="outline" onClick={() => edit()}>
                <Plus className="h-3.5 w-3.5" aria-hidden="true" /> 手动添加端口
              </Button>
            )}
          </div>

          {records.isPending ? (
            <Spinner />
          ) : records.isError ? (
            <p role="alert" className="text-sm text-destructive">黑名单读取失败：{records.error.message}</p>
          ) : list.length === 0 ? (
            <p className="text-sm text-muted-foreground">当前没有已记录的不可用端口。</p>
          ) : (
            <ul className="max-h-64 space-y-2 overflow-y-auto">
              {list.map((p) => (
                <li key={p.port} className="flex flex-wrap items-start justify-between gap-3 rounded-lg bg-muted/40 p-3 text-sm">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="mono font-semibold">{p.port}</span>
                      <Badge variant="outline">{portTransportLabels[p.transport]}</Badge>
                      {recordSourceBadge(p.reason)}
                      {p.port === currentPort && <Badge variant="warning">当前节点端口</Badge>}
                      <span className="text-xs text-muted-foreground">{fmtDate(p.updated_at)}</span>
                    </div>
                    {p.network && <p className="break-words text-xs">适用网络／地区：{p.network}</p>}
                    {p.reason && <p className="whitespace-pre-wrap break-words text-xs text-muted-foreground">{p.reason}</p>}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <Button size="sm" variant="link" disabled={save.isPending} onClick={() => edit(p)}>编辑备注</Button>
                    <Button size="sm" variant="link" onClick={() => setRemoving(p)}>移除</Button>
                  </div>
                </li>
              ))}
            </ul>
          )}

          {editing && (
            <fieldset disabled={save.isPending} className="space-y-3 rounded-lg border p-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="不可用端口">
                  <Input aria-label="不可用端口" type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} />
                </Field>
                <Field label="受影响传输">
                  <Select aria-label="受影响传输" value={transport} onChange={(e) => setTransport(e.target.value as UnavailablePort["transport"])}>
                    <option value="both">TCP + UDP</option>
                    <option value="tcp">TCP</option>
                    <option value="udp">UDP</option>
                  </Select>
                </Field>
              </div>
              <Field label="网络／地区（可选）" hint="例如：本地电信、某地区移动；无需填写个人 IP。">
                <Input aria-label="网络或地区" value={network} maxLength={120} onChange={(e) => setNetwork(e.target.value)} />
              </Field>
              <Field label="原因（可选）">
                <Textarea aria-label="不可用原因" value={reason} maxLength={500} rows={2} onChange={(e) => setReason(e.target.value)} />
              </Field>
              {existing && <p className="text-xs text-amber-700 dark:text-amber-300">该端口已在黑名单中，保存将更新其传输、网络和原因。</p>}
              {!valid && <p className="text-xs text-destructive">请填写 1–65535 的端口；网络最多 120 字节，原因最多 500 字节。</p>}
              <div className="flex justify-end gap-2">
                <Button size="sm" variant="outline" onClick={() => setEditing(false)}>取消</Button>
                <Button size="sm" disabled={!valid} loading={save.isPending} onClick={() => save.mutate()}>保存</Button>
              </div>
            </fieldset>
          )}
        </div>
      )}

      <Confirm
        open={!!removing}
        onClose={() => { if (!remove.isPending) setRemoving(null); }}
        title={`从黑名单移除端口 ${removing?.port}？`}
        description="移除后该端口可再次被随机分配，不会修改现有节点配置。"
        onConfirm={() => { if (removing) remove.mutate(removing); }}
        loading={remove.isPending}
      />
    </section>
  );
}
