import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Globe, Plus, Search, Server as ServerIcon, SlidersHorizontal } from "lucide-react";
import { api, get, post, put } from "@/lib/api";
import type { NetworkView, Node, Series, Server } from "@/lib/types";
import {
  NODE_EGRESS_PROTOCOLS,
  canBindNodeNetwork,
  networkOperationID,
  type EgressPreview,
  type EgressProfile,
  type NetworkImpact,
  type NetworkOperation,
  type NetworkReadiness,
  type NodeNetworkPolicy,
} from "@/lib/network";
import { nodeSelectFilters } from "@/lib/node-select-filters";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Dialog, Empty, Field, Input, Select, Spinner, Tabs } from "@/components/ui";
import { ManagedTransitDialog, ManagedTransitPanel } from "@/components/managed-transits";
import { NodeNetwork, defaultNodeNetworkPolicy } from "@/components/node-network";
import { ServerEgress } from "@/components/server-egress";
import { NetworkImpactPreview } from "@/components/network-impact";
import { TrafficIO } from "@/components/traffic-ways";
import { useToast } from "@/components/toast";

type Transit = {
  id: string;
  protocol: "wireguard" | "ss2022";
  updated_at: string;
  entry_server_id: number;
  landing_server_id: number;
  entry_node_id: number;
  landing_node_id: number;
  profile_id: number;
  stage: string;
  hidden: boolean;
  entry_status: string;
  landing_status: string;
  entry_checks?: { code: string; ready: boolean; message: string }[];
};

type RetirePreview = {
  ready: boolean;
  token: string;
  entry: NetworkImpact;
  landing: NetworkImpact;
};

const TRANSIT_STATUSES: Record<string, string> = {
  offline: "离线",
  apply_failed: "应用失败，请查看服务器诊断",
  publish_failed: "发布失败，等待重试",
  publishing: "等待发布",
  waiting: "等待回执",
  applied: "配置已应用",
};

const TRANSIT_STAGES: Record<string, string> = {
  pending_landing: "正在设置落地 VPS",
  pending_entry: "正在设置入口节点",
  applied: "两端已应用",
  stopping_entry: "正在停止入口",
  stopping_landing: "正在清理落地 VPS",
  retired: "已退役",
};

const EGRESS_KIND: Record<EgressProfile["kind"], string> = {
  direct: "指定网卡",
  socks5: "SOCKS5",
  ssh: "SSH",
  wireguard: "WireGuard",
  ss2022: "SS-2022",
  node: "节点落地",
};

const MANAGED_TRANSIT_PROTOCOLS = new Set(["ss", "vless", "trojan", "anytls", "hysteria2", "tuic", "socks5"]);

function TransitUsage({ id }: { id: string }) {
  const q = useQuery({
    queryKey: ["transit-traffic", id],
    queryFn: () => get<Series>(`/api/v1/transits/${id}/traffic`),
    refetchInterval: 30000,
  });
  return q.data ? <TrafficIO inbound={q.data.total_up} outbound={q.data.total_down} /> : null;
}

