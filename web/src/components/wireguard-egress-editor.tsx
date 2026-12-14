import * as React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Sparkles } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { Node } from "@/lib/types";
import { isWireGuard, networkOperationID, networkRequestUncertain, type EgressPreview, type NetworkOperation, type WireGuardEgress } from "@/lib/network";
import { Button, Dialog, Field, Input, Select, Switch, Textarea } from "@/components/ui";
import { DNSFields, EgressKindTabs, FamilyField, PathFields, type EgressEditorProps, type EgressKindTab } from "@/components/egress-editor";
import { NetworkImpactPreview } from "@/components/network-impact";
import { useToast } from "@/components/toast";

const emptyConfig = (): WireGuardEgress => ({
  server: "",
  server_port: 51820,
  public_key: "",
  addresses: [],
  allowed_ips: ["0.0.0.0/0"],
  mtu: 1408,
  persistent_keepalive: 25,
  family: "ipv4",
  dns: { transport: "udp", address: "1.1.1.1", port: 53 },
  outer: { family: "dual", dns: { transport: "udp", address: "1.1.1.1", port: 53 } },
  connect_timeout_seconds: 10,
});
type Write = { operation_id: string; expected_revision: number; expected_impact?: string; name: string; kind: "wireguard"; enabled: boolean; config: WireGuardEgress; credentials?: { wireguard_private_key: string; wireguard_preshared_key: string } };

// 解析标准 WireGuard .conf 配置文本（兼容 WARP、wg-quick 等导出格式）
function parseWireGuardConf(raw: string): {
  server?: string;
  server_port?: number;
  public_key?: string;
  private_key?: string;
  preshared_key?: string;
  addresses?: string[];
  allowed_ips?: string[];
  mtu?: number;
  keepalive?: number;
  dns?: string;
} | null {
  const lines = raw.split(/\r?\n/);
  const out: {
    server?: string;
    server_port?: number;
    public_key?: string;
    private_key?: string;
    preshared_key?: string;
    addresses?: string[];
    allowed_ips?: string[];
    mtu?: number;
    keepalive?: number;
    dns?: string;
  } = {};
  let hit = false;
  for (const line of lines) {
    const clean = line.replace(/#.*$/, "").trim();
    if (!clean || clean.startsWith("[")) continue;
    const eq = clean.indexOf("=");
    if (eq <= 0) continue;
    const k = clean.slice(0, eq).trim().toLowerCase();
    const v = clean.slice(eq + 1).trim();
    if (!v) continue;
    switch (k) {
      case "privatekey":
        out.private_key = v;
        hit = true;
        break;
      case "publickey":
        out.public_key = v;
        hit = true;
        break;
      case "presharedkey":
        out.preshared_key = v;
        hit = true;
        break;
      case "address":
        out.addresses = v.split(",").map((s) => s.trim()).filter(Boolean);
        hit = true;
        break;
      case "allowedips":
        out.allowed_ips = v.split(",").map((s) => s.trim()).filter(Boolean);
        hit = true;
        break;
      case "mtu": {
        const n = Number(v);
        if (Number.isInteger(n) && n >= 1280 && n <= 9000) out.mtu = n;
        break;
      }
      case "persistentkeepalive": {
        const n = Number(v);
        if (Number.isInteger(n) && n >= 0 && n <= 65535) out.keepalive = n;
        break;
      }
      case "dns": {
        const first = v.split(",")[0]?.trim();
        if (first) out.dns = first;
        break;
      }
      case "endpoint": {
        hit = true;
        if (v.startsWith("[")) {
          const m = v.match(/^\[([^\]]+)\]:(\d+)$/);
          if (m) {
            out.server = m[1];
            out.server_port = Number(m[2]);
          }
        } else {
          const idx = v.lastIndexOf(":");
          if (idx > 0) {
            out.server = v.slice(0, idx).trim();
            const port = Number(v.slice(idx + 1).trim());
            if (Number.isInteger(port) && port >= 1 && port <= 65535) out.server_port = port;
          }
        }
        break;
      }
    }
  }
  return hit ? out : null;
}

