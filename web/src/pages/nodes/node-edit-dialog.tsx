import { SSHClientFields } from "@/components/ssh-client-fields";
import { TunnelClientFields } from "@/components/tunnel-client-fields";
import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Shuffle } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { NetworkView, Node } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Button, Dialog, Field, Input, Select, Switch, Textarea, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { NodeNetworkPolicyFields, defaultNodeNetworkPolicy, isDefaultNetworkPolicy, resetNodeNetworkPolicy, validateNodeNetworkFields, type BindingRequest, type PortChangeResult } from "@/components/node-network";
import { UnavailablePortWarning } from "@/components/unavailable-ports";
import type { UnavailablePort } from "@/lib/unavailable-ports";
import { NetworkChecks } from "@/components/network-operations";
import { NetworkImpactPreview } from "@/components/network-impact";
import { canBindNodeNetwork, networkOperationID, networkRequestUncertain, type EgressProfile, type NetworkOperation, type NetworkReadiness, type NodeNetworkPolicy } from "@/lib/network";
import { useIsAdmin } from "@/lib/auth";

function normalizeComparablePolicy(policy: NodeNetworkPolicy | null, node: Node, revision: string): NodeNetworkPolicy | null {
  if (!policy) return null;
  if (isDefaultNetworkPolicy(policy, node)) return null;
  const out: NodeNetworkPolicy = {
    ...(policy.ingress_family === "ipv6" ? { ingress_family: "ipv6" } : {}),
    listen_mode: policy.listen_mode,
    ...(policy.listen_mode === "address" && policy.listen_address
      ? { listen_address: policy.listen_address, listen_interface_id: policy.listen_interface_id }
      : {}),
    advertise_mode: policy.advertise_mode,
    ...(policy.egress_profile_id ? { egress_profile_id: policy.egress_profile_id, egress_revision: Number(revision) || policy.egress_revision } : {}),
    on_unavailable: "block",
  };
  if (policy.ingress?.mode === "relay_only") {
    out.ingress = { mode: "relay_only", source_cidrs: policy.ingress.source_cidrs ?? [] };
  } else if (policy.ingress?.mode === "deny_countries") {
    out.ingress = {
      mode: "deny_countries",
      countries: policy.ingress.countries ?? [],
      ...(policy.ingress.source_cidrs?.length ? { source_cidrs: policy.ingress.source_cidrs } : {}),
      ...(policy.ingress.geo_provider ? { geo_provider: policy.ingress.geo_provider, geo_version: policy.ingress.geo_version } : {}),
    };
  }
  return out;
}

