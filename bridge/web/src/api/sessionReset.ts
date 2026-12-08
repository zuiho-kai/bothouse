import api from './client';
import type { Session } from './sessions';

export interface ResetTarget {
  session_key: string;
  session_id: string;
  revision: string;
}

export const readResetTarget = (project: string, resetKey: string) =>
  api.get<{ sessions: Session[]; active_keys: Record<string, string>; reset_target?: ResetTarget }>(
    `/projects/${project}/sessions`, { reset_session_key: resetKey });
