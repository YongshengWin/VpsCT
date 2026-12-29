import type { AccessRoute } from "@/components/access-routes";
import type { Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import type { TransitItem, EdgeKind, Tone, PortSlot, CanvasNode, CanvasEdge, ServerExtra } from "@/components/topology-canvas/types";
import { ROUTE_STAGES, TRANSIT_STAGES, EGRESS_KIND } from "@/components/topology-canvas/constants";

export function buildTopologyGraph({
  servers,
  allNodes,
  rawRoutes,
  serverExtras,
  serverById,
  nodeById,
  filterServerId,
  expandedServerIds,
  showMobileFlow,
}: {
  servers: Server[];
  allNodes: Node[];
  rawRoutes: AccessRoute[];
  serverExtras: ServerExtra[];
  serverById: Map<number, Server>;
  nodeById: Map<number, Node>;
  filterServerId: number;
  expandedServerIds: Set<number>;
  showMobileFlow: boolean;
}): { activeNodes: CanvasNode[]; filteredEdges: CanvasEdge[] } {
  const nodeMap = new Map<string, CanvasNode>();
  const edges: CanvasEdge[] = [];
  const slotsByServer = new Map<number, PortSlot[]>();
  const pushSlot = (serverId: number, slot: PortSlot) => {
    const list = slotsByServer.get(serverId) ?? [];
    list.push(slot);
    slotsByServer.set(serverId, list);
  };

  const deployedByServer = new Map<number, Node[]>();
  for (const n of allNodes) {
    if (n.source === "deployed" && !n.revoked && n.server_id) {
      const list = deployedByServer.get(n.server_id) ?? [];
      list.push(n);
      deployedByServer.set(n.server_id, list);
    }
  }

  for (const s of servers) {
    const srvNodes = deployedByServer.get(s.id) ?? [];
    nodeMap.set(`srv-${s.id}`, {
      id: `srv-${s.id}`,
      kind: "server",
      title: s.name,
      subtitle: s.public_host || s.agent?.public_ipv4 || "未设置公网地址",
      online: s.agent_status === "online",
      serverId: s.id,
      nodes: srvNodes,
      portSlots: [],
    });
  }

  // 1. 组网与多跳转发链
  for (const r of rawRoutes) {
    if (r.stage === "retired") continue;
    const tone: Tone =
      r.stage === "applied"
        ? "ok"
        : r.stage === "blocked" || (r.entry_status ?? "").includes("failed") || (r.ix_status ?? "").includes("failed")
          ? "error"
          : "pending";
    const entryId = `srv-${r.request.entry_server_id}`;
    const landingNode = r.request.landing_node_id > 0 ? nodeById.get(r.request.landing_node_id) : undefined;
    let landingId: string;
    let landingLabel: string;
    if (r.request.landing_node_id === 0) {
      landingId = `raw-route-${r.id}`;
      landingLabel = `${r.request.landing_host}:${r.request.landing_port}`;
      if (!nodeMap.has(landingId)) {
        nodeMap.set(landingId, {
          id: landingId,
          kind: "target",
          title: landingLabel,
          subtitle: "多跳转发目标",
        });
      }
    } else if (landingNode?.source === "deployed" && landingNode.server_id) {
      landingId = `srv-${landingNode.server_id}`;
      landingLabel = serverById.get(landingNode.server_id)?.name ?? landingNode.name;
    } else {
      landingId = `ext-node-${r.request.landing_node_id}`;
      landingLabel = r.landing_node_name || landingNode?.name || `外部节点 #${r.request.landing_node_id}`;
      if (!nodeMap.has(landingId)) {
        nodeMap.set(landingId, {
          id: landingId,
          kind: "external_node",
          title: landingLabel,
          subtitle: `${r.request.landing_host || landingNode?.server || "外部落地"}:${r.request.landing_port || landingNode?.port || ""}`,
        });
      }
    }
    const routeEdgeKind: EdgeKind = r.request.landing_node_id === 0 ? "forward" : "route";
    const routePortKey = `route-${r.id}`;
    const ixName = r.request.ix_server_id > 0 ? serverById.get(r.request.ix_server_id)?.name ?? `服务器 #${r.request.ix_server_id}` : "";
    const routeHopChain =
      r.request.ix_server_id > 0
        ? [`本机 :${r.request.entry_port}`, ixName, landingLabel]
        : [`本机 :${r.request.entry_port}`, landingLabel];
    pushSlot(r.request.entry_server_id, {
      key: routePortKey,
      port: r.request.entry_port,
      kind: "route",
      title: r.name,
      protocol: r.request.network ? r.request.network.toUpperCase() : "TCP",
      destLabel: r.request.ix_server_id > 0 ? `经 ${ixName}` : landingLabel,
      destKind: routeEdgeKind,
      tone,
      edgeId: `route-${r.id}-1`,
      edgeGroupId: `route-${r.id}`,
      hopChain: routeHopChain,
      statusText: ROUTE_STAGES[r.stage] ?? r.stage,
      route: r,
    });

    if (r.request.ix_server_id > 0) {
      const ixId = `srv-${r.request.ix_server_id}`;
      edges.push({
        id: `route-${r.id}-1`,
        groupId: `route-${r.id}`,
        kind: routeEdgeKind,
        from: entryId,
        to: ixId,
        label: `入口 :${r.request.entry_port}`,
        tone,
        sourcePortKey: routePortKey,
        route: r,
      });
      edges.push({
        id: `route-${r.id}-2`,
        groupId: `route-${r.id}`,
        kind: routeEdgeKind,
        from: ixId,
        to: landingId,
        label: r.request.landing_node_id === 0 ? "中转 → 目标" : "中转 → 落地",
        tone,
        route: r,
      });
    } else {
      edges.push({
        id: `route-${r.id}-1`,
        groupId: `route-${r.id}`,
        kind: routeEdgeKind,
        from: entryId,
        to: landingId,
        label: `转发 :${r.request.entry_port}`,
        tone,
        sourcePortKey: routePortKey,
        route: r,
      });
    }
  }

  // 2. 托管落地、外部代理出口、单机端口转发
  for (const extra of serverExtras) {
    const srv = serverById.get(extra.serverId);
    if (!srv) continue;
    const srcId = `srv-${srv.id}`;
    const isSrvExpanded = expandedServerIds.has(srv.id);

    const transitByNodeId = new Map<number, TransitItem>();
    for (const t of extra.transits) {
      if (t.stage === "retired" || t.hidden) continue;
      transitByNodeId.set(t.entry_node_id, t);
      const tone: Tone =
        t.stage === "applied"
          ? "ok"
          : (t.entry_status ?? "").includes("failed") || (t.landing_status ?? "").includes("failed")
            ? "error"
            : "pending";
      const entryNode = nodeById.get(t.entry_node_id);
      const portKey = `node-${t.entry_node_id}`;
      const landingSrvName = serverById.get(t.landing_server_id)?.name ?? `服务器 #${t.landing_server_id}`;
      if (entryNode) {
        const tPort = entryNode.listen_port || entryNode.port;
        const tunnelLabel = t.protocol === "ss2022" ? "SS-2022 隧道" : "WireGuard 隧道";
        pushSlot(srv.id, {
          key: portKey,
          port: tPort,
          kind: "node",
          title: entryNode.name,
          protocol: PROTOCOL_LABELS[entryNode.protocol] ?? entryNode.protocol.toUpperCase(),
          destLabel: landingSrvName,
          destKind: "exit",
          tone,
          edgeId: `transit-${t.id}`,
          edgeGroupId: `transit-${t.id}`,
          hopChain: [`本机 :${tPort}`, tunnelLabel, landingSrvName],
          statusText: TRANSIT_STAGES[t.stage] ?? t.stage,
          node: entryNode,
          transit: t,
        });
      }
      edges.push({
        id: `transit-${t.id}`,
        groupId: `transit-${t.id}`,
        kind: "exit",
        from: srcId,
        to: `srv-${t.landing_server_id}`,
        label: t.protocol === "ss2022" ? "SS-2022 落地" : "WG 落地",
        tone,
        sourcePortKey: portKey,
        transit: t,
        egressNode: entryNode,
      });
    }

    const profileById = new Map(extra.profiles.map((p) => [p.id, p]));
    const directNodes: Node[] = [];
    for (const n of deployedByServer.get(srv.id) ?? []) {
      if (transitByNodeId.has(n.id)) continue;
      const pid = n.network?.egress_profile_id ?? 0;
      const prof = pid ? profileById.get(pid) : undefined;
      const portKey = `node-${n.id}`;
      if (prof && !prof.managed_stage) {
        const extId = `ext-egress-${prof.id}`;
        if (!nodeMap.has(extId)) {
          nodeMap.set(extId, {
            id: extId,
            kind: "external_egress",
            title: prof.name,
            subtitle: `${EGRESS_KIND[prof.kind]} 出口 · v${prof.current_revision}`,
            online: prof.enabled,
            serverId: prof.server_id,
            egressProfile: prof,
          });
        }
        const tone: Tone = prof.enabled ? "ok" : "error";
        const nPort = n.listen_port || n.port;
        pushSlot(srv.id, {
          key: portKey,
          port: nPort,
          kind: "node",
          title: n.name,
          protocol: PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase(),
          destLabel: prof.name,
          destKind: "exit",
          tone,
          edgeId: `egress-${n.id}-${prof.id}`,
          edgeGroupId: `egress-${n.id}-${prof.id}`,
          hopChain: [`本机 :${nPort}`, `${EGRESS_KIND[prof.kind]} · ${prof.name}`],
          statusText: prof.enabled ? "已接落地" : "出口已停用",
          node: n,
          egressProfile: prof,
        });
        edges.push({
          id: `egress-${n.id}-${prof.id}`,
          groupId: `egress-${n.id}-${prof.id}`,
          kind: "exit",
          from: srcId,
          to: extId,
          label: `${EGRESS_KIND[prof.kind]} 出口`,
          tone,
          sourcePortKey: portKey,
          egressNode: n,
          egressProfile: prof,
        });
      } else {
        const tone: Tone = n.enabled ? "ok" : "pending";
        const nPort = n.listen_port || n.port;
        pushSlot(srv.id, {
          key: portKey,
          port: nPort,
          kind: "node",
          title: n.name,
          protocol: PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase(),
          destLabel: "本机直连",
          destKind: "direct",
          tone,
          edgeId: `direct-${n.id}`,
          edgeGroupId: `direct-${n.id}`,
          hopChain: [`本机 :${nPort}`, "本机直接出网"],
          statusText: n.enabled ? "直连" : "已停用",
          node: n,
        });
        if ((filterServerId > 0 && srv.id === filterServerId) || isSrvExpanded || showMobileFlow) {
          directNodes.push(n);
        }
      }
    }

    // 「仅看本机相关」或当前服务器已「展开端口」时，把本机默认直连节点连向「本机直接出网」卡片，支持逐端口查看与一键接落地
    if (directNodes.length > 0) {
      const directId = `direct-egress-${srv.id}`;
      if (!nodeMap.has(directId)) {
        nodeMap.set(directId, {
          id: directId,
          kind: "direct_egress",
          title: "本机直接出网",
          subtitle: `默认直连（${directNodes.length} 个端口）· 点击可接落地`,
          serverId: srv.id,
        });
      }
      for (const n of directNodes) {
        edges.push({
          id: `direct-${n.id}`,
          groupId: `direct-${n.id}`,
          kind: "direct",
          from: srcId,
          to: directId,
          label: `${n.name} · 直连`,
          tone: n.enabled ? "ok" : "pending",
          sourcePortKey: `node-${n.id}`,
          egressNode: n,
          directServer: srv,
        });
      }
    }

    for (const f of extra.forwards) {
      if (f.route_id || f.retired) continue;
      const targetId = `target-${f.id}`;
      const targetLabel = `${f.config.target_host}:${f.config.target_port}`;
      nodeMap.set(targetId, {
        id: targetId,
        kind: "target",
        title: targetLabel,
        subtitle: `${f.name} · 单机端口转发`,
      });
      const hasErr = Boolean(srv.diagnostics?.network_forward_errors?.[f.id]);
      const tone: Tone = hasErr ? "error" : f.enabled ? "ok" : "pending";
      const fwdPortKey = `fwd-${f.id}`;
      pushSlot(srv.id, {
        key: fwdPortKey,
        port: f.config.listen_port,
        kind: "forward",
        title: f.name,
        protocol: f.config.network.toUpperCase(),
        destLabel: targetLabel,
        destKind: "forward",
        tone,
        edgeId: `fwd-${f.id}`,
        edgeGroupId: `fwd-${f.id}`,
        hopChain: [`本机 :${f.config.listen_port}`, targetLabel],
        statusText: hasErr ? "转发异常" : f.enabled ? "转发中" : "已停用",
        forward: f,
      });
      edges.push({
        id: `fwd-${f.id}`,
        groupId: `fwd-${f.id}`,
        kind: "forward",
        from: srcId,
        to: targetId,
        label: `${f.config.network.toUpperCase()} :${f.config.listen_port}`,
        tone,
        sourcePortKey: fwdPortKey,
        forward: f,
        forwardServer: srv,
      });
    }
  }

  // 对每台服务器的端口插槽按去向聚类排序（组网 → 接落地 → 端口转发 → 本机直连），再按端口号升序，最大程度避免连线交叉
  const destRank: Record<EdgeKind, number> = { route: 0, exit: 1, forward: 2, direct: 3 };
  for (const [sid, slots] of slotsByServer) {
    slots.sort((a, b) => destRank[a.destKind] - destRank[b.destKind] || a.destLabel.localeCompare(b.destLabel) || a.port - b.port);
    const node = nodeMap.get(`srv-${sid}`);
    if (node) node.portSlots = slots;
  }

  // 按当前作用域筛选边；收起态对同源同终点 ≥ 3 条的直连 / 落地平行边自动聚合，展开态则保留逐端口独立连线
  let scopedEdges = edges;
  if (filterServerId > 0) {
    const targetKey = `srv-${filterServerId}`;
    const matchedGroups = new Set<string>();
    for (const e of edges) {
      const fromSrvId = e.from.startsWith("srv-") ? Number(e.from.slice(4)) : 0;
      if (e.from === targetKey || e.to === targetKey || (fromSrvId > 0 && expandedServerIds.has(fromSrvId))) {
        matchedGroups.add(e.groupId);
      }
    }
    scopedEdges = edges.filter((e) => matchedGroups.has(e.groupId));
  }

  const filteredEdges: CanvasEdge[] = [];
  const bundleBuckets = new Map<string, CanvasEdge[]>();
  const passthroughEdges: CanvasEdge[] = [];
  for (const e of scopedEdges) {
    const srcNode = nodeMap.get(e.from);
    const srcExpanded = Boolean(srcNode?.serverId && expandedServerIds.has(srcNode.serverId));
    if (!srcExpanded && (e.kind === "direct" || e.kind === "exit") && e.egressNode) {
      const bKey = `${e.from}|${e.to}|${e.kind}`;
      const list = bundleBuckets.get(bKey) ?? [];
      list.push(e);
      bundleBuckets.set(bKey, list);
    } else {
      passthroughEdges.push(e);
    }
  }
  filteredEdges.push(...passthroughEdges);
  for (const [bKey, list] of bundleBuckets) {
    if (list.length <= 2) {
      filteredEdges.push(...list);
    } else {
      const first = list[0];
      const tone: Tone = list.some((e) => e.tone === "error") ? "error" : list.some((e) => e.tone === "pending") ? "pending" : "ok";
      const bundledNodes = list.map((e) => e.egressNode).filter((n): n is Node => Boolean(n));
      const label =
        first.kind === "direct"
          ? `${bundledNodes.length} 个端口 · 默认直连`
          : first.egressProfile
            ? `${bundledNodes.length} 个端口 · ${EGRESS_KIND[first.egressProfile.kind]} 出口`
            : first.transit
              ? `${bundledNodes.length} 个端口 · ${first.transit.protocol === "ss2022" ? "SS-2022" : "WG"} 落地`
              : `${bundledNodes.length} 个端口 · ${first.label}`;
      filteredEdges.push({
        ...first,
        id: `bundle-${bKey}`,
        groupId: `bundle-${bKey}`,
        label,
        tone,
        sourcePortKey: undefined,
        bundledNodes,
      });
    }
  }

  const usedNodeIds = new Set<string>();
  for (const e of filteredEdges) {
    usedNodeIds.add(e.from);
    usedNodeIds.add(e.to);
  }
  if (filterServerId > 0 && nodeMap.has(`srv-${filterServerId}`)) {
    usedNodeIds.add(`srv-${filterServerId}`);
  } else if (filterServerId === 0) {
    // 全网视图也把独立直连服务器展示在最下方（避免漏掉任何机器）
    for (const s of servers) usedNodeIds.add(`srv-${s.id}`);
  }

  const activeNodes = [...usedNodeIds].map((id) => nodeMap.get(id)).filter((n): n is CanvasNode => Boolean(n));
  return { activeNodes, filteredEdges };
}
