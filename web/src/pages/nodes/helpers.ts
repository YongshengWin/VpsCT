import type { Node } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";

export type ChainDialogState =
  | { mode: "create"; frontId?: number; landingId?: number }
  | { mode: "batch"; batchIds: number[] }
  | { mode: "edit"; chainNode: Node };

export function nodeSourceTag(n: Node): string {
  if (n.source === "deployed") return n.server_name ? `[${n.server_name}]` : "[已部署]";
  if (n.source === "imported") return n.external_name ? `[导入·${n.external_name}]` : "[导入]";
  if (n.source === "chain") return "[链式]";
  return "[手动]";
}

export function nodeOptionLabel(n: Node): string {
  const proto = PROTOCOL_LABELS[n.protocol] ?? n.protocol;
  return `${nodeSourceTag(n)} ${n.name} · ${proto} :${n.port}`;
}

export function chainFrontWarningText(n: Node, lookup: Map<number, Node> | null): string | undefined {
  if (n.source !== "chain" || n.revoked || !lookup) return undefined;
  if (!n.chain_front_node_id) return "前置已移除";
  const front = lookup.get(n.chain_front_node_id);
  if (!front || front.revoked) return "前置已移除";
  if (!front.enabled) return "前置已停用";
  return undefined;
}

export type NodeSortMode = "source" | "newest" | "name" | "usage" | "custom";

export const NODE_SORT_STORAGE_KEY = "ctlvps-nodes-sort";

export function readInitialNodeSort(): NodeSortMode {
  if (typeof window === "undefined") return "source";
  const v = window.localStorage.getItem(NODE_SORT_STORAGE_KEY);
  if (v === "source" || v === "newest" || v === "name" || v === "usage" || v === "custom") return v;
  return "source";
}

export function nodeSourceGroupMeta(n: Node): { rank: number; key: string; label: string } {
  if (n.source === "deployed") {
    const label = n.server_name ? `已部署 · ${n.server_name}` : "已部署";
    return { rank: 0, key: `deployed:${n.server_id ?? 0}:${n.server_name ?? ""}`, label };
  }
  if (n.source === "chain") {
    return { rank: 1, key: "chain", label: "链式节点" };
  }
  if (n.source === "manual") {
    return { rank: 2, key: "manual", label: "手动节点" };
  }
  const extLabel = n.external_name ? `订阅导入 · ${n.external_name}` : "订阅导入";
  return { rank: 3, key: `imported:${n.external_sub_id ?? 0}:${n.external_name ?? ""}`, label: extLabel };
}

export function groupAccentBarClass(key: string): string {
  if (key.startsWith("deployed:")) return "bg-emerald-500";
  if (key === "chain") return "bg-primary";
  if (key.startsWith("imported:")) return "bg-sky-500";
  return "bg-slate-400";
}

export function compareNewest(a: Node, b: Node): number {
  const ta = Date.parse(a.created_at || "") || 0;
  const tb = Date.parse(b.created_at || "") || 0;
  if (tb !== ta) return tb - ta;
  return b.id - a.id;
}
