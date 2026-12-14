import * as React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Globe, Server as ServerIcon } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { Node, Server } from "@/lib/types";
import {
  NODE_EGRESS_PROTOCOLS,
  isProxyNode,
  networkOperationID,
  networkRequestUncertain,
  type DirectEgress,
  type EgressPreview,
  type NetworkOperation,
  type ProxyNodeEgress,
} from "@/lib/network";
import { nodeSelectFilters } from "@/lib/node-select-filters";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Button, Dialog, Field, Input, Select, Switch } from "@/components/ui";
import { DNSFields, EgressKindTabs, FamilyField, PathFields, type EgressEditorProps, type EgressKindTab } from "@/components/egress-editor";
import { NetworkImpactPreview } from "@/components/network-impact";
import { useToast } from "@/components/toast";

const defaultOuter = (): DirectEgress => ({
  family: "dual",
  dns: { transport: "udp", address: "1.1.1.1", port: 53 },
});

const emptyConfig = (): ProxyNodeEgress => ({
  node_id: 0,
  protocol: "",
  server: "",
  server_port: 0,
  udp: true,
  family: "dual",
  dns: { transport: "udp", address: "1.1.1.1", port: 53 },
  outer: defaultOuter(),
  connect_timeout_seconds: 10,
});

type WriteReq = {
  operation_id: string;
  expected_revision: number;
  expected_impact?: string;
  name: string;
  kind: "node";
  enabled: boolean;
  config: ProxyNodeEgress;
};

