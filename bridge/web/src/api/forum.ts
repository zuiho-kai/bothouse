import api from './client';

/** 记忆论坛页 (#1143): one memory = one post, ranked by the gate (contrib/gate/forum_page.py). */
export interface ForumVoter {
  /** "outcome" = the user's reaction scored at night; "self:<role>" = a role said it used this one */
  who: string;
  n: number;
}

export interface ForumPost {
  /** the 10-hex id `bothouse ctx` / memvote.py take */
  id: string;
  title: string;
  rest: string;
  page: string;
  page_title: string;
  page_desc: string;
  ups: number;
  downs: number;
  score: number;
  folded: boolean;
  /** false: the line was edited or removed from its page; title is what was pushed back then */
  alive: boolean;
  pushed: number;
  cited: number;
  /** unix seconds; 0 = unknown */
  last: number;
  voters: ForumVoter[];
  /** thread this answer belongs to (#1177) */
  tid: string;
  /** floor number in its thread, by time (1 = earliest) */
  floor: number;
  /** in its page's 历史 section: an old claim (旧说法), folded at the bottom of its thread; absent from old gates */
  hist?: boolean;
  /** the thread's conclusion floor (1 楼置顶); absent from old gates */
  conclusion?: boolean;
}

/** 楼层帖 (#1177): one question, its answers ranked like the posts. */
export interface ForumThread {
  tid: string;
  title: string;
  desc: string;
  /** answers as "page#id", best first */
  floors: string[];
  top: string;
  latest: string;
  ups: number;
  downs: number;
  pushed: number;
  last: number;
  alive: boolean;
  /** server mode (gate page()): the page this thread came from, its floor count, and its hit floors
   * ("page#id", most relevant first; empty without q) */
  page?: string;
  n?: number;
  hits?: string[];
  /** 集中帖 (one thread per feature/project/module); absent from old gates.
   * board: the topic dir the page sits in (e.g. "ai/media-gen/engines"); board_title: its display name */
  board?: string;
  board_title?: string;
  /** the conclusion floor as one clean line ('' = none) and its "page#id" */
  conclusion?: string;
  conclusion_id?: string;
  /** newest date ("YYYY-MM-DD") written in any floor, '' = none */
  date?: string;
  /** floors in the 历史 section (旧说法); n counts them too */
  old?: number;
}

export interface ForumData {
  on: boolean;
  rounds: number;
  ups: number;
  downs: number;
  cited: number;
  last_vote: number;
  posts: ForumPost[];
  threads?: ForumThread[];
  /** server mode (/forum?q=&offset=&limit=&t=, gate forum_page.page()); absent from old gates */
  q?: string;
  offset?: number;
  limit?: number;
  total_threads?: number;
  total_posts?: number;
  matched_threads?: number;
  matched_floors?: number;
  has_more?: boolean;
  /** the new forum is switched on (gate forum_engine, #2224): the gate answers only this, the page goes there */
  site?: string;
}

export interface ForumResp {
  /** the local gate answers at all */
  running: boolean;
  forum?: ForumData;
  error?: string;
}

export interface ForumParams {
  q?: string;
  offset?: number;
  limit?: number;
  /** one thread with all its floors */
  t?: string;
}

/** No params: the old whole-forum answer. With params a new gate searches and pages on its side;
 * an old gate ignores them and sends the whole forum (no total_threads), which the page searches itself. */
export const getForum = (p?: ForumParams) => {
  const qs: Record<string, string> = {};
  for (const [k, v] of Object.entries(p ?? {})) if (v !== undefined && v !== '') qs[k] = String(v);
  return api.get<ForumResp>('/forum', Object.keys(qs).length ? qs : undefined);
};
