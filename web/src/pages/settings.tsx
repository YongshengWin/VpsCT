import * as React from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Save, Send, Plus, Trash2, Sun, Moon, Monitor, RefreshCw } from "lucide-react";
import { del, get, post, put } from "@/lib/api";
import { MaintenancePanel } from "@/components/maintenance";
import { CoreUpgradeDetails } from "@/components/core-upgrade";
import type { AuditEvent, BanRule, AccessLog } from "@/lib/types";
import { fmtBytes, fmtDate, fmtDuration, cn } from "@/lib/utils";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Confirm, Dialog, Field, Input, PageHeader, Select, Spinner, Switch, Table, Tabs, Td, Th, Tr, Code } from "@/components/ui";
import { useToast } from "@/components/toast";
import { useTheme } from "@/lib/auth";

type Settings = Record<string, string>;

export function SettingsPage() {
  const [params, setParams] = useSearchParams();
  const selected = params.get("tab") || "general";
  const tab = ["general", "notify", "retention", "cores", "geoip", "security", "audit", "system"].includes(selected) ? selected : "general";
  const setTab = (value: string) => setParams(p => { p.set("tab", value); return p; });
  return (
    <div>
      <PageHeader title="设置" />
      <Tabs value={tab} onChange={setTab} items={[
        { value: "general", label: "常规" }, { value: "notify", label: "通知" }, { value: "retention", label: "数据保留" }, { value: "cores", label: "内核版本" }, { value: "geoip", label: "IP 数据" },
        { value: "security", label: "安全" }, { value: "audit", label: "审计日志" }, { value: "system", label: "系统" },
      ]} />
      <div className="mt-4">
        {tab === "general" && <GeneralTab />}
        {tab === "notify" && <NotifyTab />}
        {tab === "retention" && <RetentionTab />}
        {tab === "cores" && <CoresTab />}
        {tab === "geoip" && <GeoIPTab />}
        {tab === "security" && <SecurityTab />}
        {tab === "audit" && <AuditTab />}
        {tab === "system" && <><MaintenancePanel /><SystemTab /></>}
      </div>
    </div>
  );
}

function useSettings() {
  const qc = useQueryClient();
  const toast = useToast();
  const q = useQuery({ queryKey: ["settings"], queryFn: () => get<Settings>("/api/v1/settings") });
  const [draft, setDraft] = React.useState<Settings>({});
  const value = (k: string) => draft[k] ?? q.data?.[k] ?? "";
  const set = (k: string, v: string) => setDraft((d) => ({ ...d, [k]: v }));
  const save = useMutation({
    mutationFn: () => put<Settings>("/api/v1/settings", draft),
    onSuccess: (r) => { qc.setQueryData(["settings"], r); setDraft({}); toast.success("已保存"); qc.invalidateQueries({ queryKey: ["meta"] }); qc.invalidateQueries({ queryKey: ["core-upgrade"] }); },
    onError: (e) => toast.fromError(e),
  });
  return { q, value, set, save, dirty: Object.keys(draft).length > 0 };
}

function SaveBar({ s }: { s: ReturnType<typeof useSettings> }) {
  return <div className="mt-4 flex justify-end"><Button onClick={() => s.save.mutate()} loading={s.save.isPending} disabled={!s.dirty}><Save className="h-4 w-4" /> 保存</Button></div>;
}

