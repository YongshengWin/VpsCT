import { UnavailablePortWarning } from "@/components/unavailable-ports";
import type { UnavailablePort } from "@/lib/unavailable-ports";
import * as React from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Shuffle } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { NetworkView, Node } from "@/lib/types";
import {
  canBindNodeNetwork,
  egressSummary,
  networkOperationID,
  networkRequestUncertain,
  type EgressProfile,
  type EgressRevision,
  type NetworkOperation,
  type NetworkReadiness,
  type NodeNetworkPolicy,
} from "@/lib/network";
import { Badge, Button, Field, Input, Select, Spinner, Textarea } from "@/components/ui";
import { NetworkAddressSelect } from "@/components/network-address";
import { NetworkChecks, NetworkOperationReceipt } from "@/components/network-operations";
import { useToast } from "@/components/toast";
import { NetworkImpactPreview } from "@/components/network-impact";

export type BindingRequest = {
  operation_id: string;
  expected_revision: number;
  network: NodeNetworkPolicy | null;
  advertise_host?: string;
  expected_impact?: string;
  listen_port?: number;
};

export type PortChangeResult = {
  node: Node;
  old_port: number;
  new_port: number;
  marked_unavailable: boolean;
  operation: NetworkOperation;
};

export type CountryOption = { code: string; name?: string };

