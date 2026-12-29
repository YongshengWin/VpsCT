// 保存服务器设置或节点解析策略前的影响预览（POST …/preview）。
export interface SettingImpactNode { node_id: number; name: string; protocol: string; core: string; listen_port: number; effect: "restart" | "strategy" | "disable" | "resume"; restart_possible: boolean }
export interface SettingImpactForward { forward_id: number; name: string; listen_port: number; effect: "restart" | "disable" | "resume" | "engine"; restart_possible: boolean; engine?: "nftables" }
export interface SettingImpact {
  server_id: number;
  server_enabled: boolean;
  runtime_change: boolean;
  restart_count: number;
  other_restart_nodes: number;
  other_restart_forwards: number;
  restart_scope: string;
  nodes: SettingImpactNode[];
  forwards: SettingImpactForward[];
}
export interface SettingImpactPreview { changed: boolean; impact: SettingImpact }

export interface RestartSummary {
  // 除被修改的节点外，会随进程重启的节点和转发。
  nodes: SettingImpactNode[];
  forwards: SettingImpactForward[];
  // 共享的 sing-box 进程是否重新加载。
  shared: boolean;
  needsConfirm: boolean;
  headline: string;
}

const NAMED = 3;

function named(items: { name: string }[], unit: string) {
  const names = items.slice(0, NAMED).map((v) => `「${v.name}」`).join("、");
  return items.length > NAMED ? `${names}等 ${items.length} ${unit}` : names;
}

// 只统计真正会重启的其他对象：被修改的节点本身、停止或恢复的对象都不要求确认。
export function restartSummary(preview: SettingImpactPreview | null | undefined): RestartSummary {
  const impact = preview?.impact;
  const nodes = (impact?.nodes ?? []).filter((n) => n.effect === "restart");
  const forwards = (impact?.forwards ?? []).filter((f) => f.effect === "restart");
  const parts: string[] = [];
  if (nodes.length) parts.push(`${nodes.length} 个节点（${named(nodes, "个")}）`);
  if (forwards.length) parts.push(`${forwards.length} 条转发（${named(forwards, "条")}）`);
  return {
    nodes,
    forwards,
    shared: impact?.restart_scope === "server_singbox",
    needsConfirm: nodes.length + forwards.length > 0,
    headline: parts.length ? `保存后 ${parts.join("和 ")}会重启，连接短暂中断。` : "",
  };
}