function GeneralTab() {
  const s = useSettings();
  const { theme, setTheme } = useTheme();
  if (s.q.isLoading) return <Spinner />;
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card className="p-4 sm:p-5">
        <div className="grid gap-4">
          <Field label="站点名称"><Input value={s.value("site.name")} onChange={(e) => s.set("site.name", e.target.value)} /></Field>
          <Field label="站点外部地址" hint="订阅链接前缀；留空按请求 Host 推断（经 Cloudflare/反代时请填写）"><Input value={s.value("site.url")} onChange={(e) => s.set("site.url", e.target.value)} placeholder="https://panel.example.com" /></Field>
          <Switch checked={s.value("subscription.short_links") === "1"} onChange={(v) => s.set("subscription.short_links", v ? "1" : "0")} label="新订阅默认同时生成 /r 别名（256 位）" />
          <Switch checked={s.value("subscription.userinfo_default") === "1"} onChange={(v) => s.set("subscription.userinfo_default", v ? "1" : "0")} label="新订阅默认输出 Subscription-Userinfo 头" />
          <Field label="服务器流量用到多少开始提醒" hint="只看「服务器」的本期入站+出站汇总 ÷ 月配额。到了这个比例：总览出现一条黄条；配了 Telegram 也会推一次。还不停节点。分享不看这个数，用尽才提醒。">
            <Select value={s.value("quota.alert_percent") || "80"} onChange={(e) => s.set("quota.alert_percent", e.target.value)}>
              {(["70", "80", "90", "95"] as const).map((n) => <option key={n} value={n}>用到 {n}% 就提醒</option>)}
              {s.value("quota.alert_percent") && !["70", "80", "90", "95"].includes(s.value("quota.alert_percent")) && (
                <option value={s.value("quota.alert_percent")}>用到 {s.value("quota.alert_percent")}%</option>
              )}
            </Select>
          </Field>
          <Field label="服务器配额用尽以后（100%）" hint="「只提醒」不停机。「停掉节点」会关掉这台服务器上的全部节点，要在服务器页手动再开，不会下个月自动恢复。">
            <Select value={s.value("quota.action") === "stop" || s.value("quota.action") === "disable" ? "disable" : "alert"} onChange={(e) => s.set("quota.action", e.target.value)}>
              <option value="alert">只提醒，节点继续跑</option>
              <option value="disable">停掉该服务器全部节点</option>
            </Select>
          </Field>
          <Field label="agent 离线判定 (秒)"><Input type="number" min={30} value={s.value("agent.offline_after_seconds")} onChange={(e) => s.set("agent.offline_after_seconds", e.target.value)} /></Field>
        </div>
        <SaveBar s={s} />
      </Card>
      <Card className="p-4 sm:p-5">
        <p className="mb-3 text-sm font-medium">外观（仅本浏览器）</p>
        <div className="grid grid-cols-3 gap-2">
          {([["light", "浅色", Sun], ["dark", "深色", Moon], ["system", "跟随系统", Monitor]] as const).map(([v, label, Icon]) => (
            <button key={v} onClick={() => setTheme(v)} className={cn("flex flex-col items-center gap-2 rounded-md border p-3 text-sm transition-colors hover:bg-accent/40", theme === v && "border-primary bg-primary/5")}>
              <Icon className="h-5 w-5" />{label}
            </button>
          ))}
        </div>
      </Card>
    </div>
  );
}

function NotifyTab() {
  const s = useSettings();
  const toast = useToast();
  const test = useMutation({ mutationFn: () => post("/api/v1/settings/telegram/test"), onSuccess: () => toast.success("测试消息已发送"), onError: (e) => toast.fromError(e, "发送失败") });
  if (s.q.isLoading) return <Spinner />;
  return (
    <Card className="max-w-2xl p-4 sm:p-5">
      <p className="mb-3 text-sm leading-6 text-muted-foreground">会推：agent 离线/恢复、配置下发失败、服务器流量到 {s.value("quota.alert_percent") || "80"}%、服务器配额用尽、分享用尽、证书快到期、订阅同步失败。</p>
      <div className="grid gap-4">
        <Field label="Bot Token" hint="从 @BotFather 获取；保存后掩码显示"><Input className="mono" value={s.value("telegram.bot_token")} onChange={(e) => s.set("telegram.bot_token", e.target.value)} placeholder="123456:ABC-DEF..." /></Field>
        <Field label="Chat ID" hint="个人或群组 ID；可用 @userinfobot 查询"><Input className="mono" value={s.value("telegram.chat_id")} onChange={(e) => s.set("telegram.chat_id", e.target.value)} /></Field>
        <div className="flex flex-wrap items-center gap-4">
          <Switch checked={s.value("telegram.daily_report") === "1"} onChange={(v) => s.set("telegram.daily_report", v ? "1" : "0")} label="每日流量日报" />
          <Field label="发送时刻 (0-23 时)"><Input type="number" min={0} max={23} className="w-24" value={s.value("telegram.daily_hour")} onChange={(e) => s.set("telegram.daily_hour", e.target.value)} /></Field>
        </div>
      </div>
      <div className="mt-4 flex justify-between">
        <Button variant="outline" onClick={() => test.mutate()} loading={test.isPending} disabled={s.dirty}><Send className="h-4 w-4" /> 发送测试消息</Button>
        <Button onClick={() => s.save.mutate()} loading={s.save.isPending} disabled={!s.dirty}><Save className="h-4 w-4" /> 保存</Button>
      </div>
      {s.dirty && <p className="mt-2 text-right text-xs text-muted-foreground">先保存再测试</p>}
    </Card>
  );
}

