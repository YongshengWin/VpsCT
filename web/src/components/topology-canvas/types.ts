import type { AccessRoute } from "@/components/access-routes";
import type { EgressProfile, PortForward } from "@/lib/network";
import type { Node, Server } from "@/lib/types";

export type TransitItem = {
  id: string;
  protocol: "wireguard" | "ss2022";
  entry_server_id: number;
  landing_server_id: number;
  entry_node_id: number;
  profile_id: number;
  stage: string;
  hidden: boolean;
  entry_status: string;
  landing_status: string;
};

export type EdgeKind = "route" | "exit" | "forward" | "direct";
export type Tone = "ok" | "pending" | "error";

export interface PortSlot {
  key: string;
  port: number;
  kind: "node" | "route" | "forward";
  title: string;
  protocol: string;
  destLabel: string;
  destKind: EdgeKind;
  tone: Tone;
  edgeId: string;
  edgeGroupId: string;
  hopChain: string[];
  statusText?: string;
  node?: Node;
  route?: AccessRoute;
  forward?: PortForward;
  egressProfile?: EgressProfile;
  transit?: TransitItem;
}

export interface CanvasNode {
  id: string;
  kind: "server" | "external_node" | "external_egress" | "direct_egress" | "target";
  title: string;
  subtitle: string;
  online?: boolean;
  serverId?: number;
  nodes?: Node[];
  portSlots?: PortSlot[];
  egressProfile?: EgressProfile;
}

export interface CanvasEdge {
  id: string;
  groupId: string;
  kind: EdgeKind;
  from: string;
  to: string;
  label: string;
  tone: Tone;
  sourcePortKey?: string;
  route?: AccessRoute;
  transit?: TransitItem;
  egressNode?: Node;
  bundledNodes?: Node[];
  egressProfile?: EgressProfile;
  directServer?: Server;
  forward?: PortForward;
  forwardServer?: Server;
}

export type Selection =
  | { type: "node"; node: CanvasNode }
  | { type: "edge"; edge: CanvasEdge }
  | null;

export type Point = { x: number; y: number };
export type Viewport = { x: number; y: number; zoom: number };

export type ServerExtra = { serverId: number; transits: TransitItem[]; profiles: EgressProfile[]; forwards: PortForward[] };
export type PanState = { active: boolean; startX: number; startY: number; originX: number; originY: number; moved: boolean; tapNodeId?: string };
export type DragState = { id: string; startX: number; startY: number; originX: number; originY: number; moved: boolean };
export type PinchState = { dist: number; midX: number; midY: number; zoom: number; vx: number; vy: number };
export type RouteMutation = { isPending: boolean; mutate: (r: AccessRoute) => void };
