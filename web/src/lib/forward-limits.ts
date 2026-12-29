import { billingMode, bytesToGb, gbToBytes, validGiB, type BillingMode } from "./traffic-billing.ts";

/** Stored with a forward; the API replaces all four values at once. */
export interface ForwardLimits {
  quota_bytes: number;
  quota_billing: BillingMode;
  rate_up_bytes_per_second: number;
  rate_down_bytes_per_second: number;
}

/** Period usage of a forward with a quota, computed by the controller. */
export interface ForwardQuotaUsage {
  period_start: string;
  next_reset?: string;
  inbound: number;
  outbound: number;
  total: number;
  billed: number;
  quota: number;
  billing: BillingMode;
  percent: number;
  exhausted: boolean;
}

export interface ForwardLimitsPreview {
  limits: ForwardLimits;
  previous?: ForwardLimits;
  quota?: ForwardQuotaUsage;
  blocks_now: boolean;
  resumes_now: boolean;
  consequences: string[];
}

export const FORWARD_RATE_MIN = 16 * 1024;
export const FORWARD_RATE_MAX = 10 * 1024 ** 3;
const MBPS = 125_000; // bytes per second in one megabit per second

export interface ForwardLimitsDraft { quota: string; billing: BillingMode; up: string; down: string }

function rateText(bytes?: number): string {
  return bytes && bytes > 0 ? String(Number((bytes / MBPS).toFixed(3))) : "";
}

// The form value must convert back to the same byte rate, or saving an edit
// that never touched the limit would change it. MBPS is 2^3 * 5^6, so six
// decimals are exact for every integer rate.
function rateInput(bytes?: number): string {
  return bytes && bytes > 0 ? String(Number((bytes / MBPS).toFixed(6))) : "";
}

export function forwardLimitsDraft(limits?: Partial<ForwardLimits> | null): ForwardLimitsDraft {
  return {
    quota: bytesToGb(limits?.quota_bytes ?? 0),
    billing: billingMode(limits?.quota_billing),
    up: rateInput(limits?.rate_up_bytes_per_second),
    down: rateInput(limits?.rate_down_bytes_per_second),
  };
}

/** Empty or 0 means unlimited; otherwise megabits per second. */
export function forwardRateBytes(text: string): number | null {
  const value = text.trim();
  if (value === "") return 0;
  if (!/^\d+(?:\.\d+)?$/.test(value)) return null;
  const bytes = Math.round(Number(value) * MBPS);
  if (bytes === 0) return 0;
  return bytes >= FORWARD_RATE_MIN && bytes <= FORWARD_RATE_MAX ? bytes : null;
}

export function forwardLimitsError(draft: ForwardLimitsDraft): string {
  if (!validGiB(draft.quota, true)) return "配额需填写有效的非负 GiB 数值，留空为不限";
  if (forwardRateBytes(draft.up) === null || forwardRateBytes(draft.down) === null) return "限速需留空（不限）或填写 0.132–85899 Mbps";
  return "";
}

export function forwardLimitsPayload(draft: ForwardLimitsDraft): ForwardLimits {
  const message = forwardLimitsError(draft);
  if (message) throw new Error(message);
  return {
    quota_bytes: gbToBytes(draft.quota),
    quota_billing: draft.billing,
    rate_up_bytes_per_second: forwardRateBytes(draft.up) ?? 0,
    rate_down_bytes_per_second: forwardRateBytes(draft.down) ?? 0,
  };
}

export function forwardRateLabel(bytes?: number): string {
  return bytes && bytes > 0 ? `${rateText(bytes)} Mbps` : "不限";
}

export function forwardLimited(limits?: Partial<ForwardLimits> | null): boolean {
  return !!limits && ((limits.quota_bytes ?? 0) > 0 || (limits.rate_up_bytes_per_second ?? 0) > 0 || (limits.rate_down_bytes_per_second ?? 0) > 0);
}