function RetentionTab() {
  const s = useSettings();
  if (s.q.isLoading) return <Spinner />;
  const rows: [string, string, string][] = [
    ["traffic.sample_retention_hours", "速率采样（小时）", "每 30s 一条，用于 24h 速率曲线；默认 48"],
    ["traffic.hourly_retention_days", "小时聚合（天）", "默认 14；天聚合永久保留（很小）"],
    ["connlog.retention_days", "连接日志原始事件（天）", "默认 7；日志量大时建议 3"],
    ["connlog.aggregate_retention_days", "连接日志域名日聚合（天）", "默认 90"],
    ["access_log.retention_days", "订阅访问日志（天）", "默认 30"],
  ];
  return (
    <Card className="max-w-2xl p-4 sm:p-5">
      <p className="mb-3 text-sm text-muted-foreground">清理任务每小时执行；缩短保留期会在下一次清理时立刻删除超期数据。连接日志量大时把原始事件降到 3 天，日聚合可留久一点。</p>
      <div className="mb-4">
        <Switch checked={s.value("connlog.self_enabled") !== "0"} onChange={(v) => s.set("connlog.self_enabled", v ? "1" : "0")} label="记录自用节点连接（关闭后只记开启了日志的分享）" />
      </div>
      <div className="grid gap-4">
        {rows.map(([k, label, hint]) => <Field key={k} label={label} hint={hint}><Input type="number" min={1} value={s.value(k)} onChange={(e) => s.set(k, e.target.value)} /></Field>)}
      </div>
      <SaveBar s={s} />
    </Card>
  );
}

interface CoreChannel {
  default: string;
  latest: string;
  versions: { version: string; latest?: boolean; prerelease?: boolean; published_at?: string }[];
  source?: string;
  error?: string;
}

function VersionSelect({ value, onChange, channel, loading }: { value: string; onChange: (v: string) => void; channel?: CoreChannel; loading?: boolean }) {
  const opts: { value: string; label: string }[] = [{ value: "", label: channel?.default ? `内置默认（${channel.default}）` : "内置默认" }];
  for (const v of channel?.versions ?? []) {
    const bits = [v.version];
    if (v.latest && !v.prerelease) bits.push("最新稳定");
    if (v.prerelease) bits.push("预发布");
    if (v.published_at) bits.push(v.published_at);
    opts.push({ value: v.version, label: bits.join(" · ") });
  }
  if (value && !opts.some((o) => o.value === value)) opts.push({ value, label: `${value}（当前）` });
  return (
    <Select value={value} onChange={(e) => onChange(e.target.value)} disabled={loading}>
      {loading && opts.length <= 1 ? <option value={value}>正在拉取上游版本…</option> : opts.map((o) => <option key={o.value || "default"} value={o.value}>{o.label}</option>)}
    </Select>
  );
}

