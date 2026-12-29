// Reachability is measured by the agent on the forward's own server: a TCP
// handshake to the forward target. It is a different fact from "applied".

export type ReachabilityState = "unknown" | "reachable" | "degraded" | "unreachable" | "unsupported";

export interface ProbePoint {
  bucket: string;
  ok: number;
  fail: number;
  latency_ms?: number;
  latency_min_ms?: number;
  latency_max_ms?: number;
}

export interface Reachability {
  subject_kind: "forward" | "node";
  subject_id: number;
  server_id: number;
  state: ReachabilityState;
  reason?: string;
  message: string;
  method: string;
  since?: string;
  checked_at?: string;
  latency_ms?: number;
  consecutive_failures: number;
  failing_since?: string;
  last_ok_at?: string;
  revision?: number;
  recent?: ProbePoint[];
}

export interface LineHop extends Reachability {
  index: number;
  label: string;
  forward_id?: number;
  node_id?: number;
}

export interface LineReachability {
  kind: "access_route" | "transit";
  id: string;
  state: ReachabilityState;
  reason?: string;
  message: string;
  deciding_hop?: number;
  latency_ms?: number;
  hops: LineHop[];
}

export interface ServerReachability {
  server_id: number;
  agent_supported: boolean;
  forwards: Reachability[];
  routes: LineReachability[];
  transits: LineReachability[];
}

export interface ProbeRequest {
  id: string;
  forward_id: number;
  status: "queued" | "sent" | "done" | "expired";
  message: string;
  expires_at: string;
  result?: { outcome: "ok" | "fail" | "unsupported" | "skipped"; reason?: string; message: string; latency_ms?: number; checked_at: string };
  reachability?: Reachability;
}

export type ReachabilityTone = "success" | "warning" | "destructive" | "muted";

const LABELS: Record<ReachabilityState, string> = {
  reachable: "可达", degraded: "不稳定", unreachable: "不通", unsupported: "不支持探测", unknown: "连通未知",
};
const TONES: Record<ReachabilityState, ReachabilityTone> = {
  reachable: "success", degraded: "warning", unreachable: "destructive", unsupported: "muted", unknown: "muted",
};

// reachabilityView never presents anything but a measured "reachable" in the
// success tone: unsupported and unknown stay neutral, with their reason.
export function reachabilityView(r: { state: ReachabilityState; reason?: string; message?: string } | undefined) {
  if (!r) return { label: LABELS.unknown, tone: "muted" as ReachabilityTone, detail: "" };
  const state: ReachabilityState = r.state in LABELS ? r.state : "unknown";
  const upgrade = r.reason === "agent_upgrade_required";
  return {
    label: upgrade ? "需要新版 agent" : LABELS[state],
    tone: TONES[state],
    detail: r.message ?? "",
  };
}

export function fmtLatency(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms) || ms < 0) return "";
  if (ms < 1) return "<1 ms";
  if (ms < 10) return `${ms.toFixed(1)} ms`;
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

export interface SparkGeometry {
  // Polylines of average handshake latency; a gap in the data breaks the line.
  lines: string[];
  // x positions of buckets in which at least one probe failed.
  failures: number[];
  // A single measured bucket has no line to draw.
  dots: { x: number; y: number }[];
  maxMS: number;
  samples: number;
}

// sparkGeometry places buckets on a fixed time axis ending at `now`, so an
// agent which stopped reporting shows as an empty right edge instead of a
// stretched line.
export function sparkGeometry(points: ProbePoint[] | undefined, width: number, height: number, now = Date.now(), windowMS = 6 * 3600_000, bucketMS = 600_000): SparkGeometry {
  const out: SparkGeometry = { lines: [], failures: [], dots: [], maxMS: 0, samples: 0 };
  const start = now - windowMS;
  const usable = (points ?? [])
    .map(p => ({ ...p, t: Date.parse(p.bucket) }))
    .filter(p => Number.isFinite(p.t) && p.t + bucketMS > start && p.t <= now)
    .sort((a, b) => a.t - b.t);
  if (!usable.length) return out;
  for (const p of usable) {
    out.samples += p.ok + p.fail;
    if (p.latency_ms !== undefined && p.latency_ms > out.maxMS) out.maxMS = p.latency_ms;
  }
  const pad = 2, top = out.maxMS > 0 ? out.maxMS * 1.15 : 1;
  const x = (t: number) => round(Math.min(width - pad, Math.max(pad, pad + ((t + bucketMS / 2 - start) / windowMS) * (width - 2 * pad))));
  const y = (ms: number) => round(height - pad - (ms / top) * (height - 2 * pad - 2));
  let run: { x: number; y: number }[] = [];
  let last = Number.NEGATIVE_INFINITY;
  const flush = () => {
    if (run.length === 1) out.dots.push(run[0]);
    else if (run.length > 1) out.lines.push(run.map(p => `${p.x},${p.y}`).join(" "));
    run = [];
  };
  for (const p of usable) {
    if (p.fail > 0) out.failures.push(x(p.t));
    if (p.latency_ms === undefined) { flush(); continue; }
    if (p.t - last > bucketMS * 1.5) flush();
    run.push({ x: x(p.t), y: y(p.latency_ms) });
    last = p.t;
  }
  flush();
  return out;
}

function round(v: number) { return Math.round(v * 10) / 10; }

export function sparkSummary(points: ProbePoint[] | undefined): string {
  let ok = 0, fail = 0;
  for (const p of points ?? []) { ok += p.ok; fail += p.fail; }
  if (!ok && !fail) return "近 6 小时没有探测记录";
  return `近 6 小时探测 ${ok + fail} 次，失败 ${fail} 次`;
}
