import api from './client';

/** 收件箱: what waits on the user, from every bot and chat (bridge core/management_inbox.go). */
export interface InboxItem {
  /** "ask:<board id>" or "perm:<approval id>" */
  id: string;
  /** ask: a workspace question passed to the user; permission: a tool waits for approval; question: an agent's question card */
  kind: 'ask' | 'permission' | 'question' | 'result' | 'exception';
  board_id?: number;
  task_url?: string;
  project: string;
  title: string;
  text: string;
  /** "<platform>:<channel id>" */
  channel: string;
  channel_name: string;
  who?: string;
  at?: string;
  question?: { options: { label: string; description: string }[]; multiSelect: boolean };
  question_index?: number;
}

export const listInbox = () => api.get<{ items: InboxItem[] }>('/team/inbox');

export const answerInbox = (id: string, body: { question_index?: number; answer?: string; decision?: 'allow' | 'deny' }) =>
  api.post('/team/inbox/answer', { id, ...body });