function CoresTab() {
  const s = useSettings();
  const cat = useQuery({ queryKey: ["core-versions"], queryFn: () => get<{ singbox: CoreChannel; snell: CoreChannel; mita: CoreChannel }>("/api/v1/settings/core-versions"), staleTime: 60 * 60 * 1000 });
  if (s.q.isLoading) return <Spinner />;
  return (
    <div className="grid items-stretch gap-4 lg:grid-cols-2">
    <Card className="flex min-w-0 flex-col p-4 sm:p-5">
      <h2 className="mb-2 text-sm font-semibold">版本选择</h2>
      <p className="mb-3 text-sm leading-6 text-muted-foreground">下拉从 GitHub / Surge 拉取官方版本（约 6 小时刷新一次）。选中并保存才会下发。升级面板保留已锁定版本；sing-box 选择默认版本并保存后，也会锁定为当次具体版本。</p>
      <div className="grid gap-4">
        <Field label="sing-box" hint={cat.data?.singbox.error ? `上游暂不可用，已用备份列表。${cat.data.singbox.error}` : "VLESS / Hy2 / TUIC 走这个内核。"}>
          <VersionSelect value={s.value("core.singbox_version")} onChange={(v) => s.set("core.singbox_version", v)} channel={cat.data?.singbox} loading={cat.isLoading} />
        </Field>
        <Field label="mita（mieru）" hint="默认锁定 3.37.0；切换其他版本需填写对应官方 SHA-256，保存后升级。"><VersionSelect value={s.value("core.mita_version")} onChange={v=>s.set("core.mita_version",v)} channel={cat.data?.mita} loading={cat.isLoading} /></Field>
        <Field label="snell-server" hint={cat.data?.snell.error ? `未能探测 Surge CDN，已用已知版本。` : "只有 Snell 协议才用。v4 兼容 Surge 4 / 小火箭；v5 要 Surge 5。"}>
          <VersionSelect value={s.value("core.snell_version")} onChange={(v) => s.set("core.snell_version", v)} channel={cat.data?.snell} loading={cat.isLoading} />
        </Field>
      </div>
      <details className="mt-4 rounded-xl border border-border/70 px-3 py-2">
        <summary className="cursor-pointer text-sm font-medium text-muted-foreground">高级：下载校验（SHA-256，可留空）</summary>
        <div className="mt-3 grid gap-3">
          <Field label="sing-box SHA-256" hint="amd64=哈希"><Input className="mono" value={s.value("core.singbox_sha256")} onChange={(e) => s.set("core.singbox_sha256", e.target.value)} placeholder="可留空" /></Field>
          <Field label="mita SHA-256" hint="amd64=哈希；默认版本留空使用内置官方校验和。"><Input className="mono" value={s.value("core.mita_sha256")} onChange={e=>s.set("core.mita_sha256",e.target.value)} /></Field>
          <Field label="snell-server SHA-256"><Input className="mono" value={s.value("core.snell_sha256")} onChange={(e) => s.set("core.snell_sha256", e.target.value)} placeholder="可留空" /></Field>
        </div>
      </details>
      <div className="mt-auto"><SaveBar s={s} /></div>
    </Card>
    <Card className="min-w-0 p-4 sm:p-5">
      <CoreUpgradeDetails selectedVersion={s.value("core.singbox_version")} onSelect={v => s.set("core.singbox_version", v)} />
    </Card>
    </div>
  );
}