// 从面板已有节点（自己其他服务器部署或外部导入）一键创建服务端 sing-box 出站落地。
// 支持 VLESS、Trojan、Hysteria2、AnyTLS、TUIC v5、VMess、SS、SOCKS5、HTTP；凭据由控制端自动加密编译，不需手工复制。
export function NodeEgressEditor({
  serverID,
  initial,
  currentRevision,
  inventory,
  onClose,
  onSaved,
  onSwitchKind,
}: EgressEditorProps & { onSwitchKind: (k: EgressKindTab) => void }) {
  const toast = useToast();
  const [name, setName] = React.useState(initial?.profile.name ?? "");
  const [enabled, setEnabled] = React.useState(initial?.profile.enabled ?? true);
  const [config, setConfig] = React.useState<ProxyNodeEgress>(() =>
    initial && isProxyNode(initial.revision.config) ? initial.revision.config : emptyConfig(),
  );
  const [review, setReview] = React.useState<{ request: WriteReq; result: EgressPreview } | null>(null);

  const nodesQ = useQuery({
    queryKey: ["egress-proxy-node-candidates"],
    queryFn: () => get<Node[]>("/api/v1/nodes"),
  });
  const serversQ = useQuery({
    queryKey: ["servers"],
    queryFn: () => get<Server[]>("/api/v1/servers"),
  });

  const serverName = React.useCallback(
    (id?: number | null) => (id ? serversQ.data?.find((s) => s.id === id)?.name ?? `服务器 #${id}` : "外部导入"),
    [serversQ.data],
  );

  const candidates = React.useMemo(
    () =>
      (nodesQ.data ?? []).filter(
        (n) =>
          n.enabled &&
          !n.revoked &&
          n.source !== "chain" &&
          n.server_id !== serverID &&
          NODE_EGRESS_PROTOCOLS.has(n.protocol),
      ),
    [nodesQ.data, serverID],
  );

  const selectedNode = candidates.find((n) => n.id === config.node_id);

  const selectNode = (nodeId: number) => {
    const matched = candidates.find((n) => n.id === nodeId);
    if (!matched) {
      setConfig((prev) => ({ ...prev, node_id: 0, protocol: "", server: "", server_port: 0 }));
      return;
    }
    const udp = matched.protocol !== "http" && (matched.protocol !== "socks5" || matched.params?.udp === true);
    setConfig((prev) => ({
      ...prev,
      node_id: matched.id,
      protocol: matched.protocol,
      server: matched.server,
      server_port: matched.port,
      udp,
      dns: {
        ...prev.dns,
        transport: udp ? prev.dns.transport : "tcp",
      },
    }));
    if (!initial || !name.trim()) {
      setName(matched.name.slice(0, 128));
    }
  };

  const preview = useMutation({
    mutationFn: async () => {
      const request: WriteReq = {
        operation_id: networkOperationID(),
        expected_revision: initial?.profile.current_revision ?? 0,
        name: (name.trim() || selectedNode?.name || "").slice(0, 128),
        kind: "node",
        enabled,
        config,
      };
      const path = initial
        ? `/api/v1/egress-profiles/${initial.profile.id}/preview`
        : `/api/v1/servers/${serverID}/egress-profiles/preview`;
      const result = await post<EgressPreview>(path, {
        action: initial ? "update" : "create",
        expected_revision: request.expected_revision,
        name: request.name,
        kind: request.kind,
        enabled: request.enabled,
        config: request.config,
      });
      return { request: { ...request, expected_impact: result.impact.token }, result };
    },
    onSuccess: setReview,
    onError: (e) => toast.fromError(e, "节点出口配置无效"),
  });

  const save = useMutation({
    gcTime: 0,
    mutationFn: () =>
      initial
        ? put<NetworkOperation>(`/api/v1/egress-profiles/${initial.profile.id}`, review!.request)
        : post<NetworkOperation>(`/api/v1/servers/${serverID}/egress-profiles`, review!.request),
    onSuccess: onSaved,
    onError: (e) => toast.fromError(e),
  });

  const changed = !!initial && currentRevision !== undefined && currentRevision !== initial.profile.current_revision;
  const busy = preview.isPending || save.isPending;
  const ready = config.node_id > 0 && Boolean(name.trim() || selectedNode?.name);

  return (
    <Dialog
      open
      title={initial ? `编辑节点落地出口 · ${initial.profile.name}` : "添加落地出口"}
      size="md"
      onClose={() => { if (!busy) onClose(); }}
      footer={
        <>
          <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
          {review ? (
            <>
              <Button
                variant="outline"
                disabled={busy || networkRequestUncertain(save.error)}
                onClick={() => { setReview(null); save.reset(); }}
              >
                返回编辑
              </Button>
              <Button
                loading={save.isPending}
                disabled={!review.result.ready || (changed && !networkRequestUncertain(save.error))}
                onClick={() => save.mutate()}
              >
                {save.isError ? "重试同一请求" : "保存出口"}
              </Button>
            </>
          ) : (
            <Button loading={preview.isPending} disabled={!ready || changed} onClick={() => preview.mutate()}>
              预览并保存
            </Button>
          )}
        </>
      }
    >
      {changed && <p role="alert" className="mb-3 text-sm text-destructive">出口版本已变化，请关闭后重新打开核对。</p>}
      {review ? (
        <div className="space-y-4 text-sm">
          {!review.result.ready && <p role="alert" className="text-destructive">{review.result.issues.join("；")}</p>}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
            <dt>出口名称</dt><dd>{review.request.name}</dd>
            <dt>目标节点</dt>
            <dd>
              {selectedNode ? `${selectedNode.name}（${(PROTOCOL_LABELS[selectedNode.protocol] ?? selectedNode.protocol).toUpperCase()}）` : `节点 #${review.request.config.node_id}`}
            </dd>
            <dt>状态</dt><dd>{enabled ? "启用" : "停用"}</dd>
          </dl>
          <p className="text-muted-foreground">
            节点协议与认证凭据由控制端自动编译并加密保存，不会明文出现在响应或客户端订阅里；保存后即可在节点「接落地」或全屏画布中一键选用。
          </p>
          <NetworkImpactPreview impact={review.result.impact} />
          {save.isError && <p role="alert" className="text-destructive">{save.error.message}</p>}
        </div>
      ) : (
        <fieldset disabled={busy} className="space-y-4">
          {!initial && <EgressKindTabs value="node" onChange={onSwitchKind} />}

          <p className="rounded-xl border bg-muted/25 px-3.5 py-2.5 text-xs text-muted-foreground">
            直接选择自己其他服务器已部署的节点（VLESS、Trojan、Hysteria2、AnyTLS、TUIC、VMess、SS、SOCKS5）或外部导入的节点作为本机服务端出站落地，无需手动复制 UUID、密码或 Reality 公钥。
          </p>

          <Field label="选择目标落地节点" hint="自动过滤掉本机节点与不支持服务端出站的协议（如 Snell / Mieru）。">
            <Select
              searchable
              quickFilters={nodeSelectFilters(candidates, serversQ.data ?? [])}
              searchPlaceholder="搜索节点名、服务器或协议…"
              aria-label="选择目标落地节点"
              value={config.node_id}
              onChange={(e) => selectNode(Number(e.target.value))}
            >
              <option value={0}>{nodesQ.isPending ? "正在加载节点…" : `选择面板已有节点（共 ${candidates.length} 个可用）`}</option>
              {candidates.map((n) => (
                <option key={n.id} value={n.id}>
                  [{n.source === "deployed" ? serverName(n.server_id) : "外部导入"}] {n.name} · {(PROTOCOL_LABELS[n.protocol] ?? n.protocol).toUpperCase()} :{n.port}
                </option>
              ))}
            </Select>
          </Field>

          {selectedNode && (
            <div className="flex items-start gap-2.5 rounded-xl border border-emerald-500/30 bg-emerald-500/5 px-3.5 py-2.5 text-xs">
              {selectedNode.source === "deployed" ? (
                <ServerIcon className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" aria-hidden="true" />
              ) : (
                <Globe className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" aria-hidden="true" />
              )}
              <div className="min-w-0 space-y-0.5">
                <p className="font-medium text-foreground">
                  {selectedNode.name} · {(PROTOCOL_LABELS[selectedNode.protocol] ?? selectedNode.protocol).toUpperCase()}
                </p>
                <p className="text-muted-foreground">
                  来源：{selectedNode.source === "deployed" ? `自己服务器（${serverName(selectedNode.server_id)}）` : "外部导入 / 手动节点"} · 端口 :{selectedNode.port}
                </p>
              </div>
            </div>
          )}

          <Field label="出口名称" hint="默认自动采用目标节点名称，方便在画布和切换列表中识别。">
            <Input
              aria-label="节点出口名称"
              maxLength={128}
              placeholder={selectedNode ? selectedNode.name : "例如 美国-Reality 落地"}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>

          <details className="rounded-xl border p-3">
            <summary className="cursor-pointer text-sm font-medium text-muted-foreground hover:text-foreground">
              高级设置（地址族、外层网卡、DNS 与启用状态，默认全自动）
            </summary>
            <div className="mt-4 space-y-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <FamilyField label="业务地址族" value={config.family} onChange={(family) => setConfig((prev) => ({ ...prev, family }))} />
                <Field label="连接超时（秒）">
                  <Input
                    aria-label="连接超时"
                    type="number"
                    min={1}
                    max={60}
                    value={config.connect_timeout_seconds}
                    onChange={(e) => setConfig((prev) => ({ ...prev, connect_timeout_seconds: Number(e.target.value) }))}
                  />
                </Field>
              </div>
              <PathFields value={config.outer} inventory={inventory} outer onChange={(outer) => setConfig((prev) => ({ ...prev, outer }))} />
              <DNSFields prefix="外层 " value={config.outer.dns} onChange={(dns) => setConfig((prev) => ({ ...prev, outer: { ...prev.outer, dns } }))} />
              <DNSFields prefix="业务 " value={config.dns} onChange={(dns) => setConfig((prev) => ({ ...prev, dns }))} />
              <div className="flex items-center justify-between pt-1">
                <span className="text-sm font-medium">启用此出口</span>
                <Switch checked={enabled} onChange={setEnabled} label="启用节点出口" />
              </div>
            </div>
          </details>
        </fieldset>
      )}
    </Dialog>
  );
}
