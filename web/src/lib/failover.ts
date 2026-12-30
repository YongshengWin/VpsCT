// Failover of a fixed forward: one backup target, switched by the controller
// from what the agent measured. `config` of a forward is always the primary
// target; `failover.active` says which of the two is in use.
import type { Reachability } from "./reachability.ts";

export type ForwardTargetRole = "primary" | "backup";

export interface ForwardFailover {
  backup_host: string;
  backup_port: number;
  active: ForwardTargetRole;
}

export interface ForwardSwitchEvent {
  at: string;
  from: ForwardTargetRole;
  to: ForwardTargetRole;
  cause: "auto" | "manual" | "config";
  reason: string;
  message: string;
  operation_id?: string;
  revision: number;
}

export interface ForwardFailoverState {
  forward_id: number;
  server_id: number;
  configured: boolean;
  managed?: boolean;
  message?: string;
  enabled: boolean;
  agent_online: boolean;
  active?: ForwardTargetRole;
  active_host?: string;
  active_port?: number;
  active_since?: string;
  active_cause?: ForwardSwitchEvent["cause"];
  active_reason?: string;
  targets?: { role: ForwardTargetRole; host: string; port: number; active: boolean; reachability: Reachability }[];
  last_switch?: ForwardSwitchEvent;
  events?: ForwardSwitchEvent[];
  switches_last_hour: number;
  quota_blocked?: boolean;
  suspended_by_cap: boolean;
  paused: boolean;
  paused_at?: string;
  manual_hold: boolean;
  automatic: { code: string; message: string; wanted?: string; not_before?: string; last_error?: string; last_error_at?: string };
  limits: { min_switch_interval_seconds: number; switch_back_dwell_seconds: number; max_switches_per_hour: number };
}

export const targetRoleLabels: Record<ForwardTargetRole, string> = { primary: "主目标", backup: "备用目标" };
export const switchCauseLabels: Record<ForwardSwitchEvent["cause"], string> = { auto: "自动", manual: "手动", config: "配置变更" };

export interface FailoverDraft { host: string; port: string }

export function failoverDraft(current?: ForwardFailover | null): FailoverDraft {
  return current ? { host: current.backup_host, port: String(current.backup_port) } : { host: "", port: "" };
}

// failoverRequest is what an edit sends: undefined keeps what is stored (and
// is all a forward without a backup ever sends), an empty object removes the
// backup target, anything else sets it.
export function failoverRequest(draft: FailoverDraft, current?: ForwardFailover | null): { backup_host?: string; backup_port?: number } | undefined {
  const host = draft.host.trim();
  if (!host && !draft.port.trim()) return current ? {} : undefined;
  return { backup_host: host, backup_port: Number(draft.port) };
}

// failoverDraftProblem names what the form can know without the server. The
// server decides everything else in the preview.
export function failoverDraftProblem(draft: FailoverDraft, primaryHost: string, primaryPort: number): string {
  const host = draft.host.trim(), port = Number(draft.port);
  if (!host && !draft.port.trim()) return "";
  if (!host) return "请填写备用目标的 IP 地址，或把端口一并清空以不配置备用目标";
  if (!Number.isInteger(port) || port < 1 || port > 65535) return "备用目标端口须为 1–65535";
  if (!host.includes(":") && /[^\d.]/.test(host)) return "备用目标须为 IP 地址：待命的域名目标不会被解析，无法探测";
  if (host === primaryHost.trim() && port === primaryPort) return "备用目标不能与主目标相同";
  return "";
}

// failoverLine is the one line a forward card shows when a backup target is
// configured. It is quiet while the primary carries traffic.
export function failoverLine(f?: ForwardFailover | null): { text: string; tone: "muted" | "warning" } | null {
  if (!f) return null;
  return f.active === "backup"
    ? { text: `当前使用备用目标 ${endpoint(f.backup_host, f.backup_port)}`, tone: "warning" }
    : { text: `当前使用主目标 · 备用 ${endpoint(f.backup_host, f.backup_port)}`, tone: "muted" };
}

function endpoint(host: string, port: number) {
  return host.includes(":") ? `[${host}]:${port}` : `${host}:${port}`;
}
