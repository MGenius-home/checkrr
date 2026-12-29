export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  const idx = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / Math.pow(1024, idx);
  return `${value >= 100 || idx === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[idx]}`;
}

export function formatDurationMs(ms?: number): string {
  if (!ms || ms < 0) return '0s';
  const totalSec = Math.floor(ms / 1000);
  if (totalSec < 1) return `${ms}ms`;
  return formatSeconds(totalSec);
}

export function formatSeconds(sec?: number): string {
  if (sec === undefined || sec === null || sec < 0) return '—';
  const s = Math.round(sec);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  const remS = s % 60;
  if (m < 60) return remS > 0 ? `${m}m ${remS}s` : `${m}m`;
  const h = Math.floor(m / 60);
  const remM = m % 60;
  if (h < 24) return remM > 0 ? `${h}h ${remM}m` : `${h}h`;
  const d = Math.floor(h / 24);
  const remH = h % 24;
  return remH > 0 ? `${d}d ${remH}h` : `${d}d`;
}

export function formatRelative(iso?: string): string {
  if (!iso) return '—';
  const dt = new Date(iso).getTime();
  if (Number.isNaN(dt)) return '—';
  const diffSec = Math.round((dt - Date.now()) / 1000);
  const abs = Math.abs(diffSec);
  const unit =
    abs < 60
      ? `${abs}s`
      : abs < 3600
      ? `${Math.floor(abs / 60)}m`
      : abs < 86400
      ? `${Math.floor(abs / 3600)}h`
      : `${Math.floor(abs / 86400)}d`;
  return diffSec >= 0 ? `in ${unit}` : `${unit} ago`;
}

export function formatDateTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleString(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export function splitFilePath(fullPath: string): { dir: string; base: string } {
  const idx = Math.max(fullPath.lastIndexOf('/'), fullPath.lastIndexOf('\\'));
  if (idx < 0) return { dir: '', base: fullPath };
  return { dir: fullPath.slice(0, idx + 1), base: fullPath.slice(idx + 1) };
}

export function formatNumber(n?: number): string {
  return (n ?? 0).toLocaleString();
}
