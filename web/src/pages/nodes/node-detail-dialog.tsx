import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, Trash2, Pencil, QrCode, RotateCcw, Link2, Unlink } from "lucide-react";
import { del, get, post, put } from "@/lib/api";
import type { Node, ResolveStrategy, Series } from "@/lib/types";
import { RESOLVE_STRATEGY_LABELS } from "@/lib/types";
import { copyText, fmtDate, PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Badge, Button, Confirm, Dialog, Select, Spinner, Pre, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { SettingImpactConfirm, useSettingImpactGuard } from "@/components/setting-impact";
import { TrafficIO } from "@/components/traffic-ways";
import { TrafficBars } from "@/components/charts";
import { NodeNetworkSummary } from "@/components/node-network";
import { useIsAdmin } from "@/lib/auth";
import { ProtocolBadge, SourceBadge } from "@/pages/nodes/badges";
import { NodeEditDialog } from "@/pages/nodes/node-edit-dialog";
import { QR } from "@/pages/nodes/qr";

// 受管部署节点对服务器出口解析策略的覆盖；留空继承服务器。
function NodeResolveStrategy({ node }: { node: Node }) {
  const qc = useQueryClient();
  const toast = useToast();
  const own = node.resolve_strategy ?? "";
  const effective = node.effective_resolve_strategy;
  const snell = node.core === "snell";
  // 服务器的仅 IPv4 是硬限制，覆盖节点自己的设置。
  const restricted = effective === "ipv4_only" && own !== "ipv4_only";
  const m = useMutation({
    mutationFn: (value: string) => put<Node>(`/api/v1/nodes/${node.id}/resolve-strategy`, { resolve_strategy: value }),
    onSuccess: (_, value) => {
      toast.success(value ? "已保存，等待服务器应用配置" : "已恢复为跟随服务器，等待服务器应用配置");
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });
  // 同一 sing-box 进程的其他节点或转发会随之重启时，先确认。
  const guard = useSettingImpactGuard<string>(m.mutate);
  const busy = m.isPending || guard.checking;
  const choose = (value: string) => void guard.request(`/api/v1/nodes/${node.id}/resolve-strategy/preview`, { resolve_strategy: value }, value);
  // 一行内的状态说明：跟随时显示服务器当前值，其余只在需要提醒时出现。
  const hint = restricted
    ? own
      ? "服务器已限制为仅 IPv4，此设置暂不生效"
      : "服务器已限制为仅 IPv4，不能单独设置"
    : !own
      ? effective
        ? `当前：${RESOLVE_STRATEGY_LABELS[effective]}`
        : snell
          ? "Snell 只能关闭 IPv6"
          : ""
      : own === "ipv6_only"
        ? "没有 IPv6 记录的网站会打不开"
        : "";
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <span className="font-medium text-muted-foreground" title="只影响这个节点访问域名时用 IPv4 还是 IPv6，不改变入口和订阅；整台服务器的默认值在「编辑服务器」里设置。">域名解析</span>
      {/* 与同卡片「快捷换端口」一致的描边小按钮。 */}
      <Select className="h-8 w-auto gap-1.5 rounded-full border-border bg-card px-3 py-0 text-xs font-medium text-foreground hover:bg-accent sm:h-8 sm:text-xs [&>svg]:h-3.5 [&>svg]:w-3.5 [&>svg]:text-foreground" aria-label="本节点域名解析" value={own} disabled={busy || (restricted && !own)} onChange={(e) => choose(e.target.value)}>
        <option value="">跟随服务器</option>
        {(Object.keys(RESOLVE_STRATEGY_LABELS) as ResolveStrategy[]).map((v) => (
          <option key={v} value={v} disabled={v !== own && (restricted || (snell && (v === "prefer_ipv6" || v === "ipv6_only")))}>{RESOLVE_STRATEGY_LABELS[v]}</option>
        ))}
      </Select>
      {hint && <span className="text-muted-foreground">{hint}</span>}
      <SettingImpactConfirm preview={guard.preview} subject={`修改节点「${node.name}」的域名解析`} onClose={guard.cancel} onConfirm={guard.confirm} />
    </div>
  );
}

export function NodeDetailDialog({
  node: initialNode,
  onClose,
  onQuickChain,
  onEditChain,
  onUnchain,
}: {
  node: Node | null;
  onClose: () => void;
  onQuickChain?: (n: Node) => void;
  onEditChain?: (n: Node) => void;
  onUnchain?: (n: Node) => void;
}) {
  const qc = useQueryClient();
  const isAdmin = useIsAdmin();
  const detail = useQuery({ queryKey: ["nodes", initialNode?.id, "detail"], queryFn: () => get<Node>(`/api/v1/nodes/${initialNode!.id}`), enabled: isAdmin && !!initialNode && initialNode.source === "deployed" });
  const node = detail.data ?? initialNode;
  const toast = useToast();
  const [edit, setEdit] = React.useState(false);
  const [pendingReceipt, setPendingReceipt] = React.useState("");
  const [confirmDel, setConfirmDel] = React.useState(false);
  const [confirmRegen, setConfirmRegen] = React.useState(false);
  const [showQR, setShowQR] = React.useState(true);
  const [configTab, setConfigTab] = React.useState("uri");
  const [trafficDays, setTrafficDays] = React.useState(30);
  React.useEffect(() => {
    setPendingReceipt("");
    setEdit(false);
    setConfigTab("uri");
  }, [initialNode?.id]);
  const uri = useQuery({ queryKey: ["nodes", node?.id, "uri"], queryFn: () => get<{ uri: string; clash?: Record<string, unknown>; surge: string; wireguard?: string; singbox?: Record<string, unknown>; singbox_endpoint?: Record<string, unknown> }>(`/api/v1/nodes/${node!.id}/uri`), enabled: !!node && node.ipv6_ingress_ready !== false && node.source !== "chain" });
  const traffic = useQuery({ queryKey: ["nodes", node?.id, "traffic", trafficDays], queryFn: () => get<Series>(`/api/v1/nodes/${node!.id}/traffic?days=${trafficDays}`), refetchInterval: 30000, enabled: !!node && node.source === "deployed" });
  const delM = useMutation({
    mutationFn: () => del(`/api/v1/nodes/${node!.id}`),
    onSuccess: () => {
      const deletedId = node!.id;
      toast.success("已删除");
      onClose();
      qc.removeQueries({ queryKey: ["nodes", deletedId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["servers"] });
    },
    onError: (e) => toast.fromError(e),
  });
  const regen = useMutation({ mutationFn: () => post(`/api/v1/nodes/${node!.id}/regenerate`), onSuccess: () => { toast.success("凭据已重置，订阅将自动更新"); setConfirmRegen(false); qc.invalidateQueries({ queryKey: ["nodes"] }); }, onError: (e) => toast.fromError(e) });
  const toggle = useMutation({ mutationFn: (enabled: boolean) => put(`/api/v1/nodes/${node!.id}`, { enabled }), onSuccess: () => { qc.invalidateQueries({ queryKey: ["nodes"] }); }, onError: (e) => toast.fromError(e) });
  if (!node) return null;

  // 按当前协议实际返回的配置项组装格式标签页，避免出现空白分栏。
  const configTabs: { value: string; label: string; text: string; wrap: boolean }[] = [];
  if (uri.data) {
    if (uri.data.uri) configTabs.push({ value: "uri", label: "分享链接", text: uri.data.uri, wrap: true });
    if (uri.data.clash) {
      configTabs.push({
        value: "clash",
        label: ["ssh", "wireguard", "mieru"].includes(node.protocol) ? "mihomo" : "Clash / mihomo",
        text: JSON.stringify(uri.data.clash, null, 2),
        wrap: false,
      });
    }
    if (uri.data.surge) configTabs.push({ value: "surge", label: "Surge", text: uri.data.surge, wrap: true });
    if (uri.data.singbox || uri.data.singbox_endpoint) {
      configTabs.push({
        value: "singbox",
        label: uri.data.singbox_endpoint ? "sing-box 1.11+" : "sing-box",
        text: JSON.stringify(uri.data.singbox_endpoint ?? uri.data.singbox, null, 2),
        wrap: false,
      });
    }
    if (uri.data.wireguard) configTabs.push({ value: "wireguard", label: "WireGuard", text: uri.data.wireguard, wrap: false });
  }
  const activeTab = configTabs.find((t) => t.value === configTab) ?? configTabs[0];

  return (
    <>
      <Dialog open={!!node && !edit} onClose={onClose} title={node.name} description={`${PROTOCOL_LABELS[node.protocol] ?? node.protocol} · ${node.server}:${node.port}`} wide
        footer={
          <>
            {!node.share_id && <Button variant="ghost" className="text-red-500" onClick={() => setConfirmDel(true)}><Trash2 className="h-4 w-4" /> 删除</Button>}
            {!node.revoked && node.source !== "chain" && onQuickChain && (
              <Button variant="outline" onClick={() => { onClose(); onQuickChain(node); }}>
                <Link2 className="h-4 w-4" /> 设为链式
              </Button>
            )}
            {!node.revoked && node.source === "chain" && onEditChain && (
              <Button variant="outline" onClick={() => { onClose(); onEditChain(node); }}>
                <Link2 className="h-4 w-4" /> 改前置
              </Button>
            )}
            {!node.revoked && node.source === "chain" && onUnchain && (
              <Button variant="outline" className="text-red-500 hover:text-red-600" onClick={() => { onClose(); onUnchain(node); }}>
                <Unlink className="h-4 w-4" /> 解除链式
              </Button>
            )}
            {node.source === "deployed" && <Button variant="outline" onClick={() => setConfirmRegen(true)}><RotateCcw className="h-4 w-4" /> 重置凭据</Button>}
            <Button variant="outline" onClick={() => toggle.mutate(!node.enabled)} loading={toggle.isPending}>{node.enabled ? "禁用" : "启用"}</Button>
            <Button onClick={() => setEdit(true)}><Pencil className="h-4 w-4" /> 编辑</Button>
          </>
        }>
        <div className="mb-4 space-y-2">
          <div className="flex flex-wrap gap-2"><SourceBadge n={node} /><ProtocolBadge p={node.protocol} />{node.core && node.source === "deployed" && <Badge variant="outline">内核 {node.core}</Badge>}{node.chain_front_name && <Badge variant="info">经 {node.chain_front_name}</Badge>}{node.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}</div>
          <p className="text-xs text-muted-foreground">创建于 {fmtDate(node.created_at)}</p>
        </div>
        {node.ipv6_ingress_ready !== undefined && <p className="mb-3 text-sm text-muted-foreground">
          {node.ipv6_ingress_ready ? "仅 IPv6 入口已应用" : "仅 IPv6 入口尚未就绪，应用确认后可导出连接"}
        </p>}
        {isAdmin && node.source === "deployed" && node.server_id && (
          <NodeNetworkSummary key={node.id} nodeID={node.id} serverID={node.server_id} onNavigate={onClose} externalReceipt={pendingReceipt} extra={!node.revoked && <NodeResolveStrategy node={node} />} />
        )}
        <div className="space-y-4">
          {node.source === "chain" && (
            <section className="rounded-xl border bg-muted/20 p-4 text-sm text-muted-foreground">
              此节点为链式代理节点{node.chain_front_name ? `（经 ${node.chain_front_name} 前置）` : ""}，依赖前置节点一起通过订阅导出（Clash / mihomo、sing-box、Surge 等），不支持单独生成分享链接。
            </section>
          )}
          {uri.data && (
            <section className="space-y-3 rounded-xl border bg-muted/20 p-4" aria-label="节点连接配置">
              <div className="flex flex-wrap items-center justify-between gap-2">
                {activeTab ? (
                  <Tabs
                    variant="pill"
                    value={activeTab.value}
                    onChange={setConfigTab}
                    items={configTabs.map((t) => ({ value: t.value, label: t.label }))}
                  />
                ) : (
                  <span className="text-sm font-semibold">连接配置</span>
                )}
                {activeTab && (
                  <div className="flex items-center gap-1.5">
                    {activeTab.value === "uri" && (
                      <Button size="sm" variant={showQR ? "secondary" : "outline"} onClick={() => setShowQR((v) => !v)}>
                        <QrCode className="h-3.5 w-3.5" aria-hidden="true" /> 二维码
                      </Button>
                    )}
                    <Button size="sm" variant="outline" onClick={async () => { await copyText(activeTab.text); toast.success("已复制"); }}>
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" /> 复制
                    </Button>
                  </div>
                )}
              </div>

              {!uri.data.uri && (
                <p className="text-xs text-muted-foreground">此协议使用客户端配置，不提供通用分享链接。</p>
              )}

              {activeTab && (
                activeTab.value === "uri" && showQR ? (
                  <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-stretch">
                    <div className="flex min-w-0 flex-col justify-between gap-2.5">
                      <Pre className="whitespace-pre-wrap break-all border border-border/50 bg-card px-3.5 py-3">{activeTab.text}</Pre>
                      <p className="text-xs leading-relaxed text-muted-foreground">
                        使用 Shadowrocket、v2rayN 等客户端扫描右侧二维码，或点击右上角复制链接导入。
                      </p>
                    </div>
                    <div className="flex items-center justify-center self-center rounded-xl border border-border/60 bg-white p-2 sm:h-32 sm:w-32">
                      <QR text={activeTab.text} className="mt-0 w-28 p-0" />
                    </div>
                  </div>
                ) : (
                  <Pre className={cn("border border-border/50 bg-card", activeTab.wrap ? "whitespace-pre-wrap break-all" : "max-h-64")}>
                    {activeTab.text}
                  </Pre>
                )
              )}
            </section>
          )}

          {node.source === "deployed" && (
            <section className="space-y-3 rounded-xl border bg-muted/20 p-4" aria-label="节点流量统计">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-semibold">流量统计</span>
                <Select className="w-36" aria-label="节点流量时间范围" value={trafficDays} onChange={(e) => setTrafficDays(Number(e.target.value))}>
                  {[7, 30, 90].map((d) => <option key={d} value={d}>近 {d} 天流量</option>)}
                </Select>
              </div>
              {traffic.isError ? (
                <p className="text-sm text-destructive">流量加载失败，请稍后重试</p>
              ) : traffic.isLoading ? (
                <Spinner />
              ) : traffic.data?.has_data ? (
                <>
                  <TrafficIO inbound={traffic.data.total_up} outbound={traffic.data.total_down} />
                  <TrafficBars points={traffic.data.points} height={176} />
                  <p className="text-xs text-muted-foreground">仅汇总已采集数据；无记录的日期不代表实际未使用。</p>
                </>
              ) : (
                <p className="text-sm text-muted-foreground">该时间范围暂无用量记录</p>
              )}
            </section>
          )}
        </div>
      </Dialog>
      <NodeEditDialog open={edit} onClose={() => setEdit(false)} node={node} onOperationCreated={(id) => setPendingReceipt(id)} />
      <Confirm open={confirmDel} onClose={() => setConfirmDel(false)} onConfirm={() => delM.mutate()} loading={delM.isPending} destructive title="删除节点？" description={node.source === "deployed" ? "该节点会从服务器上撤下，使用它的订阅将不再包含它。" : "使用它的订阅将不再包含它。"} />
      <Confirm open={confirmRegen} onClose={() => setConfirmRegen(false)} onConfirm={() => regen.mutate()} loading={regen.isPending} title="重置凭据？" description="将重新生成 UUID/密码/Reality 密钥，服务器应用配置后旧凭据失效；订阅链接不变，请客户端更新订阅。" />
    </>
  );
}
