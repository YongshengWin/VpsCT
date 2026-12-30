import { UnavailablePorts } from "@/components/unavailable-ports";
import { ConfigStatusNotice, configurationState } from "@/components/config-status";
import * as React from "react";
import { MaintenancePanel } from "@/components/maintenance";
import { ServerActions } from "@/components/server-actions";
import { NetworkAddressSelect } from "@/components/network-address";
import { NetworkChecks } from "@/components/network-operations";
import { networkOperationID, type NetworkAddress, type NetworkReadiness, type NodeNetworkPolicy } from "@/lib/network";
import { ServerNetwork } from "@/components/server-network";
import { NATBadge, NATStatus, ServerNAT, NATMappingFields } from "@/components/server-nat";
import { ServerRoutes } from "@/components/server-routes";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { Copy, KeyRound, Plus, RefreshCw, Trash2, Pencil, Cpu, MemoryStick, Wifi, ShieldCheck, AlertTriangle, Wrench } from "lucide-react";
import { ApiError, get, post, put } from "@/lib/api";
import type { Server, Node, Series, ServerQuotaBilling, NetworkView, ResolveStrategy } from "@/lib/types";
import { RESOLVE_STRATEGY_LABELS } from "@/lib/types";
import { SERVER_BILLING_OPTIONS, serverBillingLabel, serverBillingMode } from "@/lib/server-billing";
import { trafficFormat, fmtBytes, fmtAgo, fmtDuration, fmtRate, gbToBytes, bytesToGb, parseResetDay, formatResetDay, copyText, STATUS_LABELS, PROTOCOL_LABELS, fmtDate, defaultNodeName } from "@/lib/utils";
import { convertTrafficInput, type TrafficUnit, calibrationPayload, trafficUsage, trafficPeriodDate, validCalibration, validGiB, type QuotaCalibrationDraft } from "@/lib/traffic-billing";
import { natDraft, natDraftConfig, type NATConfig, hasNAT, isNATServer, natConfigForDeploy, natCovers, type NATView } from "@/lib/nat";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Confirm, Dialog, Empty, Field, Input, PageHeader, Progress, Select, Spinner, Switch, Table, Td, Th, Tr, Textarea, Code, Pre, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { SettingImpactConfirm, useSettingImpactGuard } from "@/components/setting-impact";
import { ResetDayInput } from "@/components/datetime-picker";
import { TrafficBars, RateArea } from "@/components/charts";
import { TrafficIO } from "@/components/traffic-ways";
import { useAuth } from "@/lib/auth";
import { NodeCard, NodeRow, NodeDetailDialog } from "@/pages/nodes";

// ---------- shared form ----------
interface ServerForm {
  is_nat: boolean;
  name: string;
  region: string;
  public_host: string;
  public_host_ipv6: string;
  tags: string;
  notes: string;
  traffic_unit: TrafficUnit;
  tx_compensation: boolean;
  quota_gb: string;
  quota_reset_day: string;
  quota_calibrated_usage_gb: string;
  quota_calibration_kind: QuotaCalibrationDraft["kind"];
  quota_calibrated_inbound_gb: string;
  quota_calibrated_outbound_gb: string;
  quota_billing: ServerQuotaBilling;
  core_mode: string;
  resolve_strategy: ResolveStrategy;
  cert_mode: string;
  enabled: boolean;
}

const RESOLVE_STRATEGY_HINTS: Record<ResolveStrategy, string> = {
  prefer_ipv4: "域名目标优先用 IPv4 地址。节点可在详情里单独设置。",
  prefer_ipv6: "域名目标优先用 IPv6 地址。服务器没有 IPv6 时，Xray 和 mieru 节点访问双栈网站会失败（sing-box 节点会自动改用 IPv4）。客户端直接发来的 IP 地址不受影响；Snell 节点不支持。",
  ipv4_only: "只使用 IPv4 出站，可避免 IPv6 抖动。对这台服务器的全部节点生效，节点不能单独更改。",
  ipv6_only: "域名目标只用 IPv6 地址，没有 IPv6 记录的网站会打不开。客户端直接发来的 IPv4 地址仍走 IPv4；Snell 节点不支持。",
};

const emptyForm: ServerForm = { is_nat: false, name: "", region: "", public_host: "", public_host_ipv6: "", tags: "", notes: "", traffic_unit: "GiB", tx_compensation: false, quota_gb: "", quota_reset_day: "1", quota_calibrated_usage_gb: "", quota_calibration_kind: "total", quota_calibrated_inbound_gb: "", quota_calibrated_outbound_gb: "", quota_billing: "dual", core_mode: "stable", resolve_strategy: "prefer_ipv4", cert_mode: "self_signed", enabled: true };

function toForm(s: Server): ServerForm {
  return { is_nat: isNATServer(s), name: s.name, region: s.region, public_host: s.public_host, public_host_ipv6: s.public_host_ipv6 ?? "", tags: s.tags.join(","), notes: s.notes, traffic_unit: s.traffic_unit ?? "GiB", tx_compensation: !!s.tx_compensation, quota_gb: bytesToGb(s.quota_bytes, s.traffic_unit), quota_reset_day: String(s.quota_reset_day ?? 0), quota_calibrated_usage_gb: "", quota_calibration_kind: serverBillingMode(s.quota_billing) === "max" ? "directions" : "total", quota_calibrated_inbound_gb: "", quota_calibrated_outbound_gb: "", quota_billing: serverBillingMode(s.quota_billing), core_mode: s.core_mode, resolve_strategy: s.ipv4_only ? "ipv4_only" : s.resolve_strategy ?? "prefer_ipv4", cert_mode: s.cert_mode, enabled: s.enabled };
}

function formCalibration(f: ServerForm): QuotaCalibrationDraft {
  return { kind: f.quota_calibration_kind, total: f.quota_calibrated_usage_gb, inbound: f.quota_calibrated_inbound_gb, outbound: f.quota_calibrated_outbound_gb };
}

function changeUnit(f: ServerForm, unit: TrafficUnit): ServerForm {
  const convert = (value: string) => convertTrafficInput(value, f.traffic_unit, unit);
  return {
    ...f, traffic_unit: unit, quota_gb: convert(f.quota_gb),
    quota_calibrated_usage_gb: convert(f.quota_calibrated_usage_gb),
    quota_calibrated_inbound_gb: convert(f.quota_calibrated_inbound_gb),
    quota_calibrated_outbound_gb: convert(f.quota_calibrated_outbound_gb),
  };
}

function toPayload(f: ServerForm) {
  const { quota_gb, quota_calibrated_usage_gb: _total, quota_calibration_kind: _kind, quota_calibrated_inbound_gb: _inbound, quota_calibrated_outbound_gb: _outbound, ...rest } = f;
  return {
    ...rest,
    tags: f.tags.split(",").map((t) => t.trim()).filter(Boolean),
    quota_bytes: gbToBytes(quota_gb, f.traffic_unit),
    quota_reset_day: parseResetDay(f.quota_reset_day),
    ...calibrationPayload(formCalibration(f), true, f.traffic_unit),
  };
}

const fmtUTCDate = trafficPeriodDate;
const ipv6HostPlaceholder = "2001:db8::1 或 v6.example.net";