export function NodeEditDialog({
  open,
  onClose,
  node,
  onOperationCreated,
}: {
  open: boolean;
  onClose: () => void;
  node?: Node;
  onOperationCreated?: (operationId: string) => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const isAdmin = useIsAdmin();
  const markCheckboxId = React.useId();
  const [mode, setMode] = React.useState<"uri" | "fields">("uri");
  const [f, setF] = React.useState({ uri: "", name: "", protocol: "vless", server: "", port: "", params: "{}", tags: "", enabled: true });
  const [markUnavailable, setMarkUnavailable] = React.useState(true);
  const [portOpId, setPortOpId] = React.useState(() => networkOperationID());
  const [resetNetwork, setResetNetwork] = React.useState(false);
  const [policy, setPolicy] = React.useState<NodeNetworkPolicy>({ listen_mode: "all", advertise_mode: "inherit", on_unavailable: "block" });
  const [advertiseHost, setAdvertiseHost] = React.useState("");
  const [egressRevision, setEgressRevision] = React.useState("");
  const [review, setReview] = React.useState<{ request: BindingRequest; result: NetworkReadiness } | null>(null);

  const isDeployed = node?.source === "deployed" && !!node.server_id;
  const serverID = node?.server_id ?? 0;

  React.useEffect(() => {
    if (!open) {
      setReview(null);
      return;
    }
    setReview(null);
    setResetNetwork(false);
    setMarkUnavailable(true);
    setPortOpId(networkOperationID());
    if (node) {
      setMode("fields");
      const listenPort = node.listen_port || node.port;
      setF({
        uri: "",
        name: node.name,
        protocol: node.protocol,
        server: node.server,
        port: String(listenPort),
        params: JSON.stringify(node.params ?? {}, null, 2),
        tags: node.tags.join(","),
        enabled: node.enabled,
      });
      setPolicy(defaultNodeNetworkPolicy(node));
      setAdvertiseHost(node.server);
      setEgressRevision(String(node.network?.egress_revision ?? ""));
    } else {
      setMode("uri");
      setF({ uri: "", name: "", protocol: "vless", server: "", port: "", params: "{}", tags: "", enabled: true });
    }
  }, [node, open]);

  const set = (k: string, v: unknown) => setF((p) => ({ ...p, [k]: v }));

  const inventory = useQuery({
    queryKey: ["server-network", serverID],
    queryFn: () => get<NetworkView>(`/api/v1/servers/${serverID}/network`),
    enabled: open && isAdmin && isDeployed,
  });
  const profiles = useQuery({
    queryKey: ["egress-profiles", serverID],
    queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${serverID}/egress-profiles`),
    enabled: open && isAdmin && isDeployed,
  });
  const unavailable = useQuery({
    queryKey: ["unavailable-ports", serverID],
    queryFn: () => get<UnavailablePort[]>(`/api/v1/servers/${serverID}/unavailable-ports`),
    enabled: open && isAdmin && isDeployed,
  });

  const pickCandidate = useMutation({
    mutationFn: () => get<{ port: number; transport: string }>(`/api/v1/nodes/${node!.id}/port-candidate`),
    onSuccess: (res) => {
      set("port", String(res.port));
      setPortOpId(networkOperationID());
      setReview(null);
    },
    onError: (e) => toast.fromError(e, "暂时无法自动分配可用端口，可手动填写"),
  });

  const currentListenPort = node ? node.listen_port || node.port : 0;
  const parsedPort = Number(f.port);
  const portChanged = Boolean(isDeployed && isAdmin && !node?.revoked && f.port.trim() !== "" && parsedPort !== currentListenPort);
  const portValid =
    !isDeployed ||
    (/^\d+$/.test(f.port.trim()) && parsedPort >= (node?.protocol === "mieru" ? 1025 : 1) && parsedPort <= 65535);

  const canEditPolicy = Boolean(node && isDeployed && isAdmin && !node.revoked && (canBindNodeNetwork(node) || !!node.network));
  const desiredPolicy = node && canEditPolicy ? (resetNetwork ? resetNodeNetworkPolicy(node) : normalizeComparablePolicy(policy, node, egressRevision)) : node?.network ?? null;
  const initialPolicy = node ? normalizeComparablePolicy(node.network ?? null, node, String(node.network?.egress_revision ?? "")) : null;
  const hostChanged = Boolean(
    node &&
      canEditPolicy &&
      !resetNetwork &&
      desiredPolicy?.advertise_mode === "override" &&
      advertiseHost.trim() !== node.server,
  );
  const policyChanged = Boolean(
    node &&
      canEditPolicy &&
      (resetNetwork || JSON.stringify(desiredPolicy) !== JSON.stringify(initialPolicy) || hostChanged),
  );

  const tagsArray = f.tags.split(",").map((t) => t.trim()).filter(Boolean);
  const metaChanged = !node
    ? true
    : f.name.trim() !== node.name || f.enabled !== node.enabled || tagsArray.join(",") !== node.tags.join(",");

  const networkFieldsValid =
    !policyChanged || resetNetwork || (!!node && validateNodeNetworkFields(policy, advertiseHost, egressRevision, profiles.data ?? []));

  const previewMutation = useMutation({
    mutationFn: async () => {
      if (!node) throw new Error("节点不存在");
      const candidate: BindingRequest = {
        operation_id: networkOperationID(),
        expected_revision: node.network_revision ?? 0,
        network: desiredPolicy,
        ...(portChanged ? { listen_port: parsedPort } : {}),
        ...(!resetNetwork && desiredPolicy?.advertise_mode === "override" ? { advertise_host: advertiseHost.trim() } : {}),
      };
      const result = await post<NetworkReadiness>(`/api/v1/nodes/${node.id}/network/preview`, {
        network: candidate.network,
        ...(candidate.listen_port !== undefined ? { listen_port: candidate.listen_port } : {}),
        ...(candidate.advertise_host !== undefined ? { advertise_host: candidate.advertise_host } : {}),
      });
      if (!result.impact) throw new Error("控制端未返回影响范围，请更新控制端后重新预览");
      return { request: { ...candidate, network: result.network ?? candidate.network, expected_impact: result.impact.token }, result };
    },
    onSuccess: setReview,
    onError: (e) => toast.fromError(e, "无法预览网络变更"),
  });

  const saveMutation = useMutation({
    mutationFn: async () => {
      const payload: Record<string, unknown> = { name: f.name.trim(), tags: tagsArray, enabled: f.enabled };
      if (!node) {
        if (mode === "uri") payload.uri = f.uri;
        else {
          payload.protocol = f.protocol;
          payload.server = f.server;
          payload.port = Number(f.port);
          try {
            payload.params = JSON.parse(f.params || "{}");
          } catch {
            throw new Error("参数不是合法 JSON");
          }
        }
        await post<Node>("/api/v1/nodes", payload);
        return { kind: "created" as const };
      }

      const locked = node.source === "deployed" || node.source === "chain";
      if (!locked) {
        payload.protocol = f.protocol;
        payload.server = f.server;
        payload.port = Number(f.port);
        try {
          payload.params = JSON.parse(f.params || "{}");
        } catch {
          throw new Error("参数不是合法 JSON");
        }
        await put<Node>(`/api/v1/nodes/${node.id}`, payload);
        return { kind: "updated" as const };
      }

      if (metaChanged) {
        await put<Node>(`/api/v1/nodes/${node.id}`, payload);
      }

      if (policyChanged && review) {
        if (portChanged && markUnavailable && node.server_id) {
          const transport =
            ["hysteria2", "tuic", "wireguard"].includes(node.protocol) || (node.protocol === "mieru" && node.params?.transport === "UDP")
              ? "udp"
              : node.protocol === "ss" && node.params?.udp !== false
                ? "both"
                : "tcp";
          await put(`/api/v1/servers/${node.server_id}/unavailable-ports/${currentListenPort}`, {
            transport,
            reason: "更换节点端口时标记原端口不可用",
          });
        }
        const op = await put<NetworkOperation>(`/api/v1/nodes/${node.id}/network`, review.request);
        return { kind: "network" as const, opId: op.id };
      }

      if (portChanged) {
        const res = await post<PortChangeResult>(`/api/v1/nodes/${node.id}/port`, {
          operation_id: portOpId,
          expected_revision: node.network_revision ?? 0,
          port: parsedPort,
          mark_old_unavailable: markUnavailable,
        });
        return { kind: "port" as const, opId: res.operation.id, newPort: res.new_port, marked: res.marked_unavailable };
      }

      return { kind: "updated" as const };
    },
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      if (serverID) {
        void qc.invalidateQueries({ queryKey: ["servers"] });
        void qc.invalidateQueries({ queryKey: ["unavailable-ports", serverID] });
        void qc.invalidateQueries({ queryKey: ["network-operations", serverID] });
      }
      if (res.kind === "created") {
        toast.success("已添加");
      } else if (res.kind === "port") {
        onOperationCreated?.(res.opId);
        toast.success(`已保存并提交换端口至 ${res.newPort}，等待服务器应用`);
      } else if (res.kind === "network") {
        onOperationCreated?.(res.opId);
        toast.success("节点设置与网络变更已提交，等待服务器应用");
      } else {
        toast.success("已保存");
      }
      onClose();
    },
    onError: (e) => {
      if (!networkRequestUncertain(e)) setPortOpId(networkOperationID());
      toast.fromError(e);
    },
  });

  const locked = node?.source === "deployed" || node?.source === "chain";
  const busy = previewMutation.isPending || saveMutation.isPending;
  const nothingChanged = Boolean(node && locked && !metaChanged && !portChanged && !policyChanged);
  const canSaveOrPreview = Boolean(f.name.trim() || (!node && mode === "uri" && f.uri.trim())) && portValid && networkFieldsValid && !nothingChanged;
  const candidateWarning = portChanged ? unavailable.data?.find((item) => item.port === parsedPort) : undefined;

  return (
    <Dialog
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      size={isDeployed ? "md" : "sm"}
      title={review ? "核对节点网络变更" : node ? "编辑节点" : "添加节点"}
      description={isDeployed && !review ? "集中修改名称、监听端口、客户端访问地址与访问控制策略。" : undefined}
      footer={
        review ? (
          <>
            <Button variant="outline" disabled={busy || networkRequestUncertain(saveMutation.error)} onClick={() => { setReview(null); saveMutation.reset(); }}>
              返回编辑
            </Button>
            <Button disabled={!review.result.ready} loading={saveMutation.isPending} onClick={() => saveMutation.mutate()}>
              {saveMutation.isError ? "重试同一请求" : "确认保存"}
            </Button>
          </>
        ) : (
          <>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            {policyChanged ? (
              <Button disabled={!canSaveOrPreview} loading={previewMutation.isPending} onClick={() => previewMutation.mutate()}>
                预览网络影响
              </Button>
            ) : (
              <Button disabled={!canSaveOrPreview} loading={saveMutation.isPending} onClick={() => saveMutation.mutate()}>
                保存
              </Button>
            )}
          </>
        )
      }
    >
      {review && node ? (
        <div className="space-y-3 text-sm">
          <NetworkChecks view={review.result} />
          {review.result.impact && <NetworkImpactPreview impact={review.result.impact} />}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-xl border bg-muted/20 p-3.5">
            <dt className="text-muted-foreground">节点</dt>
            <dd>{f.name.trim() || node.name} · #{node.id}</dd>
            <dt className="text-muted-foreground">监听端口</dt>
            <dd>{currentListenPort}{portChanged ? ` → ${parsedPort}${markUnavailable ? "（原端口将记入黑名单）" : ""}` : "（保持不变）"}</dd>
            <dt className="text-muted-foreground">监听方式</dt>
            <dd>{review.request.network ? review.request.network.listen_address || (review.request.network.listen_mode === "public_ipv6" ? "跟随本机公网 IPv6" : "全部本机地址") : "恢复默认监听"}</dd>
            <dt className="text-muted-foreground">访问地址</dt>
            <dd className="break-all">{review.request.advertise_host ?? "继承服务器访问地址"}</dd>
          </dl>
          <p className="text-xs text-muted-foreground">应用新网络策略可能短暂重启同机的共享代理进程；节点凭据和历史流量会完整保留。</p>
        </div>
      ) : (
        <>
          {!node && <Tabs className="mb-4" value={mode} onChange={setMode} items={[{ value: "uri", label: "粘贴链接" }, { value: "fields", label: "手动填写" }]} />}
          <fieldset disabled={busy} className="grid gap-4">
            {mode === "uri" && !node ? (
              <>
                <Field label="节点链接">
                  <Textarea className="mono" rows={3} value={f.uri} onChange={(e) => set("uri", e.target.value)} placeholder={"vless://... / snell://...\n或 Surge 行：🇯🇵JP = snell, host, 11831, psk = xxx, version = 5"} />
                </Field>
                <Field label="名称" hint="可选，覆盖链接中的名称">
                  <Input value={f.name} onChange={(e) => set("name", e.target.value)} />
                </Field>
                <Field label="标签" hint="逗号分隔">
                  <Input value={f.tags} onChange={(e) => set("tags", e.target.value)} />
                </Field>
                <Switch checked={f.enabled} onChange={(v) => set("enabled", v)} label="启用" />
              </>
            ) : (
              <>
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="名称">
                    <Input aria-label="节点名称" value={f.name} onChange={(e) => set("name", e.target.value)} />
                  </Field>
                  <Field label="标签" hint="逗号分隔">
                    <Input aria-label="节点标签" value={f.tags} onChange={(e) => set("tags", e.target.value)} />
                  </Field>
                </div>
                <Switch checked={f.enabled} onChange={(v) => set("enabled", v)} label="启用节点" />

                {!locked && (
                  <>
                    <div className="grid grid-cols-3 gap-3">
                      <Field label="协议">
                        <Select
                          value={f.protocol}
                          onChange={(e) => {
                            set("protocol", e.target.value);
                            if (e.target.value === "ssh") {
                              set("port", "22");
                              set("params", JSON.stringify({ username: "", password: "", "host-key": [] }));
                            } else if (e.target.value === "wireguard") {
                              set("port", "51820");
                              set("params", JSON.stringify({ ip: "", "private-key": "", "public-key": "", udp: true, mtu: 1408, "persistent-keepalive": 25 }));
                            } else if (e.target.value === "mieru") {
                              set("port", "2999");
                              set("params", JSON.stringify({ username: "", password: "", transport: "TCP", udp: true }));
                            }
                          }}
                        >
                          {["vless", "vmess", "trojan", "ss", "hysteria2", "tuic", "anytls", "snell", "socks5", "http", "ssh", "wireguard", "mieru"].map((p) => (
                            <option key={p} value={p}>{PROTOCOL_LABELS[p] ?? p}</option>
                          ))}
                        </Select>
                      </Field>
                      <Field label="地址"><Input value={f.server} onChange={(e) => set("server", e.target.value)} /></Field>
                      <Field label="端口"><Input type="number" value={f.port} onChange={(e) => set("port", e.target.value)} /></Field>
                    </div>
                    {f.protocol === "ssh" ? (
                      <SSHClientFields value={f.params} onChange={(value) => set("params", value)} />
                    ) : f.protocol === "wireguard" || f.protocol === "mieru" ? (
                      <TunnelClientFields protocol={f.protocol} value={f.params} onChange={(value) => set("params", value)} />
                    ) : (
                      <Field label="参数 (Clash 字段 JSON)" hint="uuid / password / sni / tls / network 等">
                        <Textarea className="mono" rows={6} value={f.params} onChange={(e) => set("params", e.target.value)} />
                      </Field>
                    )}
                  </>
                )}

                {node && isDeployed && isAdmin && !node.revoked && (
                  <>
                    <div className="space-y-3 rounded-xl border bg-muted/20 p-4">
                      <Field label="接入端口" hint="更换端口保留凭据和流量记录；云安全组需放行对应端口。">
                        <div className="flex flex-wrap items-center gap-2">
                          <Input
                            aria-label="监听端口"
                            className="min-w-44 flex-1"
                            type="number"
                            min={node.protocol === "mieru" ? 1025 : 1}
                            max={65535}
                            value={f.port}
                            onChange={(e) => {
                              set("port", e.target.value);
                              setPortOpId(networkOperationID());
                            }}
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-10 shrink-0"
                            loading={pickCandidate.isPending}
                            onClick={() => pickCandidate.mutate()}
                          >
                            <Shuffle className="h-3.5 w-3.5" aria-hidden="true" /> 随机可用端口
                          </Button>
                        </div>
                      </Field>
                      <UnavailablePortWarning record={candidateWarning} />
                      {portChanged && (
                        <label htmlFor={markCheckboxId} className="flex cursor-pointer items-center gap-2 text-sm">
                          <input
                            id={markCheckboxId}
                            type="checkbox"
                            className="h-4 w-4 accent-primary"
                            checked={markUnavailable}
                            onChange={(e) => {
                              setMarkUnavailable(e.target.checked);
                              setPortOpId(networkOperationID());
                            }}
                          />
                          <span>将原端口 {currentListenPort} 记入不可用黑名单（今后部署和随机换端口自动跳过）</span>
                        </label>
                      )}
                    </div>

                    {canEditPolicy ? (
                      <div className="space-y-3 rounded-xl border bg-muted/20 p-4">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div>
                            <p className="text-sm font-semibold">访问地址与访问控制</p>
                            <p className="text-xs text-muted-foreground">设置节点监听、独立访问地址、入口来源限制与业务出口。</p>
                          </div>
                          {node.network && (
                            <Button
                              type="button"
                              size="sm"
                              variant={resetNetwork ? "secondary" : "ghost"}
                              onClick={() => setResetNetwork((v) => !v)}
                            >
                              {resetNetwork ? "取消恢复默认" : "恢复默认网络"}
                            </Button>
                          )}
                        </div>
                        {resetNetwork ? (
                          <p className="text-sm text-amber-700 dark:text-amber-300">
                            保存后将申请撤销此节点的自定义监听、来源限制与出口绑定，恢复服务器默认网络与继承访问地址。
                          </p>
                        ) : canBindNodeNetwork(node) ? (
                          <NodeNetworkPolicyFields
                            node={node}
                            policy={policy}
                            setPolicy={setPolicy}
                            host={advertiseHost}
                            setHost={setAdvertiseHost}
                            revision={egressRevision}
                            setRevision={setEgressRevision}
                            inventory={inventory.data}
                            profiles={profiles.data ?? []}
                          />
                        ) : (
                          <p className="text-xs text-muted-foreground">当前协议组合仅支持默认网络；您可点击右上角「恢复默认网络」清理历史绑定。</p>
                        )}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">
                        当前协议组合固定使用服务器默认监听与宿主机默认出口；名称、标签与接入端口可直接保存修改。
                      </p>
                    )}
                  </>
                )}
              </>
            )}
          </fieldset>
        </>
      )}
    </Dialog>
  );
}
