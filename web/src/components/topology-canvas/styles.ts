import type { EdgeKind, Tone } from "@/components/topology-canvas/types";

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
