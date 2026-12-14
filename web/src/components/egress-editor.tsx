import { NodeEgressEditor } from "@/components/node-egress-editor";
import { WireGuardEgressEditor } from "@/components/wireguard-egress-editor";
import { SS2022EgressEditor } from "@/components/ss2022-egress-editor";
import * as React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Sparkles } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { NetworkView, Node } from "@/lib/types";
import { egressSummary, interfaceName, isUpstream, isSSH, networkOperationID, networkRequestUncertain, validSOCKS5Credentials, type DirectEgress, type EgressConfig, type EgressProfile, type EgressPreview, type EgressView, type NetworkOperation, type ProxyNodeEgress, type SOCKS5Credentials, type WireGuardEgress, type SS2022Egress } from "@/lib/network";
import { Button, Dialog, Field, Input, Select, Switch, Tabs, Textarea } from "@/components/ui";
import { NetworkAddressSelect } from "@/components/network-address";
import { NetworkImpactPreview } from "@/components/network-impact";
import { useToast } from "@/components/toast";

type EgressWrite = { operation_id: string; expected_revision: number; expected_impact?: string; name: string; kind: EgressProfile["kind"]; enabled: boolean; config: EgressConfig; credentials?: SOCKS5Credentials };
const newDirect = (): DirectEgress => ({ family: "dual", dns: { transport: "udp", address: "1.1.1.1", port: 53 } });
const newSocks5 = (): Exclude<EgressConfig, WireGuardEgress | SS2022Egress | ProxyNodeEgress> => ({
  server: "",
  server_port: 1080,
  authentication: "none",
  udp: false,
  family: "dual",
  dns: { transport: "tcp", address: "1.1.1.1", port: 53 },
  outer: newDirect(),
  connect_timeout_seconds: 10,
});
const newSSH = (): Exclude<EgressConfig, WireGuardEgress | SS2022Egress | ProxyNodeEgress> => ({
  server: "",
  server_port: 22,
  authentication: "password",
  host_keys: [],
  udp: false,
  family: "dual",
  dns: { transport: "tcp", address: "1.1.1.1", port: 53 },
  outer: newDirect(),
  connect_timeout_seconds: 10,
});
const validPort = (port: number) => Number.isInteger(port) && port >= 1 && port <= 65535;
const validDNS = (dns: DirectEgress["dns"]) => dns.address.trim() !== "" && validPort(dns.port);
const cleanDNS = (dns: DirectEgress["dns"]) => ({ ...dns, address: dns.address.trim() });

// 解析常见 SOCKS5 粘贴格式：
// 1. socks5://user:pass@host:port#备注 （含 socks://、socks5h://）
// 2. user:pass@host:port
// 3. host:port:user:pass （住宅代理商家最常用格式，兼容 [ipv6]:port:user:pass）
// 4. host:port
function parseSocks5QuickInput(raw: string): { name?: string; host: string; port: number; username: string; password: string } | null {
  const text = raw.trim();
  if (!text) return null;

  // 格式 1：标准 URI
  if (/^socks(5h?|4a?)?:\/\//i.test(text)) {
    try {
      const normalized = text.replace(/^socks(5h?|4a?)?:\/\//i, "http://");
      const u = new URL(normalized);
      const port = Number(u.port);
      const host = u.hostname.replace(/^\[|\]$/g, "");
      if (!host || !validPort(port)) return null;
      const hashName = u.hash ? decodeURIComponent(u.hash.slice(1)).trim() : "";
      return {
        name: hashName || undefined,
        host,
        port,
        username: u.username ? decodeURIComponent(u.username) : "",
        password: u.password ? decodeURIComponent(u.password) : "",
      };
    } catch {
      return null;
    }
  }

  // 格式 2：user:pass@host:port（可选 #备注）
  const [body, rawHash] = text.split("#");
  const hashName = rawHash?.trim() || undefined;
  if (body.includes("@")) {
    try {
      const u = new URL(`http://${body}`);
      const port = Number(u.port);
      const host = u.hostname.replace(/^\[|\]$/g, "");
      if (!host || !validPort(port)) return null;
      return {
        name: hashName,
        host,
        port,
        username: u.username ? decodeURIComponent(u.username) : "",
        password: u.password ? decodeURIComponent(u.password) : "",
      };
    } catch {
      return null;
    }
  }

  // 格式 3/4：[ipv6]:port[:user:pass] 或 host:port[:user:pass]
  if (body.startsWith("[")) {
    const m = body.match(/^\[([^\]]+)\]:(\d+)(?::([^:]*):(.*))?$/);
    if (!m) return null;
    const port = Number(m[2]);
    if (!validPort(port)) return null;
    return { name: hashName, host: m[1].trim(), port, username: m[3] ?? "", password: m[4] ?? "" };
  }
  const parts = body.split(":");
  if (parts.length === 2) {
    const port = Number(parts[1]);
    if (!parts[0].trim() || !validPort(port)) return null;
    return { name: hashName, host: parts[0].trim(), port, username: "", password: "" };
  }
  if (parts.length >= 4) {
    const port = Number(parts[1]);
    if (!parts[0].trim() || !validPort(port)) return null;
    return { name: hashName, host: parts[0].trim(), port, username: parts[2], password: parts.slice(3).join(":") };
  }
  return null;
}

