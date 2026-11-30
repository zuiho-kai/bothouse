/**
 * 记忆论坛搜索 (user 11-30): whole-word match, ranked by where the words hit, only hit floors shown.
 *
 * - English / numbers match whole words. A latin block is also split at camelCase, letter/digit,
 *   `-` and `_` boundaries, so "InferRSI" matches "rsi" and "version" does not.
 * - CJK runs match as substrings. `#<hex>` matches a post id by prefix.
 * - Strong fields: floor title, thread title, page title, file name (last path part without .md).
 *   Body fields: floor text (rest), thread desc. The page's folders and page_desc never match.
 * - A floor hits when every word is in (its own fields ∪ its thread's title/desc) and at least one
 *   word is in its own fields. Score 2 if any word is in a strong field, else 1.
 * - Order: deleted last, higher score first, then the gate's vote order. A thread ranks by its best floor.
 *
 * Pure functions over the /forum shape (posts + threads), so a paged server answer of the same shape
 * can go through `searchForum` too.
 */
import type { ForumPost, ForumThread } from '@/api/forum';

export interface ForumQuery {
  /** lowercased latin/number words, each must match a whole word */
  words: string[];
  /** CJK runs, each must be a substring */
  cjk: string[];
  /** hex id prefixes (without #) */
  ids: string[];
}

const CJK = /[぀-ヿ㐀-䶿一-鿿豈-﫿]+/g;

