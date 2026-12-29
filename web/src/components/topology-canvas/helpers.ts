import { canBindNodeNetwork, type EgressProfile } from "@/lib/network";
import type { Node } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import type { CanvasNode } from "@/components/topology-canvas/types";
import { MANAGED_TRANSIT_PROTOCOLS } from "@/components/topology-canvas/constants";

export function estimateNodeHeight(n: CanvasNode, expanded = false): number {
  if (n.kind !== "server") return 78;
  if (expanded && n.portSlots && n.portSlots.length > 0) {
    return 94 + n.portSlots.length * 46 + 12;
  }
  const count = n.nodes?.length ?? 0;
  const hasPorts = (n.portSlots?.length ?? 0) > 0;
  if (count === 0) return hasPorts ? 104 : 86;
  const rows = Math.ceil(Math.min(count, 4) / 2);
  return 88 + rows * 24 + (hasPorts ? 22 : 0);
}

export function canNodeUseEgress(node: Node, p: EgressProfile): boolean {
  if (node.core !== "singbox" || !p.enabled || Boolean(p.managed_stage)) return false;
  if (p.kind !== "direct" && !MANAGED_TRANSIT_PROTOCOLS.has(node.protocol)) return false;
  return true;
}

export function canSwitchNodeEgress(node: Node): boolean {
  return canBindNodeNetwork(node) && node.core === "singbox";
}

export function summarizeCardProtocols(nodes: Node[]): { label: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const n of nodes) {
    const label = PROTOCOL_LABELS[n.protocol] ?? n.protocol.toUpperCase();
    counts.set(label, (counts.get(label) ?? 0) + 1);
  }
  return [...counts.entries()]
    .sort((a, b) => b[1] - a[1])
    .slice(0, 3)
    .map(([label, count]) => ({ label, count }));
}