function GeoIPTab() {
  const s = useSettings();
  const toast = useToast();
  const refreshCountry = useMutation({ mutationFn: () => post("/api/v1/geoip/refresh"), onSuccess: () => toast.success("已按当前地区库刷新入口策略"), onError: (e) => toast.fromError(e, "地区策略刷新失败") });
  const refreshLookup = useMutation({ mutationFn: () => post("/api/v1/geoip/lookup/refresh"), onSuccess: () => toast.success("IP 归属地数据库已刷新"), onError: (e) => toast.fromError(e, "IP 归属地数据库刷新失败") });
  if (s.q.isLoading) return <Spinner />;
  const countryProvider = s.value("geoip.country_provider") || "dbip-country-lite";
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card className="p-4 sm:p-5">
        <CardHeader className="p-0"><CardTitle>节点入口地区库</CardTitle><p className="mt-1 text-sm leading-6 text-muted-foreground">用于“拒绝指定国家 / 地区”策略。控制端把国家地址段固定成版本后下发到节点，不会逐连接上传客户端 IP。</p></CardHeader>
        <div className="mt-4 grid gap-4">
          <Field label="数据源"><Select value={countryProvider} onChange={e => s.set("geoip.country_provider", e.target.value)}><option value="dbip-country-lite">DB-IP Country Lite（内置，无需账号）</option><option value="maxmind-geolite2-country">MaxMind GeoLite2 Country（需要账号与 License Key）</option></Select></Field>
          {countryProvider === "maxmind-geolite2-country" && <>
            <Field label="MaxMind Account ID" hint="只用于控制端从 MaxMind 官方地址下载 GeoLite2 Country CSV。"><Input className="mono" value={s.value("geoip.maxmind_account_id")} onChange={e => s.set("geoip.maxmind_account_id", e.target.value)} /></Field>
            <Field label="MaxMind License Key" hint="按密码保存并掩码显示；不会写入节点配置。"><Input className="mono" type="password" value={s.value("geoip.maxmind_license_key")} onChange={e => s.set("geoip.maxmind_license_key", e.target.value)} placeholder="留空保留当前 key" /></Field>
          </>}
          <div className="flex flex-wrap gap-2"><Button variant="outline" onClick={() => refreshCountry.mutate()} loading={refreshCountry.isPending} disabled={s.dirty}><RefreshCw className="h-4 w-4" />按当前数据刷新已启用策略</Button></div>
          <p className="text-xs leading-5 text-muted-foreground">切换数据源只改变后续预览使用的地址库；现有节点策略仍保留原版本，点击刷新后才会重新物化并发布。国家级归属存在误差，不能识别被中转隐藏的原始客户端地区。</p>
        </div>
      </Card>
      <Card className="p-4 sm:p-5">
        <CardHeader className="p-0"><CardTitle>连接日志 IP 归属地</CardTitle><p className="mt-1 text-sm leading-6 text-muted-foreground">用于连接日志和节点列表的 IP 地点展示。默认使用本地 ip2region 数据库。</p></CardHeader>
        <div className="mt-4 grid gap-4">
          <Switch checked={s.value("geoip.online_enabled") === "1"} onChange={v => s.set("geoip.online_enabled", v ? "1" : "0")} label="允许在线 IP 归属查询" />
          <p className="-mt-2 text-xs leading-5 text-amber-700 dark:text-amber-300">开启后，控制端可能把待查询的公网客户端 IP 发送给第三方服务；关闭后只使用本地数据库和已有缓存。</p>
          <Field label="IPv4 ip2region 镜像" hint="HTTPS 地址；可填写自托管镜像。留空使用内置官方镜像。"><Input className="mono" value={s.value("geoip.ip2region_v4_mirror")} onChange={e => s.set("geoip.ip2region_v4_mirror", e.target.value)} placeholder="留空使用内置镜像" /></Field>
          <Field label="IPv6 ip2region 镜像" hint="HTTPS 地址；可填写自托管镜像。留空使用内置官方镜像。"><Input className="mono" value={s.value("geoip.ip2region_v6_mirror")} onChange={e => s.set("geoip.ip2region_v6_mirror", e.target.value)} placeholder="留空使用内置镜像" /></Field>
          <div className="flex flex-wrap gap-2"><Button variant="outline" onClick={() => refreshLookup.mutate()} loading={refreshLookup.isPending} disabled={s.dirty}><RefreshCw className="h-4 w-4" />刷新本地数据库</Button></div>
          <p className="text-xs leading-5 text-muted-foreground">镜像文件必须是受支持的 ip2region XDB，下载后会校验格式；不会执行镜像中的脚本或命令。</p>
        </div>
      </Card>
      <div className="lg:col-span-2"><SaveBar s={s} /></div>
    </div>
  );
}

