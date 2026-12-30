import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";
import { trafficIO, type TrafficUnit } from "./traffic-billing.ts";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function displayName(u?: { display_name?: string; nickname?: string; username?: string } | null): string {
  const n = (u?.display_name || u?.nickname || u?.username || "").trim();
  return n || "—";
}

export function fmtBytes(n: number | undefined | null, digits = 1, unit?: TrafficUnit): string {
  if (n === undefined || n === null || Number.isNaN(n)) return "-";
  if (n === 0) return "0 B";
  const base = unit === "GB" ? 1000 : 1024;
  const units = unit === "GB" ? ["B", "kB", "MB", "GB", "TB", "PB"] : ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  let v = Math.abs(n);
  while (v >= base && i < units.length - 1) {
    v /= base;
    i++;
  }
  return `${n < 0 ? "-" : ""}${v.toFixed(i === 0 ? 0 : digits)} ${units[i]}`;
}

export function trafficFormat(unit?: TrafficUnit) {
  return (value?: number | null, digits = 2) => fmtBytes(value, digits, unit);
}

export function fmtRate(bps: number | undefined, unit?: TrafficUnit): string {
  if (!bps) return "0 B/s";
  return fmtBytes(bps, 1, unit) + "/s";
}

export function fmtDate(s?: string | null, withTime = true): string {
  if (!s) return "-";
  const d = new Date(s);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1971) return "-";
  const pad = (n: number) => String(n).padStart(2, "0");
  const date = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  return withTime ? `${date} ${pad(d.getHours())}:${pad(d.getMinutes())}` : date;
}

export function fmtAgo(s?: string | null): string {
  if (!s) return "从未";
  const t = new Date(s).getTime();
  if (Number.isNaN(t)) return "-";
  const diff = Math.max(0, Date.now() - t) / 1000;
  if (diff < 60) return `${Math.floor(diff)} 秒前`;
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  return `${Math.floor(diff / 86400)} 天前`;
}

export function fmtDuration(sec: number): string {
  if (!sec) return "-";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d} 天 ${h} 小时`;
  if (h > 0) return `${h} 小时 ${m} 分`;
  return `${m} 分`;
}

export { GiB, gbToBytes, bytesToGb } from "./traffic-billing.ts";

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  }
}

export const PROTOCOL_LABELS: Record<string, string> = {
  vless: "VLESS",
  anytls: "AnyTLS",
  hysteria2: "Hysteria2",
  tuic: "TUIC v5",
  trojan: "Trojan",
  ss: "Shadowsocks",
  snell: "Snell",
  vmess: "VMess",
  ssh: "SSH（TCP）",
  wireguard: "WireGuard",
  mieru: "mieru",
  socks5: "SOCKS5",
  http: "HTTP",
};

const PROTOCOL_NAME: Record<string, string> = {
  vless: "VLESS",
  anytls: "AnyTLS",
  hysteria2: "Hysteria2",
  tuic: "TUIC",
  trojan: "Trojan",
  ss: "SS",
  snell: "Snell",
  vmess: "VMess",
  ssh: "SSH（TCP）",
  wireguard: "WireGuard",
  mieru: "mieru",
  socks5: "SOCKS5",
  http: "HTTP",
};

/** Default deployed node name: DMIT-US-VLESS */
export function defaultNodeName(server: { name?: string; region?: string }, protocol: string): string {
  const region = (server.region ?? "").trim().toUpperCase();
  const parts: string[] = [];
  if (server.name?.trim()) parts.push(server.name.trim());
  if (region) parts.push(region);
  const proto = PROTOCOL_NAME[protocol] ?? protocol;
  if (proto) parts.push(proto);
  return parts.join("-");
}

export function trafficTotal(up = 0, down = 0): number {
  return trafficIO(up, down).total;
}

/** 1–28 keep that day; 29–31 → 31 (last day of month); empty / invalid → 0. */
export function parseResetDay(raw: string | number): number {
  const n = typeof raw === "number" ? raw : raw.trim() === "" ? 0 : Number(raw);
  if (!Number.isFinite(n)) return 0;
  const d = Math.trunc(n);
  if (d <= 0) return 0;
  if (d >= 29) return 31;
  return d;
}

export function formatResetDay(n: number): string {
  if (n <= 0) return "";
  if (n >= 29) return "每月最后一天";
  return `每月${n}日`;
}

export const FORMAT_LABELS: Record<string, string> = {
  auto: "自动识别",
  mihomo: "Clash / mihomo",
  surge: "Surge",
  "surge-vless": "Surge（iOS 6.1+ / Mac 6.13+）",
  shadowrocket: "Shadowrocket",
  singbox: "sing-box",
  raw: "Base64 (v2rayN / v2rayU)",
  uri: "链接列表",
};

export const STATUS_LABELS: Record<string, string> = {
  active: "正常",
  exhausted: "流量用尽",
  expired: "已过期",
  paused: "已暂停",
  revoked: "已撤销",
  online: "在线",
  offline: "离线",
  pending: "待接入",
};
