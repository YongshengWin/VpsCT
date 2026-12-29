import type { AccessRoute } from "@/components/access-routes";
import type { EgressProfile } from "@/lib/network";
import type { Node, Server } from "@/lib/types";

export const NODE_W = 264;
export const EXPANDED_NODE_W = 316;
export const COL_GAP = 160;
export const ROW_GAP = 56;
export const MIN_ZOOM = 0.4;
export const MAX_ZOOM = 2.0;

export const EMPTY_SERVERS: Server[] = [];
export const EMPTY_NODES: Node[] = [];
export const EMPTY_ROUTES: AccessRoute[] = [];

export const ROUTE_STAGES: Record<string, string> = {
  pending_landing: "等待落地条件",
  pending_ix: "配置中转到落地",
  pending_entry: "配置入口转发",
  applied: "已生效",
  blocked: "已暂停",
  stopping_entry: "正在清理入口",
  stopping_ix: "正在清理中转",
  retired: "已停止",
};

export const TRANSIT_STAGES: Record<string, string> = {
  pending_landing: "配置落地 VPS",
  pending_entry: "配置入口节点",
  applied: "两端已生效",
  stopping_entry: "正在停止入口",
  stopping_landing: "正在清理落地",
  retired: "已退役",
};

export const EGRESS_KIND: Record<EgressProfile["kind"], string> = {
  direct: "指定网卡",
  socks5: "SOCKS5",
  ssh: "SSH",
  wireguard: "WireGuard",
  ss2022: "SS-2022",
  node: "节点落地",
};

export const MANAGED_TRANSIT_PROTOCOLS = new Set(["ss", "vless", "trojan", "anytls", "hysteria2", "tuic", "socks5"]);