export function ServerDialog({ open, onClose, server }: { open: boolean; onClose: () => void; server?: Server }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [f, setF] = React.useState<ServerForm>(emptyForm);
  const [mapNow, setMapNow] = React.useState(false);
  const [natMapping, setNatMapping] = React.useState(() => natDraft());
  React.useEffect(() => { setF(server ? toForm(server) : emptyForm); setMapNow(false); setNatMapping(natDraft()); }, [server?.id, open]);
  let initialNAT: NATConfig | undefined, natIssue = "";
  if (!server && f.is_nat && mapNow) {
    try { initialNAT = natDraftConfig(natMapping); if (!f.public_host.trim()) natIssue = "录入映射时请填写商家的公网 IPv4 地址或访问域名"; } catch (e) { natIssue = (e as Error).message; }
  }
  const set = <K extends keyof ServerForm>(k: K, v: ServerForm[K]) => setF((p) => ({ ...p, [k]: v }));
  const calibration = formCalibration(f);
  const calibrationEntered = (calibration.kind === "directions" ? [calibration.inbound, calibration.outbound] : [calibration.total]).some((v) => v.trim() !== "");
  const canSave = !natIssue && validGiB(f.quota_gb, true, f.traffic_unit) && (!calibrationEntered || (parseResetDay(f.quota_reset_day) > 0 && validCalibration(calibration, false, f.traffic_unit)));
  const billingChanged = !!server && f.quota_billing !== serverBillingMode(server.quota_billing);
  const ipv6Host = f.public_host_ipv6.trim();
  const checkIPv6OnSave = !f.is_nat && !!ipv6Host && ipv6Host !== (server?.public_host_ipv6 ?? "");
  const ipv6Input = React.useRef<HTMLInputElement>(null);
  const ipv6ErrorID = React.useId();
  const m = useMutation({
    networkMode: "always",
    mutationFn: (draft: ReturnType<typeof toPayload>) =>
      server ? put<Server>(`/api/v1/servers/${server.id}`, draft) : post<Server>("/api/v1/servers", { ...draft, ...(initialNAT ? { nat_config: initialNAT } : {}) }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["servers"] });
      qc.invalidateQueries({ queryKey: ["dashboard"] });
      toast.success(billingChanged ? "已保存计费方式；本期旧校准已清除" : server ? "已保存" : "已添加服务器");
      onClose();
    },
    onError: (e) => {
      if (!(e instanceof ApiError && e.code.startsWith("ipv6_"))) toast.fromError(e);
    },
  });
  const ipv6Error = m.error instanceof ApiError && m.error.code.startsWith("ipv6_") && m.variables?.public_host_ipv6.trim() === ipv6Host ? m.error.message : undefined;
  // 编辑已有服务器时先预览：其他节点或转发会随进程重启才要求确认。
  const guard = useSettingImpactGuard<ReturnType<typeof toPayload>>(m.mutate);
  const busy = m.isPending || guard.checking;
  const submit = () => {
    const draft = toPayload(f);
    if (server) void guard.request(`/api/v1/servers/${server.id}/preview`, draft, draft);
    else m.mutate(draft);
  };
  React.useEffect(() => {
    if (open && ipv6Error) ipv6Input.current?.focus();
  }, [open, ipv6Error]);
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={server ? "编辑服务器" : "添加服务器"}
      description={server ? undefined : "添加后生成注册令牌，在 VPS 上一键安装 agent。"}
      footer={
        <>
          <Button variant="outline" onClick={onClose} disabled={busy}>取消</Button>
          <Button onClick={submit} loading={busy} disabled={!canSave}>
            {guard.checking ? "正在检查影响范围…" : m.isPending ? (checkIPv6OnSave ? "正在检查 IPv6 并保存…" : "保存中…") : "保存"}
          </Button>
        </>
      }
    >
      <SettingImpactConfirm preview={guard.preview} subject={`修改服务器「${server?.name ?? ""}」的设置`} onClose={guard.cancel} onConfirm={guard.confirm} />
      <fieldset disabled={busy} className="grid gap-4 sm:grid-cols-2">
        <Field label="名称"><Input value={f.name} onChange={(e) => set("name", e.target.value)} placeholder="hk-1" /></Field>
        <Field label="地区" hint="两位代码，如 HK/JP/US"><Input value={f.region} onChange={(e) => set("region", e.target.value.toUpperCase())} maxLength={4} /></Field>
        <Field label="服务器类型" className="sm:col-span-2"><Select aria-label="服务器类型" value={f.is_nat ? "nat" : "public"} onChange={(e) => set("is_nat", e.target.value === "nat")}><option value="public" disabled={!!server && hasNAT(server.nat)}>独立公网</option><option value="nat">NAT 服务器</option></Select>{server && hasNAT(server.nat) && <p className="mt-1 text-xs text-muted-foreground">请先清除端口映射并等待生效，再改为独立公网。</p>}</Field>
        {f.is_nat && <div className="space-y-3 sm:col-span-2">
          <p className="text-sm text-muted-foreground">请先在商家面板做好端口映射。这里只记录已有映射，agent 管理连接无需映射端口。</p>
          {!server ? <>
            <Field label="端口映射"><Select aria-label="录入端口映射" value={mapNow ? "now" : "later"} onChange={(e) => setMapNow(e.target.value === "now")}><option value="later">跳过，稍后配置</option><option value="now">现在添加映射</option></Select></Field>
            {mapNow && <div className="rounded-lg border p-3 space-y-3"><NATMappingFields draft={natMapping} onChange={setNatMapping} />{natIssue && <p role="alert" className="text-sm text-destructive">{natIssue}</p>}<p className="text-xs text-muted-foreground">映射与服务器一起保存，agent 接入后自动同步。部署节点前需要等待应用成功。</p></div>}
          </> : <p className="text-sm text-muted-foreground">修改映射请打开服务器的“端口映射”。</p>}
        </div>}
        <Field label="公网地址" hint="留空则使用 agent 上报的 IP" className="sm:col-span-2"><Input value={f.public_host} onChange={(e) => set("public_host", e.target.value)} placeholder="1.2.3.4 或 hk.example.com" /></Field>
        <Field label="IPv6 公网地址" hint="仅 IPv6 节点的默认访问地址。域名须仅有 AAAA 记录。" className="sm:col-span-2">
          <Input ref={ipv6Input} aria-label="IPv6 公网地址" aria-invalid={!!ipv6Error} aria-describedby={ipv6Error ? ipv6ErrorID : undefined}
            value={f.public_host_ipv6} onChange={(e) => { if (ipv6Error) m.reset(); set("public_host_ipv6", e.target.value); }}
            placeholder={ipv6HostPlaceholder} maxLength={253} />
          {ipv6Error && <p id={ipv6ErrorID} role="alert" className="mt-2 text-xs text-destructive">{ipv6Error}</p>}
        </Field>
        <Field label={`月流量配额 (${f.traffic_unit})`} hint="0 为不限"><Input aria-label="月流量配额" type="number" min={0} step="any" value={f.quota_gb} onChange={(e) => set("quota_gb", e.target.value)} /></Field>
        <Field label="流量单位" hint="切换时自动换算，配额字节数不变">
          <div role="group" aria-label="流量单位" className="flex h-10 gap-1 rounded-lg bg-muted p-1">
            {(["GiB", "GB"] as const).map((unit) => (
              <button key={unit} type="button" aria-pressed={f.traffic_unit === unit}
                className="flex-1 rounded-md text-sm text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-background aria-pressed:font-medium aria-pressed:text-foreground aria-pressed:shadow-sm"
                onClick={() => setF((prev) => changeUnit(prev, unit))}>
                {unit} <span className="text-xs">({unit === "GB" ? 1000 : 1024})</span>
              </button>
            ))}
          </div>
        </Field>
        <Field label="重置日" hint={server && parseResetDay(f.quota_reset_day) !== server.quota_reset_day ? "更改重置日将清除本期校准；保存后可按新账期重新校准。" : "按 UTC 00:00 重置；1–28 固定那天，29/30/31 为每月最后一天。不选则按近 30 天滚动。"}><ResetDayInput value={f.quota_reset_day} onChange={(v) => setF((p) => ({ ...p, quota_reset_day: v, ...(parseResetDay(v) > 0 ? {} : { quota_calibrated_usage_gb: "", quota_calibrated_inbound_gb: "", quota_calibrated_outbound_gb: "" }) }))} /></Field>
        <Field label="流量计费方式" hint={billingChanged ? "保存后会清除本期旧校准；请按新方式重新校准。流量图仍展示实际入站和出站。" : "只影响配额、提醒和超额停用；流量图始终展示实际入站和出站。"}>
          <Select aria-label="流量计费方式" value={f.quota_billing} onChange={(e) => setF((p) => ({ ...p, quota_billing: serverBillingMode(e.target.value), quota_calibration_kind: e.target.value === "max" ? "directions" : "total", quota_calibrated_usage_gb: "", quota_calibrated_inbound_gb: "", quota_calibrated_outbound_gb: "" }))}>
            {SERVER_BILLING_OPTIONS.map(({ value, label }) => <option key={value} value={value}>{label}</option>)}
          </Select>
        </Field>
        <div className="space-y-1.5 rounded-lg border p-3 sm:col-span-2">
          <Switch aria-label="出站分段补偿" checked={f.tx_compensation} onChange={(v) => set("tx_compensation", v)} label="出站分段补偿" />
          <p className="text-xs leading-relaxed text-muted-foreground">面板统计的出站流量比 VPS 商家后台少时再打开，一般不用开。系统发送大包时会拆成多个小包，多出来的包头商家会计费，但网卡统计可能漏记；打开后面板会估算这部分并加进出站用量。只影响这台服务器的配额计算，不改变实际流量和图表。需要新版 agent，估算不了时按原方式统计；关闭后本期已加的部分保留。</p>
          {f.tx_compensation && f.quota_billing === "up" && <p className="text-xs text-muted-foreground">当前仅入站计费，出站补偿不计入配额。</p>}
        </div>
        {!server && parseResetDay(f.quota_reset_day) > 0 && <div className="space-y-3 sm:col-span-2"><CalibrationFields unit={f.traffic_unit} mode={f.quota_billing} draft={calibration} optional onChange={(draft) => setF((p) => ({ ...p, quota_calibration_kind: draft.kind, quota_calibrated_usage_gb: draft.total, quota_calibrated_inbound_gb: draft.inbound, quota_calibrated_outbound_gb: draft.outbound }))} /></div>}
        <Field label="内核模式" hint="精简模式不支持 Snell">
          <Select value={f.core_mode} onChange={(e) => set("core_mode", e.target.value)}>
            <option value="stable">稳定（sing-box + snell）</option>
            <option value="lean">精简（仅 sing-box）</option>
          </Select>
        </Field>
        <Field label="证书模式" hint="AnyTLS/Hy2/TUIC/Trojan 使用">
          <Select value={f.cert_mode} onChange={(e) => set("cert_mode", e.target.value)}>
            <option value="self_signed">自签名（客户端跳过验证）</option>
            <option value="acme">ACME 自动签发（需域名 + 80 端口）</option>
            <option value="external">外部证书文件</option>
          </Select>
        </Field>
        <Field label="标签" hint="逗号分隔"><Input value={f.tags} onChange={(e) => set("tags", e.target.value)} /></Field>
        <Field label="出口解析策略" hint={RESOLVE_STRATEGY_HINTS[f.resolve_strategy]}>
          <Select aria-label="出口解析策略" value={f.resolve_strategy} onChange={(e) => set("resolve_strategy", e.target.value as ResolveStrategy)}>
            {(Object.keys(RESOLVE_STRATEGY_LABELS) as ResolveStrategy[]).map((v) => <option key={v} value={v}>{RESOLVE_STRATEGY_LABELS[v]}</option>)}
          </Select>
        </Field>
        <div className="flex flex-col gap-3 sm:col-span-2">
          <Switch checked={f.enabled} onChange={(v) => set("enabled", v)} label="启用（关闭后 agent 停止所有节点）" />
        </div>
        <Field label="备注" className="sm:col-span-2"><Textarea value={f.notes} onChange={(e) => set("notes", e.target.value)} rows={2} /></Field>
      </fieldset>
    </Dialog>
  );
}

