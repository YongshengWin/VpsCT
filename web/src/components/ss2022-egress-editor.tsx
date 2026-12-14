import * as React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Sparkles } from "lucide-react";
import { get, post, put } from "@/lib/api";
import type { Node } from "@/lib/types";
import { isSS2022, networkOperationID, networkRequestUncertain, type EgressPreview, type NetworkOperation, type SS2022Egress } from "@/lib/network";
import { Button, Dialog, Field, Input, Select, Switch } from "@/components/ui";
import { DNSFields, EgressKindTabs, FamilyField, PathFields, type EgressEditorProps, type EgressKindTab } from "@/components/egress-editor";
import { NetworkImpactPreview } from "@/components/network-impact";
import { useToast } from "@/components/toast";

const emptyConfig = (): SS2022Egress => ({
  server: "",
  server_port: 8388,
  method: "2022-blake3-aes-128-gcm",
  family: "dual",
  dns: { transport: "udp", address: "1.1.1.1", port: 53 },
  outer: { family: "dual", dns: { transport: "udp", address: "1.1.1.1", port: 53 } },
  connect_timeout_seconds: 10,
});
type Write = { operation_id: string; expected_revision: number; expected_impact?: string; name: string; kind: "ss2022"; enabled: boolean; config: SS2022Egress; credentials?: { username: string; password: string } };
const validKey = (value: string, method: SS2022Egress["method"]) => {
  try { const bytes = Uint8Array.from(atob(value), c => c.charCodeAt(0)); return btoa(String.fromCharCode(...bytes)) === value && bytes.length === (method.endsWith("128-gcm") ? 16 : 32); } catch { return false; }
};

// 解析 ss:// 链接（支持明文 method:key@host:port#name 及 Base64 编码 userinfo）
function parseSS2022URI(raw: string): { name?: string; host: string; port: number; method: SS2022Egress["method"]; password: string } | null {
  const text = raw.trim();
  if (!/^ss:\/\//i.test(text)) return null;
  try {
    const [withoutHash, rawHash] = text.slice(5).split("#");
    const name = rawHash ? decodeURIComponent(rawHash).trim() : undefined;
    const at = withoutHash.lastIndexOf("@");
    let userinfo = "";
    let hostPort = "";
    if (at > 0) {
      userinfo = withoutHash.slice(0, at);
      hostPort = withoutHash.slice(at + 1).split("?")[0];
      if (!userinfo.includes(":")) {
        const b64 = userinfo.replace(/-/g, "+").replace(/_/g, "/");
        userinfo = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
      } else {
        userinfo = decodeURIComponent(userinfo);
      }
    } else {
      const b64 = withoutHash.split("?")[0].replace(/-/g, "+").replace(/_/g, "/");
      const decoded = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
      const idx = decoded.lastIndexOf("@");
      if (idx <= 0) return null;
      userinfo = decoded.slice(0, idx);
      hostPort = decoded.slice(idx + 1);
    }
    const colon = userinfo.indexOf(":");
    if (colon <= 0) return null;
    const method = userinfo.slice(0, colon) as SS2022Egress["method"];
    const password = userinfo.slice(colon + 1);
    if (method !== "2022-blake3-aes-128-gcm" && method !== "2022-blake3-aes-256-gcm") return null;
    let host = "";
    let port = 0;
    if (hostPort.startsWith("[")) {
      const m = hostPort.match(/^\[([^\]]+)\]:(\d+)$/);
      if (!m) return null;
      host = m[1];
      port = Number(m[2]);
    } else {
      const idx = hostPort.lastIndexOf(":");
      if (idx <= 0) return null;
      host = hostPort.slice(0, idx);
      port = Number(hostPort.slice(idx + 1));
    }
    if (!host || !Number.isInteger(port) || port < 1 || port > 65535) return null;
    return { name: name || undefined, host, port, method, password };
  } catch {
    return null;
  }
}