// 一步选择面板内其他服务器节点（VLESS / Trojan / Hysteria2 / AnyTLS / TUIC / VMess / SS / SOCKS5 等）作为本机节点的服务端出站落地。
function NodeToNodeLandingPanel({
  server,
  entryNode,
  servers,
  onClose,
  onApplied,
}: {
  server: Server;
  entryNode: Node;
  servers: Server[];
  onClose: () => void;
  onApplied: () => void;
}) {
  const toast = useToast();
  const [targetNodeId, setTargetNodeId] = React.useState(0);
  const [blockChecks, setBlockChecks] = React.useState<string[]>([]);
  const [savedProfileHint, setSavedProfileHint] = React.useState<string>("");

  const allNodesQ = useQuery({
    queryKey: ["egress-proxy-node-candidates"],
    queryFn: () => get<Node[]>("/api/v1/nodes"),
  });

  const serverName = (id?: number | null) => (id ? servers.find((s) => s.id === id)?.name ?? `服务器 #${id}` : "外部导入");

  const candidates = React.useMemo(
    () =>
      (allNodesQ.data ?? []).filter(
        (n) =>
          n.enabled &&
          !n.revoked &&
          n.source !== "chain" &&
          n.server_id !== server.id &&
          NODE_EGRESS_PROTOCOLS.has(n.protocol),
      ),
    [allNodesQ.data, server.id],
  );

  const selected = candidates.find((n) => n.id === targetNodeId);

  const applyMutation = useMutation({
    mutationFn: async (target: Node) => {
      setBlockChecks([]);
      setSavedProfileHint("");
      const udp = target.protocol !== "http" && (target.protocol !== "socks5" || target.params?.udp === true);
      const egressBody = {
        operation_id: networkOperationID(),
        expected_revision: 0,
        name: target.name.slice(0, 128),
        kind: "node" as const,
        enabled: true,
        config: {
          node_id: target.id,
          protocol: target.protocol,
          server: target.server,
          server_port: target.port,
          udp,
          family: "dual" as const,
          dns: { transport: (udp ? "udp" : "tcp") as "udp" | "tcp", address: "1.1.1.1", port: 53 },
          outer: { family: "dual" as const, dns: { transport: "udp" as const, address: "1.1.1.1", port: 53 } },
          connect_timeout_seconds: 10,
        },
      };

      const egPreview = await post<EgressPreview>(`/api/v1/servers/${server.id}/egress-profiles/preview`, {
        action: "create",
        expected_revision: egressBody.expected_revision,
        name: egressBody.name,
        kind: egressBody.kind,
        enabled: egressBody.enabled,
        config: egressBody.config,
      });
      if (!egPreview.ready) {
        setBlockChecks(egPreview.issues.length ? egPreview.issues : ["无法创建目标节点出口"]);
        throw new Error(egPreview.issues[0] || "无法创建目标节点出口");
      }
      const createdOp = await post<NetworkOperation>(`/api/v1/servers/${server.id}/egress-profiles`, {
        ...egressBody,
        expected_impact: egPreview.impact.token,
      });

      const basePolicy = defaultNodeNetworkPolicy(entryNode);
      const nextPolicy: NodeNetworkPolicy = {
        ...basePolicy,
        egress_profile_id: createdOp.resource_id,
        egress_revision: createdOp.resource_revision || 1,
      };
      const bindPreview = await post<NetworkReadiness>(`/api/v1/nodes/${entryNode.id}/network/preview`, {
        network: nextPolicy,
        ...(nextPolicy.advertise_mode === "override" ? { advertise_host: entryNode.server } : {}),
      });
      if (!bindPreview.ready) {
        const reasons = (bindPreview.checks ?? []).filter((c) => !c.ready).map((c) => c.message);
        setSavedProfileHint(`已将「${target.name}」保存到本机出口库（#${createdOp.resource_id}），但当前暂不能直接下发到本机节点：`);
        setBlockChecks(reasons.length ? reasons : ["服务器未满足应用条件，请待服务器在线后再在「用已有出口」中一键绑定"]);
        return { bound: false, targetName: target.name };
      }
      if (!bindPreview.impact?.token) {
        throw new Error("控制端未返回绑定影响凭证，请重试");
      }
      await put<NetworkOperation>(`/api/v1/nodes/${entryNode.id}/network`, {
        operation_id: networkOperationID(),
        expected_revision: entryNode.network_revision ?? 0,
        network: bindPreview.network ?? nextPolicy,
        ...(nextPolicy.advertise_mode === "override" ? { advertise_host: entryNode.server } : {}),
        expected_impact: bindPreview.impact.token,
      });
      return { bound: true, targetName: target.name };
    },
    onSuccess: (res) => {
      if (res.bound) {
        toast.success(`已将「${entryNode.name}」的出网落地切换为「${res.targetName}」，等待服务器应用`);
        onApplied();
      } else {
        toast.success(`已保存节点出口「${res.targetName}」到本机出口库`);
      }
    },
    onError: (e) => toast.fromError(e, "应用节点落地失败"),
  });

  return (
    <div className="space-y-4">
      <p className="rounded-xl border bg-muted/25 px-3.5 py-2.5 text-xs text-muted-foreground">
        直接选择自己其他服务器已部署的节点（VLESS、Trojan、Hysteria2、AnyTLS、TUIC、VMess、SS、SOCKS5）或外部导入节点作为服务端出站落地；系统会自动加密编译目标节点的协议与凭据并应用到「{entryNode.name}」，客户端连接配置不变。
      </p>

      <Field label="选择目标落地节点" hint="自动排除当前服务器自己的节点及不支持服务端出站的协议（如 Snell / Mieru）。">
        <Select
          searchable
          quickFilters={nodeSelectFilters(candidates, servers)}
          searchPlaceholder="搜索节点名、服务器名或协议…"
          aria-label="选择其他服务器节点作为落地"
          value={targetNodeId}
          onChange={(e) => {
            setTargetNodeId(Number(e.target.value));
            setBlockChecks([]);
            setSavedProfileHint("");
          }}
        >
          <option value={0}>{allNodesQ.isPending ? "正在加载节点…" : `选择落地节点（共 ${candidates.length} 个可用）`}</option>
          {candidates.map((n) => (
            <option key={n.id} value={n.id}>
              [{n.source === "deployed" ? serverName(n.server_id) : "外部导入"}] {n.name} · {(PROTOCOL_LABELS[n.protocol] ?? n.protocol).toUpperCase()} :{n.port}
            </option>
          ))}
        </Select>
      </Field>

      {selected && (
        <div className="flex flex-wrap items-center gap-2 rounded-xl border bg-muted/30 px-3.5 py-2.5 text-xs">
          <span className="text-muted-foreground">客户端</span>
          <span className="text-muted-foreground">→</span>
          <span className="rounded-md border bg-card px-2 py-0.5 font-medium">{entryNode.name}</span>
          <span className="text-muted-foreground">→</span>
          <span className="rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 font-medium text-emerald-700 dark:text-emerald-300">
            {selected.name}（{(PROTOCOL_LABELS[selected.protocol] ?? selected.protocol).toUpperCase()}）
          </span>
          <span className="text-muted-foreground">→</span>
          <span className="text-muted-foreground">网站</span>
        </div>
      )}

      {(savedProfileHint || blockChecks.length > 0) && (
        <div role="alert" className="space-y-1 rounded-xl border border-amber-500/40 bg-amber-500/5 px-3.5 py-2.5 text-xs">
          {savedProfileHint && <p className="font-medium text-foreground">{savedProfileHint}</p>}
          {blockChecks.map((msg, i) => (
            <p key={i} className="text-amber-700 dark:text-amber-300">• {msg}</p>
          ))}
        </div>
      )}

      <div className="flex flex-wrap justify-end gap-2 border-t pt-3">
        <Button variant="outline" disabled={applyMutation.isPending} onClick={onClose}>取消</Button>
        <Button
          disabled={!selected}
          loading={applyMutation.isPending}
          onClick={() => selected && applyMutation.mutate(selected)}
        >
          保存并应用落地
        </Button>
      </div>
    </div>
  );
}