export function parseQuery(q: string): ForumQuery {
  const words: string[] = [];
  const cjk: string[] = [];
  const ids: string[] = [];
  for (const m of q.matchAll(/#([0-9a-fA-F]{3,})/g)) ids.push(m[1].toLowerCase());
  const rest = q.replace(/#[0-9a-fA-F]{3,}/g, ' ');
  for (const s of rest.match(CJK) || []) cjk.push(s.toLowerCase());
  for (const w of rest.match(/[A-Za-z0-9]+/g) || []) words.push(w.toLowerCase());
  return { words: [...new Set(words)], cjk: [...new Set(cjk)], ids: [...new Set(ids)] };
}

export const queryEmpty = (q: ForumQuery) => !q.words.length && !q.cjk.length && !q.ids.length;

/** Whole words of a text: every latin/number block, plus its camelCase / letter-digit parts; lowercased. */
export function wordsOf(text: string): Set<string> {
  const out = new Set<string>();
  for (const b of text.match(/[A-Za-z0-9]+/g) || []) {
    out.add(b.toLowerCase());
    const parts = b.match(/[A-Z]+(?![a-z])|[A-Z]?[a-z]+|[0-9]+/g) || [];
    if (parts.length > 1) for (const p of parts) out.add(p.toLowerCase());
  }
  return out;
}

interface Field {
  words: Set<string>;
  text: string;
}

const field = (...parts: string[]): Field => {
  const s = parts.filter(Boolean).join('\n');
  return { words: wordsOf(s), text: s.toLowerCase() };
};

const fileName = (page: string) => (page.split('/').pop() || '').replace(/\.md$/i, '');

/** Per-post / per-thread fields, built once per /forum answer. */
export interface ForumIndex {
  posts: ForumPost[];
  threads: ForumThread[];
  byKey: Map<string, ForumPost>;
  /** key → [strong, body] */
  postFields: Map<string, [Field, Field]>;
  threadFields: Map<string, [Field, Field]>;
  /** key → gate order (index in posts) */
  postOrder: Map<string, number>;
}

export const postKey = (p: ForumPost) => p.page + '#' + p.id;

/** Old gates sent no threads: every answer is its own thread. */
export function threadsOf(posts: ForumPost[], threads?: ForumThread[]): ForumThread[] {
  return (
    threads ??
    posts.map((p) => {
      const k = postKey(p);
      return { tid: 'p' + k, title: p.title, desc: '', floors: [k], top: k, latest: k, ups: p.ups, downs: p.downs, pushed: p.pushed, last: p.last, alive: p.alive };
    })
  );
}

export function buildIndex(posts: ForumPost[], threads?: ForumThread[]): ForumIndex {
  const ts = threadsOf(posts, threads);
  const byKey = new Map<string, ForumPost>();
  const postFields = new Map<string, [Field, Field]>();
  const postOrder = new Map<string, number>();
  posts.forEach((p, i) => {
    const k = postKey(p);
    byKey.set(k, p);
    postOrder.set(k, i);
    postFields.set(k, [field(p.title, p.page_title, fileName(p.page)), field(p.rest)]);
  });
  const threadFields = new Map<string, [Field, Field]>();
  for (const t of ts) threadFields.set(t.tid, [field(t.title), field(t.desc)]);
  return { posts, threads: ts, byKey, postFields, threadFields, postOrder };
}

export interface FloorHit {
  key: string;
  post: ForumPost;
  /** 2 = a word hit a strong field (titles, page title, file name), 1 = body only */
  score: number;
}

export interface ThreadHit {
  thread: ForumThread;
  /** hit floors, best first */
  floors: FloorHit[];
  score: number;
}

export interface ForumSearchResult {
  /** alive threads first, each block by best floor */
  threads: ThreadHit[];
  matched_threads: number;
  matched_floors: number;
}

/** where one query term lands: 0 = nowhere, 1 = body, 2 = strong */
type Where = 0 | 1 | 2;

function termIn(f: [Field, Field], kind: 'w' | 'c', term: string): Where {
  const has = (x: Field) => (kind === 'w' ? x.words.has(term) : x.text.includes(term));
  if (has(f[0])) return 2;
  if (has(f[1])) return 1;
  return 0;
}

const EMPTY: [Field, Field] = [field(), field()];

export function matchFloor(ix: ForumIndex, key: string, thread: ForumThread | undefined, q: ForumQuery): FloorHit | null {
  const p = ix.byKey.get(key);
  const own = ix.postFields.get(key);
  if (!p || !own) return null;
  const tf = (thread && ix.threadFields.get(thread.tid)) || EMPTY;
  let ownAny = false;
  let strong = false;
  const terms: Array<['w' | 'c', string]> = [...q.words.map((w) => ['w', w] as ['w', string]), ...q.cjk.map((c) => ['c', c] as ['c', string])];
  for (const [kind, term] of terms) {
    const a = termIn(own, kind, term);
    const b = termIn(tf, kind, term);
    if (!a && !b) return null;
    if (a) ownAny = true;
    if (a === 2 || b === 2) strong = true;
  }
  for (const id of q.ids) {
    if (!p.id.toLowerCase().startsWith(id)) return null;
    ownAny = true;
    strong = true;
  }
  if (!ownAny) return null;
  return { key, post: p, score: strong ? 2 : 1 };
}

export function searchForum(ix: ForumIndex, q: ForumQuery): ForumSearchResult {
  const order = (k: string) => ix.postOrder.get(k) ?? Number.MAX_SAFE_INTEGER;
  const floorCmp = (a: FloorHit, b: FloorHit) =>
    Number(!a.post.alive) - Number(!b.post.alive) || b.score - a.score || order(a.key) - order(b.key);
  const hits: Array<ThreadHit & { i: number }> = [];
  let floors = 0;
  ix.threads.forEach((t, i) => {
    const fs: FloorHit[] = [];
    for (const k of t.floors) {
      const h = matchFloor(ix, k, t, q);
      if (h) fs.push(h);
    }
    if (!fs.length) return;
    fs.sort(floorCmp);
    floors += fs.length;
    hits.push({ thread: t, floors: fs, score: fs[0].score, i });
  });
  hits.sort((a, b) => Number(!a.thread.alive) - Number(!b.thread.alive) || b.score - a.score || a.i - b.i);
  return { threads: hits.map(({ thread, floors, score }) => ({ thread, floors, score })), matched_threads: hits.length, matched_floors: floors };
}
