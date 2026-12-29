import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Unlink, AlertTriangle, ArrowRight } from "lucide-react";
import { get, post } from "@/lib/api";
import type { Node, Server } from "@/lib/types";
import { nodeSelectFilters } from "@/lib/node-select-filters";
import { PROTOCOL_LABELS, cn } from "@/lib/utils";
import { Button, Confirm, Dialog, Field, Input, Select, Spinner, Tabs } from "@/components/ui";
import { useToast } from "@/components/toast";
import { type ChainDialogState, nodeOptionLabel } from "@/pages/nodes/helpers";
import { ChainSinglePanel, ChainBatchPanel } from "@/pages/nodes/chain-panels";

export function ChainDialog({
  state,
  onClose,
  onDone,
}: {
  state: ChainDialogState | null;
  onClose: () => void;
  onDone: () => void;
}) {
  const open = !!state;
  const isEdit = state?.mode === "edit";
  const editChainNode = state?.mode === "edit" ? state.chainNode : null;
  const qc = useQueryClient();
  const toast = useToast();

  // 弹窗内部独立拉取全量节点与服务器列表，不受当前页面来源筛选 Tab 限制。
  const poolQuery = useQuery({
    queryKey: ["nodes", "chain-pool"],
    queryFn: () => get<Node[]>("/api/v1/nodes"),
    enabled: open,
  });
  const serversQuery = useQuery({
    queryKey: ["servers"],
    queryFn: () => get<Server[]>("/api/v1/servers"),
    enabled: open,
  });

  const allNodes = poolQuery.data ?? [];
  const servers = serversQuery.data ?? [];
  const candidates = React.useMemo(
    () => allNodes.filter((n) => !n.revoked && n.source !== "chain"),
    [allNodes],
  );
  const existingChains = React.useMemo(
    () => allNodes.filter((n) => !n.revoked && n.source === "chain"),
    [allNodes],
  );

  const [tab, setTab] = React.useState<"single" | "batch">("single");
  const [frontId, setFrontId] = React.useState(0);
  const [landingId, setLandingId] = React.useState(0);
  const [customName, setCustomName] = React.useState<string | null>(null);
  const [keepOpen, setKeepOpen] = React.useState(false);

  // 编辑已有链式模式的状态
  const [editFrontId, setEditFrontId] = React.useState(0);
  const [editName, setEditName] = React.useState("");
  const [editNameTouched, setEditNameTouched] = React.useState(false);
  const [confirmUnchain, setConfirmUnchain] = React.useState(false);

  // 批量串联（1 对多）模式的状态
  const [batchDir, setBatchDir] = React.useState<"front-to-many" | "many-to-landing">("front-to-many");
  const [batchFixedId, setBatchFixedId] = React.useState(0);
  const [batchMultiIds, setBatchMultiIds] = React.useState<Set<number>>(new Set());
  const [batchSearch, setBatchSearch] = React.useState("");
  const [batchSource, setBatchSource] = React.useState<"" | "deployed" | "imported" | "manual">("");

  React.useEffect(() => {
    if (!state) return;
    setConfirmUnchain(false);
    if (state.mode === "edit") {
      setEditFrontId(state.chainNode.chain_front_node_id ?? 0);
      setEditName(state.chainNode.name);
      setEditNameTouched(false);
      return;
    }
    if (state.mode === "batch") {
      setTab("batch");
      setBatchDir("front-to-many");
      setBatchFixedId(0);
      setBatchMultiIds(new Set(state.batchIds));
      setBatchSearch("");
      setBatchSource("");
      setFrontId(0);
      setLandingId(0);
      setCustomName(null);
      setKeepOpen(false);
      return;
    }
    setTab("single");
    setFrontId(state.frontId ?? 0);
    setLandingId(state.landingId ?? 0);
    setCustomName(null);
    setKeepOpen(false);
    setBatchDir("front-to-many");
    setBatchFixedId(state.frontId ?? 0);
    setBatchMultiIds(new Set());
    setBatchSearch("");
    setBatchSource("");
  }, [state]);

  // 单条模式衍生数据
  const frontCandidates = React.useMemo(
    () => candidates.filter((n) => n.id !== landingId),
    [candidates, landingId],
  );
  const landingCandidates = React.useMemo(
    () => candidates.filter((n) => n.id !== frontId),
    [candidates, frontId],
  );
  const front = candidates.find((n) => n.id === frontId);
  const landing = candidates.find((n) => n.id === landingId);
  const autoSingleName = front && landing ? `${front.name} → ${landing.name}` : "";
  const singleName = customName ?? autoSingleName;
  const singleExisting = React.useMemo(() => {
    if (!front || !landing) return null;
    return existingChains.find(
      (ch) => ch.chain_front_node_id === front.id && ch.server === landing.server && ch.port === landing.port,
    ) ?? null;
  }, [existingChains, front, landing]);

  // 编辑模式衍生数据
  const editFrontCandidates = React.useMemo(() => {
    if (!editChainNode) return [];
    return candidates.filter((n) => !(n.server === editChainNode.server && n.port === editChainNode.port));
  }, [candidates, editChainNode]);
  const editFront = candidates.find((n) => n.id === editFrontId);
  const editLandingMatch = React.useMemo(() => {
    if (!editChainNode) return null;
    return candidates.find(
      (n) => n.server === editChainNode.server && n.port === editChainNode.port && n.protocol === editChainNode.protocol,
    ) ?? null;
  }, [candidates, editChainNode]);
  const editLandingSuffix = React.useMemo(() => {
    if (!editChainNode) return "";
    if (editChainNode.chain_front_name && editChainNode.name.startsWith(`${editChainNode.chain_front_name} → `)) {
      return editChainNode.name.slice(`${editChainNode.chain_front_name} → `.length);
    }
    return editLandingMatch?.name ?? `${editChainNode.server}:${editChainNode.port}`;
  }, [editChainNode, editLandingMatch]);
  const editDuplicate = React.useMemo(() => {
    if (!editChainNode || !editFront) return false;
    return existingChains.some(
      (ch) =>
        ch.id !== editChainNode.id &&
        ch.chain_front_node_id === editFront.id &&
        ch.server === editChainNode.server &&
        ch.port === editChainNode.port,
    );
  }, [editChainNode, editFront, existingChains]);

  const handleEditFrontChange = (nextFrontId: number) => {
    setEditFrontId(nextFrontId);
    if (!editNameTouched && editChainNode && editChainNode.chain_front_name && editChainNode.name.startsWith(`${editChainNode.chain_front_name} → `)) {
      const nextFront = candidates.find((n) => n.id === nextFrontId);
      if (nextFront) {
        setEditName(`${nextFront.name} → ${editLandingSuffix}`);
      }
    }
  };

  // 批量模式衍生数据
  const batchFixed = candidates.find((n) => n.id === batchFixedId);
  const batchMultiPool = React.useMemo(() => {
    const kw = batchSearch.trim().toLowerCase();
    return candidates.filter((n) => {
      if (n.id === batchFixedId) return false;
      if (batchSource && n.source !== batchSource) return false;
      if (!kw) return true;
      return (
        n.name.toLowerCase().includes(kw) ||
        n.server.toLowerCase().includes(kw) ||
        n.protocol.toLowerCase().includes(kw) ||
        (n.server_name ?? "").toLowerCase().includes(kw) ||
        (n.external_name ?? "").toLowerCase().includes(kw)
      );
    });
  }, [candidates, batchFixedId, batchSearch, batchSource]);

  const batchPairs = React.useMemo(() => {
    if (!batchFixed) return [];
    const list: { front: Node; landing: Node; name: string; exists: boolean }[] = [];
    for (const item of candidates) {
      if (item.id === batchFixed.id || !batchMultiIds.has(item.id)) continue;
      const f = batchDir === "front-to-many" ? batchFixed : item;
      const l = batchDir === "front-to-many" ? item : batchFixed;
      const exists = existingChains.some(
        (ch) => ch.chain_front_node_id === f.id && ch.server === l.server && ch.port === l.port,
      );
      list.push({ front: f, landing: l, name: `${f.name} → ${l.name}`, exists });
    }
    return list;
  }, [batchFixed, candidates, batchMultiIds, batchDir, existingChains]);
  const batchNewPairs = React.useMemo(() => batchPairs.filter((p) => !p.exists), [batchPairs]);
  const batchSkippedCount = batchPairs.length - batchNewPairs.length;

  const saveSingle = useMutation({
    mutationFn: () =>
      post<Node>("/api/v1/nodes/chain", {
        front_id: frontId,
        landing_id: landingId,
        name: singleName.trim(),
      }),
    onSuccess: (node) => {
      toast.success(`已保存链式节点 ${node.name}`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      if (keepOpen) {
        setLandingId(0);
        setCustomName(null);
      } else {
        onDone();
        onClose();
      }
    },
    onError: (e) => toast.fromError(e),
  });

  const saveEdit = useMutation({
    mutationFn: () =>
      post<Node>("/api/v1/nodes/chain", {
        front_id: editFrontId,
        landing_id: editChainNode!.id,
        name: editName.trim(),
      }),
    onSuccess: (node) => {
      toast.success(`已更新链式节点 ${node.name}`);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const clearEdit = useMutation({
    mutationFn: () => post("/api/v1/nodes/chain", { front_id: 0, landing_id: editChainNode!.id }),
    onSuccess: () => {
      const removedId = editChainNode!.id;
      toast.success(`已解除链式节点 ${editChainNode!.name}`);
      setConfirmUnchain(false);
      qc.removeQueries({ queryKey: ["nodes", removedId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const saveBatch = useMutation({
    mutationFn: async () => {
      let created = 0;
      const failed: string[] = [];
      for (const pair of batchNewPairs) {
        try {
          await post<Node>("/api/v1/nodes/chain", {
            front_id: pair.front.id,
            landing_id: pair.landing.id,
            name: pair.name,
          });
          created++;
        } catch {
          failed.push(pair.name);
        }
      }
      return { created, failed, skipped: batchSkippedCount };
    },
    onSuccess: ({ created, failed, skipped }) => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["subscriptions"] });
      if (failed.length === 0) {
        toast.success(
          skipped > 0
            ? `已创建 ${created} 条链式节点（跳过 ${skipped} 条已存在）`
            : `已创建 ${created} 条链式节点`,
        );
      } else {
        toast.error(`已创建 ${created} 条，${failed.length} 条失败`, failed.slice(0, 3).join("、"));
      }
      onDone();
      onClose();
    },
    onError: (e) => toast.fromError(e),
  });

  const swapSingle = () => {
    setFrontId(landingId);
    setLandingId(frontId);
    setCustomName(null);
  };

  const busy = saveSingle.isPending || saveEdit.isPending || clearEdit.isPending || saveBatch.isPending;

  if (isEdit && editChainNode) {
    return (
      <>
        <Dialog
          open={open}
          onClose={() => { if (!busy) onClose(); }}
          size="md"
          title={`修改链式前置 · ${editChainNode.name}`}
          description="原地更换前置节点或修改名称，保留原节点 ID，已有订阅无需重新勾选。"
          footer={
            <>
              <Button
                variant="ghost"
                className="mr-auto text-red-500 hover:text-red-600"
                disabled={busy}
                onClick={() => setConfirmUnchain(true)}
              >
                <Unlink className="h-4 w-4" /> 解除链式
              </Button>
              <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
              <Button
                loading={saveEdit.isPending}
                disabled={!editFrontId || !editName.trim() || editDuplicate}
                onClick={() => saveEdit.mutate()}
              >
                保存修改
              </Button>
            </>
          }
        >
          {poolQuery.isLoading ? (
            <Spinner />
          ) : (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center gap-2 rounded-2xl border bg-muted/30 px-4 py-3 text-xs">
                <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">客户端</span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className={cn("rounded-full px-2.5 py-1 font-semibold", editFront ? "bg-sky-500/15 text-sky-700 dark:text-sky-300" : "border border-dashed border-muted-foreground/40 text-muted-foreground")}>
                  {editFront ? `前置 · ${editFront.name}` : "请选择前置节点"}
                </span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="rounded-full bg-emerald-500/15 px-2.5 py-1 font-semibold text-emerald-700 dark:text-emerald-300">
                  落地（固定）· {editLandingSuffix} · {PROTOCOL_LABELS[editChainNode.protocol] ?? editChainNode.protocol} :{editChainNode.port}
                </span>
                <ArrowRight className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="rounded-full bg-card px-2.5 py-1 font-medium text-muted-foreground shadow-2xs">目标网站</span>
              </div>

              <Field label="前置节点（支持跨全部来源搜索）">
                <Select
                  searchable
                  aria-label="选择新前置节点"
                  quickFilters={nodeSelectFilters(editFrontCandidates, servers)}
                  value={String(editFrontId)}
                  onChange={(e) => handleEditFrontChange(Number(e.target.value))}
                >
                  <option value="0">请选择前置节点…</option>
                  {editFrontCandidates.map((n) => (
                    <option key={n.id} value={n.id}>
                      {nodeOptionLabel(n)}
                    </option>
                  ))}
                </Select>
              </Field>

              <Field label="链式节点名称">
                <Input
                  aria-label="链式节点名称"
                  value={editName}
                  onChange={(e) => {
                    setEditName(e.target.value);
                    setEditNameTouched(true);
                  }}
                />
              </Field>

              {editDuplicate && (
                <p className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                  已存在相同前置与落地的链式节点，请更换前置节点。
                </p>
              )}
            </div>
          )}
        </Dialog>
        <Confirm
          open={confirmUnchain}
          onClose={() => { if (!clearEdit.isPending) setConfirmUnchain(false); }}
          onConfirm={() => clearEdit.mutate()}
          loading={clearEdit.isPending}
          destructive
          title="解除链式节点？"
          description={`将删除链式节点「${editChainNode.name}」，其前置与落地原始节点不会受影响。`}
        />
      </>
    );
  }

  return (
    <Dialog
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      size="md"
      title="链式节点编排"
      description="从全部节点池中自由组合前置与落地，生成独立链式节点，原始节点不受影响。"
      footer={
        tab === "single" ? (
          <>
            <label className="mr-auto flex cursor-pointer items-center gap-2 text-xs text-muted-foreground select-none">
              <input
                type="checkbox"
                checked={keepOpen}
                onChange={(e) => setKeepOpen(e.target.checked)}
                className="h-4 w-4 accent-primary"
              />
              保存后继续创建下一条
            </label>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            <Button
              loading={saveSingle.isPending}
              disabled={!frontId || !landingId || frontId === landingId || !singleName.trim()}
              onClick={() => saveSingle.mutate()}
            >
              {singleExisting ? "更新已有链式" : "创建链式节点"}
            </Button>
          </>
        ) : (
          <>
            <span className="mr-auto text-xs text-muted-foreground">
              {batchPairs.length > 0
                ? `待创建 ${batchNewPairs.length} 条${batchSkippedCount > 0 ? `，将跳过 ${batchSkippedCount} 条重复` : ""}`
                : "请选择固定端与目标节点"}
            </span>
            <Button variant="outline" disabled={busy} onClick={onClose}>取消</Button>
            <Button
              loading={saveBatch.isPending}
              disabled={batchNewPairs.length === 0}
              onClick={() => saveBatch.mutate()}
            >
              批量创建（{batchNewPairs.length} 条）
            </Button>
          </>
        )
      }
    >
      <div className="mb-4">
        <Tabs
          variant="pill"
          value={tab}
          onChange={(v) => setTab(v as "single" | "batch")}
          items={[
            { value: "single", label: "单条链式" },
            { value: "batch", label: "批量串联（1 对多）" },
          ]}
        />
      </div>

      {poolQuery.isLoading ? (
        <Spinner />
      ) : tab === "single" ? (
        <ChainSinglePanel
          front={front}
          landing={landing}
          swapSingle={swapSingle}
          frontId={frontId}
          landingId={landingId}
          frontCandidates={frontCandidates}
          landingCandidates={landingCandidates}
          servers={servers}
          setFrontId={setFrontId}
          setLandingId={setLandingId}
          singleName={singleName}
          setCustomName={setCustomName}
          singleExisting={singleExisting}
        />
      ) : (
        <ChainBatchPanel
          batchDir={batchDir}
          setBatchDir={setBatchDir}
          candidates={candidates}
          servers={servers}
          batchFixedId={batchFixedId}
          setBatchFixedId={setBatchFixedId}
          batchMultiIds={batchMultiIds}
          setBatchMultiIds={setBatchMultiIds}
          batchMultiPool={batchMultiPool}
          batchSearch={batchSearch}
          setBatchSearch={setBatchSearch}
          batchSource={batchSource}
          setBatchSource={setBatchSource}
          batchPairs={batchPairs}
          batchSkippedCount={batchSkippedCount}
        />
      )}
    </Dialog>
  );
}
