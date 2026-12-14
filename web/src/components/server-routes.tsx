import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { Route, ArrowRightLeft, Network, History, Maximize2 } from "lucide-react";
import { AccessRoutes, type AccessRoute } from "@/components/access-routes";
import { ServerLanding } from "@/components/server-landing";
import { ServerForwards } from "@/components/server-forwards";
import { NetworkOperations } from "@/components/network-operations";
import { ServerRouteCanvas } from "@/components/server-route-canvas";
import { InfiniteTopologyCanvas } from "@/components/infinite-topology-canvas";
import { Badge, Button, Dialog, Tabs } from "@/components/ui";
import { get } from "@/lib/api";
import type { PortForward } from "@/lib/network";
import type { NetworkView, Node, Server } from "@/lib/types";

type RouteView = "forward" | "exit" | "ports";
type TransitBrief = { id: string; entry_node_id: number; stage: string; hidden: boolean };

const mainViewValues: RouteView[] = ["forward", "exit", "ports"];

export function ServerRoutes({ server, initialView = "routes" }: { server: Server; initialView?: "routes" | "egress" | "forwards" }) {
  const [params, setParams] = useSearchParams();
  const [historyOpen, setHistoryOpen] = React.useState(params.get("route_view") === "history");
  const [fullscreenCanvas, setFullscreenCanvas] = React.useState(false);
  const [focusNodeId, setFocusNodeId] = React.useState<number | undefined>(undefined);

  const requested = params.get("route_view");
  const mode: RouteView = mainViewValues.includes(requested as RouteView)
    ? (requested as RouteView)
    : initialView === "egress"
      ? "exit"
      : initialView === "forwards"
        ? "ports"
        : "forward";

  const inventory = useQuery({ queryKey: ["server-network", server.id], queryFn: () => get<NetworkView>(`/api/v1/servers/${server.id}/network`), refetchInterval: 10000 });
  const routes = useQuery({ queryKey: ["access-routes", server.id], queryFn: () => get<AccessRoute[]>(`/api/v1/servers/${server.id}/access-routes`), refetchInterval: 10000 });
  const forwards = useQuery({ queryKey: ["server-forwards", server.id], queryFn: () => get<PortForward[]>(`/api/v1/servers/${server.id}/forwards`), refetchInterval: 10000 });
  const nodes = useQuery({ queryKey: ["transit-entry-nodes", server.id], queryFn: () => get<Node[]>(`/api/v1/nodes?server_id=${server.id}`), refetchInterval: 10000 });
  const transits = useQuery({ queryKey: ["managed-transits", server.id, false], queryFn: () => get<TransitBrief[]>(`/api/v1/servers/${server.id}/transits`), refetchInterval: 10000 });

  const setView = (view: RouteView) =>
    setParams((previous) => {
      const next = new URLSearchParams(previous);
      next.set("tab", "routes");
      next.delete("layout");
      next.delete("exit_type");
      next.set("route_view", view);
      return next;
    });

  const handleCanvasSelect = (view: RouteView, nodeId?: number) => {
    setView(view);
    if (view === "exit" && nodeId) {
      setFocusNodeId(nodeId);
    }
  };

  const activeRoutes = (routes.data ?? []).filter((r) => r.stage !== "retired");
  const nodeRouteCount = activeRoutes.filter((r) => r.request.landing_node_id > 0).length;
  const rawChainCount = activeRoutes.filter((r) => r.request.landing_node_id === 0).length;
  const activeTransitNodeIds = new Set(
    (transits.data ?? []).filter((t) => t.stage !== "retired" && !t.hidden).map((t) => t.entry_node_id),
  );
  const landingCount = (nodes.data ?? []).filter(
    (n) => n.source === "deployed" && !n.revoked && (activeTransitNodeIds.has(n.id) || (n.network?.egress_profile_id ?? 0) > 0),
  ).length;
  const forwardTotalCount = (forwards.data ?? []).filter((f) => !f.route_id && !f.retired).length + rawChainCount;

  return (
    <div className="mt-4 space-y-4">
      {/* 顶部实时流向拓扑（仅看与当前服务器相关的网络拓扑，支持一键展开全屏画布） */}
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">当前服务器实时网络拓扑</span>
          <button
            type="button"
            onClick={() => setFullscreenCanvas(true)}
            className="inline-flex items-center gap-1.5 rounded-full border border-border/70 bg-card px-3 py-1 text-xs font-medium text-foreground transition-colors hover:border-primary/40 hover:text-primary"
          >
            <Maximize2 className="h-3.5 w-3.5 text-primary" aria-hidden="true" /> 全屏画布
          </button>
        </div>
        <ServerRouteCanvas server={server} onSelectSection={handleCanvasSelect} />
      </div>

      {/* 下方三大主 Tab：组网 | 接落地 | 端口转发，右侧放轻量「变更记录」弹窗按钮 */}
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Tabs
            variant="pill"
            value={mode}
            onChange={(v) => setView(v as RouteView)}
            items={[
              {
                value: "forward",
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Route className="h-3.5 w-3.5" aria-hidden="true" />
                    组网
                    <Badge variant={mode === "forward" ? "default" : "secondary"} className="h-5 px-1.5 text-[11px]">{nodeRouteCount}</Badge>
                  </span>
                ),
              },
              {
                value: "exit",
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" />
                    接落地
                    <Badge variant={mode === "exit" ? "default" : "secondary"} className="h-5 px-1.5 text-[11px]">{landingCount}</Badge>
                  </span>
                ),
              },
              {
                value: "ports",
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Network className="h-3.5 w-3.5" aria-hidden="true" />
                    端口转发
                    <Badge variant={mode === "ports" ? "default" : "secondary"} className="h-5 px-1.5 text-[11px]">{forwardTotalCount}</Badge>
                  </span>
                ),
              },
            ]}
          />

          <Button size="sm" variant="ghost" className="text-muted-foreground hover:text-foreground" onClick={() => setHistoryOpen(true)}>
            <History className="h-3.5 w-3.5" aria-hidden="true" /> 变更记录
          </Button>
        </div>

        <div className="min-w-0 space-y-4">
          {mode === "forward" && <AccessRoutes key={`routes-${server.id}`} server={server} />}
          {mode === "exit" && (
            <ServerLanding
              key={`landing-${server.id}`}
              server={server}
              inventory={inventory.data}
              focusNodeId={focusNodeId}
              onFocusHandled={() => setFocusNodeId(undefined)}
            />
          )}
          {mode === "ports" && <ServerForwards key={server.id} server={server} standaloneOnly showOperations={false} />}
        </div>
      </div>

      {/* 全屏无限交互拓扑画布（默认锁定当前服务器相关链路，支持平移、滚轮缩放、自由拖拽节点卡片与全网切换） */}
      {fullscreenCanvas && (
        <InfiniteTopologyCanvas
          initialServerId={server.id}
          onClose={() => setFullscreenCanvas(false)}
        />
      )}

      {/* 变更记录轻量弹窗 */}
      {historyOpen && (
        <Dialog
          open
          size="lg"
          title={`网络变更记录 · ${server.name}`}
          onClose={() => {
            setHistoryOpen(false);
            if (params.get("route_view") === "history") {
              setView("forward");
            }
          }}
        >
          <NetworkOperations serverID={server.id} />
        </Dialog>
      )}
    </div>
  );
}