function CalibrationFields({ unit = "GiB", mode, draft, optional, onChange }: { unit?: TrafficUnit; mode: ServerQuotaBilling; draft: QuotaCalibrationDraft; optional?: boolean; onChange: (draft: QuotaCalibrationDraft) => void }) {
  const max = serverBillingMode(mode) === "max";
  const update = (key: keyof QuotaCalibrationDraft, value: string) => onChange({ ...draft, [key]: value });
  return <>
    {max && <Field label="校准方式" hint="较大值计费需要运营商入站、出站各自的本期累计量，才能在方向反转后准确续算。"><Select aria-label="校准方式" value={draft.kind} onChange={(e) => onChange({ ...draft, kind: e.target.value as QuotaCalibrationDraft["kind"] })}><option value="directions">分别填写入站、出站</option><option value="total">仅填写计费总量（估算）</option></Select></Field>}
    {draft.kind === "directions" ? <div className="grid gap-3 sm:grid-cols-2">
      <Field label={`运营商本期入站 (${unit}${optional ? "，选填" : ""})`} hint="填当前完整累计量；填 0 也有效。"><Input aria-label="运营商本期入站" type="number" min={0} step="any" value={draft.inbound} onChange={(e) => update("inbound", e.target.value)} placeholder="例如 112.1" /></Field>
      <Field label={`运营商本期出站 (${unit}${optional ? "，选填" : ""})`} hint="与入站同时填写；不是新增差额。"><Input aria-label="运营商本期出站" type="number" min={0} step="any" value={draft.outbound} onChange={(e) => update("outbound", e.target.value)} placeholder="例如 80.5" /></Field>
    </div> : <Field label={`运营商当前本期已用量 (${unit}${optional ? "，选填" : ""})`} hint={`按“${serverBillingLabel(mode)}”口径填写当前总量，不是漏记差额；填 0 也有效。`}><Input aria-label="运营商当前本期已用量" type="number" min={0} step="any" value={draft.total} onChange={(e) => update("total", e.target.value)} placeholder="例如 112.1" /></Field>}
    {max && draft.kind === "total" && <p className="text-xs text-amber-700 dark:text-amber-300">仅总量无法还原两方向各自的历史累计量。后续按入站、出站新增量的较大值续算，可能偏高，页面会标记为估算。</p>}
  </>;
}

function ServerCalibrationDialog({ server, onClose }: { server: Server; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [draft, setDraft] = React.useState<QuotaCalibrationDraft>({ kind: serverBillingMode(server.quota_billing) === "max" ? "directions" : "total", total: "", inbound: "", outbound: "" });
  const format = trafficFormat(server.traffic_unit);
  const billingLabel = serverBillingLabel(server.quota_billing);
  const usage = trafficUsage(server.usage, server.quota_billing, { quota: server.quota_bytes });
  const save = useMutation({
    mutationFn: () => put<Server>(`/api/v1/servers/${server.id}`, {
      name: server.name,
      region: server.region,
      public_host: server.public_host,
      tags: server.tags,
      notes: server.notes,
      quota_bytes: server.quota_bytes,
      quota_reset_day: server.quota_reset_day,
      quota_billing: server.quota_billing,
      core_mode: server.core_mode,
      ipv4_only: server.ipv4_only,
      cert_mode: server.cert_mode,
      enabled: server.enabled,
      ...calibrationPayload(draft, false, server.traffic_unit),
    }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["servers"] });
      void qc.invalidateQueries({ queryKey: ["dashboard"] });
      toast.success("本期已用量已校准");
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });
  return <Dialog open onClose={() => { if (!save.isPending) onClose(); }} title="校准本期已用量" description={`填写运营商面板此刻按“${billingLabel}”计费的本期已用量。系统会以当前已采集流量为基准，之后继续累计增量。`} footer={<><Button variant="outline" onClick={onClose} disabled={save.isPending}>取消</Button><Button onClick={() => save.mutate()} loading={save.isPending} disabled={!validCalibration(draft, false, server.traffic_unit)}>保存校准</Button></>}>
    <div className="space-y-3">
      <p className="text-sm text-muted-foreground">计费方式：{billingLabel} · 本期实际采集（入+出）{format(usage.total)} · 当前计入配额 {format(usage.billed)}</p>
      <CalibrationFields unit={server.traffic_unit} mode={server.quota_billing} draft={draft} onChange={setDraft} />
      <p className="text-xs text-muted-foreground">校准只作用于本账期的配额与提醒；历史图表仍只展示本机实际采集的流量。下次重置后自动失效。若校准值已超过配额，可能触发已设置的停用策略。</p>
    </div>
  </Dialog>;
}

function compensationLabel(s: Server) {
  if (!s.tx_compensation) return "关闭";
  if (s.agent_status !== "online") return "等待 agent 上线";
  switch (s.usage?.tx_compensation_status) {
    case "active": return "已生效";
    case "baseline": return "正在建立基线";
    case "waiting": return "等待上报，请确认 agent 已升级";
    case "unavailable": return "队列不可用，按网卡计量";
    case "inconsistent": return "计数异常，本次按网卡计量";
    default: return "等待采样";
  }
}

function AgentStatusBadge({ s }: { s: Server["agent_status"] }) {
  return <Badge variant={s === "online" ? "success" : s === "offline" ? "destructive" : "secondary"}>{STATUS_LABELS[s]}</Badge>;
}

// ---------- list ----------
export function ServersPage() {
  const q = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers"), refetchInterval: 15000 });
  const toast = useToast();
  const qc = useQueryClient();
  const [create, setCreate] = React.useState(false);
  const checkAgentUpdates = useMutation({
    mutationFn: () => post<{ message: string }>("/api/v1/agents/update"),
    onSuccess: (r) => { toast.success(r.message); qc.invalidateQueries({ queryKey: ["servers"] }); },
    onError: (e) => toast.fromError(e),
  });
  const stale = (q.data ?? []).filter((s) => s.agent_update?.outdated).length;
  return (
    <div>
      <PageHeader title="服务器" description="受 agent 管理的 VPS，按端口计量流量并部署节点" actions={
        <>
          {stale > 0 && (
            <Button variant="outline" onClick={() => checkAgentUpdates.mutate()} loading={checkAgentUpdates.isPending} title="检查与控制端提供的 agent 版本是否一致；有差异时会随心跳自动更新">
              <RefreshCw className="h-4 w-4" /> 检查 agent 更新（{stale} 台待同步）
            </Button>
          )}
          <Button onClick={() => setCreate(true)}><Plus className="h-4 w-4" /> 添加服务器</Button>
        </>
      } />
      {q.isLoading ? (
        <Spinner />
      ) : !q.data?.length ? (
        <Empty title="还没有服务器" description="添加一台 VPS，然后用生成的命令安装 agent。" action={<Button onClick={() => setCreate(true)}>添加服务器</Button>} />
      ) : (
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
          {q.data.map((s) => {
            const format = trafficFormat(s.traffic_unit);
            const usage = trafficUsage(s.usage, s.quota_billing, { quota: s.quota_bytes });
            return (
            <Link key={s.id} to={`/servers/${s.id}`} className="block min-w-0">
              <Card className="h-full p-4 transition-colors hover:bg-accent/30">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2"><p className="wrap-break-word font-medium">{s.name}</p><NATBadge server={s} /></div>
                    <p className="wrap-break-word text-xs text-muted-foreground">{s.public_host || s.agent?.public_ipv4 || "等待 agent 上报"} {s.region && `· ${s.region}`}</p>
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <AgentStatusBadge s={s.agent_status} />
                    {s.agent_update?.outdated ? <Badge variant="secondary">agent 待自动同步</Badge> : null}
                    {s.agent && !s.agent_update?.supported ? <Badge variant="secondary">需手动更新</Badge> : null}
                  </div>
                </div>
                <div className="mt-3 grid grid-cols-3 gap-2 text-xs text-muted-foreground">
                  <span className="inline-flex items-center gap-1"><Cpu className="h-3 w-3" /> {s.metrics ? `${s.metrics.cpu_percent.toFixed(0)}%` : "-"}</span>
                  <span className="inline-flex items-center gap-1"><MemoryStick className="h-3 w-3" /> {s.metrics?.mem_total ? `${((s.metrics.mem_used / s.metrics.mem_total) * 100).toFixed(0)}%` : "-"}</span>
                  <span className="inline-flex items-center gap-1"><Wifi className="h-3 w-3" /> {s.metrics ? fmtRate(s.metrics.net_rx_rate + s.metrics.net_tx_rate, s.traffic_unit) : "-"}</span>
                </div>
                <div className="mt-3">
                  <div className="mb-1.5 space-y-1 text-xs text-muted-foreground">
                    <div className="flex items-baseline justify-between gap-2">
                      <span>本期采集 <span className="whitespace-nowrap tabular-nums">{format(usage.total)}</span></span>
                      <span className="shrink-0 whitespace-nowrap">{s.node_count} 节点</span>
                    </div>
                    {s.quota_bytes > 0 && (
                      <div className="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                        <span>配额已用（{serverBillingLabel(usage.mode)}）</span>
                        <span className="whitespace-nowrap tabular-nums">{format(usage.billed)} / {format(usage.quota)}</span>
                        {usage.estimated && <span>· 估算</span>}
                      </div>
                    )}
                  </div>
                  <Progress value={usage.percent} />
                  <TrafficIO unit={s.traffic_unit} className="mt-1.5" compact inbound={usage.inbound} outbound={usage.outbound} />
                </div>
                {(s.desired && !s.desired.in_sync) || s.agent?.apply_error ? (
                  <p className="mt-2 inline-flex items-center gap-1 text-xs text-amber-600 dark:text-amber-400"><AlertTriangle className="h-3 w-3" /> {configurationState(s)?.title || "等待同步节点设置"}</p>
                ) : null}
              </Card>
            </Link>
            );
          })}
        </div>
      )}
      <ServerDialog open={create} onClose={() => setCreate(false)} />
    </div>
  );
}

