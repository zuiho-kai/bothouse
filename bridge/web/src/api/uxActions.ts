import api from './client';

/** Explicitly archive a single inbox item (bulk clear-all is rejected by the backend). */
export const archiveInbox = (id: string) =>
  api.post<{ archived: string }>('/team/inbox/archive', { id });

/** Switch a project's CLI login directory to a same-vendor backup account home. */
export const switchProjectAccountHome = (project: string, home: string) =>
  api.post<{ home: string; changed: boolean }>(`/projects/${encodeURIComponent(project)}/account-home`, { home });

/** Atomic stop: halts active turn(s) and pauses automatic retries/watchdogs simultaneously. */
export interface AtomicStopResult {
  project: string;
  stopped: boolean;
  stopped_sessions: number;
  canceled_retries: number;
  watch_paused: boolean;
  message: string;
}

export const stopProjectAtomic = (project: string, body?: { session_key?: string; pause_watch?: boolean }) =>
  api.post<AtomicStopResult>(`/projects/${encodeURIComponent(project)}/stop`, body ?? {});

/** One-click reset of stuck/zombie interactive session state for a role. */
export const resetRoleStuck = (role: string) =>
  api.post<{ role: string; status: string; reset_sessions: number; canceled_retries: number; message: string }>(
    `/roles/${encodeURIComponent(role)}/reset-stuck`,
    {},
  );

/** Trigger config reload to reconcile saved vs applied config hash drift. */
export const reloadBridgeConfig = () =>
  api.post<{ message: string }>('/reload', {});
