import * as React from "react";
import { Link } from "react-router-dom";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowRightLeft,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  ExternalLink,
  Globe,
  LayoutGrid,
  Lock,
  Maximize2,
  MoreHorizontal,
  Move,
  Network,
  Pencil,
  Plus,
  Route,
  Search,
  Server as ServerIcon,
  SlidersHorizontal,
  Unlock,
  Waypoints,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { api, get, post, put } from "@/lib/api";
import { RouteEditor, type AccessRoute } from "@/components/access-routes";
import { EgressEditor } from "@/components/egress-editor";
import { ManagedTransitDialog } from "@/components/managed-transits";
import { NodeNetwork, defaultNodeNetworkPolicy } from "@/components/node-network";
import { ServerEgress } from "@/components/server-egress";
import {
  canBindNodeNetwork,
  networkOperationID,
  type EgressProfile,
  type EgressView,
  type NetworkOperation,
  type NetworkReadiness,
  type NodeNetworkPolicy,
  type PortForward,
} from "@/lib/network";
import type { NetworkView, Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS, cn, copyText } from "@/lib/utils";
import { Badge, Button, Confirm, Dialog, Input, Spinner, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { MobileFocusTopology } from "@/components/mobile-focus-topology";

type TransitItem = {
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

type Point = { x: number; y: number };
type Viewport = { x: number; y: number; zoom: number };

const NODE_W = 264;
const EXPANDED_NODE_W = 316;
const COL_GAP = 160;
const ROW_GAP = 56;
const MIN_ZOOM = 0.4;
const MAX_ZOOM = 2.0;

const EMPTY_SERVERS: Server[] = [];
const EMPTY_NODES: Node[] = [];
const EMPTY_ROUTES: AccessRoute[] = [];

const ROUTE_STAGES: Record<string, string> = {
  pending_landing: "等待落地条件",
  pending_ix: "配置中转到落地",
  pending_entry: "配置入口转发",
  applied: "已生效",
  blocked: "已暂停",
  stopping_entry: "正在清理入口",
  stopping_ix: "正在清理中转",
  retired: "已停止",
};

const TRANSIT_STAGES: Record<string, string> = {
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

export function edgeStroke(kind: EdgeKind, tone: Tone): { stroke: string; dash?: string; badge: string } {
  if (tone === "error") {
    return {
      stroke: "#e11d48",
      dash: "5 4",
      badge: "border-rose-500/45 bg-card/95 text-rose-600 dark:text-rose-300",
    };
  }
  if (tone === "pending") {
    return {
      stroke: "#d97706",
      dash: "6 4",
      badge: "border-amber-500/45 bg-card/95 text-amber-600 dark:text-amber-300",
    };
  }
  if (kind === "exit") {
    return {
      stroke: "#10b981",
      badge: "border-emerald-500/45 bg-card/95 text-emerald-600 dark:text-emerald-300",
    };
  }
  if (kind === "direct") {
    return {
      stroke: "#94a3b8",
      dash: "5 4",
      badge: "border-border bg-card/95 text-muted-foreground",
    };
  }
  if (kind === "forward") {
    return {
      stroke: "#64748b",
      dash: "4 4",
      badge: "border-border bg-card/95 text-muted-foreground",
    };
  }
  return {
    stroke: "#f97316",
    badge: "border-orange-500/45 bg-card/95 text-orange-600 dark:text-orange-300",
  };
}

function estimateNodeHeight(n: CanvasNode, expanded = false): number {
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

export function portDotClass(kind: EdgeKind, tone: Tone): string {
  if (tone === "error") return "bg-rose-500";
  if (tone === "pending") return "bg-amber-500";
  if (kind === "exit") return "bg-emerald-500";
  if (kind === "route") return "bg-orange-500";
  if (kind === "forward") return "bg-slate-500";
  return "bg-slate-400";
}

export function portDestPillClass(kind: EdgeKind, tone: Tone): string {
  if (tone === "error") return "bg-rose-500/12 text-rose-600 dark:text-rose-300";
  if (tone === "pending") return "bg-amber-500/12 text-amber-700 dark:text-amber-300";
  if (kind === "exit") return "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300";
  if (kind === "route") return "bg-orange-500/12 text-orange-700 dark:text-orange-300";
  if (kind === "forward") return "bg-slate-500/12 text-slate-700 dark:text-slate-300";
  return "bg-muted text-muted-foreground";
}

function useIsMobileViewport(): boolean {
  const [isMobile, setIsMobile] = React.useState(() =>
    typeof window !== "undefined" ? window.matchMedia("(max-width: 767px)").matches : false,
  );
  React.useEffect(() => {
    if (typeof window === "undefined") return;
    const mq = window.matchMedia("(max-width: 767px)");
    const onChange = (e: MediaQueryListEvent) => setIsMobile(e.matches);
    setIsMobile(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  return isMobile;
}

const MANAGED_TRANSIT_PROTOCOLS = new Set(["ss", "vless", "trojan", "anytls", "hysteria2", "tuic", "socks5"]);

function canNodeUseEgress(node: Node, p: EgressProfile): boolean {
  if (node.core !== "singbox" || !p.enabled || Boolean(p.managed_stage)) return false;
  if (p.kind !== "direct" && !MANAGED_TRANSIT_PROTOCOLS.has(node.protocol)) return false;
  return true;
}

function canSwitchNodeEgress(node: Node): boolean {
  return canBindNodeNetwork(node) && node.core === "singbox";
}

function summarizeCardProtocols(nodes: Node[]): { label: string; count: number }[] {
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

// 抽屉内通用节点选择器：节点 ≤ 4 时平铺胶囊一键切选；节点 > 4 时自动切换为带搜索的限高滚动列表，防止几十个节点撑爆抽屉。
function DrawerNodePicker({
  nodes,
  selectedId,
  onSelect,
  title,
}: {
  nodes: Node[];
  selectedId: number;
  onSelect: (id: number) => void;
  title: string;
}) {
  const [kw, setKw] = React.useState("");
  const q = kw.trim().toLowerCase();
  const filtered = q
    ? nodes.filter((n) => `${n.name} ${n.protocol} ${n.listen_port || n.port}`.toLowerCase().includes(q))
    : nodes;

  if (nodes.length <= 1) return null;

  if (nodes.length <= 4) {
    return (
      <div className="space-y-1">
        <p className="text-[11px] font-medium text-muted-foreground">{title}（共 {nodes.length} 个）</p>
        <div className="flex flex-wrap gap-1.5">
          {nodes.map((n) => (
            <button
              key={n.id}
              type="button"
              onClick={() => onSelect(n.id)}
              className={cn(
                "rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors",
                selectedId === n.id
                  ? "border-primary bg-primary/10 text-primary"
                  : "border-border bg-muted/40 text-muted-foreground hover:text-foreground",
              )}
            >
              {n.name}
            </button>
          ))}
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-1.5">
      <p className="text-[11px] font-medium text-muted-foreground">{title}（共 {nodes.length} 个）</p>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <Input
          className="h-8 pl-8 text-xs"
          placeholder="搜索节点名、协议或端口…"
          value={kw}
          onChange={(e) => setKw(e.target.value)}
        />
      </div>
      <div className="max-h-40 space-y-1 overflow-y-auto rounded-xl border bg-muted/20 p-1.5">
        {filtered.map((n) => (
          <button
            key={n.id}
            type="button"
            onClick={() => onSelect(n.id)}
            className={cn(
              "flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-[11px] transition-colors",
              selectedId === n.id
                ? "bg-primary/12 font-semibold text-primary"
                : "text-foreground/85 hover:bg-muted/60",
            )}
          >
            <span className="truncate">{n.name}</span>
            <span className="shrink-0 text-[10px] text-muted-foreground">
              {PROTOCOL_LABELS[n.protocol] ?? n.protocol} :{n.listen_port || n.port}
            </span>
          </button>
        ))}
        {filtered.length === 0 && <p className="py-2 text-center text-[11px] text-muted-foreground">没有匹配的节点</p>}
      </div>
    </div>
  );
}

// 抽屉内原地快速切换节点出口组件：点一下出口节点或连线即可直接选其他出口 / 切回本机直连，无需离开全屏画布。
function InlineEgressSwitcher({
  node,
  server,
  profiles,
  onSwitched,
  onAddEgress,
  onEditProfile,
  onSwitchManagedVPS,
  onOpenAdvanced,
  onOpenEgressLib,
  currentProfile,
}: {
  node: Node;
  server: Server;
  profiles: EgressProfile[];
  onSwitched: () => void;
  onAddEgress: () => void;
  onEditProfile?: (profile: EgressProfile) => void;
  onSwitchManagedVPS?: () => void;
  onOpenAdvanced: () => void;
  onOpenEgressLib: () => void;
  currentProfile?: EgressProfile;
}) {
  const toast = useToast();
  const currentId = node.network?.egress_profile_id ?? 0;
  const [targetId, setTargetId] = React.useState<number>(currentId);
  const [blockReasons, setBlockReasons] = React.useState<string[]>([]);

  React.useEffect(() => {
    setTargetId(currentId);
    setBlockReasons([]);
  }, [node.id, currentId]);

  const selectableProfiles = React.useMemo(
    () => profiles.filter((p) => !p.managed_stage),
    [profiles],
  );

  const switchMutation = useMutation({
    mutationFn: async (nextProfileId: number) => {
      const basePolicy = defaultNodeNetworkPolicy(node);
      const nextProf = nextProfileId > 0 ? profiles.find((p) => p.id === nextProfileId) : undefined;
      if (nextProfileId > 0 && !nextProf) {
        throw new Error("未找到所选出口，请刷新后重试");
      }
      const nextPolicy: NodeNetworkPolicy = nextProf
        ? {
            ...basePolicy,
            egress_profile_id: nextProf.id,
            egress_revision: nextProf.current_revision,
          }
        : {
            ...basePolicy,
            egress_profile_id: undefined,
            egress_revision: undefined,
          };

      const previewRes = await post<NetworkReadiness>(`/api/v1/nodes/${node.id}/network/preview`, {
        network: nextPolicy,
        ...(nextPolicy.advertise_mode === "override" ? { advertise_host: node.server } : {}),
      });
      if (!previewRes.ready) {
        const reasons = (previewRes.checks ?? []).filter((c) => !c.ready).map((c) => c.message);
        setBlockReasons(reasons.length ? reasons : ["当前条件未满足，无法直接切换，请点击「高级设置」查看详情"]);
        throw new Error(reasons[0] || "当前条件未满足，无法切换出口");
      }
      if (!previewRes.impact?.token) {
        throw new Error("控制端未返回影响范围，请重试");
      }
      setBlockReasons([]);
      return put<NetworkOperation>(`/api/v1/nodes/${node.id}/network`, {
        operation_id: networkOperationID(),
        expected_revision: node.network_revision ?? 0,
        network: previewRes.network ?? nextPolicy,
        ...(nextPolicy.advertise_mode === "override" ? { advertise_host: node.server } : {}),
        expected_impact: previewRes.impact.token,
      });
    },
    onSuccess: (_op, nextProfileId) => {
      toast.success(nextProfileId === 0 ? `已将「${node.name}」切回本机直连` : `已提交「${node.name}」出口切换，等待服务器应用`);
      onSwitched();
    },
    onError: (e) => toast.fromError(e, "切换出口失败"),
  });

  const changed = targetId !== currentId;
  const canManaged = node.core === "singbox" && MANAGED_TRANSIT_PROTOCOLS.has(node.protocol) && node.enabled;

  return (
    <div className="space-y-3">
      <div className="rounded-xl border bg-muted/30 px-3 py-2">
        <div className="flex items-center justify-between gap-2">
          <span className="truncate text-xs font-semibold text-foreground">{node.name}</span>
          <span className="shrink-0 text-[11px] text-muted-foreground">
            {PROTOCOL_LABELS[node.protocol] ?? node.protocol} :{node.listen_port || node.port}
          </span>
        </div>
        <p className="mt-0.5 text-[11px] text-muted-foreground">所属服务器：{server.name}</p>
      </div>

      {canManaged && onSwitchManagedVPS && (
        <Button size="sm" variant="outline" className="w-full justify-start border-primary/35 bg-primary/5 text-primary hover:bg-primary/10" onClick={onSwitchManagedVPS}>
          <ServerIcon className="h-3.5 w-3.5" aria-hidden="true" /> 用自己其他服务器落地（自动建隧道）
        </Button>
      )}

      <div className="space-y-1.5">
        <div className="flex items-center justify-between">
          <span className="text-xs font-medium text-foreground">代理 / 本机网卡出口</span>
          <button
            type="button"
            className="inline-flex items-center gap-1 text-[11px] font-medium text-primary hover:underline"
            onClick={onAddEgress}
          >
            <Plus className="h-3 w-3" aria-hidden="true" /> 新增出口
          </button>
        </div>

        <div className="max-h-52 space-y-1.5 overflow-y-auto pr-0.5">
          {selectableProfiles.map((p) => {
            const isCurrent = p.id === currentId;
            const isPicked = p.id === targetId;
            const usable = canNodeUseEgress(node, p);
            return (
              <button
                key={p.id}
                type="button"
                disabled={!usable || switchMutation.isPending}
                onClick={() => {
                  setTargetId(p.id);
                  setBlockReasons([]);
                }}
                className={cn(
                  "flex w-full items-center justify-between gap-2 rounded-xl border px-2.5 py-2 text-left text-xs transition-colors",
                  isPicked
                    ? "border-primary bg-primary/8 text-foreground"
                    : "border-border/70 bg-background/70 hover:border-primary/40 hover:bg-muted/40",
                  !usable && "cursor-not-allowed opacity-45",
                )}
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <Globe className="h-3.5 w-3.5 shrink-0 text-emerald-600" aria-hidden="true" />
                    <span className="truncate font-medium">{p.name}</span>
                  </div>
                  <p className="mt-0.5 pl-5 text-[11px] text-muted-foreground">
                    {EGRESS_KIND[p.kind]} · v{p.current_revision}
                    {!p.enabled ? " · 已停用" : ""}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  {isCurrent && <Badge variant="outline" className="px-1.5 py-0 text-[10px]">当前</Badge>}
                  {isPicked && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
                </div>
              </button>
            );
          })}

          <button
            type="button"
            disabled={switchMutation.isPending}
            onClick={() => {
              setTargetId(0);
              setBlockReasons([]);
            }}
            className={cn(
              "flex w-full items-center justify-between gap-2 rounded-xl border border-dashed px-2.5 py-2 text-left text-xs transition-colors",
              targetId === 0
                ? "border-primary bg-primary/8 text-foreground"
                : "border-border/70 bg-background/70 hover:border-primary/40 hover:bg-muted/40",
            )}
          >
            <div className="min-w-0">
              <p className="font-medium">本机默认直连</p>
              <p className="mt-0.5 text-[11px] text-muted-foreground">解除外部出口，改走服务器默认网卡</p>
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {currentId === 0 && <Badge variant="outline" className="px-1.5 py-0 text-[10px]">当前</Badge>}
              {targetId === 0 && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
            </div>
          </button>
        </div>

        {blockReasons.length > 0 && (
          <div role="alert" className="rounded-lg border border-rose-500/30 bg-rose-500/5 px-2.5 py-2 text-[11px] text-rose-600 dark:text-rose-300">
            {blockReasons.map((msg, i) => (
              <p key={i}>{msg}</p>
            ))}
          </div>
        )}

        {changed && (
          <Button
            size="sm"
            className="w-full"
            loading={switchMutation.isPending}
            onClick={() => switchMutation.mutate(targetId)}
          >
            {targetId === 0 ? "确认切回本机直连" : "立即切换出口"}
          </Button>
        )}
      </div>

      <div className="flex flex-col gap-1.5 border-t pt-2.5">
        {currentProfile && onEditProfile && (
          <Button size="sm" variant="outline" className="w-full justify-start" onClick={() => onEditProfile(currentProfile)}>
            <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> 编辑当前出口（改 IP / 认证）
          </Button>
        )}
        <div className="grid grid-cols-2 gap-1.5">
          <Button size="sm" variant="ghost" className="text-xs" onClick={onOpenEgressLib}>
            <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 代理出口库
          </Button>
          <Button size="sm" variant="ghost" className="text-xs" onClick={onOpenAdvanced}>
            高级版本设置
          </Button>
        </div>
      </div>
    </div>
  );
}

// 真正的全屏无限拓扑画布（类似 Figma / React Flow）：
// 铺满整个视口、动态点阵无限背景、拖空白平移、滚轮按光标缩放、节点自由拖拽实时连线、自动 Fit View 居中、悬浮玻璃 HUD。
export function InfiniteTopologyCanvas({
  initialServerId,
  onClose,
}: {
  initialServerId: number;
  onClose: () => void;
}) {
  const toast = useToast();
  const qc = useQueryClient();

  const [scope, setScope] = React.useState<"focused" | "all">("focused");
  const [mobileFocusServerId, setMobileFocusServerId] = React.useState<number>(initialServerId);

  const [viewport, setViewport] = React.useState<Viewport>({ x: 160, y: 140, zoom: 1 });
  const [manualPos, setManualPos] = React.useState<Record<string, Point>>({});
  const [measuredH, setMeasuredH] = React.useState<Record<string, number>>({});
  const [measuredPortY, setMeasuredPortY] = React.useState<Record<string, number>>({});
  const [expandedServerIds, setExpandedServerIds] = React.useState<Set<number>>(() => new Set());
  const [selected, setSelected] = React.useState<Selection>(null);
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const [isPanning, setIsPanning] = React.useState(false);
  const [draggingNodeId, setDraggingNodeId] = React.useState<string | null>(null);

  const [createForServer, setCreateForServer] = React.useState<{ server: Server; mode: "node" | "raw" } | null>(null);
  const [editingRoute, setEditingRoute] = React.useState<AccessRoute | null>(null);
  const [transitForServer, setTransitForServer] = React.useState<{ server: Server; nodeId?: number } | null>(null);
  const [stoppingRoute, setStoppingRoute] = React.useState<AccessRoute | null>(null);
  const [egressSwitchTarget, setEgressSwitchTarget] = React.useState<{ server: Server; node: Node } | null>(null);
  const [egressLibServer, setEgressLibServer] = React.useState<Server | null>(null);
  const [egressEditorTarget, setEgressEditorTarget] = React.useState<{ serverId: number; initial: EgressView | null } | null>(null);
  const [loadingProfileId, setLoadingProfileId] = React.useState<number | null>(null);
  const [activeEgressNodeId, setActiveEgressNodeId] = React.useState<number>(0);
  const [canvasQuery, setCanvasQuery] = React.useState("");
  const [serverNodeQuery, setServerNodeQuery] = React.useState("");
  const [mobileSearchOpen, setMobileSearchOpen] = React.useState(false);
  const [mobileMenuOpen, setMobileMenuOpen] = React.useState(false);
  const [mobileDragUnlocked, setMobileDragUnlocked] = React.useState(false);
  const isMobileViewport = useIsMobileViewport();
  // 手机端默认进入专为竖屏设计的「焦点星图 / 逐跳钻取图」，可随时切换至「竖向自由画布」
  const [mobileViewMode, setMobileViewMode] = React.useState<"flow" | "canvas">("flow");
  const portraitCanvas = isMobileViewport && mobileViewMode === "canvas";
  const showMobileFlow = isMobileViewport && mobileViewMode === "flow";
  // 焦点星图模式加载全网图数据，确保任意横条切换或逐跳钻取都能即时看到上下游完整关系
  const filterServerId = showMobileFlow ? 0 : scope === "focused" ? initialServerId : 0;

  const stageRef = React.useRef<HTMLDivElement | null>(null);
  const viewportRef = React.useRef(viewport);
  viewportRef.current = viewport;

  const panState = React.useRef<{ active: boolean; startX: number; startY: number; originX: number; originY: number; moved: boolean; tapNodeId?: string }>({
    active: false,
    startX: 0,
    startY: 0,
    originX: 0,
    originY: 0,
    moved: false,
  });
  const dragState = React.useRef<{ id: string; startX: number; startY: number; originX: number; originY: number; moved: boolean } | null>(null);
  const activePointersRef = React.useRef<Map<number, Point>>(new Map());
  const pinchStateRef = React.useRef<{ dist: number; midX: number; midY: number; zoom: number; vx: number; vy: number } | null>(null);
  const didAutoFit = React.useRef<string>("");

  const hasOpenSubDialog = Boolean(
    createForServer || editingRoute || transitForServer || stoppingRoute || egressSwitchTarget || egressLibServer || egressEditorTarget,
  );

  // 锁定底层页面滚动 & 监听 Esc 关闭（当内部没有打开子弹窗时；子弹窗关闭后重新锁回 hidden）
  React.useEffect(() => {
    const prev = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented && !hasOpenSubDialog) {
        if (mobileMenuOpen) {
          setMobileMenuOpen(false);
          return;
        }
        if (selected) {
          setSelected(null);
          return;
        }
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = prev;
      window.removeEventListener("keydown", onKey);
    };
  }, [onClose, hasOpenSubDialog, mobileMenuOpen, selected]);

  const serversQ = useQuery({ queryKey: ["servers"], queryFn: () => get<Server[]>("/api/v1/servers"), refetchInterval: 10000 });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: () => get<Node[]>("/api/v1/nodes"), refetchInterval: 10000 });
  const routesQ = useQuery({ queryKey: ["access-routes", "all"], queryFn: () => get<AccessRoute[]>("/api/v1/access-routes"), refetchInterval: 5000 });

  const servers = serversQ.data ?? EMPTY_SERVERS;
  const allNodes = nodesQ.data ?? EMPTY_NODES;
  const rawRoutes = routesQ.data ?? EMPTY_ROUTES;

  const perServerQueries = useQueries({
    queries: servers.map((s) => ({
      queryKey: ["topology-server-extra", s.id],
      queryFn: async () => {
        const [transits, profiles, forwards] = await Promise.all([
          get<TransitItem[]>(`/api/v1/servers/${s.id}/transits`).catch(() => [] as TransitItem[]),
          get<EgressProfile[]>(`/api/v1/servers/${s.id}/egress-profiles`).catch(() => [] as EgressProfile[]),
          get<PortForward[]>(`/api/v1/servers/${s.id}/forwards`).catch(() => [] as PortForward[]),
        ]);
        return { serverId: s.id, transits, profiles, forwards };
      },
      refetchInterval: 10000,
    })),
  });

  const perServerStamp = perServerQueries.map((q) => q.dataUpdatedAt).join(",");
  const serverExtras = React.useMemo(
    () => perServerQueries.map((q) => q.data).filter((d): d is NonNullable<typeof d> => Boolean(d)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [perServerStamp],
  );

  const serverById = React.useMemo(() => new Map(servers.map((s) => [s.id, s])), [servers]);
  const nodeById = React.useMemo(() => new Map(allNodes.map((n) => [n.id, n])), [allNodes]);
  const profilesByServerId = React.useMemo(
    () => new Map(serverExtras.map((e) => [e.serverId, e.profiles])),
    [serverExtras],
  );

  // 编辑当前出口时按需拉取网卡清单，确保「本机指定网卡 / 外层路径」字段完整
  const editorInventoryQ = useQuery({
    queryKey: ["server-network", egressEditorTarget?.serverId],
    enabled: Boolean(egressEditorTarget),
    queryFn: () => get<NetworkView>(`/api/v1/servers/${egressEditorTarget!.serverId}/network`),
  });

  const openEditProfile = React.useCallback(async (profile: EgressProfile) => {
    setLoadingProfileId(profile.id);
    try {
      const detail = await get<EgressView>(`/api/v1/egress-profiles/${profile.id}?limit=10&offset=0`);
      setEgressEditorTarget({ serverId: profile.server_id, initial: detail });
    } catch (e) {
      toast.fromError(e, "读取出口详情失败");
    } finally {
      setLoadingProfileId(null);
    }
  }, [toast]);

  const toggleServerExpanded = React.useCallback((serverId: number) => {
    setExpandedServerIds((prev) => {
      const next = new Set(prev);
      if (next.has(serverId)) next.delete(serverId);
      else next.add(serverId);
      return next;
    });
  }, []);

  // 组装图节点与边（含每台服务器真实开放的监听端口插槽清单；展开服务器时逐端口直连出边并取消聚合）
  const { visibleNodes, visibleEdges, autoPositions } = React.useMemo(() => {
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

    return { visibleNodes: activeNodes, visibleEdges: filteredEdges, autoPositions: positions };
  }, [servers, allNodes, rawRoutes, serverExtras, serverById, nodeById, filterServerId, expandedServerIds, portraitCanvas, showMobileFlow]);

  const cardElRefs = React.useRef<Record<string, HTMLDivElement | null>>({});

  const isNodeExpanded = React.useCallback(
    (n: CanvasNode): boolean =>
      n.kind === "server" && Boolean(n.serverId && expandedServerIds.has(n.serverId) && (n.portSlots?.length ?? 0) > 0),
    [expandedServerIds],
  );
  const getPos = React.useCallback(
    (id: string): Point => manualPos[id] ?? autoPositions[id] ?? { x: 0, y: 0 },
    [manualPos, autoPositions],
  );
  const getWidth = React.useCallback(
    (n: CanvasNode): number => (isNodeExpanded(n) ? EXPANDED_NODE_W : NODE_W),
    [isNodeExpanded],
  );
  const getHeight = React.useCallback(
    (n: CanvasNode): number => measuredH[n.id] ?? estimateNodeHeight(n, isNodeExpanded(n)),
    [measuredH, isNodeExpanded],
  );

  // 测量每张卡片实际高度以及展开态每个端口插槽相对卡片顶部的纵向中点，确保曲线起点像素级对齐插槽圆点
  React.useLayoutEffect(() => {
    const nextH: Record<string, number> = {};
    const nextPortY: Record<string, number> = {};
    const scale = viewportRef.current.zoom || 1;
    for (const n of visibleNodes) {
      const el = cardElRefs.current[n.id];
      if (!el) continue;
      const h = Math.round(el.offsetHeight);
      if (h > 0) nextH[n.id] = h;
      if (isNodeExpanded(n)) {
        const cardRect = el.getBoundingClientRect();
        el.querySelectorAll<HTMLElement>("[data-port-key]").forEach((slotEl) => {
          const key = slotEl.dataset.portKey;
          if (!key) return;
          const sr = slotEl.getBoundingClientRect();
          nextPortY[`${n.id}::${key}`] = Math.round((sr.top - cardRect.top + sr.height / 2) / scale);
        });
      }
    }
    setMeasuredH((prev) => {
      for (const k of Object.keys(nextH)) {
        if (prev[k] !== nextH[k]) return { ...prev, ...nextH };
      }
      return prev;
    });
    setMeasuredPortY((prev) => {
      for (const k of Object.keys(nextPortY)) {
        if (prev[k] !== nextPortY[k]) return { ...prev, ...nextPortY };
      }
      return prev;
    });
  }, [visibleNodes, expandedServerIds, isNodeExpanded]);

  // 自动居中适配整个视口（Fit View）
  const fitToView = React.useCallback(
    (overridePos?: Record<string, Point>) => {
      const el = stageRef.current;
      if (!el || visibleNodes.length === 0) return;
      const rect = el.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) return;
      const posSource = overridePos ?? manualPos;

      let minX = Infinity;
      let minY = Infinity;
      let maxX = -Infinity;
      let maxY = -Infinity;
      for (const n of visibleNodes) {
        const p = posSource[n.id] ?? autoPositions[n.id] ?? { x: 0, y: 0 };
        const w = getWidth(n);
        const h = measuredH[n.id] ?? estimateNodeHeight(n, isNodeExpanded(n));
        if (p.x < minX) minX = p.x;
        if (p.y < minY) minY = p.y;
        if (p.x + w > maxX) maxX = p.x + w;
        if (p.y + h > maxY) maxY = p.y + h;
      }
      const contentW = Math.max(1, maxX - minX);
      const contentH = Math.max(1, maxY - minY);
      const isNarrow = rect.width < 640;
      const padX = isNarrow ? 28 : 110;
      const padY = isNarrow ? 84 : 110;
      const scaleX = (rect.width - padX * 2) / contentW;
      const scaleY = (rect.height - padY * 2) / contentH;
      const nextZoom = Number(Math.max(MIN_ZOOM, Math.min(1.08, Math.min(scaleX, scaleY))).toFixed(2));
      const cx = (minX + maxX) / 2;
      const cy = (minY + maxY) / 2;
      setViewport({
        x: Math.round(rect.width / 2 - cx * nextZoom),
        y: Math.round(rect.height / 2 - cy * nextZoom),
        zoom: nextZoom,
      });
    },
    [visibleNodes, manualPos, autoPositions, measuredH, getWidth, isNodeExpanded],
  );

  // 首次加载、切换视图作用域、切换竖向画布或展开/收起端口时自动居中适配
  const expandedKey = [...expandedServerIds].sort((a, b) => a - b).join(",");
  const layoutKey = `${scope}-${portraitCanvas ? "v" : "h"}-${expandedKey}-${visibleNodes.map((n) => n.id).join("|")}`;
  React.useEffect(() => {
    if (showMobileFlow || visibleNodes.length === 0) return;
    if (didAutoFit.current === layoutKey) return;
    const raf = requestAnimationFrame(() => {
      didAutoFit.current = layoutKey;
      fitToView();
    });
    return () => cancelAnimationFrame(raf);
  }, [layoutKey, visibleNodes.length, fitToView, showMobileFlow]);

  // 鼠标滚轮以光标位置为锚点平滑缩放
  React.useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const rect = el.getBoundingClientRect();
      const cursorX = e.clientX - rect.left;
      const cursorY = e.clientY - rect.top;
      const cur = viewportRef.current;
      const factor = e.deltaY < 0 ? 1.1 : 1 / 1.1;
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((cur.zoom * factor).toFixed(3))));
      if (nextZoom === cur.zoom) return;
      const worldX = (cursorX - cur.x) / cur.zoom;
      const worldY = (cursorY - cur.y) / cur.zoom;
      setViewport({
        x: Math.round(cursorX - worldX * nextZoom),
        y: Math.round(cursorY - worldY * nextZoom),
        zoom: nextZoom,
      });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  // 按钮缩放（以视口中心为锚点）
  const zoomBy = (delta: number) => {
    const el = stageRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const cx = rect.width / 2;
    const cy = rect.height / 2;
    setViewport((cur) => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((cur.zoom + delta).toFixed(2))));
      const wx = (cx - cur.x) / cur.zoom;
      const wy = (cy - cur.y) / cur.zoom;
      return { x: Math.round(cx - wx * nextZoom), y: Math.round(cy - wy * nextZoom), zoom: nextZoom };
    });
  };

  // 启动双指捏合缩放（支持触屏双指实时缩放 + 同步平移）
  const beginPinchIfReady = () => {
    if (activePointersRef.current.size !== 2) return false;
    const pts = [...activePointersRef.current.values()];
    const dist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
    if (dist < 10) return false;
    const rect = stageRef.current?.getBoundingClientRect();
    const midX = (pts[0].x + pts[1].x) / 2 - (rect?.left ?? 0);
    const midY = (pts[0].y + pts[1].y) / 2 - (rect?.top ?? 0);
    const cur = viewportRef.current;
    pinchStateRef.current = { dist, midX, midY, zoom: cur.zoom, vx: cur.x, vy: cur.y };
    dragState.current = null;
    setDraggingNodeId(null);
    panState.current.active = false;
    setIsPanning(false);
    return true;
  };

  // 画布平移与双指缩放事件
  const handleStagePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType !== "touch" && e.button !== 0 && e.button !== 1) return;
    if (e.pointerType === "touch") {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (beginPinchIfReady()) {
        e.currentTarget.setPointerCapture(e.pointerId);
        return;
      }
    }
    if ((e.target as HTMLElement).closest("[data-topo-interactive='true']")) return;
    setMobileMenuOpen(false);
    e.currentTarget.setPointerCapture(e.pointerId);
    panState.current = {
      active: true,
      startX: e.clientX,
      startY: e.clientY,
      originX: viewportRef.current.x,
      originY: viewportRef.current.y,
      moved: false,
    };
    setIsPanning(true);
  };

  const handleStagePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch" && activePointersRef.current.has(e.pointerId)) {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (pinchStateRef.current && activePointersRef.current.size >= 2) {
        const pts = [...activePointersRef.current.values()];
        const curDist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
        const rect = stageRef.current?.getBoundingClientRect();
        const curMidX = (pts[0].x + pts[1].x) / 2 - (rect?.left ?? 0);
        const curMidY = (pts[0].y + pts[1].y) / 2 - (rect?.top ?? 0);
        const init = pinchStateRef.current;
        const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((init.zoom * (curDist / init.dist)).toFixed(3))));
        const worldX = (init.midX - init.vx) / init.zoom;
        const worldY = (init.midY - init.vy) / init.zoom;
        setViewport({
          x: Math.round(curMidX - worldX * nextZoom),
          y: Math.round(curMidY - worldY * nextZoom),
          zoom: nextZoom,
        });
        return;
      }
    }
    if (dragState.current) {
      const d = dragState.current;
      const dx = e.clientX - d.startX;
      const dy = e.clientY - d.startY;
      if (!d.moved && Math.hypot(dx, dy) >= 4) d.moved = true;
      if (d.moved) {
        const z = viewportRef.current.zoom;
        setManualPos((prev) => ({
          ...prev,
          [d.id]: { x: Math.round(d.originX + dx / z), y: Math.round(d.originY + dy / z) },
        }));
      }
      return;
    }
    if (!panState.current.active) return;
    const dx = e.clientX - panState.current.startX;
    const dy = e.clientY - panState.current.startY;
    if (!panState.current.moved && Math.hypot(dx, dy) >= 4) panState.current.moved = true;
    setViewport((cur) => ({
      ...cur,
      x: Math.round(panState.current.originX + dx),
      y: Math.round(panState.current.originY + dy),
    }));
  };

  const handleStagePointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch") {
      activePointersRef.current.delete(e.pointerId);
      if (activePointersRef.current.size < 2 && pinchStateRef.current) {
        pinchStateRef.current = null;
        return;
      }
    }
    if (dragState.current) {
      const finished = dragState.current;
      dragState.current = null;
      setDraggingNodeId(null);
      if (!finished.moved) {
        const node = visibleNodes.find((n) => n.id === finished.id);
        if (node) setSelected({ type: "node", node });
      }
      return;
    }
    if (panState.current.active) {
      const wasClick = !panState.current.moved;
      const tapNodeId = panState.current.tapNodeId;
      panState.current.active = false;
      panState.current.tapNodeId = undefined;
      setIsPanning(false);
      if (wasClick) {
        if (tapNodeId) {
          const node = visibleNodes.find((n) => n.id === tapNodeId);
          if (node) setSelected({ type: "node", node });
        } else {
          setSelected(null);
        }
      }
    }
  };

  const handleNodePointerDown = (e: React.PointerEvent<HTMLDivElement>, node: CanvasNode) => {
    if (e.pointerType !== "touch" && e.button !== 0) return;
    e.stopPropagation();
    if (e.pointerType === "touch") {
      activePointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (beginPinchIfReady()) {
        stageRef.current?.setPointerCapture(e.pointerId);
        return;
      }
      // 触屏默认锁定卡片拖拽，单指在卡片上滑动直接平滑平移画布、轻点打开卡片详情，防止误拖散布局
      if (!mobileDragUnlocked) {
        stageRef.current?.setPointerCapture(e.pointerId);
        panState.current = {
          active: true,
          startX: e.clientX,
          startY: e.clientY,
          originX: viewportRef.current.x,
          originY: viewportRef.current.y,
          moved: false,
          tapNodeId: node.id,
        };
        setIsPanning(true);
        return;
      }
    }
    stageRef.current?.setPointerCapture(e.pointerId);
    const pos = getPos(node.id);
    dragState.current = {
      id: node.id,
      startX: e.clientX,
      startY: e.clientY,
      originX: pos.x,
      originY: pos.y,
      moved: false,
    };
    setDraggingNodeId(node.id);
  };

  // 实时计算贝塞尔曲线几何（展开态按每个端口插槽精确锚定起点，终点均匀收束在目标卡片左边缘内）
  const nodeByMap = React.useMemo(() => new Map(visibleNodes.map((n) => [n.id, n])), [visibleNodes]);
  const curves = React.useMemo(() => {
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
  }, [visibleEdges, nodeByMap, getPos, getWidth, getHeight, isNodeExpanded, measuredPortY, portraitCanvas]);

  // 快捷操作 mutations
  const refreshAll = () => {
    void qc.invalidateQueries({ queryKey: ["access-routes"] });
    void qc.invalidateQueries({ queryKey: ["topology-server-extra"] });
    void qc.invalidateQueries({ queryKey: ["egress-profiles"] });
    void qc.invalidateQueries({ queryKey: ["egress-profile"] });
    void qc.invalidateQueries({ queryKey: ["managed-transits"] });
    void qc.invalidateQueries({ queryKey: ["transit-entry-nodes"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
    void qc.invalidateQueries({ queryKey: ["servers"] });
  };
  const copyRouteNode = useMutation({
    mutationFn: async (r: AccessRoute) => {
      const n = await get<{ uri: string }>(`/api/v1/access-routes/${r.id}/node`);
      if (!n.uri) throw new Error("单节点链接无法保留该线路参数，请通过订阅导入");
      if (!(await copyText(n.uri))) throw new Error("复制失败，请检查浏览器剪贴板权限");
    },
    onSuccess: () => toast.success("已复制线路接入节点"),
    onError: (e) => toast.fromError(e),
  });
  const retryRoute = useMutation({
    mutationFn: (r: AccessRoute) => post(`/api/v1/access-routes/${r.id}/retry`, { expected_revision: r.revision }),
    onSuccess: () => { refreshAll(); toast.success("已重新下发线路配置"); },
    onError: (e) => toast.fromError(e),
  });
  const stopRoute = useMutation({
    mutationFn: (r: AccessRoute) => api(`/api/v1/access-routes/${r.id}`, { method: "DELETE", json: { expected_revision: r.revision } }),
    onSuccess: () => { setStoppingRoute(null); setSelected(null); refreshAll(); toast.success("正在停止线路并按顺序清理转发"); },
    onError: (e) => toast.fromError(e),
  });

  const normalizedQuery = canvasQuery.trim().toLowerCase();
  const queryMatchedNodeIds = React.useMemo(() => {
    if (!normalizedQuery) return null;
    const set = new Set<string>();
    for (const n of visibleNodes) {
      const nodeText = `${n.title} ${n.subtitle} ${(n.nodes ?? []).map((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`).join(" ")}`.toLowerCase();
      if (nodeText.includes(normalizedQuery)) set.add(n.id);
    }
    for (const e of visibleEdges) {
      const edgeNodes = e.bundledNodes ?? (e.egressNode ? [e.egressNode] : []);
      const edgeText = `${e.label} ${e.route?.name ?? ""} ${e.egressProfile?.name ?? ""} ${edgeNodes.map((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`).join(" ")}`.toLowerCase();
      if (edgeText.includes(normalizedQuery)) {
        set.add(e.from);
        set.add(e.to);
      }
    }
    return set;
  }, [normalizedQuery, visibleNodes, visibleEdges]);

  const activeKey = hoveredId ?? (selected?.type === "edge" ? selected.edge.groupId : selected?.type === "node" ? selected.node.id : null);
  const isEdgeHi = (e: CanvasEdge) => {
    if (queryMatchedNodeIds) return queryMatchedNodeIds.has(e.from) && queryMatchedNodeIds.has(e.to);
    return !activeKey || e.groupId === activeKey || e.from === activeKey || e.to === activeKey;
  };
  const isNodeHi = (n: CanvasNode) => {
    if (queryMatchedNodeIds) return queryMatchedNodeIds.has(n.id);
    return !activeKey || n.id === activeKey || visibleEdges.some((e) => (e.groupId === activeKey || e.from === activeKey || e.to === activeKey) && (e.from === n.id || e.to === n.id));
  };

  const focusServer = serverById.get(initialServerId);
  const mobileActiveServer = serverById.get(mobileFocusServerId) ?? focusServer ?? servers.find((s) => s.enabled) ?? servers[0];
  const defaultEntryServer = focusServer ?? servers.find((s) => s.enabled) ?? servers[0];
  const loading = serversQ.isPending || nodesQ.isPending || routesQ.isPending;

  const hasOut = React.useMemo(() => new Set(visibleEdges.map((e) => e.from)), [visibleEdges]);
  const hasIn = React.useMemo(() => new Set(visibleEdges.map((e) => e.to)), [visibleEdges]);
  const edgeById = React.useMemo(() => new Map(visibleEdges.map((e) => [e.id, e])), [visibleEdges]);
  const expandableServerIds = React.useMemo(
    () =>
      visibleNodes
        .filter((n) => n.kind === "server" && n.serverId && (n.portSlots?.length ?? 0) > 0)
        .map((n) => n.serverId!),
    [visibleNodes],
  );
  const allPortsExpanded =
    expandableServerIds.length > 0 && expandableServerIds.every((id) => expandedServerIds.has(id));
  const toggleAllPorts = () => {
    setExpandedServerIds((prev) => {
      if (expandableServerIds.length > 0 && expandableServerIds.every((id) => prev.has(id))) {
        const next = new Set(prev);
        for (const id of expandableServerIds) next.delete(id);
        return next;
      }
      const next = new Set(prev);
      for (const id of expandableServerIds) next.add(id);
      return next;
    });
  };

  return (
    <>
    <div
      role="dialog"
      aria-modal="true"
      aria-label="全屏网络拓扑"
      className="fixed inset-0 z-40 overflow-hidden bg-background"
    >
      {showMobileFlow ? (
        <MobileFocusTopology
          visibleNodes={visibleNodes}
          visibleEdges={visibleEdges}
          focusServerId={mobileFocusServerId}
          onChangeFocusServer={setMobileFocusServerId}
          loading={loading}
          selected={selected}
          onSelect={setSelected}
          onSwitchCanvas={() => {
            setMobileViewMode("canvas");
            setSelected(null);
            setManualPos({});
          }}
          onClose={onClose}
          onCreateRoute={() => mobileActiveServer && setCreateForServer({ server: mobileActiveServer, mode: "node" })}
          onCreateTransit={() => mobileActiveServer && setTransitForServer({ server: mobileActiveServer })}
          hasEntryServer={Boolean(mobileActiveServer)}
        />
      ) : (
      <div
        ref={stageRef}
        onPointerDown={handleStagePointerDown}
        onPointerMove={handleStagePointerMove}
        onPointerUp={handleStagePointerUp}
        onPointerCancel={handleStagePointerUp}
        className={cn(
          "relative h-full w-full touch-none overscroll-none overflow-hidden select-none bg-background",
          isPanning ? "cursor-grabbing" : "cursor-grab",
        )}
        style={{
          backgroundImage: "radial-gradient(color-mix(in oklab, var(--color-border) 85%, transparent) 1.25px, transparent 1.25px)",
          backgroundPosition: `${viewport.x}px ${viewport.y}px`,
          backgroundSize: `${24 * viewport.zoom}px ${24 * viewport.zoom}px`,
        }}
      >
      {/* 无限画布世界图层 */}
      {loading ? (
        <div className="flex h-full w-full items-center justify-center"><Spinner /></div>
      ) : (
        <div
          className="absolute left-0 top-0 origin-top-left"
          style={{ transform: `translate3d(${viewport.x}px, ${viewport.y}px, 0) scale(${viewport.zoom})` }}
        >
          {/* SVG 贝塞尔曲线层（无边界裁切） */}
          <svg
            className="pointer-events-none absolute left-0 top-0 h-1 w-1 overflow-visible"
            aria-hidden="true"
          >
            <defs>
              {["#f97316", "#10b981", "#64748b", "#94a3b8", "#d97706", "#e11d48"].map((c) => (
                <marker
                  key={c}
                  id={`inf-arrow-${c.slice(1)}`}
                  viewBox="0 0 10 10"
                  refX="8"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path d="M 0 1 L 9 5 L 0 9 z" fill={c} />
                </marker>
              ))}
            </defs>
            {curves.map(({ edge, d }) => {
              const st = edgeStroke(edge.kind, edge.tone);
              const hi = isEdgeHi(edge);
              return (
                <path
                  key={edge.id}
                  d={d}
                  fill="none"
                  stroke={st.stroke}
                  strokeWidth={hi ? (edge.bundledNodes ? 3.2 : 2.4) : 1.5}
                  strokeDasharray={st.dash}
                  opacity={hi ? 0.95 : 0.22}
                  markerEnd={`url(#inf-arrow-${st.stroke.slice(1)})`}
                />
              );
            })}
          </svg>

          {/* 可点击连线胶囊标签层 */}
          {curves.map(({ edge, mx, my, compactLabel }) => {
            const st = edgeStroke(edge.kind, edge.tone);
            const hi = isEdgeHi(edge);
            const isSel = selected?.type === "edge" && selected.edge.id === edge.id;
            const isFocused = isSel || hoveredId === edge.groupId;
            if (compactLabel && !isFocused) return null;
            return (
              <button
                key={`lbl-${edge.id}`}
                type="button"
                data-topo-interactive="true"
                onClick={(ev) => {
                  ev.stopPropagation();
                  setSelected({ type: "edge", edge });
                }}
                onMouseEnter={() => setHoveredId(edge.groupId)}
                onMouseLeave={() => setHoveredId(null)}
                style={{ left: mx, top: my }}
                className={cn(
                  "absolute z-10 -translate-x-1/2 -translate-y-1/2 cursor-pointer whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium shadow-xs transition-opacity",
                  st.badge,
                  hi ? "opacity-100" : "opacity-25",
                  isSel && "ring-2 ring-primary/45",
                )}
              >
                {edge.label}
              </button>
            );
          })}

          {/* 可自由拖拽的节点卡片层 */}
          {visibleNodes.map((n) => {
            const pos = getPos(n.id);
            const hi = isNodeHi(n);
            const isSel = selected?.type === "node" && selected.node.id === n.id;
            const isDragging = draggingNodeId === n.id;
            const isFocus = n.serverId === initialServerId;
            const expanded = isNodeExpanded(n);
            const slotCount = n.portSlots?.length ?? 0;
            const cardWidth = getWidth(n);
            return (
              <div
                key={n.id}
                data-topo-interactive="true"
                ref={(el) => {
                  cardElRefs.current[n.id] = el;
                }}
                onPointerDown={(e) => handleNodePointerDown(e, n)}
                onMouseEnter={() => setHoveredId(n.id)}
                onMouseLeave={() => setHoveredId(null)}
                style={{ left: pos.x, top: pos.y, width: cardWidth }}
                className={cn(
                  "group absolute z-20 rounded-2xl border bg-card/95 p-3.5 text-left shadow-sm backdrop-blur-xs transition-shadow",
                  isDragging ? "z-30 cursor-grabbing shadow-xl ring-2 ring-primary/50" : "cursor-grab hover:border-primary/45 hover:shadow-md",
                  isSel && "border-primary ring-2 ring-primary/30",
                  isFocus && !isSel && "border-primary/40",
                  n.kind !== "server" && "border-dashed",
                  hi ? "opacity-100" : "opacity-30",
                )}
              >
                {/* 锚点圆点（桌面横向在左右边；手机竖向画布在上下边；展开态由每个端口插槽独立提供出点） */}
                {hasIn.has(n.id) && (
                  <span
                    aria-hidden="true"
                    className={cn(
                      "pointer-events-none absolute h-3 w-3 rounded-full border-2 border-card bg-primary/80 shadow-2xs",
                      portraitCanvas ? "-top-1.5 left-1/2 -translate-x-1/2" : "-left-1.5 top-1/2 -translate-y-1/2",
                    )}
                  />
                )}
                {hasOut.has(n.id) && (!expanded || portraitCanvas) && (
                  <span
                    aria-hidden="true"
                    className={cn(
                      "pointer-events-none absolute h-3 w-3 rounded-full border-2 border-card bg-primary/80 shadow-2xs",
                      portraitCanvas ? "-bottom-1.5 left-1/2 -translate-x-1/2" : "-right-1.5 top-1/2 -translate-y-1/2",
                    )}
                  />
                )}

                <div className="flex items-start justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-2">
                    {n.kind === "server" ? (
                      <ServerIcon className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
                    ) : n.kind === "external_egress" ? (
                      <Globe className="h-4 w-4 shrink-0 text-emerald-600" aria-hidden="true" />
                    ) : n.kind === "direct_egress" ? (
                      <Globe className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    ) : (
                      <Network className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    )}
                    <span className="truncate text-sm font-semibold">{n.title}</span>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {n.online !== undefined && (
                      <span
                        className={cn("h-2 w-2 rounded-full", n.online ? "bg-emerald-500" : "bg-muted-foreground/45")}
                        title={n.online ? "在线" : "离线"}
                      />
                    )}
                    <Move className="h-3.5 w-3.5 text-muted-foreground/40 opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
                  </div>
                </div>
                <p className="mt-1 truncate text-xs text-muted-foreground">{n.subtitle}</p>

                {expanded && n.portSlots && n.portSlots.length > 0 ? (
                  <div className="mt-2.5 space-y-1.5 border-t pt-2.5">
                    {n.portSlots.map((slot) => {
                      const slotEdge = edgeById.get(slot.edgeId);
                      const isSlotSel =
                        selected?.type === "edge" &&
                        (selected.edge.id === slot.edgeId || selected.edge.groupId === slot.edgeGroupId);
                      const isSlotHover = hoveredId === slot.edgeGroupId;
                      return (
                        <button
                          key={slot.key}
                          type="button"
                          data-port-key={slot.key}
                          data-topo-interactive="true"
                          onPointerDown={(ev) => ev.stopPropagation()}
                          onClick={(ev) => {
                            ev.stopPropagation();
                            if (slotEdge) {
                              setSelected({ type: "edge", edge: slotEdge });
                            } else {
                              setSelected({ type: "node", node: n });
                            }
                          }}
                          onMouseEnter={(ev) => {
                            ev.stopPropagation();
                            setHoveredId(slot.edgeGroupId);
                          }}
                          onMouseLeave={(ev) => {
                            ev.stopPropagation();
                            setHoveredId(n.id);
                          }}
                          className={cn(
                            "relative flex w-full cursor-pointer items-center justify-between gap-2 rounded-xl border px-2.5 py-1.5 text-left transition-colors",
                            isSlotSel
                              ? "border-primary bg-primary/10 ring-1 ring-primary/30"
                              : isSlotHover
                                ? "border-primary/45 bg-muted/70"
                                : "border-border/70 bg-muted/35 hover:border-primary/35 hover:bg-muted/60",
                          )}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-1.5">
                              <span className="mono shrink-0 rounded bg-card px-1.5 py-0.5 text-[10px] font-semibold text-foreground shadow-2xs">
                                :{slot.port}
                              </span>
                              <span className="truncate text-[11px] font-medium text-foreground">{slot.title}</span>
                            </div>
                            <p className="mt-0.5 truncate text-[10px] text-muted-foreground">{slot.protocol}</p>
                          </div>
                          <span
                            className={cn(
                              "max-w-[7.2rem] shrink-0 truncate rounded-full px-2 py-0.5 text-[10px] font-semibold",
                              portDestPillClass(slot.destKind, slot.tone),
                            )}
                            title={slot.destLabel}
                          >
                            {slot.destLabel}
                          </span>
                          {/* 端口行独立右侧连线圆点（紧贴卡片右边框，与曲线起点像素级对齐） */}
                          {slotEdge && (
                            <span
                              aria-hidden="true"
                              className={cn(
                                "pointer-events-none absolute -right-[20px] top-1/2 h-2.5 w-2.5 -translate-y-1/2 rounded-full border-2 border-card shadow-2xs transition-transform",
                                portDotClass(slot.destKind, slot.tone),
                                (isSlotSel || isSlotHover) && "scale-125",
                              )}
                            />
                          )}
                        </button>
                      );
                    })}
                  </div>
                ) : (
                  n.nodes &&
                  n.nodes.length > 0 && (
                    <div className="mt-2.5 flex flex-wrap gap-1">
                      {n.nodes.length <= 4 ? (
                        n.nodes.map((nd) => (
                          <span key={nd.id} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                            {PROTOCOL_LABELS[nd.protocol] ?? nd.protocol} :{nd.listen_port || nd.port}
                          </span>
                        ))
                      ) : (
                        <>
                          {summarizeCardProtocols(n.nodes).map((item) => (
                            <span key={item.label} className="rounded-md bg-muted px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">
                              {item.label} ×{item.count}
                            </span>
                          ))}
                          <span className="rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary">
                            共 {n.nodes.length} 个
                          </span>
                        </>
                      )}
                    </div>
                  )
                )}

                {n.kind === "server" && n.serverId && slotCount > 0 && (
                  <div className="mt-2.5 flex items-center justify-between border-t border-border/60 pt-2">
                    <span className="text-[11px] text-muted-foreground">
                      {expanded ? `已展开 ${slotCount} 个监听端口` : `${slotCount} 个监听端口`}
                    </span>
                    <button
                      type="button"
                      data-topo-interactive="true"
                      onPointerDown={(ev) => ev.stopPropagation()}
                      onClick={(ev) => {
                        ev.stopPropagation();
                        toggleServerExpanded(n.serverId!);
                      }}
                      className={cn(
                        "inline-flex cursor-pointer items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-semibold transition-colors",
                        expanded
                          ? "bg-primary/12 text-primary hover:bg-primary/20"
                          : "bg-muted text-foreground/80 hover:bg-accent hover:text-foreground",
                      )}
                    >
                      {expanded ? (
                        <>
                          收起端口 <ChevronUp className="h-3 w-3" aria-hidden="true" />
                        </>
                      ) : (
                        <>
                          展开端口 <ChevronDown className="h-3 w-3" aria-hidden="true" />
                        </>
                      )}
                    </button>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* 移动端画布模式单行极简顶部 HUD（零重叠，支持一键切回「轨道视图」） */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute inset-x-3 top-[calc(0.75rem+env(safe-area-inset-top))] z-30 flex flex-col gap-2 md:hidden"
      >
        <div className="flex items-center gap-1.5 rounded-2xl border bg-card/92 p-1.5 shadow-md backdrop-blur-md">
          <Button size="sm" variant="outline" className="h-9 w-9 shrink-0 rounded-xl p-0" aria-label="退出全屏" onClick={onClose}>
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
          </Button>
          <div className="min-w-0 flex-1">
            <Tabs
              variant="pill"
              className="w-full"
              value={scope}
              onChange={(v) => {
                setScope(v as "focused" | "all");
                setSelected(null);
              }}
              items={[
                { value: "focused", label: "本机" },
                { value: "all", label: `全部 (${servers.length})` },
              ]}
            />
          </div>
          <Button
            size="sm"
            variant="outline"
            className="h-9 shrink-0 rounded-xl px-2.5 text-xs"
            onClick={() => {
              setMobileViewMode("flow");
              setSelected(null);
            }}
          >
            焦点
          </Button>
          <Button
            size="sm"
            variant={mobileMenuOpen ? "secondary" : "ghost"}
            className="h-9 w-9 shrink-0 rounded-xl p-0"
            aria-label="更多画布操作"
            onClick={() => {
              setMobileMenuOpen((v) => !v);
              setMobileSearchOpen(false);
            }}
          >
            <MoreHorizontal className="h-4 w-4" />
          </Button>
        </div>

        {mobileSearchOpen && (
          <div className="relative rounded-2xl border bg-card/95 p-1.5 shadow-md backdrop-blur-md">
            <Search className="pointer-events-none absolute left-4 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input
              className="h-10 rounded-xl pl-9 pr-8"
              placeholder="定位节点、端口或服务器…"
              aria-label="在画布中搜索节点或服务器"
              value={canvasQuery}
              onChange={(e) => setCanvasQuery(e.target.value)}
            />
            {canvasQuery && (
              <button
                type="button"
                aria-label="清空画布搜索"
                onClick={() => setCanvasQuery("")}
                className="absolute right-3 top-1/2 inline-flex h-7 w-7 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground hover:bg-accent"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        )}

        {mobileMenuOpen && (
          <div className="grid grid-cols-2 gap-1.5 rounded-2xl border bg-card/95 p-2 shadow-lift backdrop-blur-md">
            {expandableServerIds.length > 0 && (
              <Button
                size="sm"
                variant={allPortsExpanded ? "secondary" : "outline"}
                className="justify-start rounded-xl"
                onClick={() => {
                  toggleAllPorts();
                  setMobileMenuOpen(false);
                }}
              >
                {allPortsExpanded ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
                {allPortsExpanded ? "收起端口" : "展开全部端口"}
              </Button>
            )}
            <Button
              size="sm"
              variant={mobileDragUnlocked ? "secondary" : "outline"}
              className="justify-start rounded-xl"
              onClick={() => {
                setMobileDragUnlocked((v) => !v);
                setMobileMenuOpen(false);
              }}
            >
              {mobileDragUnlocked ? <Unlock className="h-3.5 w-3.5" /> : <Lock className="h-3.5 w-3.5" />}
              {mobileDragUnlocked ? "锁定卡片位置" : "解锁拖拽排布"}
            </Button>
            <Button
              size="sm"
              variant="outline"
              className="justify-start rounded-xl"
              disabled={!defaultEntryServer}
              onClick={() => {
                setMobileMenuOpen(false);
                if (defaultEntryServer) setTransitForServer({ server: defaultEntryServer });
              }}
            >
              <ArrowRightLeft className="h-3.5 w-3.5" /> 节点接落地
            </Button>
            <Button
              size="sm"
              variant="outline"
              className="justify-start rounded-xl"
              disabled={!defaultEntryServer}
              onClick={() => {
                setMobileMenuOpen(false);
                if (defaultEntryServer) setCreateForServer({ server: defaultEntryServer, mode: "raw" });
              }}
            >
              <Network className="h-3.5 w-3.5" aria-hidden="true" /> 多跳转发链
            </Button>
            <Button
              size="sm"
              className="justify-start rounded-xl"
              disabled={!defaultEntryServer}
              onClick={() => {
                setMobileMenuOpen(false);
                if (defaultEntryServer) setCreateForServer({ server: defaultEntryServer, mode: "node" });
              }}
            >
              <Plus className="h-3.5 w-3.5" /> 创建组网
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="col-span-2 justify-center rounded-xl"
              onClick={() => {
                setManualPos({});
                setMobileMenuOpen(false);
                requestAnimationFrame(() => fitToView({}));
              }}
            >
              <LayoutGrid className="h-3.5 w-3.5" /> 整理自动布局
            </Button>
          </div>
        )}
      </div>

      {/* 桌面端左上角悬浮 HUD：退出 + 标题 + 范围切换 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute left-4 top-4 z-30 hidden max-w-[calc(100%-26rem)] flex-wrap items-center gap-2 rounded-2xl border bg-card/88 p-1.5 shadow-md backdrop-blur-md md:flex"
      >
        <Button size="sm" variant="outline" className="rounded-xl" onClick={onClose}>
          <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" /> 退出全屏
        </Button>
        <div className="hidden min-w-0 items-center gap-1.5 px-2 text-xs font-semibold xl:flex">
          <Waypoints className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
          <span className="max-w-44 truncate">{focusServer ? `${focusServer.name} · 拓扑画布` : "网络拓扑画布"}</span>
        </div>
        <Tabs
          variant="pill"
          value={scope}
          onChange={(v) => {
            setScope(v as "focused" | "all");
            setSelected(null);
          }}
          items={[
            { value: "focused", label: "仅看本机相关" },
            { value: "all", label: `全部服务器 (${servers.length})` },
          ]}
        />
        {expandableServerIds.length > 0 && (
          <Button
            size="sm"
            variant={allPortsExpanded ? "secondary" : "outline"}
            className={cn("rounded-xl", allPortsExpanded && "border border-primary/35 text-primary")}
            onClick={toggleAllPorts}
          >
            {allPortsExpanded ? (
              <>
                <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" /> 收起端口
              </>
            ) : (
              <>
                <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" /> 展开全部端口
              </>
            )}
          </Button>
        )}
        {(visibleNodes.length >= 4 || allNodes.length > 6) && (
          <div className="relative hidden w-44 lg:block">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input
              className="h-8 rounded-xl pl-8 pr-6 text-xs"
              placeholder="定位节点 / 服务器…"
              aria-label="在画布中搜索节点或服务器"
              value={canvasQuery}
              onChange={(e) => setCanvasQuery(e.target.value)}
            />
            {canvasQuery && (
              <button
                type="button"
                aria-label="清空画布搜索"
                onClick={() => setCanvasQuery("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
        )}
      </div>

      {/* 桌面端右上角悬浮 HUD：原地操作按钮 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute right-4 top-4 z-30 hidden flex-wrap items-center gap-2 rounded-2xl border bg-card/88 p-1.5 shadow-md backdrop-blur-md md:flex"
      >
        <Button size="sm" variant="outline" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setTransitForServer({ server: defaultEntryServer })}>
          <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 节点接落地
        </Button>
        <Button size="sm" variant="outline" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "raw" })}>
          <Network className="h-3.5 w-3.5" aria-hidden="true" /> 多跳转发链
        </Button>
        <Button size="sm" className="rounded-xl" disabled={!defaultEntryServer} onClick={() => defaultEntryServer && setCreateForServer({ server: defaultEntryServer, mode: "node" })}>
          <Plus className="h-3.5 w-3.5" aria-hidden="true" /> 创建组网
        </Button>
      </div>

      {/* 左下角悬浮 HUD：图例 + 手势提示 */}
      <div
        data-topo-interactive="true"
        className="pointer-events-auto absolute bottom-4 left-4 z-30 hidden flex-wrap items-center gap-3.5 rounded-2xl border bg-card/88 px-3.5 py-2 text-xs text-muted-foreground shadow-md backdrop-blur-md md:flex"
      >
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-orange-500" />组网</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-emerald-500" />接落地</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-0 w-4 border-t-2 border-dashed border-slate-400" />本机直连</span>
        <span className="inline-flex items-center gap-1.5"><span className="h-2 w-4 rounded-full bg-slate-500" />端口转发</span>
        <span className="h-3 w-px bg-border" aria-hidden="true" />
        <span>拖拽空白平移 · 拖动卡片排布 · 滚轮缩放</span>
      </div>

      {/* 右下角悬浮 HUD：缩放 + 居中适配 + 一键整理布局（手机端弹出底部抽屉时自动让位） */}
      <div
        data-topo-interactive="true"
        className={cn(
          "pointer-events-auto absolute right-3 bottom-[calc(0.75rem+env(safe-area-inset-bottom))] z-30 flex items-center gap-1 rounded-2xl border bg-card/90 p-1.5 shadow-md backdrop-blur-md md:right-4 md:bottom-4",
          selected && "max-md:hidden",
        )}
      >
        <Button size="sm" variant="ghost" className="h-9 w-9 rounded-xl p-0 md:h-8 md:w-8" aria-label="缩小画布" disabled={viewport.zoom <= MIN_ZOOM} onClick={() => zoomBy(-0.15)}>
          <ZoomOut className="h-4 w-4" />
        </Button>
        <span className="min-w-11 text-center text-xs font-medium tabular-nums md:min-w-12">{Math.round(viewport.zoom * 100)}%</span>
        <Button size="sm" variant="ghost" className="h-9 w-9 rounded-xl p-0 md:h-8 md:w-8" aria-label="放大画布" disabled={viewport.zoom >= MAX_ZOOM} onClick={() => zoomBy(0.15)}>
          <ZoomIn className="h-4 w-4" />
        </Button>
        <span className="mx-0.5 h-4 w-px bg-border" aria-hidden="true" />
        <Button size="sm" variant="ghost" className="h-9 rounded-xl px-2.5 text-xs md:h-8" title="居中适配视口" onClick={() => fitToView()}>
          <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" /> 居中
        </Button>
        <Button
          size="sm"
          variant="ghost"
          className="hidden h-8 rounded-xl px-2.5 text-xs md:inline-flex"
          title="恢复自动分列布局"
          onClick={() => {
            setManualPos({});
            requestAnimationFrame(() => fitToView({}));
          }}
        >
          <LayoutGrid className="h-3.5 w-3.5" aria-hidden="true" /> 整理布局
        </Button>
      </div>

      {/* 结束自由画布 stageRef 分支；详情抽屉由轨道视图与自由画布共用 */}
      </div>
      )}

      {/* 悬浮详情抽屉：桌面端右侧悬浮，手机端为地图式无遮罩浮起半高 Bottom Sheet（不遮暗上方高亮链路） */}
      {selected && (
        <aside
          data-topo-interactive="true"
          aria-label="拓扑选中详情"
          className="pointer-events-auto absolute inset-x-0 bottom-0 z-40 max-h-[48dvh] w-full overflow-y-auto overscroll-contain rounded-t-3xl border-t border-border/80 bg-card/98 p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] shadow-[0_-12px_36px_-10px_rgba(15,23,42,0.22)] backdrop-blur-md md:inset-x-auto md:bottom-auto md:right-4 md:top-20 md:max-h-[calc(100dvh-10rem)] md:w-[340px] md:rounded-2xl md:border md:pb-4 md:shadow-xl"
        >
          <div className="mx-auto mb-2.5 h-1 w-10 rounded-full bg-border/80 md:hidden" aria-hidden="true" />
          <div className="flex items-start justify-between gap-2 border-b pb-3">
            <div className="min-w-0">
              <p className="text-xs font-medium text-muted-foreground">
                {selected.type === "node"
                  ? selected.node.kind === "server"
                    ? "受管服务器"
                    : selected.node.kind === "external_egress"
                      ? "外部出口"
                      : selected.node.kind === "direct_egress"
                        ? "本机默认直连"
                        : "外部目标"
                  : selected.edge.kind === "route"
                    ? "组网"
                    : selected.edge.kind === "exit"
                      ? "接落地"
                      : selected.edge.kind === "direct"
                        ? "本机直连节点"
                        : "端口转发"}
              </p>
              <h3 className="mt-0.5 truncate text-base font-semibold">
                {selected.type === "node"
                  ? selected.node.title
                  : selected.edge.route?.name ?? selected.edge.egressProfile?.name ?? selected.edge.forward?.name ?? selected.edge.label}
              </h3>
            </div>
            <Button size="sm" variant="ghost" className="h-8 w-8 p-0" aria-label="关闭详情" onClick={() => setSelected(null)}>
              <X className="h-4 w-4" />
            </Button>
          </div>

          {selected.type === "node" && selected.node.kind === "server" && selected.node.serverId && (() => {
            const srv = serverById.get(selected.node.serverId!);
            if (!srv) return null;
            const srvProfiles = profilesByServerId.get(srv.id) ?? [];
            const profileMap = new Map(srvProfiles.map((p) => [p.id, p]));
            return (
              <div className="mt-3 space-y-3 text-sm">
                <div className="space-y-1 text-xs text-muted-foreground">
                  <p>地址：{srv.public_host || srv.agent?.public_ipv4 || "未设置"}</p>
                  <p>状态：{srv.agent_status === "online" ? "在线" : "离线"} · 已部署 {selected.node.nodes?.length ?? 0} 个节点</p>
                </div>
                {selected.node.nodes && selected.node.nodes.length > 0 && (() => {
                  const kw = serverNodeQuery.trim().toLowerCase();
                  const shown = kw
                    ? selected.node.nodes.filter((nd) => `${nd.name} ${nd.protocol} ${nd.listen_port || nd.port}`.toLowerCase().includes(kw))
                    : selected.node.nodes;
                  return (
                    <div className="space-y-1.5">
                      <p className="text-xs font-medium text-muted-foreground">本机节点（{selected.node.nodes.length}）</p>
                      {selected.node.nodes.length > 5 && (
                        <div className="relative">
                          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
                          <Input
                            className="h-8 pl-8 text-xs"
                            placeholder="搜索节点名、协议或端口…"
                            value={serverNodeQuery}
                            onChange={(e) => setServerNodeQuery(e.target.value)}
                          />
                        </div>
                      )}
                      <div className="max-h-56 space-y-1.5 overflow-y-auto pr-0.5">
                        {shown.map((nd) => {
                          const liveNode = nodeById.get(nd.id) ?? nd;
                          const boundProf = liveNode.network?.egress_profile_id ? profileMap.get(liveNode.network.egress_profile_id) : undefined;
                          const bindable = canSwitchNodeEgress(liveNode);
                          return (
                            <div key={nd.id} className="flex items-center justify-between gap-2 rounded-lg border bg-muted/30 px-2.5 py-2 text-xs">
                              <div className="min-w-0">
                                <p className="truncate font-medium">{liveNode.name}</p>
                                <p className="truncate text-[11px] text-muted-foreground">
                                  {PROTOCOL_LABELS[liveNode.protocol] ?? liveNode.protocol} :{liveNode.listen_port || liveNode.port}
                                  {boundProf ? ` · ${boundProf.name}` : " · 直连"}
                                </p>
                              </div>
                              {bindable && (
                                <Button
                                  size="sm"
                                  variant="outline"
                                  className="h-7 shrink-0 px-2 text-[11px]"
                                  onClick={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
                                >
                                  换出口
                                </Button>
                              )}
                            </div>
                          );
                        })}
                        {shown.length === 0 && <p className="py-2 text-center text-xs text-muted-foreground">没有匹配的节点</p>}
                      </div>
                    </div>
                  );
                })()}
                <div className="flex flex-col gap-2 pt-1">
                  <Button size="sm" onClick={() => setCreateForServer({ server: srv, mode: "node" })}>
                    <Route className="h-3.5 w-3.5" aria-hidden="true" /> 以此机为入口创建组网
                  </Button>
                  <Button size="sm" variant="outline" onClick={() => setCreateForServer({ server: srv, mode: "raw" })}>
                    <Network className="h-3.5 w-3.5" aria-hidden="true" /> 以此机添加端口转发
                  </Button>
                  <Button size="sm" variant="outline" onClick={() => setTransitForServer({ server: srv })}>
                    <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> 接另一台受管 VPS 落地
                  </Button>
                  <Button size="sm" variant="outline" onClick={() => setEgressLibServer(srv)}>
                    <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 外部代理 / 网卡出口库
                  </Button>
                  <Link to={`/servers/${srv.id}?tab=routes`} onClick={onClose}>
                    <Button size="sm" variant="ghost" className="w-full">
                      <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" /> 进入该机节点线路
                    </Button>
                  </Link>
                </div>
              </div>
            );
          })()}

          {selected.type === "node" && selected.node.kind === "external_egress" && (() => {
            const fallbackProf = selected.node.egressProfile;
            const srvId = selected.node.serverId ?? fallbackProf?.server_id ?? 0;
            const srv = serverById.get(srvId);
            const srvProfiles = profilesByServerId.get(srvId) ?? [];
            const liveProf = (fallbackProf ? srvProfiles.find((p) => p.id === fallbackProf.id) : undefined) ?? fallbackProf;
            const boundMap = new Map<number, Node>();
            for (const e of visibleEdges) {
              if (e.to !== selected.node.id) continue;
              const list = e.bundledNodes?.length ? e.bundledNodes : e.egressNode ? [e.egressNode] : [];
              for (const item of list) boundMap.set(item.id, nodeById.get(item.id) ?? item);
            }
            const boundNodes = [...boundMap.values()];
            const pickedNode = boundNodes.find((n) => n.id === activeEgressNodeId) ?? boundNodes[0];

            return (
              <div className="mt-3 space-y-3 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">
                    {liveProf ? `${EGRESS_KIND[liveProf.kind]} 出口 · v${liveProf.current_revision}` : selected.node.subtitle}
                  </span>
                  {liveProf && (
                    <Badge variant={liveProf.enabled ? "outline" : "secondary"}>
                      {liveProf.enabled ? "启用中" : "已停用"}
                    </Badge>
                  )}
                </div>

                <DrawerNodePicker
                  nodes={boundNodes}
                  selectedId={pickedNode?.id ?? 0}
                  onSelect={setActiveEgressNodeId}
                  title="选择要切换出口的节点"
                />

                {pickedNode && srv ? (
                  <InlineEgressSwitcher
                    key={`${pickedNode.id}-${pickedNode.network_revision ?? 0}`}
                    node={pickedNode}
                    server={srv}
                    profiles={srvProfiles}
                    currentProfile={liveProf}
                    onSwitched={() => {
                      refreshAll();
                      setSelected(null);
                    }}
                    onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                    onEditProfile={(p) => void openEditProfile(p)}
                    onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: pickedNode.id })}
                    onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: pickedNode })}
                    onOpenEgressLib={() => setEgressLibServer(srv)}
                  />
                ) : (
                  <div className="space-y-2 pt-1">
                    <p className="text-muted-foreground">当前没有节点引用此出口。</p>
                    {liveProf && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="w-full"
                        loading={loadingProfileId === liveProf.id}
                        onClick={() => void openEditProfile(liveProf)}
                      >
                        <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> 编辑此出口
                      </Button>
                    )}
                    {srv && (
                      <Button size="sm" variant="outline" className="w-full" onClick={() => setEgressLibServer(srv)}>
                        <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" /> 管理外部出口库
                      </Button>
                    )}
                  </div>
                )}
              </div>
            );
          })()}

          {selected.type === "node" && selected.node.kind === "direct_egress" && selected.node.serverId && (() => {
            const srv = serverById.get(selected.node.serverId!);
            if (!srv) return null;
            const srvProfiles = profilesByServerId.get(srv.id) ?? [];
            const directMap = new Map<number, Node>();
            for (const e of visibleEdges) {
              if (e.to !== selected.node.id) continue;
              const list = e.bundledNodes?.length ? e.bundledNodes : e.egressNode ? [e.egressNode] : [];
              for (const item of list) directMap.set(item.id, nodeById.get(item.id) ?? item);
            }
            const directNodes = [...directMap.values()];
            const pickedNode = directNodes.find((n) => n.id === activeEgressNodeId) ?? directNodes[0];

            return (
              <div className="mt-3 space-y-3 text-xs">
                <p className="text-muted-foreground">
                  以下本机节点当前通过「{srv.name}」默认网卡直接出网；选中支持换出口的节点即可原地接入其他服务器节点、SOCKS5 / WireGuard 或另一台受管 VPS。
                </p>
                <DrawerNodePicker
                  nodes={directNodes}
                  selectedId={pickedNode?.id ?? 0}
                  onSelect={setActiveEgressNodeId}
                  title="选择要接落地的节点"
                />

                {pickedNode ? (
                  canSwitchNodeEgress(pickedNode) ? (
                    <InlineEgressSwitcher
                      key={`${pickedNode.id}-${pickedNode.network_revision ?? 0}`}
                      node={pickedNode}
                      server={srv}
                      profiles={srvProfiles}
                      onSwitched={() => {
                        refreshAll();
                        setSelected(null);
                      }}
                      onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                      onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: pickedNode.id })}
                      onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: pickedNode })}
                      onOpenEgressLib={() => setEgressLibServer(srv)}
                    />
                  ) : (
                    <div className="space-y-2 rounded-xl border bg-muted/30 p-3">
                      <div className="flex items-center justify-between gap-2">
                        <span className="truncate font-semibold text-foreground">{pickedNode.name}</span>
                        <span className="shrink-0 text-[11px] text-muted-foreground">
                          {PROTOCOL_LABELS[pickedNode.protocol] ?? pickedNode.protocol} :{pickedNode.listen_port || pickedNode.port}
                        </span>
                      </div>
                      <p className="text-muted-foreground">
                        当前协议（{PROTOCOL_LABELS[pickedNode.protocol] ?? pickedNode.protocol}）暂不支持更换出网落地，流量将保持本机默认直连。
                      </p>
                    </div>
                  )
                ) : (
                  <p className="text-muted-foreground">当前没有默认直连的节点。</p>
                )}
              </div>
            );
          })()}

          {selected.type === "node" && selected.node.kind !== "server" && selected.node.kind !== "external_egress" && selected.node.kind !== "direct_egress" && (
            <div className="mt-3 text-xs text-muted-foreground">{selected.node.subtitle}</div>
          )}

          {selected.type === "edge" && selected.edge.route && (() => {
            const r = selected.edge.route!;
            return (
              <div className="mt-3 space-y-3 text-xs">
                <div className="flex items-center justify-between">
                  <span className="text-muted-foreground">状态</span>
                  <Badge variant={r.stage === "applied" ? "outline" : "secondary"}>{ROUTE_STAGES[r.stage] ?? r.stage}</Badge>
                </div>
                <div className="space-y-1 rounded-lg bg-muted/40 p-2.5">
                  <p className="font-medium text-foreground">
                    {serverById.get(r.request.entry_server_id)?.name ?? `#${r.request.entry_server_id}`}
                    {r.request.ix_server_id > 0 && ` → ${serverById.get(r.request.ix_server_id)?.name ?? `#${r.request.ix_server_id}`}`}
                    {` → ${r.request.landing_node_id === 0 ? `${r.request.landing_host}:${r.request.landing_port}` : (r.landing_node_name ?? `节点 #${r.request.landing_node_id}`)}`}
                  </p>
                  <p className="break-all text-muted-foreground">
                    客户端接入：{r.request.advertise_host}:{r.request.entry_port}（{r.request.network === "both" ? "TCP + UDP" : "仅 TCP"}）
                  </p>
                </div>
                {r.message && <p className="text-muted-foreground">{r.message}</p>}
                <div className="flex flex-col gap-2 pt-1">
                  {r.request.landing_node_id > 0 && (
                    <Button size="sm" disabled={r.stage !== "applied" || copyRouteNode.isPending} onClick={() => copyRouteNode.mutate(r)}>
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" /> 复制接入节点
                    </Button>
                  )}
                  {r.subscription_id && (
                    <Link to={`/subscriptions/${r.subscription_id}/edit`} onClick={onClose}>
                      <Button size="sm" variant="outline" className="w-full">查看线路订阅</Button>
                    </Link>
                  )}
                  {!r.stage.startsWith("stopping_") && r.stage !== "retired" && (
                    <Button size="sm" variant="outline" onClick={() => setEditingRoute(r)}>
                      <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> 编辑组网
                    </Button>
                  )}
                  {r.stage !== "applied" && (
                    <Button size="sm" variant="outline" disabled={retryRoute.isPending} onClick={() => retryRoute.mutate(r)}>
                      重试下发配置
                    </Button>
                  )}
                  <Button size="sm" variant="ghost" className="text-rose-600 hover:text-rose-700" onClick={() => setStoppingRoute(r)}>
                    停止并清理
                  </Button>
                </div>
              </div>
            );
          })()}

          {selected.type === "edge" && selected.edge.transit && (() => {
            const t = selected.edge.transit!;
            return (
              <div className="mt-3 space-y-3 text-xs">
                <div className="flex items-center justify-between">
                  <span className="text-muted-foreground">状态</span>
                  <Badge variant="outline">{TRANSIT_STAGES[t.stage] ?? t.stage}</Badge>
                </div>
                <p className="text-muted-foreground">
                  原节点「{selected.edge.egressNode?.name ?? `#${t.entry_node_id}`}」出网经「{serverById.get(t.landing_server_id)?.name ?? `#${t.landing_server_id}`}」（{t.protocol === "ss2022" ? "SS-2022" : "WireGuard"}）。
                </p>
                <Link to={`/servers/${t.entry_server_id}?tab=routes&route_view=exit`} onClick={onClose}>
                  <Button size="sm" variant="outline" className="w-full">前往管理接落地</Button>
                </Link>
              </div>
            );
          })()}

          {selected.type === "edge" && selected.edge.egressProfile && (selected.edge.bundledNodes?.length || selected.edge.egressNode) && (() => {
            const ep = selected.edge.egressProfile!;
            const srv = serverById.get(ep.server_id);
            const srvProfiles = profilesByServerId.get(ep.server_id) ?? [];
            const liveProf = srvProfiles.find((p) => p.id === ep.id) ?? ep;
            const list = (selected.edge.bundledNodes?.length ? selected.edge.bundledNodes : [selected.edge.egressNode!]).map((n) => nodeById.get(n.id) ?? n);
            const liveNode = list.find((n) => n.id === activeEgressNodeId) ?? list[0];
            if (!srv || !liveNode) return null;
            return (
              <div className="mt-3 space-y-3 text-xs">
                <p className="text-muted-foreground">
                  客户端连接原节点配置不变，仅切换出网落地出口。
                </p>
                <DrawerNodePicker
                  nodes={list}
                  selectedId={liveNode.id}
                  onSelect={setActiveEgressNodeId}
                  title="此聚合连线包含的节点"
                />
                <InlineEgressSwitcher
                  key={`${liveNode.id}-${liveNode.network_revision ?? 0}`}
                  node={liveNode}
                  server={srv}
                  profiles={srvProfiles}
                  currentProfile={liveProf}
                  onSwitched={() => {
                    refreshAll();
                    setSelected(null);
                  }}
                  onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                  onEditProfile={(p) => void openEditProfile(p)}
                  onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: liveNode.id })}
                  onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
                  onOpenEgressLib={() => setEgressLibServer(srv)}
                />
              </div>
            );
          })()}

          {selected.type === "edge" && selected.edge.kind === "direct" && (selected.edge.bundledNodes?.length || selected.edge.egressNode) && selected.edge.directServer && (() => {
            const srv = selected.edge.directServer!;
            const srvProfiles = profilesByServerId.get(srv.id) ?? [];
            const list = (selected.edge.bundledNodes?.length ? selected.edge.bundledNodes : [selected.edge.egressNode!]).map((n) => nodeById.get(n.id) ?? n);
            const liveNode = list.find((n) => n.id === activeEgressNodeId) ?? list[0];
            if (!liveNode) return null;
            return (
              <div className="mt-3 space-y-3 text-xs">
                <p className="text-muted-foreground">
                  当前通过「{srv.name}」本机默认网卡直接出网，可直接为其切换其他服务器节点、外部出口或接另一台受管 VPS。
                </p>
                <DrawerNodePicker
                  nodes={list}
                  selectedId={liveNode.id}
                  onSelect={setActiveEgressNodeId}
                  title="此聚合直连包含的节点"
                />
                {canSwitchNodeEgress(liveNode) ? (
                  <InlineEgressSwitcher
                    key={`${liveNode.id}-${liveNode.network_revision ?? 0}`}
                    node={liveNode}
                    server={srv}
                    profiles={srvProfiles}
                    onSwitched={() => {
                      refreshAll();
                      setSelected(null);
                    }}
                    onAddEgress={() => setEgressEditorTarget({ serverId: srv.id, initial: null })}
                    onSwitchManagedVPS={() => setTransitForServer({ server: srv, nodeId: liveNode.id })}
                    onOpenAdvanced={() => setEgressSwitchTarget({ server: srv, node: liveNode })}
                    onOpenEgressLib={() => setEgressLibServer(srv)}
                  />
                ) : (
                  <div className="rounded-xl border bg-muted/30 p-3 text-muted-foreground">
                    当前协议（{PROTOCOL_LABELS[liveNode.protocol] ?? liveNode.protocol}）暂不支持更换出网落地，流量将保持本机默认直连。
                  </div>
                )}
              </div>
            );
          })()}

          {selected.type === "edge" && selected.edge.forward && selected.edge.forwardServer && (
            <div className="mt-3 space-y-3 text-xs">
              <p className="text-muted-foreground">
                端口转发：{selected.edge.forward.config.network.toUpperCase()} :{selected.edge.forward.config.listen_port} → {selected.edge.forward.config.target_host}:{selected.edge.forward.config.target_port}
              </p>
              <Link to={`/servers/${selected.edge.forwardServer.id}?tab=routes&route_view=ports`} onClick={onClose}>
                <Button size="sm" variant="outline" className="w-full">前往管理端口转发</Button>
              </Link>
            </div>
          )}
          </aside>
      )}
    </div>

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
