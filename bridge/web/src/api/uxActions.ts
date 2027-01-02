import api from './client';

/** Explicitly archive a single inbox item (bulk clear-all is rejected by the backend). */
export const archiveInbox = (id: string) =>
  api.post<{ archived: string }>('/team/inbox/archive', { id });

/** Switch a project's CLI login directory to a same-vendor backup account home. */
export const switchProjectAccountHome = (project: string, home: string) =>
  api.post<{ home: string; changed: boolean }>(`/projects/${encodeURIComponent(project)}/account-home`, { home });

/** Atomic stop request payload aligned with core AtomicStopRequest. */
export interface AtomicStopRequest {
  session_key?: string;
  channel?: string;
  reason?: string;
  pause_watchdog?: boolean;
}

/** Atomic stop result aligned with core AtomicStopResult. */
export interface AtomicStopResult {
  stopped_sessions: string[];
  cancelled_retries: number;
  cancelled_idle_wakes: number;
  watchdog_paused: boolean;
  pause_key?: string;
  projects_affected: string[];
}

export const stopProjectAtomic = (project: string, body?: AtomicStopRequest) =>
  api.post<AtomicStopResult>(`/projects/${encodeURIComponent(project)}/stop`, body ?? {});

/** One-click reset of stuck/zombie interactive session state for a role. */
export const resetRoleStuck = (role: string) =>
  api.post<{ role: string; status: string; reset_sessions: number; canceled_retries: number; message: string }>(
    `/roles/${encodeURIComponent(role)}/reset-stuck`,
    {},
  );

