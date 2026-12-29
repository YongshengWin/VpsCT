import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post } from "@/lib/api";
import { fmtLatency, reachabilityView, sparkGeometry, sparkSummary, type LineReachability, type ProbePoint, type ProbeRequest, type ReachabilityTone, type ServerReachability } from "@/lib/reachability";
import { useToast } from "@/components/toast";
import { cn } from "@/lib/utils";

// One read per server feeds every forward, route and transit card on the
// page; react-query shares it between them.
function useServerReachability(serverID: number) {
  return useQuery({
    queryKey: ["server-reachability", serverID], enabled: serverID > 0,
    queryFn: () => get<ServerReachability>(`/api/v1/servers/${serverID}/reachability`),
    refetchInterval: 30000,
  });
}

const DOT: Record<ReachabilityTone, string> = {
  success: "bg-emerald-500", warning: "bg-amber-500", destructive: "bg-rose-500", muted: "bg-muted-foreground/40",
};
const TEXT: Record<ReachabilityTone, string> = {
  success: "text-foreground", warning: "text-amber-700 dark:text-amber-300", destructive: "text-rose-700 dark:text-rose-300", muted: "text-muted-foreground",
};

function State({ tone, label }: { tone: ReachabilityTone; label: string }) {
  return <span className={cn("inline-flex shrink-0 items-center gap-1.5 font-medium", TEXT[tone])}>
    <span aria-hidden="true" className={cn("h-1.5 w-1.5 rounded-full", DOT[tone])} />{label}
  </span>;
}

export function LatencySparkline({ points, className }: { points?: ProbePoint[]; className?: string }) {
  const w = 72, h = 18;
  const g = sparkGeometry(points, w, h);
  if (!g.samples) return null;
  const summary = `${sparkSummary(points)}${g.maxMS > 0 ? `，握手延迟最高 ${fmtLatency(g.maxMS)}` : ""}`;
  return <svg role="img" aria-label={summary} viewBox={`0 0 ${w} ${h}`} width={w} height={h} className={cn("shrink-0 text-muted-foreground", className)}>
    <title>{summary}</title>
    {g.lines.map(l => <polyline key={l} points={l} fill="none" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" strokeLinejoin="round" />)}
    {g.dots.map(d => <circle key={`${d.x},${d.y}`} cx={d.x} cy={d.y} r="1" fill="currentColor" />)}
    {g.failures.map(x => <line key={x} x1={x} x2={x} y1={h - 4} y2={h} className="stroke-rose-500" strokeWidth="1.5" strokeLinecap="round" />)}
  </svg>;
}

// ForwardReachability is the connectivity line of a forward card. It is kept
// apart from the applied/enabled badge: the two answer different questions.
export function ForwardReachability({ serverID, forwardID, enabled }: { serverID: number; forwardID: number; enabled: boolean }) {
  const qc = useQueryClient(), toast = useToast();
  const q = useServerReachability(serverID);
  const r = q.data?.forwards.find(f => f.subject_id === forwardID);
  const probe = useMutation({
    mutationFn: async () => {
      const queued = await post<ProbeRequest>(`/api/v1/forwards/${forwardID}/reachability/probe`, {});
      // 202 is not a result: poll the request until the agent has answered.
      for (let i = 0; i < 20; i++) {
        await new Promise(resolve => setTimeout(resolve, 3000));
        const current = await get<ProbeRequest>(`/api/v1/forward-probes/${queued.id}`);
        if (current.status === "done" || current.status === "expired") return current;
      }
      return queued;
    },
    onSuccess: p => {
      qc.invalidateQueries({ queryKey: ["server-reachability", serverID] });
      if (p.status !== "done" || !p.result) toast.info(p.status === "expired" ? p.message : "探测已排队，agent 尚未返回结果，稍后会自动更新");
      else if (p.result.outcome === "ok") toast.success(`TCP 握手成功，${fmtLatency(p.result.latency_ms)}`);
      else toast.error(p.result.message);
    },
    onError: e => toast.fromError(e),
  });
  if (!enabled || q.isPending || q.isError || !r) return null;
  const view = reachabilityView(r);
  const latency = r.state === "reachable" || r.state === "degraded" ? fmtLatency(r.latency_ms) : "";
  const measured = r.state === "reachable" || r.state === "degraded" || r.state === "unreachable";
  return <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted-foreground" title="由本机 agent 对转发目标做 TCP 握手探测，不发送业务数据；与“已启用 / 已应用”是两件事">
    <State tone={view.tone} label={view.label} />
    {latency && <span className="font-mono text-foreground">{latency}</span>}
    <LatencySparkline points={r.recent} />
    {r.state !== "reachable" && view.detail && <span className="min-w-0 wrap-anywhere">{view.detail}</span>}
    {q.data?.agent_supported && (measured || r.reason === "pending" || r.reason === "stale") &&
      <button type="button" className="font-medium text-primary underline-offset-2 hover:underline disabled:opacity-60" disabled={probe.isPending} onClick={() => probe.mutate()}>
        {probe.isPending ? "探测中…" : "立即探测"}
      </button>}
  </div>;
}

function Line({ line, hops }: { line?: LineReachability; hops: boolean }) {
  if (!line) return null;
  const view = reachabilityView(line);
  return <div className="space-y-1 text-xs text-muted-foreground" title="各段由所在服务器的 agent 做 TCP 握手探测；每一段都可达，线路才显示可达">
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
      <State tone={view.tone} label={view.label} />
      {line.state === "reachable" && line.latency_ms !== undefined && <span>各段握手合计 <span className="font-mono text-foreground">{fmtLatency(line.latency_ms)}</span></span>}
      {line.state !== "reachable" && <span className="min-w-0 wrap-anywhere">{line.message}</span>}
    </div>
    {hops && line.hops.length > 1 && <ul className="space-y-0.5">
      {line.hops.map(hop => {
        const v = reachabilityView(hop);
        return <li key={hop.index} className={cn("flex flex-wrap items-center gap-x-2", line.deciding_hop === hop.index && "text-foreground")}>
          <span>第 {hop.index + 1} 段 {hop.label}</span>
          <State tone={v.tone} label={v.label} />
          {hop.state === "reachable" && hop.latency_ms !== undefined && <span className="font-mono">{fmtLatency(hop.latency_ms)}</span>}
        </li>;
      })}
    </ul>}
  </div>;
}

export function RouteReachability({ serverID, routeID }: { serverID: number; routeID: string }) {
  const q = useServerReachability(serverID);
  return <Line hops line={q.data?.routes.find(r => r.id === routeID)} />;
}

export function TransitReachability({ serverID, transitID }: { serverID: number; transitID: string }) {
  const q = useServerReachability(serverID);
  return <Line hops={false} line={q.data?.transits.find(t => t.id === transitID)} />;
}