function SecurityTab() {
  const s = useSettings();
  const qc = useQueryClient();
  const toast = useToast();
  const bans = useQuery({ queryKey: ["bans"], queryFn: () => get<BanRule[]>("/api/v1/bans") });
  const access = useQuery({ queryKey: ["access-log"], queryFn: () => get<AccessLog[]>("/api/v1/access-log?limit=100") });
  const [add, setAdd] = React.useState(false);
  const [f, setF] = React.useState({ kind: "ip", value: "", reason: "" });
  const [confirmDel, setConfirmDel] = React.useState<BanRule | null>(null);
  const create = useMutation({ mutationFn: () => post<BanRule>("/api/v1/bans", f), onSuccess: () => { toast.success("已添加封禁"); setAdd(false); setF({ kind: "ip", value: "", reason: "" }); qc.invalidateQueries({ queryKey: ["bans"] }); }, onError: (e) => toast.fromError(e) });
  const remove = useMutation({ mutationFn: (id: number) => del(`/api/v1/bans/${id}`), onSuccess: () => { setConfirmDel(null); qc.invalidateQueries({ queryKey: ["bans"] }); }, onError: (e) => toast.fromError(e) });
  const toggle = useMutation({ mutationFn: (b: BanRule) => put(`/api/v1/bans/${b.id}`, { ...b, enabled: !b.enabled }), onSuccess: () => qc.invalidateQueries({ queryKey: ["bans"] }), onError: (e) => toast.fromError(e) });
  if (s.q.isLoading) return <Spinner />;
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <div className="space-y-4">
        <Card className="p-4 sm:p-5">
          <Field label="订阅端点限速（每 IP 每分钟次数）" hint="超过返回 429；同一 token 每分钟也受限"><Input type="number" min={1} value={s.value("security.subscription_rate_per_min")} onChange={(e) => s.set("security.subscription_rate_per_min", e.target.value)} /></Field>
          <p className="mt-3 text-xs text-muted-foreground">其他内置防护：登录失败限速、订阅 token 仅存哈希、agent 令牌一次性注册、CSRF 同源 Cookie。管理面板建议放在 Cloudflare 后并仅开放到自己的 IP。</p>
          <SaveBar s={s} />
        </Card>
        <Card>
          <CardHeader className="flex-row items-center justify-between"><CardTitle>封禁规则</CardTitle><Button size="sm" variant="outline" onClick={() => setAdd(true)}><Plus className="h-4 w-4" /> 添加</Button></CardHeader>
          <CardContent>
            {!bans.data?.length ? <p className="text-sm text-muted-foreground">无。可按 IP、CIDR 或 User-Agent 关键字拒绝订阅访问。</p> : (
              <>
                <div className="space-y-2 md:hidden">
                  {bans.data.map((b) => (
                    <div key={b.id} className="rounded-xl border border-border/60 bg-muted/20 p-3 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <Badge variant="outline">{b.kind}</Badge>
                          <span className="mono truncate font-medium">{b.value}</span>
                        </div>
                        <Button size="icon" variant="ghost" className="text-red-500" onClick={() => setConfirmDel(b)} aria-label="删除封禁规则"><Trash2 className="h-4 w-4" /></Button>
                      </div>
                      {b.reason && <p className="mt-1 text-muted-foreground">{b.reason}</p>}
                      <div className="mt-2 border-t border-border/60 pt-2">
                        <Switch checked={b.enabled} onChange={() => toggle.mutate(b)} label={b.enabled ? "已启用" : "已禁用"} />
                      </div>
                    </div>
                  ))}
                </div>
                <div className="hidden md:block">
                  <Table>
                    <thead><tr className="border-b"><Th>类型</Th><Th>值</Th><Th>原因</Th><Th>启用</Th><Th></Th></tr></thead>
                    <tbody>{bans.data.map((b) => <Tr key={b.id}><Td><Badge variant="outline">{b.kind}</Badge></Td><Td className="mono text-xs">{b.value}</Td><Td className="text-xs text-muted-foreground">{b.reason}</Td><Td><Switch checked={b.enabled} onChange={() => toggle.mutate(b)} /></Td><Td className="text-right"><Button size="icon" variant="ghost" className="text-red-500" onClick={() => setConfirmDel(b)}><Trash2 className="h-4 w-4" /></Button></Td></Tr>)}</tbody>
                  </Table>
                </div>
              </>
            )}
          </CardContent>
        </Card>
      </div>
      <Card>
        <CardHeader><CardTitle>最近订阅访问</CardTitle></CardHeader>
        <CardContent>
          {access.isLoading ? <Spinner /> : !access.data?.length ? <p className="text-sm text-muted-foreground">无</p> : (
            <div className="max-h-128 overflow-auto">
              <div className="space-y-2 md:hidden">
                {access.data.map((l) => (
                  <div key={l.id} className="flex items-center justify-between gap-2 rounded-xl border border-border/60 bg-muted/20 p-3 text-xs">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="mono font-medium">{l.ip}</span>
                        <Badge variant={l.status === 200 ? "success" : "destructive"}>{l.status}</Badge>
                      </div>
                      <p className="mt-1 text-muted-foreground">{fmtDate(l.ts)} · {l.format}</p>
                    </div>
                    <Button size="sm" variant="outline" title="封禁此 IP" onClick={() => { setF({ kind: "ip", value: l.ip, reason: "来自访问日志" }); setAdd(true); }}>封禁</Button>
                  </div>
                ))}
              </div>
              <div className="hidden md:block">
                <Table>
                  <thead><tr className="border-b"><Th>时间</Th><Th>IP</Th><Th>格式</Th><Th>状态</Th><Th></Th></tr></thead>
                  <tbody>{access.data.map((l) => (
                    <Tr key={l.id}>
                      <Td className="whitespace-nowrap text-xs">{fmtDate(l.ts)}</Td>
                      <Td className="mono text-xs">{l.ip}</Td>
                      <Td className="text-xs">{l.format}</Td>
                      <Td><Badge variant={l.status === 200 ? "success" : "destructive"}>{l.status}</Badge></Td>
                      <Td className="text-right"><Button size="sm" variant="ghost" title="封禁此 IP" onClick={() => { setF({ kind: "ip", value: l.ip, reason: "来自访问日志" }); setAdd(true); }}>封禁</Button></Td>
                    </Tr>
                  ))}</tbody>
                </Table>
              </div>
            </div>
          )}
        </CardContent>
      </Card>
      <Dialog open={add} onClose={() => setAdd(false)} title="添加封禁" footer={<><Button variant="outline" onClick={() => setAdd(false)}>取消</Button><Button onClick={() => create.mutate()} loading={create.isPending}>添加</Button></>}>
        <div className="grid gap-3">
          <Field label="类型"><Select value={f.kind} onChange={(e) => setF({ ...f, kind: e.target.value })}><option value="ip">IP</option><option value="cidr">CIDR</option><option value="ua">User-Agent 包含</option></Select></Field>
          <Field label="值"><Input className="mono" value={f.value} onChange={(e) => setF({ ...f, value: e.target.value })} placeholder={f.kind === "cidr" ? "1.2.3.0/24" : f.kind === "ua" ? "python-requests" : "1.2.3.4"} /></Field>
          <Field label="原因"><Input value={f.reason} onChange={(e) => setF({ ...f, reason: e.target.value })} /></Field>
        </div>
      </Dialog>
      <Confirm open={!!confirmDel} onClose={() => setConfirmDel(null)} onConfirm={() => confirmDel && remove.mutate(confirmDel.id)} destructive title="删除封禁规则？" />
    </div>
  );
}

