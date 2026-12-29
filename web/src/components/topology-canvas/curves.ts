import type { CanvasNode, CanvasEdge, Point } from "@/components/topology-canvas/types";
import { COL_GAP } from "@/components/topology-canvas/constants";

  // 实时计算贝塞尔曲线几何（展开态按每个端口插槽精确锚定起点，终点均匀收束在目标卡片左边缘内）
export function computeCurves({
  visibleEdges,
  nodeByMap,
  getPos,
  getWidth,
  getHeight,
  isNodeExpanded,
  measuredPortY,
  portraitCanvas,
}: {
  visibleEdges: CanvasEdge[];
  nodeByMap: Map<string, CanvasNode>;
  getPos: (id: string) => Point;
  getWidth: (n: CanvasNode) => number;
  getHeight: (n: CanvasNode) => number;
  isNodeExpanded: (n: CanvasNode) => boolean;
  measuredPortY: Record<string, number>;
  portraitCanvas: boolean;
}) {
  const pairCount = new Map<string, number>();
  const pairSeen = new Map<string, number>();
  const expandedDirectCount = new Map<string, number>();
  for (const e of visibleEdges) {
    const key = `${e.from}->${e.to}`;
    pairCount.set(key, (pairCount.get(key) ?? 0) + 1);
    if (e.kind === "direct") {
      expandedDirectCount.set(e.from, (expandedDirectCount.get(e.from) ?? 0) + 1);
    }
  }
  const rawCurves = visibleEdges.map((e) => {
    const fn = nodeByMap.get(e.from);
    const tn = nodeByMap.get(e.to);
    if (!fn || !tn) return null;
    const fp = getPos(fn.id);
    const tp = getPos(tn.id);
    const fw = getWidth(fn);
    const fh = getHeight(fn);
    const th = getHeight(tn);
    const key = `${e.from}->${e.to}`;
    const total = pairCount.get(key) ?? 1;
    const idx = pairSeen.get(key) ?? 0;
    pairSeen.set(key, idx + 1);

    const srcExpanded = isNodeExpanded(fn);
    const tw = getWidth(tn);

    if (portraitCanvas) {
      // 手机竖向自由画布：连线自上而下，从父卡片底边平滑连向子卡片顶边
      const srcSpread = Math.min(Math.max(0, fw - 40), (total - 1) * 18);
      const srcOffset = total > 1 ? ((idx / (total - 1)) - 0.5) * srcSpread : 0;
      const x1 = fp.x + fw / 2 + srcOffset;
      const y1 = fp.y + fh;

      const dstSpread = Math.min(Math.max(0, tw - 40), (total - 1) * 14);
      const dstOffset = total > 1 ? ((idx / (total - 1)) - 0.5) * dstSpread : 0;
      const x2 = tp.x + tw / 2 + dstOffset;
      const y2 = tp.y;

      const vSpan = y2 - y1;
      const dy = Math.max(36, Math.abs(vSpan) * 0.45);
      const cy1 = y1 + dy;
      const cy2 = y2 - dy;
      const d = `M ${x1} ${y1} C ${x1} ${cy1}, ${x2} ${cy2}, ${x2} ${y2}`;
      const mx = Math.round((x1 + x2) / 2);
      const my = Math.round((y1 + y2) / 2);
      const compactLabel = srcExpanded && e.kind === "direct" && (expandedDirectCount.get(e.from) ?? 0) >= 2;
      return { edge: e, d, mx, my, compactLabel };
    }

    const x1 = fp.x + fw;
    let y1: number;
    if (srcExpanded && e.sourcePortKey) {
      const measuredY = measuredPortY[`${fn.id}::${e.sourcePortKey}`];
      if (measuredY !== undefined) {
        y1 = fp.y + measuredY;
      } else {
        const slotIdx = (fn.portSlots ?? []).findIndex((s) => s.key === e.sourcePortKey);
        y1 = fp.y + (slotIdx >= 0 ? 96 + slotIdx * 46 + 20 : fh / 2);
      }
    } else {
      const srcSpread = Math.min(Math.max(0, fh - 28), (total - 1) * 24);
      const srcOffset = total > 1 ? ((idx / (total - 1)) - 0.5) * srcSpread : 0;
      y1 = fp.y + fh / 2 + srcOffset;
    }

    const x2 = tp.x;
    const dstSpread = Math.min(Math.max(0, th - 26), (total - 1) * (srcExpanded ? 6 : 24));
    const dstOffset = total > 1 ? ((idx / (total - 1)) - 0.5) * dstSpread : 0;
    const y2 = tp.y + th / 2 + dstOffset;

    const span = x2 - x1;
    const dx = Math.max(64, Math.abs(span) * 0.45);
    const cx1 = x1 + dx;
    const cx2 = x2 - dx;
    const d = `M ${x1} ${y1} C ${cx1} ${y1}, ${cx2} ${y2}, ${x2} ${y2}`;

    // 若是向右跨两列的长连线（> 260px），把标签稳稳放在第一段列间隙中线（x1 + COL_GAP/2），避免落到中间列卡片上
    let t = 0.5;
    if (span > 260) {
      const targetX = x1 + COL_GAP / 2;
      let lo = 0;
      let hi = 0.5;
      for (let iter = 0; iter < 10; iter++) {
        const mid = (lo + hi) / 2;
        const mu = 1 - mid;
        const bx = mu * mu * mu * x1 + 3 * mu * mu * mid * cx1 + 3 * mu * mid * mid * cx2 + mid * mid * mid * x2;
        if (bx < targetX) lo = mid; else hi = mid;
      }
      t = (lo + hi) / 2;
    }
    const u = 1 - t;
    const mx = Math.round(u * u * u * x1 + 3 * u * u * t * cx1 + 3 * u * t * t * cx2 + t * t * t * x2);
    const my = Math.round(u * u * u * y1 + 3 * u * u * t * y1 + 3 * u * t * t * y2 + t * t * t * y2);
    // 展开态下若同服务器有 ≥ 2 条直连线，默认隐藏重复的「直连」文字胶囊（端口行内已标明去向，悬停/选中该端口时再浮现）
    const compactLabel = srcExpanded && e.kind === "direct" && (expandedDirectCount.get(e.from) ?? 0) >= 2;
    return { edge: e, d, mx, my, compactLabel };
  }).filter((item): item is NonNullable<typeof item> => Boolean(item));

  // 对可见的同列间隙连线胶囊做轻量纵向防撞避让，确保文字标签绝不重叠
  const visibleLabels = rawCurves.filter((c) => !c.compactLabel).sort((a, b) => a.my - b.my);
  for (let i = 1; i < visibleLabels.length; i++) {
    const cur = visibleLabels[i];
    for (let j = 0; j < i; j++) {
      const prev = visibleLabels[j];
      if (Math.abs(cur.mx - prev.mx) < 120 && cur.my - prev.my < 28) {
        cur.my = prev.my + 28;
      }
    }
  }
  return rawCurves;
}

export type CanvasCurve = ReturnType<typeof computeCurves>[number];
