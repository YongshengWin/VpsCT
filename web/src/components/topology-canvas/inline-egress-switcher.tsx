import * as React from "react";
import { useMutation } from "@tanstack/react-query";
import { Check, Globe, Pencil, Plus, Server as ServerIcon, SlidersHorizontal } from "lucide-react";
import { post, put } from "@/lib/api";
import { defaultNodeNetworkPolicy } from "@/components/node-network";
import { networkOperationID, type EgressProfile, type NetworkOperation, type NetworkReadiness, type NodeNetworkPolicy } from "@/lib/network";
import type { Node, Server } from "@/lib/types";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Badge, Button } from "@/components/ui";
import { useToast } from "@/components/toast";
import { EGRESS_KIND, MANAGED_TRANSIT_PROTOCOLS } from "@/components/topology-canvas/constants";
import { canNodeUseEgress } from "@/components/topology-canvas/helpers";

// 抽屉内原地快速切换节点出口组件：点一下出口节点或连线即可直接选其他出口 / 切回本机直连，无需离开全屏画布。
export function InlineEgressSwitcher({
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
