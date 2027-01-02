import api from './client';

export type InboxDecisionCategory = 'approval' | 'review' | 'rate_limit' | 'budget' | 'result';

export interface InboxProgressItem {
  id: string;
  board_id?: number;
  project: string;
  title: string;
  summary: string;
  heartbeat_at?: string;
  stale: boolean;
}

/** 收件箱: what waits on the user, from every bot and chat (bridge core/management_inbox.go). */
export interface InboxItem {
  /** "ask:<board id>" or "perm:<approval id>" */
  id: string;
  /** ask: a workspace question passed to the user; permission: a tool waits for approval; question: an agent's question card */
  kind: 'ask' | 'permission' | 'question' | 'result' | 'exception';
  /** Structured Needs You category: approval | review | rate_limit | budget | result */
  decision_category?: InboxDecisionCategory;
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
  cooling_until?: string;
  vendor?: string;
  account_home?: string;
  backup_homes?: string[];
}

export interface InboxResponse {
  items: InboxItem[];
  /** Single-row in-place running progress items, kept separate from Needs You decision items. */
  progress?: InboxProgressItem[];
  /** asks, permission prompts and choices waiting for an answer/approval */
  pending_count?: number;
  /** unrecoverable exceptions the user should look at */
  exception_count?: number;
  /** unseen action-needed items; drives the rail badge, accepted results never count */
  badge_count?: number;
}

export const listInbox = () => api.get<InboxResponse>('/team/inbox');

export const markInboxSeen = () => api.post('/team/inbox/seen', {});

export const answerInbox = (id: string, body: { question_index?: number; answer?: string; decision?: 'allow' | 'deny' }) =>
  api.post('/team/inbox/answer', { id, ...body });