export function SS2022EgressEditor({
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
  const [config, setConfig] = React.useState<SS2022Egress>(initial && isSS2022(initial.revision.config) ? initial.revision.config : emptyConfig());
  const [mode, setMode] = React.useState(initial?.revision.has_credentials ? "retain" : "replace");
  const [key, setKey] = React.useState("");
  const [quickLink, setQuickLink] = React.useState("");
  const [review, setReview] = React.useState<{ request: Write; result: EgressPreview } | null>(null);
  const toast = useToast();
  const patch = (v: Partial<SS2022Egress>) => setConfig((prev) => ({ ...prev, ...v }));

  const ssNodesQuery = useQuery({
    queryKey: ["egress-import-ss2022-nodes"],
    enabled: !initial,
    queryFn: () => get<Node[]>("/api/v1/nodes"),
  });
  const ss2022Nodes = React.useMemo(
    () => (ssNodesQuery.data ?? []).filter((n) => n.protocol === "ss" && !n.revoked && n.server && n.port > 0 && n.server_id !== serverID && (n.params?.cipher === "2022-blake3-aes-128-gcm" || n.params?.cipher === "2022-blake3-aes-256-gcm")),
    [ssNodesQuery.data, serverID],
  );

  const applyQuick = (raw: string) => {
    const parsed = parseSS2022URI(raw);
    if (!parsed) {
      toast.error("未能识别 SS-2022 链接（需为 ss:// 且加密方式为 2022-blake3-aes-128/256-gcm）");
      return;
    }
    if (!name.trim() || parsed.name) {
      setName((parsed.name || `SS-2022 · ${parsed.host}`).slice(0, 128));
    }
    patch({ server: parsed.host, server_port: parsed.port, method: parsed.method });
    setKey(parsed.password);
    setMode("replace");
    setQuickLink("");
    toast.success(`已解析 ${parsed.host}:${parsed.port}`);
  };

  const preview = useMutation({ gcTime: 0, mutationFn: async () => {
    const request: Write = { operation_id: networkOperationID(), expected_revision: initial?.profile.current_revision ?? 0, name: name.trim(), kind: "ss2022", enabled,
      config: { ...config, server: config.server.trim(), dns: { ...config.dns, address: config.dns.address.trim() }, outer: { ...config.outer, dns: { ...config.outer.dns, address: config.outer.dns.address.trim() } } },
      ...(mode === "replace" ? { credentials: { username: "", password: key.trim() } } : {}) };
    const { operation_id: _operationID, ...body } = request;
    const result = await post<EgressPreview>(initial ? `/api/v1/egress-profiles/${initial.profile.id}/preview` : `/api/v1/servers/${serverID}/egress-profiles/preview`, { ...body, action: initial ? "update" : "create" });
    return { request: { ...request, expected_impact: result.impact.token }, result };
  }, onSuccess: setReview, onError: e => toast.fromError(e, "SS-2022 出口配置无效") });
  const save = useMutation({ gcTime: 0, mutationFn: () => initial ? put<NetworkOperation>(`/api/v1/egress-profiles/${initial.profile.id}`, review!.request) : post<NetworkOperation>(`/api/v1/servers/${serverID}/egress-profiles`, review!.request), onSuccess: onSaved, onError: e => toast.fromError(e) });
  const changed = !!initial && currentRevision !== undefined && currentRevision !== initial.profile.current_revision;
  const busy = preview.isPending || save.isPending;
  const ready = !!name.trim() && !!config.server.trim() && !!config.dns.address.trim() && !!config.outer.dns.address.trim() && config.server_port > 0 && config.server_port <= 65535 && config.connect_timeout_seconds >= 1 && config.connect_timeout_seconds <= 60 && (mode === "retain" && !!initial?.revision.has_credentials || validKey(key, config.method));

  return <Dialog open title={initial ? `编辑 SS-2022 出口 · ${initial.profile.name}` : "添加外部出口"} size="md" onClose={() => { if (!busy) onClose(); }} footer={<>
    <Button variant="outline" disabled={busy} onClick={onClose}>关闭</Button>
    {review ? <><Button variant="outline" disabled={busy || networkRequestUncertain(save.error)} onClick={() => { setReview(null); save.reset(); }}>返回编辑</Button><Button loading={save.isPending} disabled={!review.result.ready || changed && !networkRequestUncertain(save.error)} onClick={() => save.mutate()}>{save.isError ? "重试同一请求" : "保存出口"}</Button></> : <Button loading={preview.isPending} disabled={!ready || changed} onClick={() => preview.mutate()}>预览并保存</Button>}
  </>}>
    {changed && <p role="alert" className="mb-3 text-sm text-destructive">出口版本已变化，请重新打开核对。</p>}
    {review ? <div className="space-y-4 text-sm">
      {!review.result.ready && <p role="alert" className="text-destructive">{review.result.issues.join("；")}</p>}
      <p>{review.request.name} · {review.request.config.server}:{review.request.config.server_port} · {enabled ? "启用" : "停用"}</p>
      <p className="text-muted-foreground">密钥不会显示在预览或订阅中；现有节点保持各自绑定的出口版本。</p>
      <NetworkImpactPreview impact={review.result.impact} />
      {save.isError && <p role="alert" className="text-destructive">{save.error.message}</p>}
    </div> : <fieldset disabled={busy} className="space-y-4">
      {!initial && <EgressKindTabs value="ss2022" onChange={onSwitchKind} />}

      {/* 快捷导入 ss:// 链接或面板已有 SS-2022 节点 */}
      {!initial && (
        <div className="space-y-2.5 rounded-xl border bg-muted/25 p-3">
          <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
            <Sparkles className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
            快捷导入（粘贴 ss:// 链接，或直接选用面板已有 SS-2022 节点）
          </div>
          <div className="flex gap-2">
            <Input
              aria-label="粘贴 SS-2022 链接"
              placeholder="粘贴 ss://2022-blake3-aes-128-gcm:密钥@IP:端口#备注"
              value={quickLink}
              onChange={(e) => setQuickLink(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && quickLink.trim()) {
                  e.preventDefault();
                  applyQuick(quickLink);
                }
              }}
            />
            <Button type="button" size="sm" variant="outline" className="shrink-0" disabled={!quickLink.trim()} onClick={() => applyQuick(quickLink)}>
              解析填入
            </Button>
          </div>
          {ss2022Nodes.length > 0 && (
            <Select
              aria-label="从已有 SS-2022 节点快速填入"
              value=""
              onChange={(e) => {
                const n = ss2022Nodes.find((item) => item.id === Number(e.target.value));
                if (!n) return;
                setName(n.name.slice(0, 128));
                patch({ server: n.server, server_port: n.port, method: n.params.cipher as SS2022Egress["method"] });
                if (typeof n.params.password === "string") { setKey(n.params.password); setMode("replace"); }
                toast.success(`已带入节点 ${n.name}`);
              }}
            >
              <option value="">或从面板已有 SS-2022 节点一键带入（含自己服务器部署与外部导入，共 {ss2022Nodes.length} 个）…</option>
              {ss2022Nodes.map((n) => (
                <option key={n.id} value={n.id}>
                  [{n.source === "deployed" ? "自己服务器" : "外部导入"}] {n.name}（{n.server}:{n.port}）
                </option>
              ))}
            </Select>
          )}
        </div>
      )}

      {/* 核心主表单：精简到 3 行 */}
      <Field label="出口名称">
        <Input aria-label="SS-2022 出口名称" placeholder="例如 日本 SS-2022 落地" value={name} onChange={e => setName(e.target.value)} />
      </Field>
      <div className="grid gap-3 sm:grid-cols-[2fr_1fr]">
        <Field label="上游地址（IP 或域名）"><Input aria-label="SS-2022 上游地址" placeholder="例如 203.0.113.10" value={config.server} onChange={e => patch({ server: e.target.value })} /></Field>
        <Field label="端口"><Input aria-label="SS-2022 上游端口" type="number" min={1} max={65535} value={config.server_port} onChange={e => patch({ server_port: Number(e.target.value) })} /></Field>
      </div>
      <Field label="加密方法">
        <Select aria-label="SS-2022 加密方法" value={config.method} onChange={e => { patch({ method: e.target.value as SS2022Egress["method"] }); setMode("replace"); setKey(""); }}>
          <option value="2022-blake3-aes-128-gcm">2022 BLAKE3 AES-128-GCM</option>
          <option value="2022-blake3-aes-256-gcm">2022 BLAKE3 AES-256-GCM</option>
        </Select>
      </Field>
      {initial?.revision.has_credentials && (
        <Field label="密钥处理">
          <Select aria-label="SS-2022 密钥处理" value={mode} onChange={e => { setMode(e.target.value); setKey(""); }}>
            <option value="retain">保留当前版本密钥</option>
            <option value="replace">更换密钥</option>
          </Select>
        </Field>
      )}
      {mode === "replace" && (
        <Field label="上游 Base64 密钥" hint="需与服务端一致（128-GCM 为 16 字节 Base64，256-GCM 为 32 字节 Base64）。">
          <Input aria-label="SS-2022 上游密钥" type="password" autoComplete="new-password" placeholder="粘贴 Base64 密钥" value={key} onChange={e => setKey(e.target.value)} />
        </Field>
      )}

      {/* 专家设置折叠，DNS 默认 1.1.1.1:53 */}
      <details className="rounded-xl border bg-muted/15 p-3.5 text-sm">
        <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">高级设置（DNS、出站网卡与超时，已设好默认值）</summary>
        <div className="mt-4 space-y-4">
          <FamilyField label="业务地址族" value={config.family} onChange={family => patch({ family })} />
          <DNSFields prefix="业务 " value={config.dns} onChange={dns => patch({ dns })} />
          <div className="space-y-3 border-t pt-3">
            <p className="text-xs font-medium text-muted-foreground">连接上游的外层路径</p>
            <PathFields outer inventory={inventory} value={config.outer} onChange={outer => patch({ outer })} />
            <DNSFields prefix="上游解析 " value={config.outer.dns} onChange={dns => patch({ outer: { ...config.outer, dns } })} />
          </div>
          <Field label="连接超时（秒）"><Input aria-label="SS-2022 连接超时" type="number" min={1} max={60} value={config.connect_timeout_seconds} onChange={e => patch({ connect_timeout_seconds: Number(e.target.value) })} /></Field>
          <Switch label="启用出口" checked={enabled} onChange={setEnabled} />
        </div>
      </details>
    </fieldset>}
  </Dialog>;
}
