export function fmtBps(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) return "0 bps";
  if (bps >= 1e9) return `${(bps / 1e9).toFixed(2)} Gbps`;
  if (bps >= 1e6) return `${(bps / 1e6).toFixed(1)} Mbps`;
  if (bps >= 1e3) return `${(bps / 1e3).toFixed(0)} Kbps`;
  return `${bps.toFixed(0)} bps`;
}

export function fmtBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

export function fmtUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "—";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export function fmtRelativeTime(unixSec: bigint | number): string {
  const ts = typeof unixSec === "bigint" ? Number(unixSec) : unixSec;
  if (!ts) return "never";
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - ts);
  if (diff < 60) return `${diff}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}

export function fmtKbps(kbps: number): string {
  if (!Number.isFinite(kbps) || kbps <= 0) return "0 Kbps";
  if (kbps >= 1000) return `${(kbps / 1000).toFixed(kbps >= 10000 ? 1 : 2)} Mbps`;
  return `${kbps.toFixed(0)} Kbps`;
}

export function rsrpQuality(rsrp: number): { label: string; color: string } {
  if (rsrp >= -85) return { label: "Excellent", color: "text-emerald-400" };
  if (rsrp >= -100) return { label: "Good", color: "text-sky-400" };
  if (rsrp >= -115) return { label: "Fair", color: "text-amber-400" };
  return { label: "Poor", color: "text-rose-400" };
}

export function sinrQuality(sinr: number): { label: string; color: string } {
  if (sinr >= 20) return { label: "Excellent", color: "text-emerald-400" };
  if (sinr >= 13) return { label: "Good", color: "text-sky-400" };
  if (sinr >= 5) return { label: "Fair", color: "text-amber-400" };
  return { label: "Poor", color: "text-rose-400" };
}