export function FamilyField({ value, label, onChange }: { value: DirectEgress["family"]; label: string; onChange: (v: DirectEgress["family"]) => void }) {
  return <Field label={label}><Select aria-label={label} value={value} onChange={(e) => onChange(e.target.value as DirectEgress["family"])}><option value="dual">IPv4 与 IPv6</option><option value="ipv4">仅 IPv4</option><option value="ipv6">仅 IPv6</option></Select></Field>;
}

export function DNSFields({ value, onChange, prefix = "", tcpOnly = false }: { value: DirectEgress["dns"]; onChange: (v: DirectEgress["dns"]) => void; prefix?: string; tcpOnly?: boolean }) {
  return <div className="grid gap-3 sm:grid-cols-[1fr_2fr_1fr]">
    <Field label={`${prefix}DNS 传输`}><Select aria-label={`${prefix}DNS 传输`} value={value.transport} onChange={(e) => onChange({ ...value, transport: e.target.value as "udp" | "tcp" })}><option value="udp" disabled={tcpOnly}>UDP</option><option value="tcp">TCP</option></Select></Field>
    <Field label={`${prefix}DNS 服务器 IP`}><Input aria-label={`${prefix}DNS 服务器 IP`} value={value.address} placeholder="1.1.1.1" onChange={(e) => onChange({ ...value, address: e.target.value })} /></Field>
    <Field label={`${prefix}DNS 端口`}><Input aria-label={`${prefix}DNS 端口`} type="number" min={1} max={65535} value={value.port} onChange={(e) => onChange({ ...value, port: Number(e.target.value) })} /></Field>
  </div>;
}

export function PathFields({ value, onChange, inventory, outer = false }: { value: DirectEgress; onChange: (v: DirectEgress) => void; inventory?: NetworkView; outer?: boolean }) {
  const patch = (v: Partial<DirectEgress>) => onChange({ ...value, ...v });
  return <>
    <Field label={outer ? "连接上游的网卡" : "出口网卡"} hint="使用宿主机已有路由，不修改默认网关。仅绑定源 IP 时，实际出口仍由宿主机路由决定。"><Select aria-label={outer ? "连接上游的网卡" : "出口网卡"} value={value.interface_id ?? ""} onChange={(e) => patch({ interface_id: e.target.value || undefined, source_ipv4: undefined, source_ipv6: undefined })}>
      <option value="">按宿主机路由</option>
      {value.interface_id && !inventory?.interfaces.some((n) => n.interface.id === value.interface_id && n.present) && <option value={value.interface_id}>{interfaceName(inventory, value.interface_id)}</option>}
      {inventory?.interfaces.filter((n) => n.present && n.interface.kind !== "loopback").map((n) => <option key={n.interface.id} value={n.interface.id}>{n.interface.name}{n.interface.up && n.interface.carrier ? "" : "（链路不可用）"}</option>)}
    </Select></Field>
    <FamilyField label={outer ? "连接上游的地址族" : "业务地址族"} value={value.family} onChange={(family) => patch({ family, ...(family === "ipv4" ? { source_ipv6: undefined } : family === "ipv6" ? { source_ipv4: undefined } : {}) })} />
    {value.family !== "ipv6" && <Field label="IPv4 源地址"><NetworkAddressSelect label="IPv4 源地址" value={value.source_ipv4} onChange={(v) => patch({ source_ipv4: v })} inventory={inventory} interfaceID={value.interface_id} family="ipv4" /></Field>}
    {value.family !== "ipv4" && <Field label="IPv6 源地址"><NetworkAddressSelect label="IPv6 源地址" value={value.source_ipv6} onChange={(v) => patch({ source_ipv6: v })} inventory={inventory} interfaceID={value.interface_id} family="ipv6" /></Field>}
  </>;
}

