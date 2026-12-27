import api from './client';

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
