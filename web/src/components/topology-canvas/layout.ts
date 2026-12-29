import type { CanvasNode, CanvasEdge, Point } from "@/components/topology-canvas/types";
import { NODE_W, EXPANDED_NODE_W, COL_GAP, ROW_GAP } from "@/components/topology-canvas/constants";
import { estimateNodeHeight } from "@/components/topology-canvas/helpers";

export function layoutTopology({
  activeNodes,
  filteredEdges,
  expandedServerIds,
  portraitCanvas,
}: {
  activeNodes: CanvasNode[];
  filteredEdges: CanvasEdge[];
  expandedServerIds: Set<number>;
  portraitCanvas: boolean;
}): Record<string, Point> {
  const cardW = (n: CanvasNode) => (n.kind === "server" && n.serverId && expandedServerIds.has(n.serverId) && (n.portSlots?.length ?? 0) > 0 ? EXPANDED_NODE_W : NODE_W);
  const cardH = (n: CanvasNode) => estimateNodeHeight(n, Boolean(n.serverId && expandedServerIds.has(n.serverId)));

  // 自动层级排布（拓扑分层：入口 → 中转 → 落地；独立直连服务器整齐排在最下方）
  const inDeg = new Map<string, number>();
  const outDeg = new Map<string, number>();
  const adj = new Map<string, string[]>();
  for (const n of activeNodes) {
    inDeg.set(n.id, 0);
    outDeg.set(n.id, 0);
    adj.set(n.id, []);
  }
  for (const e of filteredEdges) {
    if (!inDeg.has(e.from) || !inDeg.has(e.to)) continue;
    inDeg.set(e.to, (inDeg.get(e.to) ?? 0) + 1);
    outDeg.set(e.from, (outDeg.get(e.from) ?? 0) + 1);
    adj.get(e.from)!.push(e.to);
  }

  const connectedNodes = activeNodes.filter((n) => (inDeg.get(n.id) ?? 0) > 0 || (outDeg.get(n.id) ?? 0) > 0);
  const isolatedNodes = activeNodes.filter((n) => (inDeg.get(n.id) ?? 0) === 0 && (outDeg.get(n.id) ?? 0) === 0);

  const depth = new Map<string, number>();
  const queue: string[] = [];
  for (const n of connectedNodes) {
    if ((inDeg.get(n.id) ?? 0) === 0) {
      depth.set(n.id, 0);
      queue.push(n.id);
    }
  }
  while (queue.length > 0) {
    const cur = queue.shift()!;
    const d = depth.get(cur) ?? 0;
    for (const nxt of adj.get(cur) ?? []) {
      const nextD = Math.min(d + 1, 3);
      if ((depth.get(nxt) ?? -1) < nextD) {
        depth.set(nxt, nextD);
        queue.push(nxt);
      }
    }
  }
  let maxD = 0;
  for (const n of connectedNodes) {
    const d = depth.get(n.id) ?? 0;
    if (d > maxD) maxD = d;
  }
  // 仅将跨机终点服务器/目标对齐到最右侧一列；本机直接出网 / 外部出口紧贴其所属服务器右侧（自然层级），避免跨列拉长线压过中转机
  for (const n of connectedNodes) {
    if (n.kind !== "direct_egress" && n.kind !== "external_egress" && (outDeg.get(n.id) ?? 0) === 0 && maxD > 0) {
      depth.set(n.id, maxD);
    }
  }

  const colBuckets: CanvasNode[][] = Array.from({ length: maxD + 1 }, () => []);
  for (const n of connectedNodes) {
    colBuckets[depth.get(n.id) ?? 0].push(n);
  }

  const kindOrder: Record<CanvasNode["kind"], number> = {
    server: 0,
    external_node: 1,
    external_egress: 2,
    direct_egress: 3,
    target: 4,
  };

  // 简单防交叉排序：按出边/入边关联度 + 语义类型排序
  if (colBuckets.length >= 2) {
    const rank = new Map<string, number>();
    colBuckets[0].sort((a, b) => {
      const aRelay = (adj.get(a.id) ?? []).some((t) => (depth.get(t) ?? 0) < maxD) ? 0 : 1;
      const bRelay = (adj.get(b.id) ?? []).some((t) => (depth.get(t) ?? 0) < maxD) ? 0 : 1;
      return aRelay - bRelay || kindOrder[a.kind] - kindOrder[b.kind] || a.title.localeCompare(b.title);
    });
    colBuckets[0].forEach((n, idx) => rank.set(n.id, idx));
    for (let c = 1; c < colBuckets.length; c++) {
      colBuckets[c].sort((a, b) => {
        const avg = (id: string) => {
          const parents = filteredEdges.filter((e) => e.to === id).map((e) => rank.get(e.from) ?? 0);
          return parents.length ? parents.reduce((s, v) => s + v, 0) / parents.length : 99;
        };
        return avg(a.id) - avg(b.id) || kindOrder[a.kind] - kindOrder[b.kind] || a.title.localeCompare(b.title);
      });
      colBuckets[c].forEach((n, idx) => rank.set(n.id, idx));
    }
  }

  const positions: Record<string, Point> = {};
  let maxConnectedBottom = 0;

  if (portraitCanvas) {
    // 手机端自由画布：采用自上而下分层排布（入口在上 → 中转在中 → 落地在下），贴合竖屏比例不缩成蚂蚁
    const V_TIER_GAP = 108;
    const H_SIBLING_GAP = 24;
    let curY = 0;
    for (const tier of colBuckets) {
      if (tier.length === 0) continue;
      // 每行最多排 2 张（若含已展开宽卡则单张居中）
      const maxPerRow = tier.some((n) => cardW(n) > NODE_W) ? 1 : 2;
      for (let i = 0; i < tier.length; i += maxPerRow) {
        const row = tier.slice(i, i + maxPerRow);
        const rowW = row.reduce((sum, n, idx) => sum + cardW(n) + (idx > 0 ? H_SIBLING_GAP : 0), 0);
        let x = Math.round(-rowW / 2);
        let rowH = 0;
        for (const n of row) {
          positions[n.id] = { x, y: curY };
          x += cardW(n) + H_SIBLING_GAP;
          const h = cardH(n);
          if (h > rowH) rowH = h;
        }
        curY += rowH + (i + maxPerRow < tier.length ? 32 : V_TIER_GAP);
      }
      maxConnectedBottom = curY;
    }
    if (isolatedNodes.length > 0) {
      let curIsoY = connectedNodes.length > 0 ? maxConnectedBottom + 24 : 0;
      for (const n of isolatedNodes) {
        const w = cardW(n);
        positions[n.id] = { x: Math.round(-w / 2), y: curIsoY };
        curIsoY += cardH(n) + 24;
      }
    }
  } else {
    // 桌面端：经典从左到右分层排布；高扇出叶子列折成 2 列子网格
    const SUB_COL_GAP = 44;
    const colMeta = colBuckets.map((col) => {
      const colMaxW = col.reduce((m, n) => Math.max(m, cardW(n)), NODE_W);
      const split = col.length > 5 && col.every((n) => (outDeg.get(n.id) ?? 0) === 0);
      if (!split) {
        const h = col.reduce((sum, n, idx) => sum + cardH(n) + (idx > 0 ? ROW_GAP : 0), 0);
        return { split: false, width: colMaxW, height: h };
      }
      const leftCount = Math.ceil(col.length / 2);
      const leftH = col.slice(0, leftCount).reduce((sum, n, idx) => sum + cardH(n) + (idx > 0 ? ROW_GAP : 0), 0);
      const rightH = col.slice(leftCount).reduce((sum, n, idx) => sum + cardH(n) + (idx > 0 ? ROW_GAP : 0), 0);
      return { split: true, width: NODE_W * 2 + SUB_COL_GAP, height: Math.max(leftH, rightH) };
    });

    const maxColH = Math.max(0, ...colMeta.map((m) => m.height));
    let curX = 0;

    colBuckets.forEach((col, cIdx) => {
      const meta = colMeta[cIdx];
      if (!meta.split) {
        let y = Math.round((maxColH - meta.height) / 2);
        for (const n of col) {
          positions[n.id] = { x: curX, y };
          const h = cardH(n);
          y += h + ROW_GAP;
          if (y > maxConnectedBottom) maxConnectedBottom = y;
        }
      } else {
        const leftCount = Math.ceil(col.length / 2);
        const halves = [col.slice(0, leftCount), col.slice(leftCount)];
        halves.forEach((half, subIdx) => {
          const halfH = half.reduce((sum, n, idx) => sum + cardH(n) + (idx > 0 ? ROW_GAP : 0), 0);
          let y = Math.round((maxColH - halfH) / 2);
          const x = curX + subIdx * (NODE_W + SUB_COL_GAP);
          for (const n of half) {
            positions[n.id] = { x, y };
            const h = cardH(n);
            y += h + ROW_GAP;
            if (y > maxConnectedBottom) maxConnectedBottom = y;
          }
        });
      }
      curX += meta.width + COL_GAP;
    });

    if (isolatedNodes.length > 0) {
      const startY = connectedNodes.length > 0 ? maxConnectedBottom + 48 : 0;
      isolatedNodes.forEach((n, idx) => {
        const col = idx % 3;
        const row = Math.floor(idx / 3);
        positions[n.id] = { x: col * (NODE_W + 48), y: startY + row * (142 + 28) };
      });
    }
  }

  return positions;
}
