import api from './client';

export interface LastMessage {
  role: string;
  content: string;
  timestamp: string;
}

export interface Session {
  id: string;
  session_key: string;
  name: string;
  platform: string;
  agent_type: string;
  active: boolean;
  live: boolean;
  created_at: string;
  updated_at: string;
  history_count: number;
  last_message: LastMessage | null;
  user_name?: string;
  chat_name?: string;
}

export interface SessionDetail extends Session {
  active_session_id?: string;
  agent_session_id: string;
  history_start?: number;
  history: { role: string; content: string; timestamp: string }[];
}

export interface ProactiveSessionTarget {
  session_key: string;
  platform: string;
}

export const listSessions = (project: string) =>
  api.get<{ sessions: Session[]; active_keys: Record<string, string>; proactive_targets?: ProactiveSessionTarget[] }>(`/projects/${project}/sessions`);
export const getSession = (project: string, id: string, historyLimit?: number, historyBefore?: number) =>
  api.get<SessionDetail>(`/projects/${project}/sessions/${id}`, {
    ...(historyLimit ? { history_limit: String(historyLimit) } : {}),
    ...(historyBefore !== undefined ? { history_before: String(historyBefore) } : {}),
  });
export const getSessionModel = (project: string, sessionKey: string, sessionId: string) =>
  api.get<{ model: string }>(`/projects/${project}/model`, {
    session_key: sessionKey,
    ...(sessionId ? { session_id: sessionId } : {}),
  });
export const createSession = (project: string, body: { session_key: string; name?: string }) =>
  api.post(`/projects/${project}/sessions`, body);
export const deleteSession = (project: string, id: string) => api.delete(`/projects/${project}/sessions/${id}`);
export const switchSession = (project: string, body: { session_key: string; session_id: string }) =>
  api.post(`/projects/${project}/sessions/switch`, body);
export const sendMessage = (project: string, body: { session_key: string; message: string }) =>
  api.post(`/projects/${project}/send`, body);