export function CountryMultiSelect({
  options,
  value,
  onChange,
  loading,
  error,
}: {
  options: CountryOption[];
  value: string[];
  onChange: (value: string[]) => void;
  loading?: boolean;
  error?: string;
}) {
  const [open, setOpen] = React.useState(false);
  const [search, setSearch] = React.useState("");
  const root = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (!open) return;
    const close = (event: MouseEvent) => {
      if (!root.current?.contains(event.target as globalThis.Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, [open]);
  const merged: CountryOption[] = [...options, ...value.filter((code) => !options.some((option) => option.code === code)).map((code) => ({ code }))];
  const query = search.trim().toLocaleLowerCase();
  const filtered = merged.filter((option) => !query || `${option.code} ${option.name ?? ""}`.toLocaleLowerCase().includes(query));
  const toggle = (code: string) => onChange(value.includes(code) ? value.filter((item) => item !== code) : [...value, code]);
  return (
    <div ref={root} className="relative">
      <button
        type="button"
        className="flex min-h-10 w-full items-center gap-2 rounded-xl border border-transparent bg-muted px-3.5 py-2 text-left text-sm hover:bg-accent focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-primary/25"
        onClick={() => setOpen((v) => !v)}
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={loading}
      >
        <span className={value.length ? "min-w-0 flex-1 truncate" : "min-w-0 flex-1 truncate text-muted-foreground/70"}>
          {loading ? "正在读取当前地址库…" : value.length ? value.join(", ") : "选择国家 / 地区"}
        </span>
        <span className="text-muted-foreground" aria-hidden="true">⌄</span>
      </button>
      {open && (
        <div className="absolute z-50 mt-2 w-full overflow-hidden rounded-2xl border border-border/60 bg-card p-2 shadow-lift">
          <Input autoFocus aria-label="搜索国家或地区代码" placeholder="搜索代码，例如 CN、US…" value={search} onChange={(e) => setSearch(e.target.value)} />
          <div className="mt-2 max-h-56 overflow-y-auto" role="listbox" aria-multiselectable="true">
            {error ? (
              <p className="px-2 py-3 text-sm text-destructive">{error}</p>
            ) : filtered.length === 0 ? (
              <p className="px-2 py-3 text-sm text-muted-foreground">没有可选国家，请先在“设置 → IP 数据”配置并刷新地址库。</p>
            ) : (
              filtered.map((option) => (
                <label key={option.code} className="flex cursor-pointer items-center gap-2 rounded-lg px-2 py-2 text-sm hover:bg-accent">
                  <input type="checkbox" checked={value.includes(option.code)} onChange={() => toggle(option.code)} className="h-4 w-4 accent-primary" />
                  <span>
                    {option.code}
                    {option.name ? ` · ${option.name}` : ""}
                  </span>
                </label>
              ))
            )}
          </div>
          <div className="mt-2 flex items-center justify-between border-t border-border/60 px-1 pt-2 text-xs text-muted-foreground">
            <span>已选 {value.length} 个</span>
            <button type="button" className="text-primary hover:underline disabled:opacity-40" disabled={!value.length} onClick={() => onChange([])}>
              清空
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

export function defaultNodeNetworkPolicy(node: Node): NodeNetworkPolicy {
  return node.network ?? { listen_mode: "all", advertise_mode: "inherit", on_unavailable: "block" };
}

export function resetNodeNetworkPolicy(node: Node): NodeNetworkPolicy | null {
  return node.network?.ingress_family === "ipv6"
    ? {
        ingress_family: "ipv6",
        listen_mode: "public_ipv6",
        listen_interface_id: node.network.listen_interface_id,
        advertise_mode: "inherit_ipv6",
        on_unavailable: "block",
      }
    : null;
}

export function isDefaultNetworkPolicy(policy: NodeNetworkPolicy, node: Node): boolean {
  if (policy.ingress_family === "ipv6") return false;
  if (policy.listen_mode !== "all" || policy.listen_address || policy.listen_interface_id) return false;
  if (policy.advertise_mode !== "inherit") return false;
  if (policy.egress_profile_id) return false;
  if (policy.ingress && (policy.ingress.mode === "relay_only" || policy.ingress.mode === "deny_countries")) return false;
  return !node.network;
}

export function NodeNetworkPolicyFields({
  node,
  policy,
  setPolicy,
  host,
  setHost,
  revision,
  setRevision,
  inventory,
  profiles,
  egressOnly = false,
}: {
  node: Node;
  policy: NodeNetworkPolicy;
  setPolicy: (next: NodeNetworkPolicy) => void;
  host: string;
  setHost: (value: string) => void;
  revision: string;
  setRevision: (value: string) => void;
  inventory?: NetworkView;
  profiles: EgressProfile[];
  egressOnly?: boolean;
}) {
  const ingressMode = policy.ingress?.mode ?? "none";
  const ipv6 = policy.ingress_family === "ipv6";
  const selected = profiles.find((p) => p.id === policy.egress_profile_id);
  const countryCatalog = useQuery({
    queryKey: ["geoip-countries"],
    queryFn: () => get<{ countries: CountryOption[] }>("/api/v1/geoip/countries"),
    enabled: !egressOnly && ingressMode === "deny_countries",
    staleTime: 5 * 60 * 1000,
  });
  const historical = useQuery({
    queryKey: ["egress-revision", policy.egress_profile_id, Number(revision)],
    enabled: !!policy.egress_profile_id && Number.isSafeInteger(Number(revision)) && Number(revision) > 0,
    queryFn: () => get<EgressRevision>(`/api/v1/egress-profiles/${policy.egress_profile_id}/revisions/${Number(revision)}`),
  });

  return (
    <div className="space-y-4">
      {!egressOnly && (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            {node.core === "singbox" && (
              <Field label="接入方式">
                <Select
                  aria-label="接入方式"
                  value={ipv6 ? "ipv6" : "default"}
                  onChange={(e) => {
                    const only = e.target.value === "ipv6";
                    setPolicy({
                      ...policy,
                      ingress_family: only ? "ipv6" : "default",
                      listen_mode: only ? "public_ipv6" : "all",
                      listen_address: undefined,
                      listen_interface_id: undefined,
                      advertise_mode: only ? "inherit_ipv6" : "inherit",
                    });
                  }}
                >
                  <option value="default">普通接入</option>
                  <option value="ipv6">仅 IPv6 接入</option>
                </Select>
              </Field>
            )}
            <Field label="节点监听">
              <Select
                aria-label="节点监听"
                value={policy.listen_mode}
                onChange={(e) =>
                  setPolicy({
                    ...policy,
                    listen_mode: e.target.value as NodeNetworkPolicy["listen_mode"],
                    listen_address: undefined,
                    listen_interface_id: undefined,
                  })
                }
              >
                {ipv6 ? <option value="public_ipv6">跟随本机公网 IPv6</option> : <option value="all">全部本机地址</option>}
                <option value="address">{ipv6 ? "指定本机 IPv6" : "指定本机 IP"}</option>
              </Select>
            </Field>
          </div>
          {policy.listen_mode === "address" && (
            <Field label="监听 IP" hint="请选择 agent 上报的可用地址。">
              <NetworkAddressSelect
                label="监听 IP"
                optional={false}
                family={ipv6 ? "ipv6" : undefined}
                inventory={inventory}
                value={policy.listen_address ? { interface_id: policy.listen_interface_id!, address: policy.listen_address } : undefined}
                onChange={(v) => setPolicy({ ...policy, listen_address: v?.address, listen_interface_id: v?.interface_id })}
              />
            </Field>
          )}
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="客户端访问地址">
              <Select
                aria-label="客户端访问地址模式"
                value={policy.advertise_mode}
                onChange={(e) => setPolicy({ ...policy, advertise_mode: e.target.value as NodeNetworkPolicy["advertise_mode"] })}
              >
                <option value={ipv6 ? "inherit_ipv6" : "inherit"}>{ipv6 ? "继承服务器 IPv6 地址 / DDNS" : "继承服务器访问地址"}</option>
                <option value="override">此节点独立设置</option>
              </Select>
            </Field>
            <Field label="入口来源限制">
              <Select
                aria-label="入口来源限制"
                value={ingressMode}
                onChange={(e) => {
                  const value = e.target.value;
                  setPolicy({
                    ...policy,
                    ingress:
                      value === "none"
                        ? undefined
                        : value === "relay_only"
                          ? { mode: "relay_only", source_cidrs: [] }
                          : { mode: "deny_countries", countries: [] },
                  });
                }}
              >
                <option value="none">允许所有来源</option>
                <option value="relay_only">仅允许指定中转来源</option>
                <option value="deny_countries">拒绝指定国家 / 地区</option>
              </Select>
            </Field>
          </div>
          {policy.advertise_mode === "override" && (
            <Field label="独立访问 IP / 域名" hint="填写客户端可达的入口，不能包含协议、端口或路径；不会把出口地址写入订阅。">
              <Input aria-label="独立访问 IP 或域名" value={host} maxLength={253} onChange={(e) => setHost(e.target.value)} />
            </Field>
          )}
          {ingressMode === "relay_only" && (
            <Field label="允许的中转出口 CIDR" hint="每行一个 IPv4/IPv6 网段；填写落地 VPS 实际看到的中转出口地址。">
              <Textarea
                rows={3}
                className="mono"
                value={(policy.ingress?.source_cidrs ?? []).join("\n")}
                onChange={(e) => setPolicy({ ...policy, ingress: { mode: "relay_only", source_cidrs: e.target.value.split(/[\s,]+/).filter(Boolean) } })}
                placeholder={"203.0.113.10/32\n2001:db8::/64"}
              />
            </Field>
          )}
          {ingressMode === "deny_countries" && (
            <>
              <Field
                label="拒绝的国家 / 地区"
                hint={
                  countryCatalog.isError
                    ? "当前地址库不可用，请先到设置 → IP 数据配置并刷新。"
                    : "从当前地址库选择；保存时控制端会固定数据源版本并物化 IPv4/IPv6 地址集合。"
                }
              >
                <CountryMultiSelect
                  options={countryCatalog.data?.countries ?? []}
                  value={policy.ingress?.countries ?? []}
                  onChange={(countries) => setPolicy({ ...policy, ingress: { mode: "deny_countries", countries, source_cidrs: policy.ingress?.source_cidrs } })}
                  loading={countryCatalog.isPending}
                  error={countryCatalog.isError ? "无法读取当前地址库" : undefined}
                />
              </Field>
              <Field label="中转出口例外 CIDR（可选）" hint="这些实际来源跳过 GeoIP 国家拒绝，不绕过节点认证和其他网络保护。">
                <Textarea
                  rows={2}
                  className="mono"
                  value={(policy.ingress?.source_cidrs ?? []).join("\n")}
                  onChange={(e) =>
                    setPolicy({
                      ...policy,
                      ingress: { mode: "deny_countries", countries: policy.ingress?.countries ?? [], source_cidrs: e.target.value.split(/[\s,]+/).filter(Boolean) },
                    })
                  }
                  placeholder="203.0.113.10/32"
                />
              </Field>
            </>
          )}
        </>
      )}

      <Field label="业务出口">
        <Select
          aria-label="节点业务出口"
          value={policy.egress_profile_id ?? ""}
          onChange={(e) => {
            const p = profiles.find((p) => p.id === Number(e.target.value));
            setPolicy({ ...policy, egress_profile_id: p?.id, egress_revision: p?.current_revision });
            setRevision(String(p?.current_revision ?? ""));
          }}
        >
          <option value="">使用宿主机默认出口</option>
          {policy.egress_profile_id && !selected && <option value={policy.egress_profile_id}>原出口 #{policy.egress_profile_id}（无法读取）</option>}
          {profiles.map((p) => (
            <option
              key={p.id}
              value={p.id}
              disabled={
                node.core !== "singbox" ||
                !p.enabled ||
                (p.kind !== "direct" && !["ss", "vless", "trojan", "anytls", "hysteria2", "tuic", "socks5"].includes(node.protocol)) ||
                Boolean(p.managed_stage)
              }
            >
              {p.name}
              {p.enabled ? "" : "（已停用）"}
            </option>
          ))}
        </Select>
      </Field>
      {policy.egress_profile_id ? (
        <div className="space-y-2">
          <Field label="固定出口版本" hint="新模板版本不会自动替换旧绑定。这里明确选择需要应用的版本。">
            <Input aria-label="固定出口版本" type="number" min={1} max={selected?.current_revision ?? 4096} value={revision} onChange={(e) => setRevision(e.target.value)} />
          </Field>
          {selected && (
            <p className="text-xs text-muted-foreground">
              最新版本 {selected.current_revision}
              {!selected.enabled && " · 此出口已停用，需到服务器出口页恢复"}
            </p>
          )}
          {historical.isFetching ? (
            <Spinner />
          ) : historical.isError ? (
            <p className="text-sm text-destructive">所选版本读取失败：{historical.error.message}</p>
          ) : (
            historical.data && <p className="text-xs text-muted-foreground">{egressSummary(historical.data.config, inventory)}</p>
          )}
        </div>
      ) : null}
      {(selected?.kind === "socks5" || selected?.kind === "ssh") && (
        <p className="text-xs text-muted-foreground">
          私网中转的本机授权须对应节点 #{node.id}、出口 #{selected.id}。上游连接与上游 DNS 分别授权；保存出口模板不会授予本机权限。
        </p>
      )}
    </div>
  );
}

export function validateNodeNetworkFields(policy: NodeNetworkPolicy, host: string, revision: string, profiles: EgressProfile[]): boolean {
  const ingressMode = policy.ingress?.mode ?? "none";
  const selected = profiles.find((p) => p.id === policy.egress_profile_id);
  return (
    (policy.listen_mode !== "address" || !!policy.listen_address) &&
    (policy.advertise_mode !== "override" || !!host.trim()) &&
    (ingressMode === "none" || (ingressMode === "relay_only" ? !!policy.ingress?.source_cidrs?.length : !!policy.ingress?.countries?.length)) &&
    (!policy.egress_profile_id || (Number.isSafeInteger(Number(revision)) && Number(revision) >= 1 && !!selected && Number(revision) <= selected.current_revision))
  );
}

/**
 * 节点详情中的紧凑状态与快捷换端口组件（取代原本割裂的「访问控制」双卡片）
 */
export function NodeNetworkSummary({
  nodeID,
  serverID,
  onNavigate,
  externalReceipt,
  extra,
}: {
  nodeID: number;
  serverID: number;
  onNavigate: () => void;
  externalReceipt?: string;
  /** One more control in the header row, before the links. */
  extra?: React.ReactNode;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const [quickOpen, setQuickOpen] = React.useState(false);
  const [portInput, setPortInput] = React.useState("");
  const [markUnavailable, setMarkUnavailable] = React.useState(true);
  const [opId, setOpId] = React.useState(() => networkOperationID());
  const [receipt, setReceipt] = React.useState("");
  const markCheckboxId = React.useId();

  const q = useQuery({ queryKey: ["nodes", nodeID, "detail"], queryFn: () => get<Node>(`/api/v1/nodes/${nodeID}`), refetchInterval: 10000 });
  const profiles = useQuery({ queryKey: ["egress-profiles", serverID], queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${serverID}/egress-profiles`), refetchInterval: 15000 });
  const unavailable = useQuery({
    queryKey: ["unavailable-ports", serverID],
    queryFn: () => get<UnavailablePort[]>(`/api/v1/servers/${serverID}/unavailable-ports`),
    refetchInterval: 15000,
  });

  const refreshGeo = useMutation({
    mutationFn: () => post<{ updated_nodes: number; version?: string }>("/api/v1/geoip/refresh", {}),
    onSuccess: (v) => {
      toast.success(`GeoIP 策略已刷新${v.version ? `（${v.version}）` : ""}`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });

  const pickCandidate = useMutation({
    mutationFn: () => get<{ port: number; transport: string }>(`/api/v1/nodes/${nodeID}/port-candidate`),
    onSuccess: (res) => {
      setPortInput(String(res.port));
      setOpId(networkOperationID());
    },
    onError: (e) => toast.fromError(e, "暂时无法自动分配可用端口，可手动填写"),
  });

  const changePort = useMutation({
    mutationFn: (n: Node) =>
      post<PortChangeResult>(`/api/v1/nodes/${nodeID}/port`, {
        operation_id: opId,
        expected_revision: n.network_revision ?? 0,
        port: portInput.trim() ? Number(portInput) : 0,
        mark_old_unavailable: markUnavailable,
      }),
    onSuccess: (res) => {
      setQuickOpen(false);
      setReceipt(res.operation.id);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
      void qc.invalidateQueries({ queryKey: ["unavailable-ports", serverID] });
      void qc.invalidateQueries({ queryKey: ["network-operations", serverID] });
      toast.success(
        `端口已更换为 ${res.new_port}${res.marked_unavailable ? `（原端口 ${res.old_port} 已加入黑名单）` : ""}，等待服务器应用`,
      );
    },
    onError: (e) => {
      if (!networkRequestUncertain(e)) setOpId(networkOperationID());
      toast.fromError(e, "更换端口失败");
    },
  });

  if (q.isPending) return <Spinner />;
  if (q.isError) return <p className="mb-4 text-sm text-destructive">节点状态加载失败：{q.error.message}</p>;

  const n = q.data;
  const currentPort = n.listen_port || n.port;
  const p = profiles.data?.find((item) => item.id === n.network?.egress_profile_id);
  const currentBlockedRecord = unavailable.data?.find((item) => item.port === currentPort);
  const candidatePortNum = Number(portInput);
  const candidateWarning = portInput.trim() && candidatePortNum !== currentPort ? unavailable.data?.find((item) => item.port === candidatePortNum) : undefined;
  const ingress = n.network?.ingress;
  const ingressText =
    ingress?.mode === "relay_only"
      ? `仅允许 ${(ingress.source_cidrs ?? []).length} 个中转网段`
      : ingress?.mode === "deny_countries"
        ? `拒绝 ${(ingress.countries ?? []).join(", ") || "指定地区"}`
        : "允许所有来源";
  const listenText = n.network?.listen_address || (n.network?.listen_mode === "public_ipv6" ? "跟随本机公网 IPv6" : "全部本机地址");
  const egressText = n.network?.egress_profile_id ? `${p?.name ?? `出口 #${n.network.egress_profile_id}`} · 版本 ${n.network.egress_revision}` : "宿主机默认出口";
  const portValid =
    portInput.trim() === "" ||
    (/^\d+$/.test(portInput.trim()) &&
      candidatePortNum >= (n.protocol === "mieru" ? 1025 : 1) &&
      candidatePortNum <= 65535 &&
      candidatePortNum !== currentPort);

  const openQuickPort = () => {
    setMarkUnavailable(true);
    setOpId(networkOperationID());
    setPortInput("");
    setQuickOpen(true);
    pickCandidate.mutate();
  };

  const activeReceipt = receipt || externalReceipt || "";

  return (
    <section className="mb-4 space-y-3 rounded-xl border bg-muted/20 p-4" aria-label="节点端口与网络状态">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2.5">
          <span className="text-xs font-medium text-muted-foreground">接入端口</span>
          <span className="mono text-lg font-bold tabular-nums">{currentPort}</span>
          {currentBlockedRecord && <Badge variant="warning">当前端口在不可用黑名单</Badge>}
          {!n.revoked && !quickOpen && (
            <Button size="sm" variant="outline" onClick={openQuickPort}>
              <Shuffle className="h-3.5 w-3.5" aria-hidden="true" /> 快捷换端口
            </Button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-3 text-xs">
          {extra}
          {n.network?.ingress?.mode === "deny_countries" && (
            <Button size="sm" variant="ghost" loading={refreshGeo.isPending} onClick={() => refreshGeo.mutate()}>
              刷新 GeoIP
            </Button>
          )}
        </div>
      </div>

      {currentBlockedRecord && !quickOpen && <UnavailablePortWarning record={currentBlockedRecord} />}

      {quickOpen && (
        <div className="space-y-3 rounded-xl border bg-card p-3.5">
          <Field label="新监听端口" hint="留空或点击右侧按钮自动挑选一个避开黑名单的可用端口；换端口保留凭据与流量记录。">
            <div className="flex flex-wrap items-center gap-2">
              <Input
                aria-label="新监听端口"
                className="min-w-44 flex-1"
                type="number"
                min={n.protocol === "mieru" ? 1025 : 1}
                max={65535}
                placeholder="留空自动随机可用端口"
                value={portInput}
                onChange={(e) => {
                  setPortInput(e.target.value);
                  setOpId(networkOperationID());
                }}
              />
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-10 shrink-0"
                loading={pickCandidate.isPending}
                disabled={changePort.isPending}
                onClick={() => pickCandidate.mutate()}
              >
                <Shuffle className="h-3.5 w-3.5" aria-hidden="true" /> 随机换一个
              </Button>
            </div>
          </Field>

          <UnavailablePortWarning record={candidateWarning} />

          <label htmlFor={markCheckboxId} className="flex cursor-pointer items-center gap-2 text-sm">
            <input
              id={markCheckboxId}
              type="checkbox"
              className="h-4 w-4 accent-primary"
              checked={markUnavailable}
              onChange={(e) => {
                setMarkUnavailable(e.target.checked);
                setOpId(networkOperationID());
              }}
            />
            <span>将原端口 {currentPort} 记入不可用黑名单（今后部署和随机换端口自动跳过）</span>
          </label>

          {!portValid && portInput.trim() !== "" && (
            <p className="text-xs text-destructive">
              请输入不同于当前端口的有效端口号（{n.protocol === "mieru" ? "1025–65535" : "1–65535"}）。
            </p>
          )}

          <div className="flex justify-end gap-2">
            <Button size="sm" variant="outline" disabled={changePort.isPending} onClick={() => setQuickOpen(false)}>
              取消
            </Button>
            <Button size="sm" disabled={!portValid} loading={changePort.isPending} onClick={() => changePort.mutate(n)}>
              {changePort.isError && networkRequestUncertain(changePort.error) ? "重试同一请求" : "确认换端口"}
            </Button>
          </div>
        </div>
      )}

      <div className="grid gap-2 border-t border-border/60 pt-2.5 text-xs text-muted-foreground sm:grid-cols-3">
        <div>
          <span className="font-medium text-foreground">监听：</span>
          {listenText}
        </div>
        <div>
          <span className="font-medium text-foreground">入口来源：</span>
          {ingressText}
        </div>
        <div>
          <span className="font-medium text-foreground">业务出口：</span>
          {egressText}
          {" · "}
          <Link className="text-primary hover:underline" title="新建或修改这台服务器的出口配置；节点使用哪个出口在「编辑」里选" to={`/servers/${serverID}?tab=egress`} onClick={onNavigate}>
            管理出口
          </Link>
        </div>
      </div>

      {n.network?.ingress?.mode === "deny_countries" && (
        <p className="text-xs text-muted-foreground">
          <a className="underline" href="https://db-ip.com" target="_blank" rel="noreferrer">
            IP Geolocation by DB-IP
          </a>{" "}
          · 国家地址数据仅用于入口策略；如需调整监听、来源限制或出口，请点击下方「编辑」。
        </p>
      )}

      {activeReceipt && <NetworkOperationReceipt id={activeReceipt} />}
    </section>
  );
}

/**
 * 供服务器「节点出口」页（embedded=true）使用的出口绑定面板
 */
function EmbeddedEgressEditor({
  node,
  currentRevision,
  inventory,
  profiles,
  onClose,
  onSaved,
}: {
  node: Node;
  currentRevision: number;
  inventory?: NetworkView;
  profiles: EgressProfile[];
  onClose: () => void;
  onSaved: (op: NetworkOperation) => void;
}) {
  const [policy, setPolicy] = React.useState<NodeNetworkPolicy>(() => defaultNodeNetworkPolicy(node));
  const [host, setHost] = React.useState(node.server);
  const [revision, setRevision] = React.useState(String(node.network?.egress_revision ?? ""));
  const [review, setReview] = React.useState<{ request: BindingRequest; result: NetworkReadiness } | null>(null);
  const toast = useToast();
  const stale = currentRevision !== (node.network_revision ?? 0);
  const selected = profiles.find((p) => p.id === policy.egress_profile_id);

  const preview = useMutation({
    mutationFn: async () => {
      const candidate: BindingRequest = {
        operation_id: networkOperationID(),
        expected_revision: node.network_revision ?? 0,
        network: { ...policy, ...(policy.egress_profile_id ? { egress_revision: Number(revision) } : {}) },
        ...(policy.advertise_mode === "override" ? { advertise_host: host.trim() } : {}),
      };
      const result = await post<NetworkReadiness>(`/api/v1/nodes/${node.id}/network/preview`, {
        network: candidate.network,
        ...(candidate.advertise_host !== undefined ? { advertise_host: candidate.advertise_host } : {}),
      });
      if (!result.impact) throw new Error("控制端未返回影响范围，请更新控制端后重新预览");
      return { request: { ...candidate, network: result.network ?? candidate.network, expected_impact: result.impact.token }, result };
    },
    onSuccess: setReview,
    onError: (e) => toast.fromError(e, "无法预览出口变更"),
  });

  const save = useMutation({
    mutationFn: () => put<NetworkOperation>(`/api/v1/nodes/${node.id}/network`, review!.request),
    onSuccess: onSaved,
    onError: (e) => toast.fromError(e),
  });

  const fieldsValid = validateNodeNetworkFields(policy, host, revision, profiles);
  const busy = preview.isPending || save.isPending;

  return (
    <div className="space-y-4 rounded-xl border bg-muted/20 p-4">
      <div>
        <p className="font-medium">{!review ? "选择节点出口" : "核对出口变更"}</p>
        <p className="mt-1 text-sm text-muted-foreground">选择这台节点使用的业务出口。</p>
      </div>
      {stale && <p role="alert" className="text-sm text-destructive">节点网络版本已变化，请关闭后重新打开核对。</p>}
      {!review ? (
        <fieldset disabled={busy} className="space-y-4">
          <NodeNetworkPolicyFields
            node={node}
            policy={policy}
            setPolicy={setPolicy}
            host={host}
            setHost={setHost}
            revision={revision}
            setRevision={setRevision}
            inventory={inventory}
            profiles={profiles}
            egressOnly
          />
        </fieldset>
      ) : (
        <div className="space-y-3 text-sm">
          <NetworkChecks view={review.result} />
          {review.result.impact && <NetworkImpactPreview impact={review.result.impact} />}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
            <dt>节点</dt>
            <dd>{node.name} · #{node.id}</dd>
            <dt>出口</dt>
            <dd>{review.request.network?.egress_profile_id ? `${selected?.name ?? "原出口"} · 固定版本 ${review.request.network.egress_revision}` : "宿主机默认出口"}</dd>
          </dl>
        </div>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
        {review ? (
          <>
            <Button size="sm" variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); save.reset(); }}>返回编辑</Button>
            <Button size="sm" disabled={!review.result.ready || (stale && !networkRequestUncertain(save.error))} loading={save.isPending} onClick={() => save.mutate()}>
              {save.isError ? "重试同一请求" : "提交出口变更"}
            </Button>
          </>
        ) : (
          <Button size="sm" disabled={!fieldsValid || stale} loading={preview.isPending} onClick={() => preview.mutate()}>预览变更</Button>
        )}
      </div>
    </div>
  );
}

export function NodeNetwork({ nodeID, serverID, onNavigate, embedded = false }: { nodeID: number; serverID: number; onNavigate: () => void; embedded?: boolean }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [editing, setEditing] = React.useState<Node | null>(null);
  const [receipt, setReceipt] = React.useState("");

  const q = useQuery({ queryKey: ["nodes", nodeID, "detail"], queryFn: () => get<Node>(`/api/v1/nodes/${nodeID}`), refetchInterval: 10000, enabled: embedded });
  const inventory = useQuery({ queryKey: ["server-network", serverID], queryFn: () => get<NetworkView>(`/api/v1/servers/${serverID}/network`), refetchInterval: 10000, enabled: embedded });
  const profiles = useQuery({ queryKey: ["egress-profiles", serverID], queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${serverID}/egress-profiles`), refetchInterval: 10000, enabled: embedded });
  const capabilities = useQuery({
    queryKey: ["network-capabilities", serverID, q.data?.core],
    enabled: embedded && q.isSuccess,
    queryFn: () => get<NetworkReadiness>(`/api/v1/servers/${serverID}/network/capabilities?core=${q.data!.core}`),
    refetchInterval: 10000,
  });

  if (!embedded) {
    return <NodeNetworkSummary nodeID={nodeID} serverID={serverID} onNavigate={onNavigate} />;
  }
  if (q.isPending) return <Spinner />;
  if (q.isError) return <p className="mt-4 text-sm text-destructive">节点网络加载失败：{q.error.message}</p>;

  const n = q.data;
  const p = profiles.data?.find((p) => p.id === n.network?.egress_profile_id);
  const qualified = canBindNodeNetwork(n);
  const disabled = Boolean(p?.managed_stage && p.managed_stage !== "retired") || n.revoked || (!qualified && !n.network) || !profiles.isSuccess || !capabilities.isSuccess;

  const saved = (op: NetworkOperation) => {
    setEditing(null);
    setReceipt(op.id);
    void qc.invalidateQueries({ queryKey: ["nodes"] });
    void qc.invalidateQueries({ queryKey: ["egress-profile"] });
    void qc.invalidateQueries({ queryKey: ["network-operations", serverID] });
    void qc.invalidateQueries({ queryKey: ["servers"] });
    toast.success("节点出口变更已提交，等待服务器应用");
  };

  return (
    <section className="mt-4 space-y-4 rounded-xl border bg-card p-4">
      <div>
        <h3 className="font-semibold">将出口应用到节点</h3>
        <p className="mt-1 text-sm text-muted-foreground">选择这台节点使用的业务出口，不会改变节点现有端口和入口限制。</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="rounded-lg border bg-muted/20 p-3">
          <p className="text-xs text-muted-foreground">接入端口</p>
          <p className="mt-1 text-lg font-semibold">{n.listen_port || n.port}</p>
          <p className="mt-1 text-xs text-muted-foreground">
            监听 {n.network?.listen_address || (n.network?.listen_mode === "public_ipv6" ? "跟随本机公网 IPv6" : "默认 / 全部本机地址")}
          </p>
        </div>
        <div className="rounded-lg border bg-muted/20 p-3">
          <p className="text-xs text-muted-foreground">当前出口</p>
          <p className="mt-1 text-lg font-semibold">{n.network?.egress_profile_id ? p?.name ?? `出口 #${n.network.egress_profile_id}` : "宿主机默认出口"}</p>
          <p className="mt-1 text-xs text-muted-foreground">{n.network?.egress_profile_id ? `固定版本 ${n.network.egress_revision}` : "未绑定独立出口"}</p>
        </div>
      </div>
      {!editing && capabilities.data && !capabilities.data.ready && <NetworkChecks view={capabilities.data} />}
      {(inventory.isError || profiles.isError || capabilities.isError) && (
        <p role="alert" className="text-sm text-destructive">网卡、出口或运行条件暂时无法读取，请刷新后再编辑。</p>
      )}
      {!editing && (
        <Button size="sm" variant="outline" disabled={disabled} onClick={() => setEditing(n)}>
          选择并应用出口
        </Button>
      )}
      {editing && (
        <EmbeddedEgressEditor
          node={editing}
          currentRevision={n.network_revision ?? 0}
          inventory={inventory.data}
          profiles={profiles.data ?? []}
          onClose={() => setEditing(null)}
          onSaved={saved}
        />
      )}
      {receipt && <NetworkOperationReceipt id={receipt} />}
    </section>
  );
}
