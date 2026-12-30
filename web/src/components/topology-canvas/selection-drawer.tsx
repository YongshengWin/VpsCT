import * as React from "react";
import { Link } from "react-router-dom";
import { ArrowRightLeft, Copy, ExternalLink, Network, Pencil, Route, Search, SlidersHorizontal, X } from "lucide-react";
import type { AccessRoute } from "@/components/access-routes";
import type { EgressProfile, EgressView } from "@/lib/network";
import type { Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Badge, Button, Input } from "@/components/ui";
import type { CanvasEdge, Selection, RouteMutation } from "@/components/topology-canvas/types";
import { ROUTE_STAGES, TRANSIT_STAGES, EGRESS_KIND } from "@/components/topology-canvas/constants";
import { canSwitchNodeEgress } from "@/components/topology-canvas/helpers";
import { DrawerNodePicker } from "@/components/topology-canvas/drawer-node-picker";
import { InlineEgressSwitcher } from "@/components/topology-canvas/inline-egress-switcher";

export function SelectionDrawer({
  onClose,
  selected,
  setSelected,
  setCreateForServer,
  setEditingRoute,
  setTransitForServer,
  setStoppingRoute,
  setEgressSwitchTarget,
  setEgressLibServer,
  setEgressEditorTarget,
  loadingProfileId,
  activeEgressNodeId,
  setActiveEgressNodeId,
  serverNodeQuery,
  setServerNodeQuery,
  serverById,
  nodeById,
  profilesByServerId,
  openEditProfile,
  visibleEdges,
  refreshAll,
  copyRouteNode,
  retryRoute,
}: {
  onClose: () => void;
  selected: NonNullable<Selection>;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  setCreateForServer: React.Dispatch<React.SetStateAction<{ server: Server; mode: "node" | "raw" } | null>>;
  setEditingRoute: React.Dispatch<React.SetStateAction<AccessRoute | null>>;
  setTransitForServer: React.Dispatch<React.SetStateAction<{ server: Server; nodeId?: number } | null>>;
  setStoppingRoute: React.Dispatch<React.SetStateAction<AccessRoute | null>>;
  setEgressSwitchTarget: React.Dispatch<React.SetStateAction<{ server: Server; node: Node } | null>>;
  setEgressLibServer: React.Dispatch<React.SetStateAction<Server | null>>;
  setEgressEditorTarget: React.Dispatch<React.SetStateAction<{ serverId: number; initial: EgressView | null } | null>>;
  loadingProfileId: number | null;
  activeEgressNodeId: number;
  setActiveEgressNodeId: React.Dispatch<React.SetStateAction<number>>;
  serverNodeQuery: string;
  setServerNodeQuery: React.Dispatch<React.SetStateAction<string>>;
  serverById: Map<number, Server>;
  nodeById: Map<number, Node>;
  profilesByServerId: Map<number, EgressProfile[]>;
  openEditProfile: (profile: EgressProfile) => Promise<void>;
  visibleEdges: CanvasEdge[];
  refreshAll: () => void;
  copyRouteNode: RouteMutation;
  retryRoute: RouteMutation;
}) {
  return (
    <aside
      data-topo-interactive="true"
      aria-label="拓扑选中详情"
      className="pointer-events-auto absolute inset-x-0 bottom-0 z-40 max-h-[48dvh] w-full overflow-y-auto overscroll-contain rounded-t-3xl border-t border-border/80 bg-card/98 p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] shadow-[0_-12px_36px_-10px_rgba(15,23,42,0.22)] backdrop-blur-md md:inset-x-auto md:bottom-auto md:right-4 md:top-20 md:max-h-[calc(100dvh-10rem)] md:w-[340px] md:rounded-2xl md:border md:pb-4 md:shadow-xl"
    >
      <div className="mx-auto mb-2.5 h-1 w-10 rounded-full bg-border/80 md:hidden" aria-hidden="true" />
      <div className="flex items-start justify-between gap-2 border-b pb-3">
        <div className="min-w-0">
          <p className="text-xs font-medium text-muted-foreground">
            {selected.type === "node"
              ? selected.node.kind === "server"
                ? "受管服务器"
                : selected.node.kind === "external_egress"
                  ? "外部出口"
                  : selected.node.kind === "direct_egress"
                    ? "本机默认直连"
                    : "外部目标"
              : selected.edge.kind === "route"
                ? "组网"
                : selected.edge.kind === "exit"
                  ? "接落地"
                  : selected.edge.kind === "direct"
                    ? "本机直连节点"
                    : "端口转发"}
          </p>
          <h3 className="mt-0.5 truncate text-base font-semibold">
            {selected.type === "node"
              ? selected.node.title
              : selected.edge.route?.name ?? selected.edge.egressProfile?.name ?? selected.edge.forward?.name ?? selected.edge.label}
          </h3>
        </div>
        <Button size="sm" variant="ghost" className="h-8 w-8 p-0" aria-label="关闭详情" onClick={() => setSelected(null)}>
          <X className="h-4 w-4" />
        </Button>
      </div>

      {selected.type === "node" && selected.node.kind === "server" && selected.node.serverId && (() => {
        const srv = serverById.get(selected.node.serverId!);
        if (!srv) return null;
        const srvProfiles = profilesByServerId.get(srv.id) ?? [];
        const profileMap = new Map(srvProfiles.map((p) => [p.id, p]));
        return (
          <div className="mt-3 space-y-3 text-sm">
            <div className="space-y-1 text-xs text-muted-foreground">
              <p>地址：{srv.public_host || srv.agent?.public_ipv4 || "未设置"}</p>
              <p>状态：{srv.agent_status === "online" ? "在线" : "离线"} · 已部署 {selected.node.nodes?.length ?? 0} 个节点</p>
            </div>
            {selected.node.nodes && selected.node.nodes.length > 0 && (() => {
              const kw = serverNodeQuery.trim().toLowerCase();
              const shown = kw
                ? selected.node.nodes.filter((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`.toLowerCase().includes(kw))
                : selected.node.nodes;
              return (
                <div className="space-y-1.5">
                  <p className="text-xs font-medium text-muted-foreground">本机节点（{selected.node.nodes.length}）</p>
                  {selected.node.nodes.length > 5 && (
                    <div className="relative">
                      <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                      <Input
                        className="h-8 pl-8 text-xs"
                        placeholder="搜索节点名、协议或端口…"
                        value={serverNodeQuery}
                        onChange={(e) => setServerNodeQuery(e.target.value)}
                      />
                    </div>
                  )}
                  <div className="max-h-56 space-y-1.5 overflow-y-auto pr-0.5">
                    {shown.map((nd) => {
                      const liveNode = nodeById.get(nd.id) ?? nd;
                      const boundProf = liveNode.network?.egress_profile_id ? profileMap.get(liveNode.network.egress_profile_id) : undefined;
                      const bindable = canSwitchNodeEgress(liveNode);
                      return (
                        <div key={nd.id} className="flex items-center justify-between gap-2 rounded-lg border bg-muted/30 px-2.5 py-2 text-xs">
                          <div className="min-w-0">
                            <p className="truncate font-medium">{liveNode.name}</p>
                            <p className="truncate text-[11px] text-muted-foreground">
                              {PROTOCOL_LABELS[liveNode.protocol] ?? liveNode.protocol} :{liveNode.listen_port || liveNode.port}
                              {boundProf ? ` · ${boundProf.name}` : " · 直连"}
                            </p>
                          </div>
                          {bindable && (
                            <Button
                              size="sm"
                              variant="outline"
                              className="h-7 shrink-0 px-2 text-[11px]"
                              onClick={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
                            >
                              换出口
                            </Button>
                          )}
                        </div>
                      );
                    })}
                    {shown.length === 0 && <p className="py-2 text-center text-xs text-muted-foreground">没有匹配的节点</p>}
                  </div>
                </div>
              );
            })()}
            <div className="flex flex-col gap-2 pt-1">
              <Button size="sm" onClick={() => setCreateForServer({ server: srv, mode: "node" })}>
                <Route className="h-3.5 w-3.5" aria-hidden="true" /> 以此机为入口创建组网
              </Button>
              <Button size="sm" variant="outline" onClick={() => setCreateForServer({ server: srv, mode: "raw" })}>
                <Network className="h-3.5 w-3.5" aria-hidden="true" /> 以此机添加端口转发
              </Button>
              <Button size="sm" variant="outline" onClick={() => setTransitForServer({ server: srv })}>
                <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 接另一台受管 VPS 落地
              </Button>
              <Button size="sm" variant="outline" onClick={() => setEgressLibServer(srv)}>
                <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 外部代理 / 网卡出口库
              </Button>
              <Link to={`/servers/${srv.id}?tab=routes`} onClick={onClose}>
                <Button size="sm" variant="ghost" className="w-full">
                  <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" /> 进入该机节点线路
                </Button>
              </Link>
            </div>
          </div>
        );
      })()}

      {selected.type === "node" && selected.node.kind === "external_egress" && (() => {
        const fallbackProf = selected.node.egressProfile;
        const srvId = selected.node.serverId ?? fallbackProf?.server_id ?? 0;
        const srv = serverById.get(srvId);
        const srvProfiles = profilesByServerId.get(srvId) ?? [];
        const liveProf = (fallbackProf ? srvProfiles.find((p) => p.id === fallbackProf.id) : undefined) ?? fallbackProf;
        const boundMap = new Map<number, Node>();
        for (const e of visibleEdges) {
          if (e.to !== selected.node.id) continue;
          const list = e.bundledNodes?.length ? e.bundledNodes : e.egressNode ? [e.egressNode] : [];
          for (const item of list) boundMap.set(item.id, nodeById.get(item.id) ?? item);
        }
        const boundNodes = [...boundMap.values()];
        const pickedNode = boundNodes.find((n) => n.id === activeEgressNodeId) ?? boundNodes[0];

        return (
          <div className="mt-3 space-y-3 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">
                {liveProf ? `${EGRESS_KIND[liveProf.kind]} 出口 · v${liveProf.current_revision}` : selected.node.subtitle}
              </span>
              {liveProf && (
                <Badge variant={liveProf.enabled ? "outline" : "secondary"}>
                  {liveProf.enabled ? "启用中" : "已停用"}
                </Badge>
              )}
            </div>

            <DrawerNodePicker
              nodes={boundNodes}
              selectedId={pickedNode?.id ?? 0}
              onSelect={setActiveEgressNodeId}
              title="选择要切换出口的节点"
            />

            {pickedNode && srv ? (
              <InlineEgressSwitcher
                key={`${pickedNode.id}-${pickedNode.network_revision ?? 0}`}
                node={pickedNode}
                server={srv}
                profiles={srvProfiles}
                currentProfile={liveProf}
                onSwitched={() => {
                  refreshAll();
                  setSelected(null);
                }}
                onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                onEditProfile={(p) => void openEditProfile(p)}
                onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: pickedNode.id })}
                onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: pickedNode })}
                onOpenEgressLib={() => setEgressLibServer(srv)}
              />
            ) : (
              <div className="space-y-2 pt-1">
                <p className="text-muted-foreground">当前没有节点引用此出口。</p>
                {liveProf && (
                  <Button
                    size="sm"
                    variant="outline"
                    className="w-full"
                    loading={loadingProfileId === liveProf.id}
                    onClick={() => void openEditProfile(liveProf)}
                  >
                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> 编辑此出口
                  </Button>
                )}
                {srv && (
                  <Button size="sm" variant="outline" className="w-full" onClick={() => setEgressLibServer(srv)}>
                    <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 管理外部出口库
                  </Button>
                )}
              </div>
            )}
          </div>
        );
      })()}

      {selected.type === "node" && selected.node.kind === "direct_egress" && selected.node.serverId && (() => {
        const srv = serverById.get(selected.node.serverId!);
        if (!srv) return null;
        const srvProfiles = profilesByServerId.get(srv.id) ?? [];
        const directMap = new Map<number, Node>();
        for (const e of visibleEdges) {
          if (e.to !== selected.node.id) continue;
          const list = e.bundledNodes?.length ? e.bundledNodes : e.egressNode ? [e.egressNode] : [];
          for (const item of list) directMap.set(item.id, nodeById.get(item.id) ?? item);
        }
        const directNodes = [...directMap.values()];
        const pickedNode = directNodes.find((n) => n.id === activeEgressNodeId) ?? directNodes[0];

        return (
          <div className="mt-3 space-y-3 text-xs">
            <p className="text-muted-foreground">
              以下本机节点当前通过「{srv.name}」默认网卡直接出网；选中支持换出口的节点即可原地接入其他服务器节点、SOCKS5 / WireGuard 或另一台受管 VPS。
            </p>
            <DrawerNodePicker
              nodes={directNodes}
              selectedId={pickedNode?.id ?? 0}
              onSelect={setActiveEgressNodeId}
              title="选择要接落地的节点"
            />

            {pickedNode ? (
              canSwitchNodeEgress(pickedNode) ? (
                <InlineEgressSwitcher
                  key={`${pickedNode.id}-${pickedNode.network_revision ?? 0}`}
                  node={pickedNode}
                  server={srv}
                  profiles={srvProfiles}
                  onSwitched={() => {
                    refreshAll();
                    setSelected(null);
                  }}
                  onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                  onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: pickedNode.id })}
                  onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: pickedNode })}
                  onOpenEgressLib={() => setEgressLibServer(srv)}
                />
              ) : (
                <div className="space-y-2 rounded-xl border bg-muted/30 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-semibold text-foreground">{pickedNode.name}</span>
                    <span className="shrink-0 text-[11px] text-muted-foreground">
                      {PROTOCOL_LABELS[pickedNode.protocol] ?? pickedNode.protocol} :{pickedNode.listen_port || pickedNode.port}
                    </span>
                  </div>
                  <p className="text-muted-foreground">
                    当前协议（{PROTOCOL_LABELS[pickedNode.protocol] ?? pickedNode.protocol}）暂不支持更换出网落地，流量将保持本机默认直连。
                  </p>
                </div>
              )
            ) : (
              <p className="text-muted-foreground">当前没有默认直连的节点。</p>
            )}
          </div>
        );
      })()}

      {selected.type === "node" && selected.node.kind !== "server" && selected.node.kind !== "external_egress" && selected.node.kind !== "direct_egress" && (
        <div className="mt-3 text-xs text-muted-foreground">{selected.node.subtitle}</div>
      )}

      {selected.type === "edge" && selected.edge.route && (() => {
        const r = selected.edge.route!;
        return (
          <div className="mt-3 space-y-3 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">状态</span>
              <Badge variant={r.stage === "applied" ? "outline" : "secondary"}>{ROUTE_STAGES[r.stage] ?? r.stage}</Badge>
            </div>
            <div className="space-y-1 rounded-lg bg-muted/40 p-2.5">
              <p className="font-medium text-foreground">
                {serverById.get(r.request.entry_server_id)?.name ?? `#${r.request.entry_server_id}`}
                {r.request.ix_server_id > 0 && ` → ${serverById.get(r.request.ix_server_id)?.name ?? `#${r.request.ix_server_id}`}`}
                {` → ${r.request.landing_node_id === 0 ? `${r.request.landing_host}:${r.request.landing_port}` : (r.landing_node_name ?? `节点 #${r.request.landing_node_id}`)}`}
              </p>
              <p className="break-all text-muted-foreground">
                客户端接入：{r.request.advertise_host}:{r.request.entry_port}（{r.request.network === "both" ? "TCP + UDP" : "仅 TCP"}）
              </p>
            </div>
            {r.message && <p className="text-muted-foreground">{r.message}</p>}
            <div className="flex flex-col gap-2 pt-1">
              {r.request.landing_node_id > 0 && (
                <Button size="sm" disabled={r.stage !== "applied" || copyRouteNode.isPending} onClick={() => copyRouteNode.mutate(r)}>
                  <Copy className="h-3.5 w-3.5" aria-hidden="true" /> 复制接入节点
                </Button>
              )}
              {r.subscription_id && (
                <Link to={`/subscriptions/${r.subscription_id}/edit`} onClick={onClose}>
                  <Button size="sm" variant="outline" className="w-full">查看线路订阅</Button>
                </Link>
              )}
              {!r.stage.startsWith("stopping_") && r.stage !== "retired" && (
                <Button size="sm" variant="outline" onClick={() => setEditingRoute(r)}>
                  <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> 编辑组网
                </Button>
              )}
              {r.stage !== "applied" && (
                <Button size="sm" variant="outline" disabled={retryRoute.isPending} onClick={() => retryRoute.mutate(r)}>
                  重试下发配置
                </Button>
              )}
              <Button size="sm" variant="ghost" className="text-rose-600 hover:text-rose-700" onClick={() => setStoppingRoute(r)}>
                停止并清理
              </Button>
            </div>
          </div>
        );
      })()}

      {selected.type === "edge" && selected.edge.transit && (() => {
        const t = selected.edge.transit!;
        return (
          <div className="mt-3 space-y-3 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">状态</span>
              <Badge variant="outline">{TRANSIT_STAGES[t.stage] ?? t.stage}</Badge>
            </div>
            <p className="text-muted-foreground">
              原节点「{selected.edge.egressNode?.name ?? `#${t.entry_node_id}`}」出网经「{serverById.get(t.landing_server_id)?.name ?? `#${t.landing_server_id}`}」（{t.protocol === "ss2022" ? "SS-2022" : "WireGuard"}）。
            </p>
            <Link to={`/servers/${t.entry_server_id}?tab=routes&route_view=exit`} onClick={onClose}>
              <Button size="sm" variant="outline" className="w-full">前往管理接落地</Button>
            </Link>
          </div>
        );
      })()}

      {selected.type === "edge" && selected.edge.egressProfile && (selected.edge.bundledNodes?.length || selected.edge.egressNode) && (() => {
        const ep = selected.edge.egressProfile!;
        const srv = serverById.get(ep.server_id);
        const srvProfiles = profilesByServerId.get(ep.server_id) ?? [];
        const liveProf = srvProfiles.find((p) => p.id === ep.id) ?? ep;
        const list = (selected.edge.bundledNodes?.length ? selected.edge.bundledNodes : [selected.edge.egressNode!]).map((n) => nodeById.get(n.id) ?? n);
        const liveNode = list.find((n) => n.id === activeEgressNodeId) ?? list[0];
        if (!srv || !liveNode) return null;
        return (
          <div className="mt-3 space-y-3 text-xs">
            <p className="text-muted-foreground">
              客户端连接原节点配置不变，仅切换出网落地出口。
            </p>
            <DrawerNodePicker
              nodes={list}
              selectedId={liveNode.id}
              onSelect={setActiveEgressNodeId}
              title="此聚合连线包含的节点"
            />
            <InlineEgressSwitcher
              key={`${liveNode.id}-${liveNode.network_revision ?? 0}`}
              node={liveNode}
              server={srv}
              profiles={srvProfiles}
              currentProfile={liveProf}
              onSwitched={() => {
                refreshAll();
                setSelected(null);
              }}
              onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
              onEditProfile={(p) => void openEditProfile(p)}
              onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: liveNode.id })}
              onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
              onOpenEgressLib={() => setEgressLibServer(srv)}
            />
          </div>
        );
      })()}

      {selected.type === "edge" && selected.edge.kind === "direct" && (selected.edge.bundledNodes?.length || selected.edge.egressNode) && selected.edge.directServer && (() => {
        const srv = selected.edge.directServer!;
        const srvProfiles = profilesByServerId.get(srv.id) ?? [];
        const list = (selected.edge.bundledNodes?.length ? selected.edge.bundledNodes : [selected.edge.egressNode!]).map((n) => nodeById.get(n.id) ?? n);
        const liveNode = list.find((n) => n.id === activeEgressNodeId) ?? list[0];
        if (!liveNode) return null;
        return (
          <div className="mt-3 space-y-3 text-xs">
            <p className="text-muted-foreground">
              当前通过「{srv.name}」本机默认网卡直接出网，可直接为其切换其他服务器节点、外部出口或接另一台受管 VPS。
            </p>
            <DrawerNodePicker
              nodes={list}
              selectedId={liveNode.id}
              onSelect={setActiveEgressNodeId}
              title="此聚合直连包含的节点"
            />
            {canSwitchNodeEgress(liveNode) ? (
              <InlineEgressSwitcher
                key={`${liveNode.id}-${liveNode.network_revision ?? 0}`}
                node={liveNode}
                server={srv}
                profiles={srvProfiles}
                onSwitched={() => {
                  refreshAll();
                  setSelected(null);
                }}
                onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: liveNode.id })}
                onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
                onOpenEgressLib={() => setEgressLibServer(srv)}
              />
            ) : (
              <div className="rounded-xl border bg-muted/30 p-3 text-muted-foreground">
                当前协议（{PROTOCOL_LABELS[liveNode.protocol] ?? liveNode.protocol}）暂不支持更换出网落地，流量将保持本机默认直连。
              </div>
            )}
          </div>
        );
      })()}

      {selected.type === "edge" && selected.edge.forward && selected.edge.forwardServer && (
        <div className="mt-3 space-y-3 text-xs">
          <p className="text-muted-foreground">
            端口转发：{selected.edge.forward.config.network.toUpperCase()} :{selected.edge.forward.config.listen_port} → {selected.edge.forward.config.target_host}:{selected.edge.forward.config.target_port}
          </p>
          <Link to={`/servers/${selected.edge.forwardServer.id}?tab=routes&route_view=ports`} onClick={onClose}>
            <Button size="sm" variant="outline" className="w-full">前往管理端口转发</Button>
          </Link>
        </div>
      )}
      </aside>
  );
}