export function WireGuardEgressEditor({
  serverID,
  initial,
  currentRevision,
  inventory,
  onClose,
  onSaved,
  onSwitchKind,
}: EgressEditorProps & { onSwitchKind: (k: EgressKindTab) => void }) {
  const [name, setName] = React.useState(initial?.profile.name ?? "");
  const [enabled, setEnabled] = React.useState(initial?.profile.enabled ?? true);
  const [config, setConfig] = React.useState<WireGuardEgress>(initial && isWireGuard(initial.revision.config) ? initial.revision.config : emptyConfig());
  const [mode, setMode] = React.useState(initial?.revision.has_credentials ? "retain" : "replace");
  const [key, setKey] = React.useState("");
  const [psk, setPSK] = React.useState("");
  const [quickConf, setQuickConf] = React.useState("");
  const [review, setReview] = React.useState<{ request: Write; result: EgressPreview } | null>(null);
  const toast = useToast();
  const patch = (v: Partial<WireGuardEgress>) => setConfig((prev) => ({ ...prev, ...v }));

  const wgNodesQuery = useQuery({
    queryKey: ["egress-import-wg-nodes"],
    enabled: !initial,
    queryFn: () => get<Node[]>("/api/v1/nodes"),
  });
  const wgNodes = React.useMemo(
    () => (wgNodesQuery.data ?? []).filter((n) => n.protocol === "wireguard" && !n.revoked && n.server && n.port > 0),
    [wgNodesQuery.data],
  );

  const applyConf = (raw: string) => {
    const parsed = parseWireGuardConf(raw);
    if (!parsed) {
      toast.error("未能识别 WireGuard 配置，请粘贴包含 [Interface] / [Peer] 的 .conf 内容");
      return;
    }
    const addrs = parsed.addresses?.length ? parsed.addresses : config.addresses;
    const hasV4 = addrs.some((a) => !a.includes(":"));
    const hasV6 = addrs.some((a) => a.includes(":"));
    const family: WireGuardEgress["family"] = hasV4 && hasV6 ? "dual" : hasV6 ? "ipv6" : "ipv4";
    const allowed = parsed.allowed_ips?.length ? parsed.allowed_ips : family === "dual" ? ["0.0.0.0/0", "::/0"] : family === "ipv6" ? ["::/0"] : ["0.0.0.0/0"];
    if (!name.trim() && parsed.server) {
      setName(`WireGuard · ${parsed.server}`.slice(0, 128));
    }
    setConfig((prev) => ({
      ...prev,
      server: parsed.server ?? prev.server,
      server_port: parsed.server_port ?? prev.server_port,
      public_key: parsed.public_key ?? prev.public_key,
      addresses: addrs,
      allowed_ips: allowed,
      family,
      mtu: parsed.mtu ?? prev.mtu,
      persistent_keepalive: parsed.keepalive ?? prev.persistent_keepalive,
      dns: parsed.dns ? { ...prev.dns, address: parsed.dns } : prev.dns,
    }));
    if (parsed.private_key) {
      setKey(parsed.private_key);
      setMode("replace");
    }
    if (parsed.preshared_key) setPSK(parsed.preshared_key);
    setQuickConf("");
    toast.success("已解析 WireGuard 配置");
  };

  const preview = useMutation({ gcTime: 0, mutationFn: async () => {
    const request: Write = { operation_id: networkOperationID(), expected_revision: initial?.profile.current_revision ?? 0, name: name.trim(), kind: "wireguard", enabled, config: { ...config, server: config.server.trim(), public_key: config.public_key.trim(), addresses: config.addresses.map(v => v.trim()).filter(Boolean), allowed_ips: config.allowed_ips.map(v => v.trim()).filter(Boolean) }, ...(mode === "replace" ? { credentials: { wireguard_private_key: key.trim(), wireguard_preshared_key: psk.trim() } } : {}) };
    const { operation_id: _operationID, ...body } = request;
    const result = await post<EgressPreview>(initial ? `/api/v1/egress-profiles/${initial.profile.id}/preview` : `/api/v1/servers/${serverID}/egress-profiles/preview`, { ...body, action: initial ? "update" : "create" });
    return { request: { ...request, expected_impact: result.impact.token }, result };
  }, onSuccess: setReview, onError: e => toast.fromError(e, "WireGuard 出口配置无效") });
  const save = useMutation({ gcTime: 0, mutationFn: () => initial ? put<NetworkOperation>(`/api/v1/egress-profiles/${initial.profile.id}`, review!.request) : post<NetworkOperation>(`/api/v1/servers/${serverID}/egress-profiles`, review!.request), onSuccess: onSaved, onError: e => toast.fromError(e) });
  const changed = !!initial && currentRevision !== undefined && currentRevision !== initial.profile.current_revision;
  const busy = preview.isPending || save.isPending;
  const ready = !!name.trim() && !!config.server.trim() && !!config.public_key.trim() && !!config.dns.address.trim() && !!config.outer.dns.address.trim() && config.addresses.some(v => v.trim()) && (mode === "retain" || !!key.trim());

  return <Dialog open title={initial ? `编辑 WireGuard 出口 · ${initial.profile.name}` : "添加外部出口"} size="md" onClose={() => { if (!busy) onClose(); }} footer={<>
    <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
    {review ? <><Button variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); save.reset(); }}>返回编辑</Button><Button loading={save.isPending} disabled={!review.result.ready || changed && !networkRequestUncertain(save.error)} onClick={() => save.mutate()}>{save.isError ? "重试同一请求" : "保存出口"}</Button></> : <Button loading={preview.isPending} disabled={!ready || changed} onClick={() => preview.mutate()}>预览并保存</Button>}
  </>}>
    {changed && <p role="alert" className="mb-3 text-sm text-destructive">出口版本已变化，请重新打开核对；请求结果不确定时可以重试同一请求。</p>}
    {review ? <div className="space-y-4 text-sm">
      {!review.result.ready && <p role="alert" className="text-destructive">{review.result.issues.join("；")}</p>}
      <p>{review.request.name} · {review.request.config.server}:{review.request.config.server_port} · {enabled ? "启用" : "停用"}</p>
      <p className="text-muted-foreground">已绑定节点保持原版本。每个节点必须使用自己的私钥和远端 Peer。</p>
      <NetworkImpactPreview impact={review.result.impact} />
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}</p>}
    </div> : <fieldset disabled={busy} className="space-y-4">
      {!initial && <EgressKindTabs value="wireguard" onChange={onSwitchKind} />}

      {/* 快捷导入 WireGuard .conf 或面板已有节点 */}
      {!initial && (
        <div className="space-y-2.5 rounded-xl border bg-muted/25 p-3">
          <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
            <Sparkles className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
            快捷导入（直接粘贴 WireGuard .conf 配置，自动填入全部字段）
          </div>
          <Textarea
            aria-label="粘贴 WireGuard 配置文件"
            rows={3}
            placeholder={"[Interface]\nPrivateKey = ...\nAddress = 172.16.0.2/32\n[Peer]\nPublicKey = ...\nEndpoint = engage.cloudflareclient.com:2408"}
            value={quickConf}
            onChange={(e) => setQuickConf(e.target.value)}
          />
          <div className="flex flex-wrap items-center justify-between gap-2">
            {wgNodes.length > 0 ? (
              <Select
                aria-label="从面板已有 WireGuard 节点带入"
                className="flex-1"
                value=""
                onChange={(e) => {
                  const n = wgNodes.find((item) => item.id === Number(e.target.value));
                  if (!n) return;
                  const p = n.params ?? {};
                  const addrs: string[] = [];
                  if (typeof p.ip === "string" && p.ip) addrs.push(p.ip.includes("/") ? p.ip : `${p.ip}/32`);
                  if (typeof p.ipv6 === "string" && p.ipv6) addrs.push(p.ipv6.includes("/") ? p.ipv6 : `${p.ipv6}/128`);
                  const hasV4 = addrs.some((a) => !a.includes(":"));
                  const hasV6 = addrs.some((a) => a.includes(":"));
                  const family: WireGuardEgress["family"] = hasV4 && hasV6 ? "dual" : hasV6 ? "ipv6" : "ipv4";
                  setName(n.name.slice(0, 128));
                  setConfig((prev) => ({
                    ...prev,
                    server: n.server,
                    server_port: n.port,
                    public_key: typeof p["public-key"] === "string" ? p["public-key"] : prev.public_key,
                    addresses: addrs.length ? addrs : prev.addresses,
                    family,
                    allowed_ips: family === "dual" ? ["0.0.0.0/0", "::/0"] : family === "ipv6" ? ["::/0"] : ["0.0.0.0/0"],
                  }));
                  if (typeof p["private-key"] === "string") { setKey(p["private-key"]); setMode("replace"); }
                  if (typeof p["pre-shared-key"] === "string") setPSK(p["pre-shared-key"]);
                  toast.success(`已带入节点 ${n.name}`);
                }}
              >
                <option value="">或从已有 WireGuard 节点带入（{wgNodes.length}）…</option>
                {wgNodes.map((n) => <option key={n.id} value={n.id}>{n.name}（{n.server}:{n.port}）</option>)}
              </Select>
            ) : <span className="text-xs text-muted-foreground">兼容 WARP / wg-quick 标准配置文件</span>}
            <Button type="button" size="sm" variant="outline" disabled={!quickConf.trim()} onClick={() => applyConf(quickConf)}>
              解析填入
            </Button>
          </div>
        </div>
      )}

      {/* 核心主表单：精简到 4 行 */}
      <Field label="出口名称">
        <Input aria-label="WireGuard 出口名称" placeholder="例如 WARP 出口或美国 WG" value={name} onChange={e => setName(e.target.value)} />
      </Field>
      <div className="grid gap-3 sm:grid-cols-[2fr_1fr]">
        <Field label="Peer 地址（IP 或域名）"><Input aria-label="WireGuard Peer 地址" placeholder="例如 engage.cloudflareclient.com" value={config.server} onChange={e => patch({ server: e.target.value })} /></Field>
        <Field label="UDP 端口"><Input aria-label="WireGuard Peer 端口" type="number" min={1} max={65535} value={config.server_port} onChange={e => patch({ server_port: Number(e.target.value) })} /></Field>
      </div>
      <Field label="远端 Peer 公钥"><Input aria-label="WireGuard Peer 公钥" placeholder="粘贴 Peer PublicKey" value={config.public_key} onChange={e => patch({ public_key: e.target.value })} /></Field>
      {initial?.revision.has_credentials && (
        <Field label="密钥处理">
          <Select aria-label="WireGuard 密钥处理" value={mode} onChange={e => { setMode(e.target.value); setKey(""); setPSK(""); }}>
            <option value="retain">保留当前版本密钥</option>
            <option value="replace">更换密钥</option>
          </Select>
        </Field>
      )}
      {mode === "replace" && (
        <Field label="本节点私钥"><Input aria-label="WireGuard 本节点私钥" type="password" autoComplete="new-password" placeholder="粘贴 PrivateKey" value={key} onChange={e => setKey(e.target.value)} /></Field>
      )}
      <Field label="本地隧道地址" hint="每行一个 CIDR，如 172.16.0.2/32；双栈时各填一行 IPv4 与 IPv6。">
        <Textarea aria-label="WireGuard 隧道地址" rows={2} placeholder="172.16.0.2/32" value={config.addresses.join("\n")} onChange={e => patch({ addresses: e.target.value.split("\n") })} />
      </Field>

      {/* 所有专家参数默认折叠，DNS / MTU / 保活均已预填 */}
      <details className="rounded-xl border bg-muted/15 p-3.5 text-sm">
        <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">高级设置（预共享密钥、网段、MTU、DNS 与外层网卡，已设好默认值）</summary>
        <div className="mt-4 space-y-4">
          {mode === "replace" && (
            <Field label="预共享密钥（可选）"><Input aria-label="WireGuard 预共享密钥" type="password" autoComplete="new-password" value={psk} onChange={e => setPSK(e.target.value)} /></Field>
          )}
          <FamilyField label="业务地址族" value={config.family} onChange={family => patch({ family })} />
          <Field label="允许的目标网段" hint="每行一个 CIDR，须包含业务 DNS；未覆盖的目标不会回退直连。">
            <Textarea aria-label="WireGuard 目标网段" rows={2} value={config.allowed_ips.join("\n")} onChange={e => patch({ allowed_ips: e.target.value.split("\n") })} />
          </Field>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="MTU"><Input aria-label="WireGuard MTU" type="number" min={1280} max={9000} value={config.mtu} onChange={e => patch({ mtu: Number(e.target.value) })} /></Field>
            <Field label="保活间隔（秒，0 关闭）"><Input aria-label="WireGuard 保活间隔" type="number" min={0} max={65535} value={config.persistent_keepalive} onChange={e => patch({ persistent_keepalive: Number(e.target.value) })} /></Field>
          </div>
          <DNSFields prefix="业务 " value={config.dns} onChange={dns => patch({ dns })} />
          <div className="space-y-3 border-t pt-3">
            <p className="text-xs font-medium text-muted-foreground">连接 Peer 的外层路径</p>
            <PathFields outer inventory={inventory} value={config.outer} onChange={outer => patch({ outer })} />
            <DNSFields prefix="Peer 解析 " value={config.outer.dns} onChange={dns => patch({ outer: { ...config.outer, dns } })} />
          </div>
          <Switch label="启用出口" checked={enabled} onChange={setEnabled} />
        </div>
      </details>
    </fieldset>}
  </Dialog>;
}