// ---------- detail ----------
interface Revision {
  revision: number;
  hash: string;
  status: string;
  error: string;
  created_at: string;
  summary?: { nodes: unknown[] };
}

export function ServerDetailPage() {
  const { id } = useParams();
  const nav = useNavigate();
  const qc = useQueryClient();
  const toast = useToast();
  const { meta } = useAuth();
  const q = useQuery({ queryKey: ["servers", id], queryFn: () => get<Server>(`/api/v1/servers/${id}`), refetchInterval: 10000 });
  const [trafficRange, setTrafficRange] = React.useState<"current" | "7" | "30" | "90">("current");
  const [trafficSelection, setTrafficSelection] = React.useState({ serverID: id, nodeID: "server" });
  const nodes = useQuery({ queryKey: ["nodes", { server_id: id }], queryFn: () => get<Node[]>(`/api/v1/nodes?server_id=${id}&include_revoked=1`) });
  const trafficNode = trafficSelection.serverID === id
    ? nodes.data?.find((n) => String(n.id) === trafficSelection.nodeID)
    : undefined;
  const trafficSubject = trafficNode ? String(trafficNode.id) : "server";
  const currentPeriodAvailable = !trafficNode && (q.data?.quota_reset_day ?? 0) > 0;
  const selectedTrafficRange = currentPeriodAvailable ? trafficRange : trafficRange === "current" ? "30" : trafficRange;
  const traffic = useQuery({
    queryKey: ["servers", id, "traffic", trafficSubject, selectedTrafficRange],
    queryFn: () => get<Series>(trafficNode
      ? `/api/v1/nodes/${trafficNode.id}/traffic?days=${selectedTrafficRange}`
      : selectedTrafficRange === "current" ? `/api/v1/servers/${id}/traffic?period=current` : `/api/v1/servers/${id}/traffic?days=${selectedTrafficRange}`),
    refetchInterval: 30000,
  });
  const samples = useQuery({ queryKey: ["servers", id, "samples"], queryFn: () => get<{ ts: string; rx_rate: number; tx_rate: number }[]>(`/api/v1/servers/${id}/samples?hours=24`), refetchInterval: 60000 });
  const desired = useQuery({ queryKey: ["servers", id, "desired"], queryFn: () => get<Revision[]>(`/api/v1/servers/${id}/desired?limit=5`) });
  const [edit, setEdit] = React.useState(false);
  const [calibrateOpen, setCalibrateOpen] = React.useState(false);
  const [deploy, setDeploy] = React.useState(false);
  const [enroll, setEnroll] = React.useState<{ token: string; install_command: string; expires_at: string } | null>(null);
  const [confirmDel, setConfirmDel] = React.useState(false);
  const [confirmReset, setConfirmReset] = React.useState(false);
  const [searchParams, setSearchParams] = useSearchParams();
  type ServerTab = "nodes" | "nat" | "routes" | "network" | "egress" | "forwards" | "diag" | "revisions";
  const selectedTab = searchParams.get("tab");
  const tab: ServerTab = ["nodes", "nat", "routes", "network", "egress", "forwards", "diag", "revisions"].includes(selectedTab ?? "") ? selectedTab as ServerTab : "nodes";
  const setTab = (value: ServerTab) => setSearchParams((previous) => { const next = new URLSearchParams(previous); next.set("tab", value); return next; }, { replace: true });
  const routeTab = tab === "routes" || tab === "egress" || tab === "forwards";
  const [nodeDetail, setNodeDetail] = React.useState<Node | null>(null);
  const [maintenanceOpen, setMaintenanceOpen] = React.useState(false);
  const [maintenanceBusy, setMaintenanceBusy] = React.useState(false);

  const enrollM = useMutation({ mutationFn: () => post<{ token: string; install_command: string; expires_at: string }>(`/api/v1/servers/${id}/enroll-token`), onSuccess: setEnroll, onError: (e) => toast.fromError(e) });
  const republish = useMutation({ mutationFn: () => post(`/api/v1/servers/${id}/republish`), onSuccess: () => { toast.success("已重试，等待服务器同步"); qc.setQueryData<Server>(["servers", id], (old) => old?.desired ? { ...old, desired: { ...old.desired, in_sync: false, status: "pending", error: "" }, agent: old.agent ? { ...old.agent, apply_error: "" } : old.agent } : old); qc.invalidateQueries({ queryKey: ["servers", id] }); }, onError: (e) => toast.fromError(e) });
  const checkAgentUpdate = useMutation({
    mutationFn: () => post<{ queued?: boolean; manual?: boolean; message: string; agent_update?: { command?: string } }>(`/api/v1/servers/${id}/update-agent`),
    onSuccess: async (r) => {
      qc.invalidateQueries({ queryKey: ["servers", id] });
      if (r.manual && r.agent_update?.command) {
        await copyText(r.agent_update.command);
        toast.success(r.message + "（命令已复制）");
        return;
      }
      toast.success(r.message);
    },
    onError: (e) => toast.fromError(e),
  });
  const onServerDeleted = React.useCallback(() => { toast.success("服务器记录已删除"); void qc.invalidateQueries({ queryKey: ["servers"] }); void qc.invalidateQueries({ queryKey: ["nodes"] }); void qc.invalidateQueries({ queryKey: ["subscriptions"] }); nav("/servers"); }, [qc, nav]);
  const resetTok = useMutation({ mutationFn: () => post(`/api/v1/servers/${id}/reset-token`), onSuccess: () => { toast.success("已吊销 agent 令牌，需重新注册"); setConfirmReset(false); qc.invalidateQueries({ queryKey: ["servers", id] }); } });

  if (q.isLoading) return <Spinner />;
  const s = q.data;
  if (!s) return <Empty title="服务器不存在" />;
  const usage = trafficUsage(s.usage, s.quota_billing, { quota: s.quota_bytes });
  const format = trafficFormat(s.traffic_unit);
  const m = s.metrics;
  const d = s.diagnostics;

  return (
    <div>
      <PageHeader
        back={{ to: "/servers", label: "服务器" }}
        title={s.name}
        description={`${s.public_host || s.agent?.public_ipv4 || "—"} ${s.region ? `· ${s.region}` : ""} ${m?.hostname ? `· ${m.hostname}` : ""}`}
        actions={
          <>
            <AgentStatusBadge s={s.agent_status} />
            <NATBadge server={s} />
            {s.agent_status === "pending" && <Button size="sm" onClick={() => enrollM.mutate()} loading={enrollM.isPending}><KeyRound className="h-4 w-4" /> 生成安装命令</Button>}
            <Button size="sm" variant="outline" onClick={() => setDeploy(true)}><Plus className="h-4 w-4" /> 部署节点</Button>
            <Button size="sm" variant="outline" onClick={() => setEdit(true)}><Pencil className="h-4 w-4" /> 编辑</Button>
            <ServerActions items={[
              { label: isNATServer(s) ? "查看端口映射" : "配置 NAT", icon: <Wifi className="h-4 w-4" />, onClick: () => setTab("nat") },
              { label: "agent 维护", icon: <Wrench className="h-4 w-4" />, onClick: () => setMaintenanceOpen(true) },
              ...(s.agent && !s.diagnostics?.maintenance ? [{ label: s.agent_update?.supported ? "检查 agent 更新" : "复制 agent 更新命令", icon: <Copy className="h-4 w-4" />, onClick: () => checkAgentUpdate.mutate(), disabled: checkAgentUpdate.isPending || maintenanceBusy }] : []),
              { label: "删除服务器记录", icon: <Trash2 className="h-4 w-4" />, onClick: () => setConfirmDel(true), disabled: maintenanceBusy, destructive: true },
            ]} />
          </>
        }
      />

      <MaintenancePanel key={`maintenance-${s.id}`} server={{ id: s.id, name: s.name }} open={maintenanceOpen} onOpen={() => setMaintenanceOpen(true)} onClose={() => setMaintenanceOpen(false)} onBusyChange={setMaintenanceBusy} deleteOpen={confirmDel} onDeleteClose={() => setConfirmDel(false)} onDeleted={onServerDeleted} />

      {s.agent && <div className="mb-4 rounded-md border p-3 text-sm">安全状态：{s.agent_status === "pending" ? "尚未接入 agent" : !s.diagnostics?.security_version ? "旧版 agent，尚未启用新版安全策略" : !s.diagnostics.security_policy ? "本机安全策略加载失败，程序与配置变更已关闭" : s.diagnostics.security_paused ? "本机已暂停配置变更" : "更新文件校验与本机安全策略已启用"}</div>}
      {s.diagnostics?.metering_error && <div className="mb-4 rounded-md border border-red-500/40 p-3 text-sm text-destructive">节点流量采集异常：{s.diagnostics.metering_error}。当前用量可能未更新。</div>}
      {!maintenanceBusy && <ConfigStatusNotice server={s} retrying={republish.isPending} disabled={maintenanceBusy} onRetry={() => republish.mutate()} onDetails={() => setTab("diag")} />}
      {s.agent && s.agent_update && !s.agent_update.supported && (
        <div className="mb-4 rounded-md border border-amber-500/40 bg-amber-500/5 p-3 text-sm">
          请先在此 VPS 通过独立可信渠道配置验证器、签名根和本地安装器，再执行「更多」中的迁移命令。完成后只接受受信签名版本；未完成前不会自动更新。
        </div>
      )}
      {s.agent_update?.outdated && !s.diagnostics?.maintenance && (
        <div className="mb-4 rounded-md border border-sky-500/40 bg-sky-500/5 p-3 text-sm">
          agent 与控制端提供的版本不同，将随心跳自动同步。
        </div>
      )}

      <div className="mt-6">
        <Tabs variant="underline" value={routeTab ? "routes" : tab} onChange={setTab} items={[{ value: "nodes", label: `节点与概览 (${nodes.data?.filter((n) => !n.revoked).length ?? 0})` }, { value: "routes", label: "节点线路" }, { value: "network", label: "网卡与流量" }, ...((isNATServer(s) || tab === "nat") ? [{ value: "nat" as const, label: "端口映射" }] : []), { value: "diag", label: "诊断" }, { value: "revisions", label: "配置版本" }]} />
      </div>

      <div aria-label="服务器分区内容" className="mt-6 flow-root *:first:mt-0">
      {tab === "nodes" && s.is_nat && !hasNAT(s.nat) && <div role="note" className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-sm"><span>这是 NAT 服务器，请先在商家面板做好端口映射，再填写公网端口和实例端口。</span><Button size="sm" variant="outline" onClick={() => setTab("nat")}>配置端口映射</Button></div>}
      {tab === "nodes" && <>
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Card className="p-4"><p className="text-xs text-muted-foreground">CPU / 负载</p><p className="mt-1 text-xl font-semibold">{m ? `${m.cpu_percent.toFixed(0)}%` : "-"}</p><p className="text-xs text-muted-foreground">load {m?.load1?.toFixed(2) ?? "-"} / {m?.load5?.toFixed(2) ?? "-"}</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">内存</p><p className="mt-1 text-xl font-semibold">{m?.mem_total ? `${((m.mem_used / m.mem_total) * 100).toFixed(0)}%` : "-"}</p><p className="text-xs text-muted-foreground">{fmtBytes(m?.mem_used)} / {fmtBytes(m?.mem_total)}</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">磁盘</p><p className="mt-1 text-xl font-semibold">{m?.disk_total ? `${((m.disk_used / m.disk_total) * 100).toFixed(0)}%` : "-"}</p><p className="text-xs text-muted-foreground">{fmtBytes(m?.disk_used)} / {fmtBytes(m?.disk_total)}</p></Card>
        <Card className="p-4"><p className="text-xs text-muted-foreground">实时速率</p><p className="mt-1 text-xl font-semibold">{m ? fmtRate(m.net_rx_rate + m.net_tx_rate, s.traffic_unit) : "-"}</p><p className="text-xs text-muted-foreground">入 {fmtRate(m?.net_rx_rate, s.traffic_unit)} · 出 {fmtRate(m?.net_tx_rate, s.traffic_unit)}</p></Card>
      </div>

      <div className="mt-4 grid gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader>
            <CardTitle>服务器流量</CardTitle>
            <div className="grid gap-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
              <Select aria-label="流量统计对象" value={trafficSubject} onChange={(e) => { setTrafficSelection({ serverID: id, nodeID: e.target.value }); if (e.target.value !== "server" && trafficRange === "current") setTrafficRange("30"); }}>
                <option value="server">整台服务器</option>
                {(nodes.data ?? []).map((n) => <option key={n.id} value={String(n.id)}>{n.name} · {PROTOCOL_LABELS[n.protocol] ?? n.protocol}{n.revoked ? "（已撤销）" : ""}</option>)}
              </Select>
              <Select aria-label="服务器流量时间范围" value={selectedTrafficRange} onChange={(e) => setTrafficRange(e.target.value as "current" | "7" | "30" | "90")}>
                {currentPeriodAvailable && <option value="current">本期（{formatResetDay(s.quota_reset_day)}重置）</option>}
                {[7, 30, 90].map((days) => <option key={days} value={String(days)}>近 {days} 天</option>)}
              </Select>
            </div>
          </CardHeader>
          <CardContent>
            {traffic.isLoading ? <p className="text-sm text-muted-foreground">正在加载流量…</p>
              : traffic.isError ? <p className="text-destructive">流量加载失败</p>
              : traffic.data?.has_data ? <><TrafficIO unit={s.traffic_unit} inbound={traffic.data.total_up} outbound={traffic.data.total_down} /><TrafficBars unit={s.traffic_unit} points={traffic.data.points} /></>
              : <p className="text-sm text-muted-foreground">暂无用量记录</p>}
            <p className="text-xs text-muted-foreground">{trafficNode
              ? "当前只显示所选节点的入站和出站流量。仅汇总已采集记录。"
              : selectedTrafficRange === "current"
                ? `本期从 ${fmtUTCDate(s.usage?.period_start)} 起，下次 ${fmtUTCDate(s.usage?.next_reset)} 重置（UTC）。柱状图仅显示网卡实测；校准量不补入历史。包含 SSH、系统更新等流量，与节点合计不必相等。`
                : "服务器按网卡收发计量，包含 SSH、系统更新等流量，与节点合计不必相等。仅汇总已采集记录。"}</p>
            {nodes.isError && <p className="mt-2 text-xs text-destructive">节点列表加载失败，暂时只能查看整台服务器。</p>}
          </CardContent>
        </Card>
        <Card>
          <CardHeader><div className="flex flex-wrap items-center justify-between gap-2"><CardTitle>本期用量与配额</CardTitle>{s.quota_reset_day > 0 && <Button size="sm" variant="outline" onClick={() => setCalibrateOpen(true)}>校准已用量</Button>}</div></CardHeader>
          <CardContent>
            {s.usage && (
              <>
                <p className="text-2xl font-semibold tabular-nums">{format(usage.billed)}</p>
                <p className="text-xs text-muted-foreground">{usage.estimated ? "计入配额已用（估算）" : "计入配额已用"} · {usage.quota > 0 ? `${format(usage.quota)} 配额 · ${usage.percent.toFixed(1)}% · 剩余 ${format(usage.remaining)}` : "未设置配额"}</p>
                <Progress className="mt-3" value={usage.percent} />
                <dl className="mt-4 space-y-1.5 text-xs text-muted-foreground">
                  <div className="flex justify-between gap-2"><dt>计费方式</dt><dd className="text-right">{serverBillingLabel(usage.mode)}</dd></div>
                  <div className="flex justify-between gap-2"><dt>本期已采集（入+出）</dt><dd className="tabular-nums">{format(usage.total)}</dd></div>
                  <div className="flex justify-between gap-2"><dt className="shrink-0">出站分段补偿</dt><dd className="text-right" title={s.usage.tx_compensation_sampled_at && fmtDate(s.usage.tx_compensation_sampled_at)}>{compensationLabel(s)}</dd></div>
                  {!!s.usage.tx_compensation_bytes && <div className="flex justify-between gap-2"><dt>本期出站补偿（估算）</dt><dd className="tabular-nums">+{format(s.usage.tx_compensation_bytes)}</dd></div>}
                  {s.usage.quota_calibrated_usage_bytes != null && <div className="flex justify-between gap-2"><dt>校准时运营商已用</dt><dd className="text-right tabular-nums">{format(s.usage.quota_calibrated_usage_bytes)}{s.usage.quota_calibrated_at ? ` · ${fmtDate(s.usage.quota_calibrated_at)}` : ""}</dd></div>}
                  {s.usage.quota_calibration_observed_bytes != null && <div className="flex justify-between gap-2"><dt>校准时按计费方式已采集</dt><dd className="tabular-nums">{format(s.usage.quota_calibration_observed_bytes)}</dd></div>}
                  {s.usage.quota_calibrated_inbound_bytes != null && s.usage.quota_calibrated_outbound_bytes != null && <div className="flex justify-between gap-2"><dt>校准时运营商方向累计</dt><dd className="text-right tabular-nums">入站 {format(s.usage.quota_calibrated_inbound_bytes)} · 出站 {format(s.usage.quota_calibrated_outbound_bytes)}</dd></div>}
                  <div className="flex justify-between gap-2"><dt>{s.quota_reset_day > 0 ? "本期开始（UTC）" : "滚动统计起点（UTC）"}</dt><dd>{fmtUTCDate(s.usage.period_start)}</dd></div>
                  <div className="flex justify-between gap-2"><dt>下次重置（UTC）</dt><dd>{s.usage.next_reset ? fmtUTCDate(s.usage.next_reset) : "近 30 天滚动"}</dd></div>
                </dl>
                <TrafficIO unit={s.traffic_unit} className="mt-4" inbound={usage.inbound} outbound={usage.outbound} />
                {s.usage.quota_calibrated_at && <p className="mt-2 text-xs text-muted-foreground">{s.usage.quota_calibrated_inbound_bytes != null && s.usage.quota_calibrated_outbound_bytes != null ? "配额按校准后的两方向完整累计量计算；" : "配额按校准计费总量加上后续采集量计算；"}采集明细仍是本机实测。{usage.estimated && "较大值模式仅有总量校准，结果可能偏高，标为估算。"}</p>}
              </>
            )}
            <dl className="mt-4 space-y-1.5 text-xs text-muted-foreground">
              <div className="flex justify-between"><dt>agent 版本</dt><dd>{s.agent?.version || "-"}</dd></div>
              <div className="flex justify-between"><dt>最后心跳</dt><dd>{fmtAgo(s.agent?.last_seen_at)}</dd></div>
              <div className="flex justify-between"><dt>运行时间</dt><dd>{m ? fmtDuration(m.uptime_sec) : "-"}</dd></div>
              <div className="flex justify-between"><dt>配置版本</dt><dd>{s.desired ? `rev ${s.desired.revision} ${s.desired.in_sync ? "✓" : "…"}` : "-"}</dd></div>
              <div className="flex justify-between"><dt>内核</dt><dd>{m?.kernel || "-"} {m?.arch}</dd></div>
            </dl>
          </CardContent>
        </Card>
      </div>

      {samples.data && samples.data.length > 1 && (
        <Card className="mt-4">
          <CardHeader><CardTitle>近 24 小时速率</CardTitle></CardHeader>
          <CardContent><RateArea unit={s.traffic_unit} points={samples.data} /></CardContent>
        </Card>
      )}
      </>}

      {(tab === "routes" || tab === "egress" || tab === "forwards") && <ServerRoutes key={`routes-${s.id}`} server={s} initialView={tab} />}

      {tab === "nodes" && (
        <div className="mt-4">
          {!nodes.data?.length ? (
            <Empty title="尚未部署节点" description="点击「部署节点」在这台服务器上创建 VLESS Reality、Hysteria2、Snell 等入口。" action={<Button onClick={() => setDeploy(true)}>部署节点</Button>} />
          ) : (
            <>
              <div className="space-y-2.5 md:hidden">
                {nodes.data.map((n) => (
                  <NodeCard
                    key={n.id}
                    n={n}
                    onOpen={() => setNodeDetail(n)}
                    configurationHint={!n.revoked && n.enabled ? configurationState(s, republish.isPending)?.title : undefined}
                  />
                ))}
              </div>
              <div className="hidden md:block">
                <Table>
                  <thead><tr className="border-b"><Th>名称</Th><Th>协议</Th><Th>地址</Th><Th>归属</Th><Th>近 30 天用量</Th><Th>状态</Th><Th></Th></tr></thead>
                  <tbody>{nodes.data.map((n) => <NodeRow key={n.id} n={n} onOpen={() => setNodeDetail(n)} configurationHint={!n.revoked && n.enabled ? configurationState(s, republish.isPending)?.title : undefined} />)}</tbody>
                </Table>
              </div>
            </>
          )}
        </div>
      )}

      {tab === "nodes" && <UnavailablePorts key={`ports-${s.id}`} serverID={s.id} />}

      {tab === "nat" && <ServerNAT key={`nat-${s.id}`} server={s} />}
      {tab === "network" && <ServerNetwork server={s} />}

      {tab === "diag" && (
        <div className="mt-4 grid gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader><CardTitle className="flex items-center gap-2"><ShieldCheck className="h-4 w-4" /> 主机健康</CardTitle></CardHeader>
            <CardContent>
              {!d ? <p className="text-sm text-muted-foreground">等待 agent 上报</p> : (
                <ul className="grid grid-cols-2 gap-2 text-sm">
                  <Diag ok={d.bbr} label={`拥塞控制 ${d.congestion_ctl || "?"}`} />
                  <Diag ok={d.time_sync} label="时间同步" />
                  <Diag ok={Math.abs(d.clock_skew_ms) < 2000} label={`时钟偏差 ${d.clock_skew_ms} ms`} />
                  <Diag ok={d.ipv4_reachable} label="IPv4 出网" />
                  <Diag ok={d.ipv6_reachable} label="IPv6 出网" warnOnly />
                  <Diag ok={d.nftables} label="nftables 计量" />
                  <Diag ok={d.systemd} label="服务管理器" />
                  <Diag ok={d.oom_events === 0} label={`OOM 事件 ${d.oom_events}`} />
                </ul>
              )}
              {(isNATServer(s) || s.nat?.status === "error") && <div className="mt-3 flex flex-wrap items-center gap-2 text-sm"><span>NAT 端口适配</span><NATStatus server={s} />{s.nat?.error && <span className="wrap-break-word text-destructive">{s.nat.error}</span>}<Button size="sm" variant="link" onClick={() => setTab("nat")}>查看配置</Button></div>}
              {d?.warnings?.length ? <ul className="mt-3 space-y-1 text-xs text-amber-600 dark:text-amber-400">{d.warnings.map((w, i) => <li key={i}>• {w}</li>)}</ul> : null}
              {d?.certs?.length ? (
                <div className="mt-4">
                  <p className="mb-1 text-xs font-medium text-muted-foreground">证书</p>
                  {d.certs.map((c) => <p key={c.domain} className="text-xs">{c.domain} · {c.mode} · 到期 {fmtDate(c.not_after, false)}</p>)}
                </div>
              ) : null}
            </CardContent>
          </Card>
          <Card>
            <CardHeader><CardTitle>内核进程</CardTitle></CardHeader>
            <CardContent>
              {!d?.cores?.length ? <p className="text-sm text-muted-foreground">无</p> : (
                <div className="space-y-3">
                  {d.cores.map((c) => (
                    <div key={c.name} className="rounded-md border p-3 text-sm">
                      <div className="flex items-center justify-between">
                        <span className="font-medium">{c.name} <span className="text-xs text-muted-foreground">{c.version}</span></span>
                        <Badge variant={!c.wanted ? "secondary" : c.active ? "success" : "destructive"}>{!c.wanted ? "未启用" : c.active ? "运行中" : "未运行"}</Badge>
                      </div>
                      <p className="mt-1 text-xs text-muted-foreground">
                        {c.installed ? "已安装" : "未安装"} · 内存 {fmtBytes(c.rss_bytes)} · 重启 {c.nrestarts} 次{c.instances ? ` · ${c.instances} 个实例` : ""}
                      </p>
                      {c.last_error && <p className="mt-1 break-all text-xs text-red-500">{c.last_error}</p>}
                    </div>
                  ))}
                </div>
              )}
              {d?.recent_errors?.length ? (
                <div className="mt-4">
                  <p className="mb-1 text-xs font-medium text-muted-foreground">sing-box 最近告警</p>
                  <Pre className="max-h-48">{d.recent_errors.join("\n")}</Pre>
                </div>
              ) : null}
              {d && d.connlog_lag > 0 && <p className="mt-3 text-xs text-muted-foreground">连接日志待上传：{d.connlog_lag} 条</p>}
            </CardContent>
          </Card>
        </div>
      )}

      {tab === "revisions" && (
        <Card className="mt-4">
          <CardContent className="pt-5 sm:pt-6">
            {!desired.data?.length ? <p className="text-sm text-muted-foreground">尚无配置版本</p> : (
              <>
                <div className="space-y-2.5 md:hidden">
                  {desired.data.map((r) => (
                    <div key={r.revision} className="rounded-xl border border-border/60 bg-muted/20 p-3 text-sm">
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-semibold">rev {r.revision}</span>
                        <Badge variant={r.status === "applied" ? "success" : r.status === "failed" ? "destructive" : "secondary"}>{r.status}</Badge>
                      </div>
                      <p className="mt-1 text-xs text-muted-foreground">
                        节点数：{r.summary?.nodes?.length ?? "-"} · {fmtDate(r.created_at)}
                      </p>
                      {r.error && <p className="mt-1.5 wrap-break-word text-xs text-red-500">{r.error}</p>}
                    </div>
                  ))}
                </div>
                <div className="hidden md:block">
                  <Table>
                    <thead><tr className="border-b"><Th>版本</Th><Th>状态</Th><Th>节点数</Th><Th>时间</Th><Th>错误</Th></tr></thead>
                    <tbody>
                      {desired.data.map((r) => (
                        <Tr key={r.revision}>
                          <Td>rev {r.revision}</Td>
                          <Td><Badge variant={r.status === "applied" ? "success" : r.status === "failed" ? "destructive" : "secondary"}>{r.status}</Badge></Td>
                          <Td>{r.summary?.nodes?.length ?? "-"}</Td>
                          <Td className="text-muted-foreground">{fmtDate(r.created_at)}</Td>
                          <Td className="max-w-md wrap-break-word text-xs text-red-500">{r.error}</Td>
                        </Tr>
                      ))}
                    </tbody>
                  </Table>
                </div>
              </>
            )}
            <div className="mt-4 flex flex-wrap gap-2">
              <Button size="sm" variant="outline" onClick={() => enrollM.mutate()} loading={enrollM.isPending}><KeyRound className="h-4 w-4" /> 重新生成安装命令</Button>
              {s.agent && s.agent_update?.command && (
                <Button size="sm" variant="outline" onClick={async () => {
                  await copyText(s.agent_update!.command!);
                  toast.success("已复制更新命令，在该 VPS 上执行即可，不用重新注册");
                }}><RefreshCw className="h-4 w-4" /> 复制更新 agent 命令</Button>
              )}
              <Button size="sm" variant="outline" className="text-red-500" onClick={() => setConfirmReset(true)}>吊销 agent 令牌</Button>
            </div>
          </CardContent>
        </Card>
      )}

      </div>

      <ServerDialog open={edit} onClose={() => setEdit(false)} server={s} />
      {calibrateOpen && <ServerCalibrationDialog server={s} onClose={() => setCalibrateOpen(false)} />}
      <DeployDialog open={deploy} onClose={() => setDeploy(false)} server={s} protocols={meta?.protocols ?? []} onConfigureNAT={() => { setDeploy(false); setTab("nat"); }} />
      <Dialog open={!!enroll} onClose={() => setEnroll(null)} title="安装 agent" description="先从独立可信发行渠道安装验证器、安装脚本和本机策略，再以 root 执行以下命令。令牌 15 分钟有效，仅可使用一次。">
        {enroll && (
          <div className="space-y-3">
            <Pre className="whitespace-pre-wrap break-all">{enroll.install_command}</Pre>
            <Button onClick={async () => { await copyText(enroll.install_command); toast.success("已复制"); }}><Copy className="h-4 w-4" /> 复制命令</Button>
            <p className="text-xs text-muted-foreground">脚本会安装 nftables/chrony，下载 ctlvps-agent，注册并由 systemd 或 Alpine OpenRC 管理。Alpine 支持 sing-box 节点。安装完成后此页面会显示「在线」。</p>
          </div>
        )}
      </Dialog>
      <Confirm open={confirmReset} onClose={() => setConfirmReset(false)} onConfirm={() => resetTok.mutate()} destructive title="吊销 agent 令牌？" description="agent 将无法继续通信，需要重新生成安装命令并注册。" />
      <NodeDetailDialog node={nodeDetail} onClose={() => setNodeDetail(null)} />
    </div>
  );
}

function Diag({ ok, label, warnOnly }: { ok: boolean; label: string; warnOnly?: boolean }) {
  return (
    <li className="flex items-center gap-2">
      <span className={`h-2 w-2 rounded-full ${ok ? "bg-emerald-500" : warnOnly ? "bg-amber-500" : "bg-red-500"}`} />
      {label}
    </li>
  );
}

interface IPv6DeployPreview {
  readiness: NetworkReadiness;
  advertise_host: string;
  listen_address: string;
  port: number;
  confirmation?: string;
}

function DeployDialog({ open, onClose, server, protocols, onConfigureNAT }: { open: boolean; onClose: () => void; server: Server; protocols: string[]; onConfigureNAT: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [f, setF] = React.useState({ protocol: "vless", name: "", port: "", sni: "", domain: "", obfs: false, snell_version: 4, mieru_transport: "TCP", ss_method: "2022-blake3-aes-128-gcm", ss_network: "tcp", cert_mode: "", cert_id: "" });
  const [transport, setTransport] = React.useState("tcp");
  const [ws, setWS] = React.useState({ path: "/", host: "" });
  const [serviceName, setServiceName] = React.useState("");
  const [xhttp, setXHTTP] = React.useState({ path: "/", host: "", mode: "auto" });
  const [ipv6, setIPv6] = React.useState(false);
  const [overrideHost, setOverrideHost] = React.useState("");
  const [fixedListener, setFixedListener] = React.useState(false);
  const [listener, setListener] = React.useState<NetworkAddress>();
  const [review, setReview] = React.useState<{ result: IPv6DeployPreview; operationID: string } | null>(null);
  React.useEffect(() => {
    if (!open) {
      setIPv6(false);
      setTransport("tcp");
      setWS({ path: "/", host: "" });
      setServiceName("");
      setXHTTP({ path: "/", host: "", mode: "auto" });
      setOverrideHost("");
      setFixedListener(false);
      setListener(undefined);
      setReview(null);
    }
  }, [open]);
  const set = (k: string, v: unknown) => setF((p) => ({ ...p, [k]: v }));
  const nat = useQuery({ queryKey: ["server-nat", server.id], queryFn: () => get<NATView>(`/api/v1/servers/${server.id}/nat`), enabled: open && isNATServer(server) });
  const natConfig = natConfigForDeploy(nat.data);
  const natMissing = !!natConfig?.mappings.length && !natCovers(natConfig, f.protocol, f.port ? Number(f.port) : undefined, f.mieru_transport, f.ss_network);
  const natUnconfigured = isNATServer(server) && !natConfig?.mappings.length;
  const natAwaiting = isNATServer(server) && (server.agent_status !== "online" || !nat.data || nat.data.pending || nat.data.report?.status !== "applied");
  const inventory = useQuery({
    queryKey: ["server-network", server.id],
    queryFn: () => get<NetworkView>(`/api/v1/servers/${server.id}/network`),
    enabled: open && ipv6,
  });
  const protocolSupportsIPv6 = (p: string) => ["vless", "ss", "anytls", "trojan", "hysteria2", "tuic", "socks5"].includes(p);
  const endpoint = `/api/v1/servers/${server.id}/nodes`;
  const usingXHTTP = f.protocol === "vless" && transport === "xhttp";
  const hasTransport = f.protocol === "vless" || f.protocol === "trojan";
  const usingTLSCombo = hasTransport && ["ws", "grpc", "tcp-tls"].includes(transport);
  const tlsBlocked = ipv6 ? "新增的 TLS 组合目前只支持普通接入。" : (server.tls_transport_block_reason ?? "服务器未报告 TLS 传输能力。");
  const tls = usingTLSCombo || ["anytls", "hysteria2", "tuic", "trojan"].includes(f.protocol);
  const xhttpBlocked = ipv6 ? "XHTTP 目前只支持普通接入。" : (server.xhttp_block_reason ?? "服务器未报告 XHTTP 部署能力。");
  const payload = () => {
    const combination: Record<string, unknown> = {};
    if (usingTLSCombo) {
      combination[f.protocol] = {
        transport: transport === "tcp-tls" ? "tcp" : transport,
        security: "tls",
        ...(transport === "ws" && { ws }),
        ...(transport === "grpc" && { grpc: { service_name: serviceName } }),
      };
    } else if (f.protocol === "vless") {
      combination.vless = { transport, security: "reality", ...(usingXHTTP ? { xhttp } : { flow: "xtls-rprx-vision" }) };
    }
    const base = {
      ...f, ...combination, port: Number(f.port) || 0, snell_version: Number(f.snell_version),
      sni: f.protocol === "vless" && !usingTLSCombo ? f.sni : "", domain: tls ? f.domain : "",
      cert_mode: tls ? f.cert_mode : "", cert_id: tls && (f.cert_mode || server.cert_mode) === "external" ? f.cert_id : "",
    };
    if (!ipv6) return base;
    const host = overrideHost.trim();
    const network: NodeNetworkPolicy = {
      ingress_family: "ipv6",
      listen_mode: fixedListener ? "address" : "public_ipv6",
      ...(fixedListener && listener ? { listen_address: listener.address, listen_interface_id: listener.interface_id } : {}),
      advertise_mode: host ? "override" : "inherit_ipv6",
      on_unavailable: "block",
    };
    return { ...base, ingress_family: "ipv6", network, ...(host ? { advertise_host: host } : {}) };
  };
  const preview = useMutation({
    mutationFn: () => post<IPv6DeployPreview>(`${endpoint}/preview`, payload()),
    onSuccess: result => setReview({ result, operationID: networkOperationID() }),
    onError: e => toast.fromError(e),
  });
  const m = useMutation({
    mutationFn: () => post<Node>(endpoint, review
      ? { ...payload(), port: review.result.port, operation_id: review.operationID, expected_ipv6: review.result.confirmation }
      : payload()),
    onSuccess: () => {
      toast.success("节点已创建，可在「配置版本」核对应用状态");
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
      onClose();
    },
    onError: e => toast.fromError(e),
  });
  const list = protocols.filter((p) => !(server.core_mode === "lean" && ["snell","mieru"].includes(p)));
  const busy = preview.isPending || m.isPending;
  const canPreview = !ipv6 || (protocolSupportsIPv6(f.protocol) && !!(overrideHost.trim() || server.public_host_ipv6) && (!fixedListener || !!listener));
  const canSubmit = !(usingXHTTP && xhttpBlocked) && !(usingTLSCombo && (tlsBlocked || (transport === "grpc" && !serviceName.trim()))) && canPreview && (!review || (review.result.readiness.ready && !!review.result.confirmation)) && (!ipv6 || !isNATServer(server));
  return (
    <Dialog open={open} onClose={onClose} title={`在 ${server.name} 上部署节点`} description="凭据自动生成。TLS 协议按所选证书模式部署。"
      footer={<>
        <Button variant="outline" onClick={() => review ? setReview(null) : onClose()} disabled={busy}>{review ? "返回编辑" : "取消"}</Button>
        <Button disabled={!canSubmit || natUnconfigured || natMissing || natAwaiting} onClick={() => ipv6 && !review ? preview.mutate() : m.mutate()} loading={busy}>
          {ipv6 && !review ? "检查并预览" : "部署"}
        </Button>
      </>}>
      {review ? <div className="space-y-3">
        <NetworkChecks view={review.result.readiness} />
        <dl className="grid grid-cols-[auto_1fr] gap-2 text-sm">
          <dt>访问地址</dt><dd className="break-all">{review.result.advertise_host}</dd>
          <dt>监听 IPv6</dt><dd className="break-all">{review.result.listen_address || "等待核验"}</dd>
          <dt>节点端口</dt><dd>{review.result.port}</dd>
        </dl>
      </div> : <fieldset disabled={busy} className="grid gap-4 sm:grid-cols-2">
        <Field label="协议">
          <Select aria-label="协议" value={f.protocol} onChange={(e) => { set("protocol", e.target.value); setTransport("tcp"); }}>
            {list.map((p) => <option key={p} value={p} disabled={(ipv6 && !protocolSupportsIPv6(p)) || (!!natConfig?.mappings.length && !natCovers(natConfig, p, undefined, f.mieru_transport, f.ss_network))}>{PROTOCOL_LABELS[p] ?? p}</option>)}
          </Select>
        </Field>
        {!isNATServer(server) && <Field label="接入方式" hint="仅 IPv6 接入时，业务出站仍由节点出口配置决定。">
          <Select aria-label="接入方式" value={ipv6 ? "ipv6" : "default"} onChange={e => {
            const only = e.target.value === "ipv6";
            setIPv6(only);
            if (only && !protocolSupportsIPv6(f.protocol)) set("protocol", list.find(protocolSupportsIPv6) ?? "vless");
          }}>
            <option value="default">普通接入</option><option value="ipv6" disabled={usingXHTTP || usingTLSCombo}>仅 IPv6 接入{usingXHTTP || usingTLSCombo ? "（此传输暂不支持）" : ""}</option>
          </Select>
        </Field>}
        {hasTransport && <>
          <Field label="传输方式" hint={[f.protocol === "vless" && xhttpBlocked, tlsBlocked].filter(Boolean).join(" ")}>
            <Select aria-label={`${f.protocol === "vless" ? "VLESS" : "Trojan"} 传输方式`} value={transport} onChange={e => setTransport(e.target.value)}>
              <option value="tcp">{f.protocol === "vless" ? "TCP + REALITY + Vision" : "TCP + TLS"}</option>
              {f.protocol === "vless" && <option value="xhttp" disabled={!!xhttpBlocked}>XHTTP + REALITY</option>}
              {f.protocol === "vless" && <option value="tcp-tls" disabled={!!tlsBlocked}>TCP + TLS</option>}
              <option value="ws" disabled={!!tlsBlocked}>WebSocket + TLS</option>
              <option value="grpc" disabled={!!tlsBlocked}>gRPC + TLS</option>
            </Select>
          </Field>
          {f.protocol === "vless" && !usingTLSCombo && <Field label="REALITY 握手域名" hint="客户端使用此域名作为 SNI；留空使用 www.sony.com。"><Input aria-label="REALITY 握手域名" value={f.sni} onChange={e => set("sni", e.target.value)} placeholder="www.sony.com" /></Field>}
          {transport === "ws" && <>
            <Field label="WebSocket 路径"><Input aria-label="WebSocket 路径" value={ws.path} maxLength={512} onChange={e => setWS({ ...ws, path: e.target.value })} /></Field>
            <Field label="WebSocket Host" hint="可选，设置客户端 HTTP 请求头。按 Host 分流需配置前置代理。"><Input aria-label="WebSocket Host" value={ws.host} maxLength={253} onChange={e => setWS({ ...ws, host: e.target.value })} /></Field>
          </>}
          {transport === "grpc" && <Field label="gRPC 服务名"><Input aria-label="gRPC 服务名" value={serviceName} maxLength={128} required onChange={e => setServiceName(e.target.value)} /></Field>}
          {usingXHTTP && <>
            <Field label="XHTTP 路径" hint="以 / 开头，不含查询参数。"><Input aria-label="XHTTP 路径" maxLength={512} value={xhttp.path} placeholder="/" onChange={e => setXHTTP({ ...xhttp, path: e.target.value })} /></Field>
            <Field label="XHTTP 模式"><Select aria-label="XHTTP 模式" value={xhttp.mode} onChange={e => setXHTTP({ ...xhttp, mode: e.target.value })}>
              <option value="auto">自动（auto）</option><option value="packet-up">packet-up</option><option value="stream-up">stream-up</option><option value="stream-one">stream-one</option>
            </Select></Field>
            <Field label="XHTTP Host" hint="可选的 HTTP 请求域名，与 REALITY 的 SNI 分开设置。" className="sm:col-span-2"><Input aria-label="XHTTP Host" maxLength={253} value={xhttp.host} onChange={e => setXHTTP({ ...xhttp, host: e.target.value })} /></Field>
          </>}
        </>}
        {ipv6 && <>
          <Field label="IPv6 客户端访问地址" hint={server.public_host_ipv6 ? `留空继承 ${server.public_host_ipv6}` : "未配置服务器 IPv6 默认地址，请填写独立地址。"} className="sm:col-span-2">
            <Input value={overrideHost} onChange={e => setOverrideHost(e.target.value)} placeholder={ipv6HostPlaceholder} maxLength={253} />
          </Field>
          <Field label="节点监听" hint="本机同时存在多个公网 IPv6 时，可指定其中一个。">
            <Select aria-label="节点监听" value={fixedListener ? "address" : "public_ipv6"} onChange={e => setFixedListener(e.target.value === "address")}>
              <option value="public_ipv6">跟随本机公网 IPv6</option><option value="address">指定本机 IPv6</option>
            </Select>
          </Field>
          {fixedListener && <Field label="本机 IPv6">
            <NetworkAddressSelect label="本机 IPv6" family="ipv6" value={listener} onChange={setListener} inventory={inventory.data} optional={false} />
          </Field>}
        </>}
        <Field label="名称" hint="留空自动生成"><Input value={f.name} onChange={(e) => set("name", e.target.value)} placeholder={defaultNodeName(server, f.protocol)} /></Field>
        <Field label={isNATServer(server) ? "公网端口" : "端口"} hint={isNATServer(server) ? "留空从商家映射的可用公网端口选择" : "留空随机 20000-50000"}><Input aria-label="节点端口" type="number" min={1} max={65535} value={f.port} onChange={(e) => set("port", e.target.value)} /></Field>
        {f.protocol === "ss" && <>
          <Field label="SS 加密方式" hint="无需域名或证书；兼容传统 SS 的客户端可选 AES-GCM 或 ChaCha20。">
            <Select aria-label="SS 加密方式" value={f.ss_method} onChange={e => set("ss_method", e.target.value)}>
              <option value="2022-blake3-aes-128-gcm">SS-2022 AES-128-GCM（默认）</option>
              <option value="2022-blake3-aes-256-gcm">SS-2022 AES-256-GCM</option>
              <option value="aes-128-gcm">SS AES-128-GCM</option>
              <option value="aes-256-gcm">SS AES-256-GCM</option>
              <option value="chacha20-ietf-poly1305">SS ChaCha20-Poly1305</option>
            </Select>
          </Field>
          <Field label="SS 传输" hint="仅 TCP 适合只有 TCP 映射的 NAT 落地；需要 UDP 转发时选择 TCP+UDP。">
            <Select aria-label="SS 传输" value={f.ss_network} onChange={e => set("ss_network", e.target.value)}>
              <option value="tcp">仅 TCP</option><option value="both">TCP + UDP</option>
            </Select>
          </Field>
        </>}
        {f.protocol === "socks5" && (
          <p className="rounded-lg border border-amber-500/35 bg-amber-500/5 px-3 py-2 text-xs leading-relaxed text-muted-foreground sm:col-span-2">
            将自动生成随机高强度用户名和密码（TCP 传输，无需证书）。SOCKS5 本身不加密流量，公网裸连易被识别；建议部署后在节点设置里限制来源 IP 白名单，或用于内网、其他软件代理及作为其他 VPS 的出口落地。
          </p>
        )}
        {tls && (
          <>
            <Field label="TLS 域名" hint={ipv6 ? "留空使用 IPv6 客户端访问域名" : "留空用服务器公网地址"}><Input aria-label="TLS 域名" value={f.domain} onChange={(e) => set("domain", e.target.value)} /></Field>
            <Field label="证书模式" hint="留空继承服务器">
              <Select aria-label="证书模式" value={f.cert_mode} onChange={(e) => set("cert_mode", e.target.value)}>
                <option value="">继承（{server.cert_mode}）</option>
                <option value="self_signed">自签名</option>
                <option value="acme">ACME</option>
                <option value="external">外部证书</option>
              </Select>
            </Field>
          </>
        )}
        {tls && (f.cert_mode || server.cert_mode) === "external" && <Field label="外部证书 ID" hint="填写此 VPS 本机安全策略中已登记的证书名称"><Input value={f.cert_id} onChange={(e) => set("cert_id", e.target.value)} maxLength={64} /></Field>}
        {f.protocol === "hysteria2" && <div className="sm:col-span-2"><Switch checked={f.obfs} onChange={(v) => set("obfs", v)} label="启用 Salamander 混淆（对抗 QUIC 封锁）" /></div>}
        {f.protocol === "wireguard" && <p className="text-sm text-muted-foreground">每个节点使用独立端口和单用户密钥，可在节点详情导出标准 WireGuard 配置。用户态接入不创建宿主机 VPN 或子网路由。</p>}
        {f.protocol === "mieru" && <Field label="mieru 传输" hint="独立 mita 实例，支持 mihomo。"><Select value={f.mieru_transport} onChange={e=>set("mieru_transport",e.target.value)}><option>TCP</option><option>UDP</option></Select></Field>}
        {f.protocol === "snell" && (
          <Field label="Snell 版本">
            <Select value={String(f.snell_version)} onChange={(e) => set("snell_version", Number(e.target.value))}>
              <option value="4">v4（兼容最广）</option>
              <option value="5">v5（Surge 5.x+）</option>
            </Select>
          </Field>
        )}
      </fieldset>}
      {natMissing && <p role="alert" className="mt-3 text-sm text-destructive">NAT 映射未覆盖此公网端口或协议；UDP 节点需要 UDP 映射，SS 仅 TCP 模式需要 TCP 映射，TCP+UDP 模式需要两种映射。</p>}
      {natUnconfigured && <div role="alert" className="mt-3 rounded-lg border border-amber-500/30 p-3 text-sm">请先在商家面板做好端口映射，再填写映射配置。<Button size="sm" variant="link" onClick={onConfigureNAT}>去配置端口映射</Button></div>}
      {!natUnconfigured && natAwaiting && <p role="alert" className="mt-3 text-sm text-muted-foreground">等待在线 agent 确认 NAT 配置后再部署节点。</p>}
      {f.protocol === "ss" ? <p className="mt-4 text-xs text-muted-foreground">订阅会同步 UDP 开关；通用 ss:// 链接不携带此开关，仅 TCP 节点手动导入后需在客户端关闭 UDP。</p> : <p className="mt-4 text-xs text-muted-foreground">提示：TCP+QUIC 双入口更稳——同一台机器同时部署 VLESS Reality 与 Hysteria2，客户端用 <Code>url-test</Code> 组自动切换。</p>}
    </Dialog>
  );
}
