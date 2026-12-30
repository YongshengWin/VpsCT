import * as React from "react";
import { RouteEditor, type AccessRoute } from "@/components/access-routes";
import { EgressEditor } from "@/components/egress-editor";
import { ManagedTransitDialog } from "@/components/managed-transits";
import { NodeNetwork } from "@/components/node-network";
import { ServerEgress } from "@/components/server-egress";
import type { EgressView } from "@/lib/network";
import type { NetworkView, Node, Server } from "@/lib/types";
import { Button, Confirm, Dialog } from "@/components/ui";
import { useToast } from "@/components/toast";
import type { Selection, RouteMutation } from "@/components/topology-canvas/types";
import { MANAGED_TRANSIT_PROTOCOLS } from "@/components/topology-canvas/constants";

export function CanvasDialogs({
  toast,
  setSelected,
  createForServer,
  setCreateForServer,
  editingRoute,
  setEditingRoute,
  transitForServer,
  setTransitForServer,
  stoppingRoute,
  setStoppingRoute,
  egressSwitchTarget,
  setEgressSwitchTarget,
  egressLibServer,
  setEgressLibServer,
  egressEditorTarget,
  setEgressEditorTarget,
  servers,
  serverById,
  editorInventoryQ,
  refreshAll,
  stopRoute,
  defaultEntryServer,
}: {
  toast: ReturnType<typeof useToast>;
  setSelected: React.Dispatch<React.SetStateAction<Selection>>;
  createForServer: { server: Server; mode: "node" | "raw" } | null;
  setCreateForServer: React.Dispatch<React.SetStateAction<{ server: Server; mode: "node" | "raw" } | null>>;
  editingRoute: AccessRoute | null;
  setEditingRoute: React.Dispatch<React.SetStateAction<AccessRoute | null>>;
  transitForServer: { server: Server; nodeId?: number } | null;
  setTransitForServer: React.Dispatch<React.SetStateAction<{ server: Server; nodeId?: number } | null>>;
  stoppingRoute: AccessRoute | null;
  setStoppingRoute: React.Dispatch<React.SetStateAction<AccessRoute | null>>;
  egressSwitchTarget: { server: Server; node: Node } | null;
  setEgressSwitchTarget: React.Dispatch<React.SetStateAction<{ server: Server; node: Node } | null>>;
  egressLibServer: Server | null;
  setEgressLibServer: React.Dispatch<React.SetStateAction<Server | null>>;
  egressEditorTarget: { serverId: number; initial: EgressView | null } | null;
  setEgressEditorTarget: React.Dispatch<React.SetStateAction<{ serverId: number; initial: EgressView | null } | null>>;
  servers: Server[];
  serverById: Map<number, Server>;
  editorInventoryQ: { data: NetworkView | undefined };
  refreshAll: () => void;
  stopRoute: RouteMutation;
  defaultEntryServer: Server | undefined;
}) {
  return (
    <>
      {/* 画布外层同级子弹窗（独立于画布 stageRef，避免画布平移/pointerCapture 拦截弹窗点击与滚轮） */}
      {createForServer && (
        <RouteEditor
          key={createForServer.server.id}
          server={createForServer.server}
          servers={servers}
          mode={createForServer.mode}
          onClose={() => setCreateForServer(null)}
          onSaved={() => {
            setCreateForServer(null);
            refreshAll();
          }}
        />
      )}

      {editingRoute && (() => {
        const entrySrv = serverById.get(editingRoute.request.entry_server_id) ?? defaultEntryServer;
        if (!entrySrv) return null;
        return (
          <RouteEditor
            key={`edit-${editingRoute.id}-${editingRoute.revision}`}
            server={entrySrv}
            servers={servers}
            mode={editingRoute.request.landing_node_id === 0 ? "raw" : "node"}
            editing={editingRoute}
            onClose={() => setEditingRoute(null)}
            onSaved={() => {
              setEditingRoute(null);
              setSelected(null);
              refreshAll();
            }}
          />
        );
      })()}

      {transitForServer && (
        <ManagedTransitDialog
          key={`${transitForServer.server.id}-${transitForServer.nodeId ?? 0}`}
          server={transitForServer.server}
          initialNodeId={transitForServer.nodeId}
          onClose={() => setTransitForServer(null)}
          onSaved={() => {
            setTransitForServer(null);
            refreshAll();
          }}
        />
      )}

      {egressSwitchTarget && (
        <Dialog
          open
          size="lg"
          title={`切换节点出口 · ${egressSwitchTarget.node.name}`}
          onClose={() => {
            setEgressSwitchTarget(null);
            refreshAll();
          }}
        >
          <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border bg-muted/40 px-3.5 py-2.5 text-xs">
              <span className="text-muted-foreground">需要新增外部 SOCKS5 / 网卡出口，或改接面板内另一台受管 VPS？</span>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const srv = egressSwitchTarget.server;
                    setEgressSwitchTarget(null);
                    setEgressLibServer(srv);
                  }}
                >
                  管理 / 新增外部出口
                </Button>
                {egressSwitchTarget.node.core === "singbox" &&
                  MANAGED_TRANSIT_PROTOCOLS.has(egressSwitchTarget.node.protocol) &&
                  egressSwitchTarget.node.enabled && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        const target = egressSwitchTarget;
                        setEgressSwitchTarget(null);
                        setTransitForServer({ server: target.server, nodeId: target.node.id });
                      }}
                    >
                      改接另一台受管 VPS →
                    </Button>
                  )}
              </div>
            </div>
            <NodeNetwork
              key={egressSwitchTarget.node.id}
              nodeID={egressSwitchTarget.node.id}
              serverID={egressSwitchTarget.server.id}
              onNavigate={() => {}}
              embedded
            />
          </div>
        </Dialog>
      )}

      {egressLibServer && (
        <Dialog
          open
          size="lg"
          title={`代理 / 网卡出口库 · ${egressLibServer.name}`}
          onClose={() => {
            setEgressLibServer(null);
            refreshAll();
          }}
        >
          <ServerEgress
            key={egressLibServer.id}
            server={egressLibServer}
            inlineBinding={false}
            hideManaged
            showOperations={false}
            title="已保存的代理 / 网卡出口"
            description="可从自己其他服务器部署的或外部导入的 SOCKS5 / SS-2022 节点一键带入，也可粘贴链接添加 SOCKS5、WireGuard、SSH、SS-2022 及本机指定网卡；若想直接借用自己另一台受管服务器出网，点抽屉里的「用自己其他服务器落地」即可自动建隧道。"
          />
        </Dialog>
      )}

      {egressEditorTarget && (
        <EgressEditor
          key={`${egressEditorTarget.serverId}-${egressEditorTarget.initial?.profile.id ?? "new"}`}
          serverID={egressEditorTarget.serverId}
          initial={egressEditorTarget.initial}
          currentRevision={egressEditorTarget.initial?.profile.current_revision}
          inventory={editorInventoryQ.data}
          onClose={() => setEgressEditorTarget(null)}
          onSaved={(op) => {
            setEgressEditorTarget(null);
            refreshAll();
            toast.success(op.status === "saved" ? "出口已保存，可直接点选切换" : "出口变更已提交，等待服务器应用");
          }}
        />
      )}

      <Confirm
        open={Boolean(stoppingRoute)}
        onClose={() => setStoppingRoute(null)}
        onConfirm={() => stoppingRoute && stopRoute.mutate(stoppingRoute)}
        loading={stopRoute.isPending}
        destructive
        title={`停止线路 · ${stoppingRoute?.name ?? ""}`}
        description="关闭入口转发并按顺序清理中转段；落地节点继续保留，本线路订阅将不再输出接入节点。"
      />
    </>
  );
}
