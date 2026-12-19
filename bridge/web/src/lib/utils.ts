import { clsx, type ClassValue } from 'clsx';

export function cn(...inputs: ClassValue[]) {
  return clsx(inputs);
}

export function formatUptime(seconds: number): string {
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h ${m}m`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export function formatTime(iso: string): string {
  if (!iso) return '-';
  return new Date(iso).toLocaleString();
}

export function truncate(s: string, max: number): string {
  return s.length > max ? s.slice(0, max) + '...' : s;
}

/**
 * A version as shown on the page: "1.2.3" → "v1.2.3"; "" stays as it is. A source build is "dev";
 * with the commit the bridge reports (/status, /update) it becomes "dev · abc1234", so a screenshot
 * names the build (#3090 #14/#24).
 */
export const versionTag = (s: string, commit?: string) => {
  if (s === 'dev') return commit ? `dev · ${commit.slice(0, 7)}` : s;
  return s && !s.startsWith('v') ? `v${s}` : s;
};

/** Hover text with the full build info, or undefined when the bridge reported none. */
export const buildInfoTitle = (commit?: string, buildTime?: string) =>
  [commit && `commit ${commit}`, buildTime && `built ${buildTime}`].filter(Boolean).join(' · ') || undefined;
