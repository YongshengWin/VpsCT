import type { Node } from "@/lib/types";
import { PROTOCOL_LABELS } from "@/lib/utils";
import { Badge } from "@/components/ui";

export function ProtocolBadge({ p }: { p: string }) {
  return <Badge variant="outline">{PROTOCOL_LABELS[p] ?? p}</Badge>;
}

export function SourceBadge({ n }: { n: Node }) {
  if (n.share_id) return <Badge variant="info">分享 · {n.share_name}</Badge>;
  if (n.source === "deployed") return <Badge variant="success">部署 · {n.server_name}</Badge>;
  if (n.source === "imported") return <Badge variant="secondary">导入 · {n.external_name}</Badge>;
  if (n.source === "chain") return <Badge variant="info">链式{n.chain_front_name ? ` · 经 ${n.chain_front_name}` : ""}</Badge>;
  return <Badge variant="secondary">手动</Badge>;
}