function AuditTab() {
  const q = useQuery({ queryKey: ["audit"], queryFn: () => get<AuditEvent[]>("/api/v1/audit?limit=200") });
  return (
    <Card>
      <CardContent className="pt-4">
        {q.isLoading ? <Spinner /> : !q.data?.length ? <p className="text-sm text-muted-foreground">无记录</p> : (
          <>
            <div className="space-y-2 md:hidden">
              {q.data.map((e) => (
                <div key={e.id} className="rounded-xl border border-border/60 bg-muted/20 p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <Code>{e.action}</Code>
                    <span className="text-muted-foreground">{fmtDate(e.ts)}</span>
                  </div>
                  <p className="mt-1.5 break-all font-medium">{e.target || "—"}</p>
                  <p className="mt-1 text-muted-foreground">{e.username || "—"} · <span className="mono">{e.ip}</span></p>
                  {e.detail ? <pre className="mono mt-1.5 whitespace-pre-wrap break-all rounded-lg bg-card p-2 text-2xs leading-snug text-muted-foreground">{JSON.stringify(e.detail)}</pre> : null}
                </div>
              ))}
            </div>
            <div className="hidden md:block">
              <Table>
                <thead><tr className="border-b"><Th>时间</Th><Th>用户</Th><Th>操作</Th><Th>对象</Th><Th>详情</Th><Th>IP</Th></tr></thead>
                <tbody>{q.data.map((e) => (
                  <Tr key={e.id}>
                    <Td className="whitespace-nowrap text-xs">{fmtDate(e.ts)}</Td>
                    <Td className="text-xs">{e.username || "—"}</Td>
                    <Td><Code>{e.action}</Code></Td>
                    <Td className="max-w-[16rem] break-all text-xs">{e.target}</Td>
                    <Td className="max-w-md text-xs text-muted-foreground">{e.detail ? <pre className="mono whitespace-pre-wrap break-all text-2xs leading-snug">{JSON.stringify(e.detail)}</pre> : ""}</Td>
                    <Td className="mono text-xs text-muted-foreground">{e.ip}</Td>
                  </Tr>
                ))}</tbody>
              </Table>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

interface SystemStatus {
  version: string; go: string; started_at: string; uptime_sec: number; goroutines: number; heap_bytes: number; data_dir: string; data_bytes?: number;
  jobs?: Record<string, { interval_sec: number; last_run?: string; error?: string }>;
  connlog?: Record<string, number>;
}

const JOB_LABEL: Record<string, string> = {
  agent_watch: "agent 在线检查",
  backup: "数据库备份",
  daily_report: "Telegram 日报",
  desired_refresh: "期望状态刷新",
  external_sync: "外部订阅同步",
  forward_failover: "转发故障切换检查",
  ipv6_endpoint_dns: "IPv6 访问地址解析",
  network_operations: "网络变更下发",
  retention: "过期数据清理",
  share_tick: "分享配额 / 到期",
};

function jobInterval(sec: number): string {
  if (sec < 60) return `${sec} 秒`;
  if (sec % 3600 === 0) return `${sec / 3600} 小时`;
  if (sec % 60 === 0) return `${sec / 60} 分钟`;
  return fmtDuration(sec);
}

function SystemTab() {
  const q = useQuery({ queryKey: ["system"], queryFn: () => get<SystemStatus>("/api/v1/system/status"), refetchInterval: 15000 });
  if (q.isLoading || !q.data) return <Spinner />;
  const d = q.data;
  const jobs = Object.entries(d.jobs ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const facts: [string, React.ReactNode][] = [
    ["版本", d.version],
    ["Go", d.go],
    ["运行时间", `${fmtDuration(d.uptime_sec)}（自 ${fmtDate(d.started_at)}）`],
    ["堆内存", `${fmtBytes(d.heap_bytes)} · ${d.goroutines} goroutines`],
    ["数据目录", <span className="mono text-xs">{d.data_dir}{d.data_bytes ? `（${fmtBytes(d.data_bytes)}）` : ""}</span>],
  ];
  if (d.connlog) facts.push(["连接日志库", `${fmtBytes(d.connlog.db_bytes)} · ${d.connlog.raw_events?.toLocaleString()} 条`]);
  return (
    <Card className="p-5 sm:p-6">
      <div className="grid gap-x-10 gap-y-2 sm:grid-cols-2">
        {facts.map(([k, v]) => (
          <div key={k} className="grid grid-cols-[6.5rem_minmax(0,1fr)] items-baseline gap-3 text-sm">
            <span className="text-muted-foreground">{k}</span>
            <span className="min-w-0 break-all">{v}</span>
          </div>
        ))}
      </div>
      <p className="mt-4 text-xs leading-5 text-muted-foreground">备份在数据目录：<Code>ctlvps.db</Code>、<Code>connlog.db</Code>，每日快照进 <Code>backups/</Code>，留 7 份。</p>
      <h3 className="mb-3 mt-8 text-base font-bold">后台任务</h3>
      {!jobs.length ? <p className="text-sm text-muted-foreground">无</p> : (
        <>
          <div className="space-y-2 md:hidden">
            {jobs.map(([name, j]) => (
              <div key={name} className="rounded-xl border border-border/60 bg-muted/20 p-3 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold text-foreground">{JOB_LABEL[name] ?? name}</span>
                  <span className="text-muted-foreground">每 {jobInterval(j.interval_sec)}</span>
                </div>
                <p className="mt-1 text-muted-foreground">上次运行：{j.last_run ? fmtDate(j.last_run) : "—"}</p>
                {j.error && <p className="mt-1 break-all text-red-500">{j.error}</p>}
              </div>
            ))}
          </div>
          <div className="hidden md:block">
            <Table>
              <thead><tr className="border-b"><Th>任务</Th><Th>周期</Th><Th>上次运行</Th><Th>错误</Th></tr></thead>
              <tbody>{jobs.map(([name, j]) => (
                <Tr key={name}>
                  <Td className="text-sm">{JOB_LABEL[name] ?? name}</Td>
                  <Td className="text-sm text-muted-foreground">{jobInterval(j.interval_sec)}</Td>
                  <Td className="text-sm text-muted-foreground">{j.last_run ? fmtDate(j.last_run) : "—"}</Td>
                  <Td className="text-sm text-red-500">{j.error || "—"}</Td>
                </Tr>
              ))}</tbody>
            </Table>
          </div>
        </>
      )}
    </Card>
  );
}
