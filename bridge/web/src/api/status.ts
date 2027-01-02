import api from './client';

export interface SystemStatus {
  version: string;
  /** Build commit and time (ldflags or go vcs info); absent when the binary carries none. */
  commit?: string;
  build_time?: string;
  uptime_seconds: number;
  connected_platforms: string[];
  projects_count: number;
  next_ready?: boolean;
  bridge_adapters: { platform: string; project: string; capabilities: string[] }[];
  /** Present only when the bridge WebSocket server is running (management.go handleStatus). */
  bridge?: { enabled: boolean; port: number; path: string; token: string; token_set: boolean };
  /** Optional saved-vs-applied config hash metadata; gracefully absent on older servers. */
  appliedConfigHash?: string;
  savedConfigHash?: string;
  configDrift?: boolean;
  applied_config_hash?: string;
  saved_config_hash?: string;
  config_drift?: boolean;
  config_reload_error?: string;
  config_pending_restart?: string[];
}

export const getStatus = () => api.get<SystemStatus>('/status');
export const getVersion = () => api.get<{ version: string }>('/version');
export const restartSystem = (body?: { session_key?: string; platform?: string }) => api.post('/restart', body);
export const reloadConfig = () => api.post<{ message: string; projects_added: string[]; projects_removed: string[]; projects_updated: string[]; projects_failed?: Record<string, string>; hot_load_error?: string }>('/reload');
