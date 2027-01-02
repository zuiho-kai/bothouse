import api from './client';

export type CanonicalBoardState = 'running' | 'needs_you' | 'in_review' | 'blocked' | 'done';

/** One open row of the team task board (bridge core/management_team_board.go, GET /team/board). */
export interface BoardRow {
  id: number;
  name: string;
  /** the status text the board shows (free text) */
  status: string;
  who: string;
  what: string;
  /** stuck | running | waiting | paused | review | release | on_hold | done */
  state: string;
  /** Canonical 4-state enum (plus done for completed substeps). */
  canonical_state?: CanonicalBoardState;
  /** Single-line human-readable checkpoint summary. */
  checkpoint?: string;
  /** Elapsed duration in seconds when known. */
  elapsed_seconds?: number;
  /** Real attributed USD cost when priced; undefined when unpriced. */
  cost_usd?: number | null;
  /** Explicitly true when the model or task has no verified price. */
  unpriced?: boolean;
  note?: string;
  chats: string[];
  /** "<platform>:<id>": the channel the row belongs to */
  chat?: string;
  chat_name?: string;
  /** opens the channel in its platform's client ("" = none, DSH channels open in the desktop window) */
  chat_url?: string;
  /** the row's task-forum post and task card links */
  post?: string;
  card?: string;
  dispatcher?: string;
  assigner?: string;
  at?: string;
  at_ts?: number;
  progress_at?: number;
  goal?: boolean;
  whole_task?: boolean;
  goal_owner?: string;
  goal_steps?: number[];
  step_goal?: number;
  depends_on?: number[];
  evidence?: { name: string; proof: string }[];
  remaining?: string;
  pr_url?: string;
  review_accepted_at?: string;
  review_rejected?: string;
}

/** Every channel's board in one list, the same board.jsonl `board list --all` reads (#2739). */
export const listAllBoards = () => api.get<{ team: boolean; items: BoardRow[] }>('/team/board', { names: '1' });
