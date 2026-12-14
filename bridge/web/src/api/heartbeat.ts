import api from './client';

export interface HeartbeatStatus {
  enabled: boolean;
  paused: boolean;
  interval_mins: number;
  only_when_idle: boolean;
  session_key: string;
  silent: boolean;
  run_count: number;
  error_count: number;
  skipped_busy: number;
  last_run: string;
  last_error: string;
  /** On but not running: member_paused | channel_gone. */
  problem?: string;
}

export const getHeartbeat = (project: string) => api.get<HeartbeatStatus>(`/projects/${project}/heartbeat`);
export const setHeartbeat = (project: string, body: { enabled: boolean; interval_mins?: number }) =>
  api.put<HeartbeatStatus>(`/projects/${project}/heartbeat`, body);
export const triggerHeartbeat = (project: string) => api.post(`/projects/${project}/heartbeat/run`);