export type EgressKindTab = "node" | "socks5" | "direct" | "wireguard" | "ss2022" | "ssh";
export function EgressKindTabs({ value, onChange }: { value: EgressKindTab; onChange: (next: EgressKindTab) => void }) {
  return (
    <Tabs
      variant="pill"
      value={value}
      onChange={(v) => onChange(v as EgressKindTab)}
      items={[
        { value: "node", label: "面板节点" },
        { value: "socks5", label: "SOCKS5" },
        { value: "direct", label: "指定网卡" },
        { value: "wireguard", label: "WireGuard" },
        { value: "ss2022", label: "SS-2022" },
        { value: "ssh", label: "SSH" },
      ]}
    />
  );
}

export type EgressEditorProps = { serverID: number; initial: EgressView | null; currentRevision?: number; inventory?: NetworkView; defaultKind?: EgressKindTab; onClose: () => void; onSaved: (op: NetworkOperation) => void };
export function EgressEditor(props: EgressEditorProps) {
  const [kind, setKind] = React.useState<EgressKindTab>(() => {
    const k = props.initial?.profile.kind;
    if (k === "node" || k === "wireguard" || k === "ss2022" || k === "direct" || k === "ssh" || k === "socks5") return k;
    return props.defaultKind ?? "node";
  });
  if (kind === "node") return <NodeEgressEditor {...props} onSwitchKind={setKind} />;
  if (kind === "wireguard") return <WireGuardEgressEditor {...props} onSwitchKind={setKind} />;
  if (kind === "ss2022") return <SS2022EgressEditor {...props} onSwitchKind={setKind} />;
  return <ProxyEgressEditor {...props} activeKind={kind} onSwitchKind={setKind} />;
}