// 统一的「接落地」视图：按本机节点一行一个展示当前出口，统一整合其他服务器节点落地、受管 VPS 自动隧道与外部代理/网卡落地。
export function ServerLanding({
  server,
  inventory,
  focusNodeId,
  onFocusHandled,
}: {
  server: Server;
  inventory?: NetworkView;
  focusNodeId?: number;
  onFocusHandled?: () => void;
}) {
  const toast = useToast();
  const qc = useQueryClient();

  const [landingDialog, setLandingDialog] = React.useState<{ node: Node; tab: "node" | "managed" | "egress" } | null>(null);
  const [transitDialogNodeId, setTransitDialogNodeId] = React.useState<number | null>(null);
  const [egressLibOpen, setEgressLibOpen] = React.useState(false);
  const [retire, setRetire] = React.useState<Transit | null>(null);
  const [hide, setHide] = React.useState<Transit | null>(null);
  const [showRetired, setShowRetired] = React.useState(false);
  const [nodeSearch, setNodeSearch] = React.useState("");
  const [landingFilter, setLandingFilter] = React.useState<"all" | "bound" | "direct">("all");

  const nodes = useQuery({
    queryKey: ["transit-entry-nodes", server.id],
    queryFn: () => get<Node[]>(`/api/v1/nodes?server_id=${server.id}`),
    refetchInterval: 10000,
  });
  const servers = useQuery({
    queryKey: ["servers"],
    queryFn: () => get<Server[]>("/api/v1/servers"),
  });
  const transits = useQuery({
    queryKey: ["managed-transits", server.id, showRetired],
    queryFn: () => get<Transit[]>(`/api/v1/servers/${server.id}/transits${showRetired ? "?include_hidden=1" : ""}`),
    refetchInterval: 5000,
  });
  const profiles = useQuery({
    queryKey: ["egress-profiles", server.id],
    queryFn: () => get<EgressProfile[]>(`/api/v1/servers/${server.id}/egress-profiles`),
    refetchInterval: 10000,
  });

  const deployedNodes = React.useMemo(
    () => (nodes.data ?? []).filter((n) => n.source === "deployed" && !n.revoked),
    [nodes.data],
  );
  const activeTransits = React.useMemo(
    () => (transits.data ?? []).filter((t) => t.stage !== "retired" && !t.hidden),
    [transits.data],
  );
  const retiredTransits = React.useMemo(
    () => (transits.data ?? []).filter((t) => t.stage === "retired" || t.hidden),
    [transits.data],
  );

  const profileById = React.useMemo(() => new Map((profiles.data ?? []).map((p) => [p.id, p])), [profiles.data]);
  const customProfileCount = React.useMemo(() => (profiles.data ?? []).filter((p) => !p.managed_stage).length, [profiles.data]);
  const transitByNodeId = React.useMemo(() => new Map(activeTransits.map((t) => [t.entry_node_id, t])), [activeTransits]);
  const serverName = (id: number) => servers.data?.find((s) => s.id === id)?.name ?? `服务器 #${id}`;

  const otherEnabledServers = React.useMemo(
    () => (servers.data ?? []).filter((s) => s.id !== server.id && s.enabled),
    [servers.data, server.id],
  );
  const canUseManagedVPS = (n: Node) => n.core === "singbox" && MANAGED_TRANSIT_PROTOCOLS.has(n.protocol) && n.enabled;
  const canBindEgress = (n: Node) => canBindNodeNetwork(n) && n.core === "singbox";

  const openLandingForNode = React.useCallback(
    (n: Node) => {
      const hasProfile = Boolean(n.network?.egress_profile_id);
      if (hasProfile) {
        setLandingDialog({ node: n, tab: "egress" });
      } else {
        setLandingDialog({ node: n, tab: "node" });
      }
    },
    [],
  );

  // 从顶部实时拓扑点「换落地 / 接落地」时自动打开对应节点的统一接落地弹窗
  React.useEffect(() => {
    if (!focusNodeId || !deployedNodes.length) return;
    const matched = deployedNodes.find((n) => n.id === focusNodeId);
    if (matched) {
      if (!transitByNodeId.has(matched.id) && canBindEgress(matched)) {
        openLandingForNode(matched);
      }
      onFocusHandled?.();
    }
  }, [focusNodeId, deployedNodes, transitByNodeId, onFocusHandled, openLandingForNode]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["managed-transits"] });
    void qc.invalidateQueries({ queryKey: ["transit-entry-nodes"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
    void qc.invalidateQueries({ queryKey: ["egress-profiles"] });
  };

  const retry = useMutation({
    mutationFn: (t: Transit) => post(`/api/v1/transits/${t.id}/retry`, { expected_updated_at: t.updated_at }),
    onSuccess: refresh,
    onError: (e) => toast.fromError(e),
  });
  const retirePreview = useMutation({
    mutationFn: (t: Transit) => post<RetirePreview>(`/api/v1/transits/${t.id}/retire-preview`, {}),
    onError: (e) => toast.fromError(e),
  });
  const removeTransit = useMutation({
    mutationFn: () => api(`/api/v1/transits/${retire!.id}`, { method: "DELETE", json: { expected_impact: retirePreview.data!.token } }),
    onSuccess: () => {
      setRetire(null);
      refresh();
      toast.success("已提交停止落地，等待两端清理");
    },
    onError: (e) => toast.fromError(e),
  });
  const visibility = useMutation({
    mutationFn: ({ item, hidden }: { item: Transit; hidden: boolean }) =>
      post<Transit>(`/api/v1/transits/${item.id}/visibility`, { expected_updated_at: item.updated_at, hidden }),
    onSuccess: (_, req) => {
      setHide(null);
      refresh();
      toast.success(req.hidden ? "已从列表移除，可展开历史记录找回" : "已恢复显示");
    },
    onError: (e) => {
      toast.fromError(e);
      refresh();
    },
  });

  return (
    <div className="space-y-4">
      {/* 1. 本机节点落地状态总览（主卡片） */}
      <Card>
        <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
          <div>
            <CardTitle>本机节点出口落地</CardTitle>
            <p className="mt-1 text-sm text-muted-foreground">
              客户端直连本机原节点（或经组网转发进入本机节点）时，改变访问网站的最终出口 IP；支持直接选自己另一台受管服务器自动建隧道，或接入 SOCKS5 / SS-2022 / WireGuard / 本机指定网卡。
            </p>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" onClick={() => setEgressLibOpen(true)}>
              <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
              代理 / 网卡出口库
              {customProfileCount > 0 && <Badge variant="secondary" className="h-5 px-1.5 text-[11px]">{customProfileCount}</Badge>}
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={!deployedNodes.some(canUseManagedVPS)}
              onClick={() => setTransitDialogNodeId(0)}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" /> 用自己服务器落地
            </Button>
          </div>
        </CardHeader>

        <CardContent className="space-y-3">
          {nodes.isPending ? (
            <div className="flex justify-center py-6"><Spinner /></div>
          ) : nodes.isError ? (
            <p role="alert" className="text-sm text-destructive">节点加载失败：{nodes.error.message}</p>
          ) : deployedNodes.length === 0 ? (
            <Empty compact title="这台服务器还没有已部署的节点" description="先到「节点与概览」部署节点，再回来为它接落地。" />
          ) : (
            <div className="space-y-2.5">
              {deployedNodes.length > 5 && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border bg-muted/25 px-3 py-2">
                  <div className="flex flex-wrap items-center gap-1.5 text-xs">
                    {([
                      { id: "all", label: `全部 (${deployedNodes.length})` },
                      { id: "bound", label: `已接落地 (${deployedNodes.filter((n) => transitByNodeId.has(n.id) || Boolean(n.network?.egress_profile_id)).length})` },
                      { id: "direct", label: `本机直连 (${deployedNodes.filter((n) => !transitByNodeId.has(n.id) && !n.network?.egress_profile_id).length})` },
                    ] as const).map((item) => (
                      <button
                        key={item.id}
                        type="button"
                        onClick={() => setLandingFilter(item.id)}
                        className={`rounded-lg px-2.5 py-1 font-medium transition-colors ${landingFilter === item.id ? "bg-primary text-primary-foreground" : "bg-card text-muted-foreground hover:text-foreground"}`}
                      >
                        {item.label}
                      </button>
                    ))}
                  </div>
                  <div className="relative w-full sm:w-60">
                    <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                    <Input
                      className="h-8 pl-8 text-xs"
                      placeholder="搜索节点名、协议或端口…"
                      value={nodeSearch}
                      onChange={(e) => setNodeSearch(e.target.value)}
                    />
                  </div>
                </div>
              )}
              {deployedNodes
                .filter((n) => {
                  const hasLanding = transitByNodeId.has(n.id) || Boolean(n.network?.egress_profile_id);
                  if (landingFilter === "bound" && !hasLanding) return false;
                  if (landingFilter === "direct" && hasLanding) return false;
                  const kw = nodeSearch.trim().toLowerCase();
                  if (!kw) return true;
                  const profName = n.network?.egress_profile_id ? profileById.get(n.network.egress_profile_id)?.name ?? "" : "";
                  return `${n.name} ${n.protocol} ${n.listen_port || n.port} ${profName}`.toLowerCase().includes(kw);
                })
                .map((n) => {
                const transit = transitByNodeId.get(n.id);
                const profileId = n.network?.egress_profile_id ?? 0;
                const profile = !transit && profileId > 0 ? profileById.get(profileId) : undefined;
                const bindable = canBindEgress(n);
                const managedEligible = canUseManagedVPS(n);

                return (
                  <div key={n.id} className="rounded-xl border bg-card p-4 transition-colors hover:border-border">
                    <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
                      {/* 左：节点 → 落地 */}
                      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2.5">
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="truncate font-medium">{n.name}</span>
                            {!n.enabled && <Badge variant="secondary">已停用</Badge>}
                          </div>
                          <p className="mt-0.5 text-xs text-muted-foreground">
                            {PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase()} · :{n.listen_port || n.port}
                          </p>
                        </div>

                        <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground/60" aria-hidden="true" />

                        {transit ? (
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-3 py-1 text-xs font-medium text-emerald-700 dark:text-emerald-300">
                              <ServerIcon className="h-3.5 w-3.5" aria-hidden="true" />
                              受管 VPS：{serverName(transit.landing_server_id)}
                            </span>
                            <Badge variant={transit.stage === "applied" ? "outline" : "secondary"}>
                              {TRANSIT_STAGES[transit.stage] ?? transit.stage}
                            </Badge>
                          </div>
                        ) : profile ? (
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-3 py-1 text-xs font-medium text-emerald-700 dark:text-emerald-300">
                              <Globe className="h-3.5 w-3.5" aria-hidden="true" />
                              {profile.name}
                            </span>
                            <Badge variant="outline">
                              {EGRESS_KIND[profile.kind]} · v{n.network?.egress_revision ?? profile.current_revision}
                            </Badge>
                          </div>
                        ) : (
                          <span className="inline-flex items-center gap-1.5 rounded-full border border-dashed px-3 py-1 text-xs text-muted-foreground">
                            <Globe className="h-3.5 w-3.5" aria-hidden="true" />
                            本机直接出网
                          </span>
                        )}
                      </div>

                      {/* 右：操作按钮 */}
                      <div className="flex shrink-0 flex-wrap items-center gap-2">
                        {transit ? (
                          <>
                            {[transit.entry_status, transit.landing_status].some((s) => s === "apply_failed" || s === "publish_failed") &&
                              !["retired", "applied"].includes(transit.stage) && (
                                <Button size="sm" disabled={retry.isPending} onClick={() => retry.mutate(transit)}>
                                  重试配置
                                </Button>
                              )}
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => {
                                setRetire(transit);
                                retirePreview.reset();
                                retirePreview.mutate(transit);
                              }}
                            >
                              停止落地
                            </Button>
                          </>
                        ) : (
                          <>
                            {(bindable || managedEligible) ? (
                              <Button
                                size="sm"
                                variant={profile ? "outline" : "default"}
                                onClick={() => openLandingForNode(n)}
                              >
                                {profile ? "换落地 / 切直连" : "接落地"}
                              </Button>
                            ) : (
                              <span className="text-xs text-muted-foreground">当前协议暂不支持接落地</span>
                            )}
                          </>
                        )}
                      </div>
                    </div>

                    {/* 受管 VPS 落地的附加状态与用量详情 */}
                    {transit && (
                      <div className="mt-3 space-y-2 border-t pt-3">
                        {transit.entry_checks?.length ? (
                          <div role="status" className="text-xs text-amber-700">
                            <p className="font-medium">落地已就绪，入口仍被阻断：</p>
                            {transit.entry_checks.map((c) => <p key={c.code}>{c.message}</p>)}
                          </div>
                        ) : null}
                        <details className="text-xs text-muted-foreground">
                          <summary className="cursor-pointer select-none hover:text-foreground">查看隧道协议、同步状态与用量</summary>
                          <div className="mt-2.5 space-y-1.5">
                            <p>{transit.protocol === "ss2022" ? "SS-2022" : "WireGuard"} · 入口节点 #{transit.entry_node_id} · 出站规则 #{transit.profile_id}</p>
                            <p>入口：{TRANSIT_STATUSES[transit.entry_status] ?? "等待"} · 落地：{TRANSIT_STATUSES[transit.landing_status] ?? "等待"}</p>
                            <p>落地近 30 天用量（独立统计）：</p>
                            <TransitUsage id={transit.id} />
                          </div>
                        </details>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {/* 历史受管落地记录（默认收起） */}
          <div className="pt-1">
            <button
              type="button"
              className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
              onClick={() => setShowRetired((v) => !v)}
            >
              {showRetired ? "隐藏已退役的受管 VPS 落地记录" : "查看已退役 / 已移除的受管 VPS 落地记录"}
            </button>
            {showRetired && (
              <div className="mt-2.5 space-y-2">
                {retiredTransits.length === 0 ? (
                  <p className="text-xs text-muted-foreground">没有已退役的受管 VPS 落地记录。</p>
                ) : (
                  retiredTransits.map((t) => {
                    const entryName = nodes.data?.find((item) => item.id === t.entry_node_id)?.name ?? `节点 #${t.entry_node_id}`;
                    return (
                      <div key={t.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-dashed px-3.5 py-2.5 text-xs">
                        <div>
                          <span className="font-medium">{entryName} → {serverName(t.landing_server_id)}</span>
                          <span className="ml-2 text-muted-foreground">{TRANSIT_STAGES[t.stage] ?? t.stage}</span>
                        </div>
                        {t.hidden ? (
                          <Button size="sm" variant="outline" disabled={visibility.isPending} onClick={() => visibility.mutate({ item: t, hidden: false })}>
                            恢复显示
                          </Button>
                        ) : (
                          <Button size="sm" variant="outline" onClick={() => setHide(t)}>
                            从列表移除
                          </Button>
                        )}
                      </div>
                    );
                  })
                )}
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      {/* 代理 / 网卡出口库弹窗（默认收起，保持主页面清爽） */}
      {egressLibOpen && (
        <Dialog
          open
          size="lg"
          title={`代理 / 网卡出口库 · ${server.name}`}
          onClose={() => {
            setEgressLibOpen(false);
            refresh();
          }}
        >
          <ServerEgress
            key={server.id}
            server={server}
            inlineBinding={false}
            hideManaged
            showOperations={false}
            title="已保存的代理 / 网卡出口"
            description="可从自己其他服务器部署的或外部导入的 SOCKS5 / SS-2022 节点一键带入，也可粘贴链接手动添加 SOCKS5、WireGuard、SSH、SS-2022 或指定本机网卡。若要直接借用自己另一台受管服务器出网，点节点的「接落地 → 用自己服务器落地」即可自动建隧道，无需手动建出口。"
          />
        </Dialog>
      )}

      {/* 统一的节点接落地弹窗：页签一「用其他服务器节点」，页签二「用自己服务器自动建隧道」，页签三「用已有出口 / 外部代理 / 网卡」 */}
      {landingDialog && (
        <Dialog
          open
          size="lg"
          title={`为节点接落地 · ${landingDialog.node.name}`}
          onClose={() => {
            setLandingDialog(null);
            refresh();
          }}
        >
          <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Tabs
                variant="pill"
                value={landingDialog.tab}
                onChange={(v) => setLandingDialog((cur) => (cur ? { ...cur, tab: v as "node" | "managed" | "egress" } : null))}
                items={[
                  { value: "node", label: "用其他服务器节点" },
                  ...(canUseManagedVPS(landingDialog.node)
                    ? [{ value: "managed", label: `用自己服务器自动建隧道（${otherEnabledServers.length}）` }]
                    : []),
                  { value: "egress", label: `已有出口 / 外部代理 / 网卡（${customProfileCount}）` },
                ]}
              />
            </div>

            {landingDialog.tab === "node" ? (
              <NodeToNodeLandingPanel
                key={`node-landing-${server.id}-${landingDialog.node.id}`}
                server={server}
                entryNode={landingDialog.node}
                servers={servers.data ?? []}
                onClose={() => {
                  setLandingDialog(null);
                  refresh();
                }}
                onApplied={() => {
                  setLandingDialog(null);
                  refresh();
                }}
              />
            ) : landingDialog.tab === "managed" && canUseManagedVPS(landingDialog.node) ? (
              <ManagedTransitPanel
                key={`${server.id}-${landingDialog.node.id}`}
                server={server}
                inventory={inventory}
                initialNodeId={landingDialog.node.id}
                lockNode
                onClose={() => {
                  setLandingDialog(null);
                  refresh();
                }}
                onSaved={() => {
                  setLandingDialog(null);
                  refresh();
                }}
              />
            ) : (
              <div className="space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border bg-muted/40 px-3.5 py-2.5 text-xs">
                  <span className="text-muted-foreground">
                    可切换已保存的节点落地、家宽 SOCKS5、WireGuard、SS-2022、SSH 或本机指定网卡出口，也可切回「宿主机默认出口（直连）」。
                  </span>
                  <Button
                    size="sm"
                    variant="outline"
                    className="shrink-0"
                    onClick={() => {
                      setLandingDialog(null);
                      setEgressLibOpen(true);
                    }}
                  >
                    ＋ 管理 / 新增出口
                  </Button>
                </div>
                <NodeNetwork
                  key={landingDialog.node.id}
                  nodeID={landingDialog.node.id}
                  serverID={server.id}
                  onNavigate={() => {}}
                  embedded
                />
              </div>
            )}
          </div>
        </Dialog>
      )}

      {/* 接另一台受管 VPS 弹窗 */}
      {transitDialogNodeId !== null && (
        <ManagedTransitDialog
          key={`${server.id}-${transitDialogNodeId}`}
          server={server}
          inventory={inventory}
          initialNodeId={transitDialogNodeId > 0 ? transitDialogNodeId : undefined}
          onClose={() => setTransitDialogNodeId(null)}
          onSaved={() => {
            setTransitDialogNodeId(null);
            refresh();
          }}
        />
      )}

      {/* 停止受管 VPS 落地确认弹窗 */}
      {retire && (
        <Dialog
          open
          title="停止这条受管 VPS 落地？"
          onClose={() => setRetire(null)}
          footer={
            <>
              <Button variant="outline" onClick={() => setRetire(null)}>取消</Button>
              <Button
                variant="destructive"
                loading={removeTransit.isPending}
                disabled={!retirePreview.data?.ready || retirePreview.isPending}
                onClick={() => removeTransit.mutate()}
              >
                阻断并退役
              </Button>
            </>
          }
        >
          <div className="space-y-3 text-sm">
            {retirePreview.data && (
              <>
                <NetworkImpactPreview impact={retirePreview.data.entry} />
                <NetworkImpactPreview impact={retirePreview.data.landing} />
              </>
            )}
            <p>先阻断入口，再撤销落地服务。节点不会自动改为直连；两端代理可能重启。离线端会等待恢复，完成计量结算后才显示“已退役”。</p>
            {retirePreview.isPending && <p className="text-muted-foreground">正在核对两端影响…</p>}
            {retirePreview.isError && <p role="alert" className="text-destructive">{retirePreview.error.message}</p>}
          </div>
        </Dialog>
      )}

      {/* 移除已退役记录确认弹窗 */}
      {hide && (
        <Dialog
          open
          title="从列表移除已退役记录？"
          onClose={() => { if (!visibility.isPending) setHide(null); }}
          footer={
            <>
              <Button variant="outline" disabled={visibility.isPending} onClick={() => setHide(null)}>取消</Button>
              <Button loading={visibility.isPending} onClick={() => visibility.mutate({ item: hide, hidden: true })}>移除显示</Button>
            </>
          }
        >
          <p className="text-sm">这条受管落地记录已经退役。移除后不会再显示在常用列表，历史流量与审计仍完整保留。</p>
        </Dialog>
      )}
    </div>
  );
}