function ProxyEgressEditor({ serverID, initial, currentRevision, inventory, onClose, onSaved, activeKind, onSwitchKind }: EgressEditorProps & { activeKind: "socks5" | "direct" | "ssh"; onSwitchKind: (k: EgressKindTab) => void }) {
  const [name, setName] = React.useState(initial?.profile.name ?? "");
  const [enabled, setEnabled] = React.useState(initial?.profile.enabled ?? true);
  // 新建时默认按 activeKind 初始化
  const [config, setConfig] = React.useState<Exclude<EgressConfig, WireGuardEgress | SS2022Egress | ProxyNodeEgress>>(() => {
    if (initial) return initial.revision.config as Exclude<EgressConfig, WireGuardEgress | SS2022Egress | ProxyNodeEgress>;
    return activeKind === "direct" ? newDirect() : activeKind === "ssh" ? newSSH() : newSocks5();
  });
  const canRetain = !!initial?.revision.has_credentials;
  const [credentialMode, setCredentialMode] = React.useState(canRetain ? "retain" : "replace");
  const [credentials, setCredentials] = React.useState<SOCKS5Credentials>({ username: "", password: "" });
  const [quickLink, setQuickLink] = React.useState("");
  const [review, setReview] = React.useState<{ request: EgressWrite; result: EgressPreview } | null>(null);

  const socksNodesQuery = useQuery({
    queryKey: ["egress-import-socks5-nodes"],
    enabled: !initial,
    queryFn: () => get<Node[]>("/api/v1/nodes"),
  });
  const socks5Nodes = React.useMemo(
    () => (socksNodesQuery.data ?? []).filter((n) => n.protocol === "socks5" && !n.revoked && n.server && n.port > 0 && n.server_id !== serverID),
    [socksNodesQuery.data, serverID],
  );
  const socks = isUpstream(config);
  const ssh = isSSH(config);
  const transportName = ssh ? "SSH" : "SOCKS5";
  const currentKind: "socks5" | "direct" | "ssh" = ssh ? "ssh" : socks ? "socks5" : "direct";
  const toast = useToast();

  // SOCKS5 新建或替换凭据时：用户名与密码全空自动视作无认证，省去手动切「上游认证」下拉框。
  const resolvedAuth = socks && !ssh
    ? (credentialMode === "retain" && canRetain
      ? config.authentication
      : (credentials.username !== "" || credentials.password !== "" ? "password" : "none"))
    : socks ? config.authentication : "none";

  const applyQuickText = (raw: string) => {
    const parsed = parseSocks5QuickInput(raw);
    if (!parsed) {
      toast.error("未能识别代理格式，请粘贴 socks5://user:pass@IP:端口 或 IP:端口:用户名:密码");
      return;
    }
    const hasAuth = parsed.username !== "" || parsed.password !== "";
    if (!name.trim() || parsed.name) {
      setName((parsed.name || `SOCKS5 · ${parsed.host}`).slice(0, 128));
    }
    setConfig((prev) => {
      const base = isUpstream(prev) && !isSSH(prev) ? prev : newSocks5();
      return { ...base, server: parsed.host, server_port: parsed.port, authentication: hasAuth ? "password" : "none" };
    });
    setCredentials({ username: parsed.username, password: parsed.password });
    setCredentialMode("replace");
    setQuickLink("");
    toast.success(`已解析 ${parsed.host}:${parsed.port}${hasAuth ? "（含账密）" : "（无认证）"}`);
  };

  const switchKind = (nextKind: EgressKindTab) => {
    onSwitchKind(nextKind);
    if (nextKind === "node" || nextKind === "wireguard" || nextKind === "ss2022") return;
    setConfig(nextKind === "direct" ? newDirect() : nextKind === "ssh" ? newSSH() : newSocks5());
    setCredentials({ username: "", password: "" });
    setCredentialMode("replace");
  };

  const preview = useMutation({ gcTime: 0, mutationFn: async () => {
    const cleaned: EgressConfig = isUpstream(config)
      ? { ...config, authentication: resolvedAuth as typeof config.authentication, server: config.server.trim(), dns: cleanDNS(config.dns), outer: { ...config.outer, dns: cleanDNS(config.outer.dns) } }
      : { ...config, dns: cleanDNS(config.dns) };
    const body = {
      expected_revision: initial?.profile.current_revision ?? 0,
      name: name.trim(),
      kind: (ssh ? "ssh" : socks ? "socks5" : "direct") as EgressProfile["kind"],
      enabled,
      config: cleaned,
      ...(socks && resolvedAuth !== "none" && credentialMode === "replace" ? { credentials: { ...credentials } } : {}),
    };
    const result = await post<EgressPreview>(initial ? `/api/v1/egress-profiles/${initial.profile.id}/preview` : `/api/v1/servers/${serverID}/egress-profiles/preview`, { ...body, action: initial ? "update" : "create" });
    return { request: { ...body, operation_id: networkOperationID(), expected_impact: result.impact.token }, result };
  }, onSuccess: setReview, onError: (e) => toast.fromError(e, "无法预览出口变更") });

  const save = useMutation({ gcTime: 0, mutationFn: () => initial ? put<NetworkOperation>(`/api/v1/egress-profiles/${initial.profile.id}`, review!.request) : post<NetworkOperation>(`/api/v1/servers/${serverID}/egress-profiles`, review!.request), onSuccess: onSaved, onError: (e) => toast.fromError(e) });
  const changedWhileEditing = !!initial && currentRevision !== undefined && initial.profile.current_revision !== currentRevision;
  const changesRuntime = review?.result.impact.runtime_change ?? false;
  const ready = name.trim() !== "" && validDNS(config.dns) && (
    !socks || (
      config.server.trim() !== ""
      && validPort(config.server_port)
      && validDNS(config.outer.dns)
      && Number.isInteger(config.connect_timeout_seconds)
      && config.connect_timeout_seconds >= 1
      && config.connect_timeout_seconds <= 60
      && (
        resolvedAuth === "none"
        || (credentialMode === "retain" && canRetain)
        || (ssh
          ? credentials.username.trim() !== "" && (config.authentication === "private_key" ? !!credentials.private_key?.trim() : credentials.password !== "")
          : validSOCKS5Credentials(credentials))
      )
    )
  );
  const validHostKeys = !ssh || (config.host_keys.length > 0 && config.host_keys.every((v) => v.trim() !== ""));
  const busy = preview.isPending || save.isPending;

  return <Dialog open title={initial ? `编辑出口 · ${initial.profile.name}` : "添加外部出口"} size="md" onClose={() => { if (!busy) onClose(); }} footer={<>
    <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
    {review ? <><Button variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); preview.reset(); save.reset(); }}>返回编辑</Button><Button loading={save.isPending} disabled={!review.result.ready || (changedWhileEditing && !networkRequestUncertain(save.error))} onClick={() => save.mutate()}>{save.isError ? "重试同一请求" : changesRuntime ? "提交出口变更" : "保存出口"}</Button></> : <Button loading={preview.isPending} disabled={!ready || !validHostKeys || changedWhileEditing} onClick={() => preview.mutate()}>预览并保存</Button>}
  </>}>
    {changedWhileEditing && <p role="alert" className="mb-3 text-sm text-destructive">出口版本已变化。{networkRequestUncertain(save.error) ? "上次请求结果尚未确认，请重试同一请求核对结果。" : "请关闭并重新打开，核对最新版本后再编辑。"}</p>}
    {review ? <div className="space-y-4 text-sm">
      {!review.result.ready && <div role="alert" className="text-destructive"><p>当前变更尚不能提交</p><ul className="list-disc pl-5">{review.result.issues.map((issue, i) => <li key={i}>{issue}</li>)}</ul></div>}
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
        <dt>名称</dt><dd>{review.request.name}</dd>
        <dt>出口</dt><dd className="break-all">{egressSummary(review.request.config, inventory)}</dd>
        <dt>源地址</dt><dd className="break-all">{(socks ? config.outer : config).source_ipv4?.address || "IPv4 自动"} / {(socks ? config.outer : config).source_ipv6?.address || "IPv6 自动"}</dd>
        {socks && <>
          <dt>上游认证</dt><dd>{resolvedAuth === "none" ? "无认证" : credentialMode === "retain" ? "保留当前版本凭据" : "使用本次填写的新凭据"}</dd>
        </>}
        <dt>目标状态</dt><dd>{enabled ? "启用" : "停用"}</dd>
      </dl>
      <p className="text-muted-foreground">{initial ? `将保存为版本 ${initial.profile.current_revision + 1}。现有 ${review.result.impact.reference_count} 个引用保持原版本，需在节点中改选才迁移。` : "保存为本机出口模板，稍后在节点「接落地」中选用即生效。"}</p>
      <NetworkImpactPreview impact={review.result.impact} />
      {changesRuntime && <div className="rounded-lg border border-amber-500/40 bg-amber-500/5 p-3"><p>{enabled ? "将恢复引用节点原固定出口版本。" : "将阻断引用该出口的节点业务。"}</p></div>}
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}。{networkRequestUncertain(save.error) ? "请求结果尚未确认；请重试同一请求核对结果。" : "请返回编辑并重新预览。"}</p>}
    </div> : <fieldset disabled={busy} className="space-y-4">
      {/* 出口类型快速切换（新建时 5 类平级无缝切换，常用 SOCKS5 排第一） */}
      {!initial ? (
        <EgressKindTabs value={currentKind} onChange={switchKind} />
      ) : (
        <Field label="出口类型" hint="类型不能在原出口上更换；请另建出口后重新绑定节点。">
          <Select aria-label="出口类型" value={currentKind} disabled>
            <option value="socks5">SOCKS5 代理</option>
            <option value="direct">本机指定网卡</option>
            <option value="ssh">SSH 中转（TCP）</option>
          </Select>
        </Field>
      )}

      {/* 对齐节点导入：SOCKS5 新建时支持一键粘贴链接 / 四段式或从已有节点填入 */}
      {!initial && socks && !ssh && (
        <div className="space-y-2.5 rounded-xl border bg-muted/25 p-3">
          <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
            <Sparkles className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
            快捷导入（对齐节点导入，支持直接粘贴链接或商家四段式）
          </div>
          <div className="flex gap-2">
            <Input
              aria-label="粘贴 SOCKS5 链接或四段式"
              placeholder="粘贴 socks5://user:pass@IP:端口#备注 或 IP:端口:用户名:密码"
              value={quickLink}
              onChange={(e) => setQuickLink(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && quickLink.trim()) {
                  e.preventDefault();
                  applyQuickText(quickLink);
                }
              }}
            />
            <Button type="button" size="sm" variant="outline" className="shrink-0" disabled={!quickLink.trim()} onClick={() => applyQuickText(quickLink)}>
              解析填入
            </Button>
          </div>
          {socks5Nodes.length > 0 && (
            <Select
              aria-label="从面板已有 SOCKS5 节点快速填入"
              value=""
              onChange={(e) => {
                const n = socks5Nodes.find((item) => item.id === Number(e.target.value));
                if (!n) return;
                const user = typeof n.params?.username === "string" ? n.params.username : "";
                const pass = typeof n.params?.password === "string" ? n.params.password : "";
                const hasAuth = user !== "" || pass !== "";
                setName(n.name.slice(0, 128));
                setConfig({
                  ...newSocks5(),
                  server: n.server,
                  server_port: n.port,
                  authentication: hasAuth ? "password" : "none",
                  udp: n.params?.udp === true,
                  dns: { transport: n.params?.udp === true ? "udp" : "tcp", address: "1.1.1.1", port: 53 },
                });
                setCredentials({ username: user, password: pass });
                setCredentialMode("replace");
              }}
            >
              <option value="">或从面板已有 SOCKS5 节点一键带入（含自己服务器部署与外部导入，共 {socks5Nodes.length} 个）…</option>
              {socks5Nodes.map((n) => (
                <option key={n.id} value={n.id}>
                  [{n.source === "deployed" ? "自己服务器" : "外部导入"}] {n.name}（{n.server}:{n.port}）
                </option>
              ))}
            </Select>
          )}
        </div>
      )}

      {/* 核心主表单：精简到 3 行以内 */}
      <Field label="出口名称">
        <Input aria-label="出口名称" placeholder={socks ? "例如 美国住宅 SOCKS5" : "例如 原生 IP 网卡出口"} value={name} maxLength={128} onChange={(e) => setName(e.target.value)} />
      </Field>

      {socks ? <>
        <div className="grid gap-3 sm:grid-cols-[2fr_1fr]">
          <Field label={`${transportName} 地址（IP 或域名）`}>
            <Input aria-label={`${transportName} 上游 IP 或域名`} placeholder="例如 203.0.113.10" value={config.server} maxLength={253} onChange={(e) => setConfig({ ...config, server: e.target.value })} />
          </Field>
          <Field label="端口">
            <Input aria-label="上游端口" type="number" min={1} max={65535} value={config.server_port} onChange={(e) => setConfig({ ...config, server_port: Number(e.target.value) })} />
          </Field>
        </div>

        {ssh ? <>
          <Field label="SSH 认证方式">
            <Select aria-label="上游认证" value={config.authentication} onChange={(e) => { setConfig({ ...config, authentication: e.target.value as "password" | "private_key" }); setCredentials({ username: "", password: "" }); setCredentialMode("replace"); }}>
              <option value="password">用户名和密码</option>
              <option value="private_key">SSH 私钥</option>
            </Select>
          </Field>
          <Field label="可信 SSH 主机公钥" hint="每行一个完整公钥，不能留空或填写指纹。">
            <Textarea aria-label="可信 SSH 主机公钥" rows={2} value={config.host_keys.join("\n")} onChange={(e) => setConfig({ ...config, host_keys: e.target.value.split("\n") })} />
          </Field>
        </> : null}

        {canRetain && (
          <Field label="认证凭据">
            <Select aria-label="认证信息" value={credentialMode} onChange={(e) => { setCredentialMode(e.target.value); setCredentials({ username: "", password: "" }); }}>
              <option value="retain">保留当前已保存凭据</option>
              <option value="replace">更换凭据{!ssh ? "（留空即为无认证）" : ""}</option>
            </Select>
          </Field>
        )}

        {credentialMode === "replace" && (
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={ssh ? "用户名" : "用户名（无认证可留空）"}>
              <Input aria-label="上游用户名" autoComplete="off" placeholder={ssh ? "必填" : "可选"} value={credentials.username} onChange={(e) => setCredentials({ ...credentials, username: e.target.value })} />
            </Field>
            {ssh && config.authentication === "private_key" ? (
              <>
                <Field label="SSH 私钥"><Textarea aria-label="SSH 出口私钥" rows={4} value={credentials.private_key ?? ""} onChange={(e) => setCredentials({ ...credentials, private_key: e.target.value })} /></Field>
                <Field label="私钥口令（可选）"><Input aria-label="SSH 出口私钥口令" type="password" autoComplete="new-password" value={credentials.private_key_passphrase ?? ""} onChange={(e) => setCredentials({ ...credentials, private_key_passphrase: e.target.value })} /></Field>
              </>
            ) : (
              <Field label={ssh ? "密码" : "密码（无认证可留空）"}>
                <Input aria-label="上游密码" type="password" autoComplete="new-password" placeholder={ssh ? "必填" : "可选"} value={credentials.password} onChange={(e) => setCredentials({ ...credentials, password: e.target.value })} />
              </Field>
            )}
          </div>
        )}

        {!ssh && credentials.username !== "" && credentials.password === "" && credentialMode === "replace" && (
          <p className="text-xs text-amber-700">SOCKS5 填写用户名时需同时填写密码；无认证请两项均留空。</p>
        )}

        {/* 所有专家级选项统一折叠，DNS 已预填 1.1.1.1:53 */}
        <details className="rounded-xl border bg-muted/15 p-3.5 text-sm">
          <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">高级设置（UDP、DNS、出站网卡与超时，已设好默认值）</summary>
          <div className="mt-4 space-y-4">
            {!ssh && <Switch checked={config.udp} onChange={(udp) => setConfig({ ...config, udp, dns: { ...config.dns, transport: udp ? config.dns.transport : "tcp" } })} label="启用 UDP 转发（需上游 SOCKS5 支持）" />}
            <FamilyField label="业务地址族" value={config.family} onChange={(family) => setConfig({ ...config, family })} />
            <DNSFields prefix="业务 " value={config.dns} tcpOnly={!config.udp} onChange={(dns) => setConfig({ ...config, dns })} />
            <div className="space-y-3 border-t pt-3">
              <p className="text-xs font-medium text-muted-foreground">本机连接 {transportName} 上游路径</p>
              <PathFields outer value={config.outer} inventory={inventory} onChange={(outer) => setConfig({ ...config, outer })} />
              <DNSFields prefix="上游解析 " value={config.outer.dns} onChange={(dns) => setConfig({ ...config, outer: { ...config.outer, dns } })} />
            </div>
            <Field label="连接超时（秒）"><Input aria-label="连接超时（秒）" type="number" min={1} max={60} value={config.connect_timeout_seconds} onChange={(e) => setConfig({ ...config, connect_timeout_seconds: Number(e.target.value) })} /></Field>
            <Switch checked={enabled} onChange={setEnabled} label="启用出口" />
          </div>
        </details>
      </> : <>
        {/* 本机指定网卡模式 */}
        <PathFields value={config} inventory={inventory} onChange={setConfig} />
        <details className="rounded-xl border bg-muted/15 p-3.5 text-sm">
          <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">高级设置（业务 DNS 与启停状态，默认 1.1.1.1:53）</summary>
          <div className="mt-4 space-y-4">
            <DNSFields value={config.dns} onChange={(dns) => setConfig({ ...config, dns })} />
            <p className="text-xs text-muted-foreground">业务 DNS 须填写字面量 IP，与业务连接走相同出口网卡。</p>
            <Switch checked={enabled} onChange={setEnabled} label="启用出口" />
          </div>
        </details>
      </>}
    </fieldset>}
  </Dialog>;
}
