import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { MessagesSquare, RotateCw } from 'lucide-react';
import { Button, LoadingState, PageHeader } from '@/components/ui';
import { OpenChannels } from '@/components/OpenChannels';
import { cn } from '@/lib/utils';
import { getForum, type ForumData, type ForumPost, type ForumResp, type ForumThread, type ForumVoter } from '@/api/forum';
import { forumTexts, type ForumTexts } from './texts';
import { buildIndex, parseQuery, postKey, queryEmpty, searchForum, type ThreadHit } from './forumSearch';
import { copyText } from '@/lib/clipboard';

/**
 * 记忆论坛 (#1143): the memories each role gets per turn, as forum posts — a one-line title, up/down
 * votes and score, how often it was pushed and cited, the page it came from and the [#id] that
 * `bothouse ctx` takes. Ranking is the gate's (forum_scores.py, Reddit best); this page only shows
 * it. Ported from the static page the user approved on 11-06 (vps-arm /opt/overflow-site/forum.py),
 * minus the full push/vote log the user did not ask for.
 *
 * 楼层帖 (#1177, user 11-07: one thread per question, every answer under it carries its own weight):
 * the list shows threads; opening one (?t=<tid>) shows its answers ranked by votes, each with its floor
 * number (by time), date and source page. Threads come from the gate (forum_page.threads).
 *
 * 集中帖 (user 11-30: one thread per feature/project/module, 1 楼置顶当前结论): a row is title + the
 * conclusion in one line + floors + newest date, with its board as a small tag; inside, the conclusion
 * floor is pinned, the body floors follow in the gate's order and the 历史 section's floors fold into
 * 「旧说法 N 条」 at the bottom. Old gates send none of these fields; their threads look as before.
 */

/** unix seconds → "11-06 13:33" in the viewer's time zone (like the static page's 北京时间). */
export function when(sec: number): string {
  if (!sec) return '';
  const d = new Date(sec * 1000);
  const two = (n: number) => String(n).padStart(2, '0');
  return `${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`;
}

function voterLabel(T: ForumTexts, v: ForumVoter) {
  return v.who === 'outcome' ? T.outcome : T.self(v.who.replace(/^self:/, ''));
}

/** old claims (hist) after the rest, otherwise in the given order */
const histLast = (ps: ForumPost[]) => [...ps].sort((a, b) => Number(!!a.hist) - Number(!!b.hist));
const hitLabel = (T: ForumTexts, p: ForumPost) => `${p.hist ? T.oldTag : ''}${T.floorNo(p.floor)}：${p.title}`;

function Tag({ children, strong }: { children: string; strong?: boolean }) {
  return (
    <span
      className={cn(
        'rounded px-1.5 text-[11px] ring-1',
        strong ? 'bg-accent-text/10 font-semibold text-accent-text ring-accent-text/40' : 'bg-surface-sunken text-ink-soft ring-hairline',
      )}
    >
      {children}
    </span>
  );
}

function Post({ p, rank, T, tags, pinned }: { p: ForumPost; rank: number | null; T: ForumTexts; tags?: string[]; pinned?: boolean }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    void copyText(p.id).then((ok) => {
      if (!ok) return;
      setCopied(true);
      setTimeout(() => setCopied(false), 800);
    });
  };
  return (
    <div
      className={cn(
        'flex gap-3 rounded-card bg-surface-raised px-3 py-2.5 ring-1',
        pinned ? 'ring-2 ring-accent-text/60' : 'ring-hairline',
        (p.folded || p.hist) && 'opacity-55',
      )}
      data-testid="forum-post"
      data-conclusion={p.conclusion || undefined}
      data-hist={p.hist || undefined}
    >
      <div className="flex min-w-[52px] flex-col items-center text-[13px] tabular-nums">
        <b className="text-green-700 dark:text-green-400">▲ {p.ups}</b>
        <b className="text-red-700 dark:text-red-400">▼ {p.downs}</b>
        <span className="text-xs text-ink-mute">{T.score} {p.score.toFixed(2)}</span>
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-2">
          {rank !== null && <span className="text-xs text-ink-mute">{rank}</span>}
          {pinned && <Tag strong>{T.conclusion}</Tag>}
          {tags?.map((t) => <Tag key={t}>{t}</Tag>)}
          <span className="text-base font-semibold text-ink" data-testid="forum-post-title">{p.title || T.noText}</span>
          <button
            type="button"
            onClick={copy}
            title={T.copy}
            className={cn(
              'rounded border px-1.5 font-mono text-[13px] font-semibold',
              copied
                ? 'border-green-300 bg-green-100 text-green-800'
                : 'border-orange-300 bg-orange-50 text-orange-700 dark:border-orange-700 dark:bg-orange-950 dark:text-orange-300',
            )}
          >
            {copied ? T.copied : `[#${p.id}]`}
          </button>
          {p.folded && <span className="rounded border border-red-600 px-1 text-[11px] text-red-600">{T.folded}</span>}
        </div>
        {p.rest && <div className="mt-0.5 text-sm text-ink-soft">{p.rest}</div>}
        <div className="mt-1 text-xs text-ink-soft">
          {p.page_title}
          {p.page_desc && <> — {p.page_desc.slice(0, 60)}</>}
          <span className="ml-2 text-ink-mute">{p.page}</span>
        </div>
        <div className="mt-0.5 text-xs text-ink-mute">
          {T.stats(p.pushed, p.cited, when(p.last))}
          {p.voters.length > 0 && ' · ' + p.voters.map((v) => `${voterLabel(T, v)} ×${v.n}`).join('；')}
        </div>
      </div>
    </div>
  );
}

const LIMIT = 50;
const DEBOUNCE_MS = 250;

/** A new gate answers /forum?q=&offset=&limit= itself (page(), 4541 threads); an old one ignores the
 * params, sends the whole forum without total_threads, and the page searches it here (forumSearch). */
const isServer = (f?: ForumData) => typeof f?.total_threads === 'number';

/** one list row: the thread, its hit floors (most relevant first) and floor counts */
interface Row {
  thread: ForumThread;
  hits: ForumPost[];
  nHits: number;
  nAll: number;
}

const keyMap = (posts: ForumPost[]) => new Map(posts.map((p) => [postKey(p), p] as const));

export default function ForumPage() {
  const { i18n } = useTranslation();
  const T = forumTexts(i18n.language || 'en');
  const [data, setData] = useState<ForumResp | null>(null);
  const [more, setMore] = useState<ForumData[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState('');
  const [q, setQ] = useState('');
  const [dq, setDq] = useState('');
  // old gate seen: search locally from then on, no request per keystroke
  const [client, setClient] = useState(false);
  const seq = useRef(0);

  useEffect(() => {
    const id = setTimeout(() => setDq(q.trim()), DEBOUNCE_MS);
    return () => clearTimeout(id);
  }, [q]);
  const serverQ = client ? '' : dq;

  const load = useCallback(async (query: string) => {
    const n = ++seq.current;
    setLoading(true);
    try {
      const r = await getForum({ q: query, offset: 0, limit: LIMIT });
      if (n !== seq.current) return;
      if (r.forum?.site) {
        // new forum switched on (#2224): whole-page jump; replace so Back skips this tab instead of bouncing here again
        window.location.replace(r.forum.site);
        return;
      }
      setData(r);
      setMore([]);
      setError('');
      if (r.running && r.forum && !isServer(r.forum)) setClient(true);
    } catch (e: any) {
      if (n === seq.current) setError(e?.message || String(e));
    } finally {
      if (n === seq.current) setLoading(false);
    }
  }, []);

  useEffect(() => { load(serverQ); }, [load, serverQ]);

  const forum = data?.forum;
  const server = isServer(forum);
  const [params, setParams] = useSearchParams();
  const open = params.get('t') || '';
  const [showAll, setShowAll] = useState(false);
  const go = (tid: string) => {
    setShowAll(false);
    setParams(tid ? { t: tid } : {});
  };

  // ---- server mode: pages of threads, each with its own posts
  const pages = useMemo(() => (server && forum ? [forum, ...more] : []), [server, forum, more]);
  const srvPosts = useMemo(() => keyMap(pages.flatMap((f) => f.posts)), [pages]);
  const srvThreads = useMemo(() => pages.flatMap((f) => f.threads ?? []), [pages]);
  const hasMore = pages.length > 0 && !!pages[pages.length - 1].has_more;

  const loadMore = async () => {
    const n = seq.current;
    setLoadingMore(true);
    try {
      const r = await getForum({ q: serverQ, offset: srvThreads.length, limit: LIMIT });
      if (n !== seq.current || !r.forum) return;
      setMore((m) => [...m, r.forum!]);
    } catch (e: any) {
      if (n === seq.current) setError(e?.message || String(e));
    } finally {
      setLoadingMore(false);
    }
  };

  // ---- client mode (old gate): the whole forum, searched here
  const query = useMemo(() => parseQuery(dq), [dq]);
  const searching = server ? !!dq : !queryEmpty(query);
  const ix = useMemo(() => buildIndex(server ? [] : forum?.posts ?? [], server ? [] : forum?.threads), [forum, server]);
  const result = useMemo(() => (!server && searching ? searchForum(ix, query) : null), [server, ix, query, searching]);

  const rows: Row[] = useMemo(() => {
    if (server)
      return srvThreads.map((t) => {
        const keys = dq ? t.hits ?? [] : [];
        return {
          thread: t,
          hits: keys.map((k) => srvPosts.get(k)).filter((p): p is ForumPost => !!p),
          nHits: keys.length,
          nAll: t.n ?? t.floors.length,
        };
      });
    const all: ThreadHit[] = result ? result.threads : ix.threads.map((t) => ({ thread: t, floors: [], score: 0 }));
    return all.map((h) => ({ thread: h.thread, hits: h.floors.map((f) => f.post), nHits: h.floors.length, nAll: h.thread.floors.length }));
  }, [server, srvThreads, srvPosts, dq, result, ix]);
  const live = rows.filter((r) => r.thread.alive);
  const gone = rows.filter((r) => !r.thread.alive);
  const byKey = server ? srvPosts : ix.byKey;

  // ---- open thread: server mode fetches it whole (?t=<tid>&q=), with its hit floors
  const [detail, setDetail] = useState<{ tid: string; q: string; forum?: ForumData; error?: string } | null>(null);
  const dseq = useRef(0);
  useEffect(() => {
    if (!server || !open) return;
    const n = ++dseq.current;
    getForum({ t: open, q: dq })
      .then((r) => {
        if (n === dseq.current) setDetail({ tid: open, q: dq, forum: r.forum, error: r.error });
      })
      .catch((e: any) => {
        if (n === dseq.current) setDetail({ tid: open, q: dq, error: e?.message || String(e) });
      });
  }, [server, open, dq]);
  const detailReady = !!detail && detail.tid === open && detail.q === dq;

  let cur: ForumThread | undefined;
  let curPosts: Map<string, ForumPost> = byKey;
  let curHits: string[] | undefined;
  if (server) {
    if (detailReady) {
      cur = detail!.forum?.threads?.find((t) => t.tid === open);
      curPosts = keyMap(detail!.forum?.posts ?? []);
      curHits = dq ? cur?.hits : undefined;
    }
  } else {
    cur = open ? ix.threads.find((t) => t.tid === open) : undefined;
    curHits = cur && result ? result.threads.find((h) => h.thread.tid === cur!.tid)?.floors.map((f) => f.key) : undefined;
  }
  const onlyHits = !!curHits?.length && !showAll;
  const curFloors = cur ? (onlyHits ? curHits! : cur.floors) : [];
  // 集中帖: conclusion pinned, body floors in the gate's order (its posts array), old claims folded last
  const board = cur?.conclusion !== undefined;
  const order = new Map([...curPosts.keys()].map((k, i) => [k, i] as const));
  const shownPosts = curFloors
    .map((k) => curPosts.get(k))
    .filter((p): p is ForumPost => !!p)
    .map((p, i) => ({ p, k: postKey(p), i }));
  if (board) {
    const group = (p: ForumPost) => (p.conclusion ? 0 : p.hist ? 2 : 1);
    shownPosts.sort((a, b) => group(a.p) - group(b.p) || (order.get(a.k) ?? a.i) - (order.get(b.k) ?? b.i));
  } else if (onlyHits) shownPosts.sort((a, b) => Number(!!a.p.hist) - Number(!!b.p.hist));
  const oldPosts = board ? shownPosts.filter((x) => x.p.hist) : [];
  const mainPosts = board ? shownPosts.filter((x) => !x.p.hist) : shownPosts;
  const liveFloors = cur ? (cur.n ?? cur.floors.length) - (cur.old ?? 0) : 0;

  /** 集中帖 row (new gate): title, conclusion line, live floors, newest date; board as a tag */
  const boardRow = (r: Row, rank: number | null) => {
    const t = r.thread;
    const hits = histLast(r.hits);
    const live = (t.n ?? t.floors.length) - (t.old ?? 0);
    return (
      <button
        key={t.tid}
        type="button"
        onClick={() => go(t.tid)}
        data-testid="forum-thread"
        data-hit={hits.map((p) => p.id).join(' ') || undefined}
        className="block w-full rounded-card bg-surface-raised px-3 py-2.5 text-left ring-1 ring-hairline hover:ring-accent-text"
      >
        <div className="flex items-baseline gap-2">
          {rank !== null && <span className="text-xs text-ink-mute">{rank}</span>}
          {t.board_title && (
            <span title={t.board} data-testid="forum-board">
              <Tag>{t.board_title}</Tag>
            </span>
          )}
          <span className="min-w-0 truncate text-base font-semibold text-ink">{t.title || T.noText}</span>
          <span className="ml-auto shrink-0 text-xs tabular-nums text-ink-mute" data-testid="forum-thread-meta">
            {r.nHits ? T.hitFloors(r.nHits, r.nAll) : T.floors(live)}
            {t.date && ` · ${T.recent(t.date)}`}
          </span>
        </div>
        {t.conclusion && (
          <div className="mt-0.5 truncate text-sm text-ink-soft" data-testid="forum-conclusion">
            {t.conclusion}
          </div>
        )}
        {hits.length > 0 && (
          <div className="mt-0.5 truncate text-xs text-ink-mute" data-testid="forum-row-hits">
            <span>{T.hit} · </span>
            {hits.slice(0, 3).map((p) => hitLabel(T, p)).join(' · ')}
            {r.nHits > 3 && ` · ${T.moreHits(r.nHits - 3)}`}
          </div>
        )}
      </button>
    );
  };

  const row = (r: Row, rank: number | null) => {
    const t = r.thread;
    if (t.conclusion !== undefined) return boardRow(r, rank);
    // searching: show the best hit floor, not the thread's top-voted one
    const top = r.hits[0] ?? byKey.get(t.top);
    return (
      <button
        key={t.tid}
        type="button"
        onClick={() => go(t.tid)}
        data-testid="forum-thread"
        data-hit={r.hits.map((p) => p.id).join(' ') || undefined}
        className={cn('flex w-full gap-3 rounded-card bg-surface-raised px-3 py-2.5 text-left ring-1 ring-hairline hover:ring-accent-text', top?.folded && 'opacity-55')}
      >
        <div className="flex min-w-[52px] flex-col items-center text-[13px] tabular-nums">
          <b className="text-ink">{r.nHits ? T.hitFloors(r.nHits, r.nAll) : T.floors(r.nAll)}</b>
          <span className="text-xs text-green-700 dark:text-green-400">▲ {t.ups}</span>
          <span className="text-xs text-red-700 dark:text-red-400">▼ {t.downs}</span>
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-2">
            {rank !== null && <span className="text-xs text-ink-mute">{rank}</span>}
            <span className="text-base font-semibold text-ink">{t.title || T.noText}</span>
            {t.latest !== t.top && <span className="rounded border border-amber-500 px-1 text-[11px] text-amber-600">{T.disagree}</span>}
          </div>
          {t.desc && <div className="mt-0.5 text-sm text-ink-soft">{t.desc}</div>}
          {top && (
            <div className="mt-1 truncate text-sm text-ink-soft">
              <span className="text-ink-mute">{r.hits.length ? T.hit : T.best} · {T.floorNo(top.floor)}：</span>
              {top.title}
            </div>
          )}
          {r.hits.length > 0 && top?.rest && <div className="mt-0.5 line-clamp-2 text-xs text-ink-soft">{top.rest}</div>}
          {r.hits.length > 1 && (
            <div className="mt-0.5 truncate text-xs text-ink-mute">
              {r.hits.slice(1, 3).map((p) => hitLabel(T, p)).join(' · ')}
              {r.nHits > 3 && ` · ${T.moreHits(r.nHits - 3)}`}
            </div>
          )}
          <div className="mt-0.5 text-xs text-ink-mute">{T.threadStats(t.pushed, when(t.last))}</div>
        </div>
      </button>
    );
  };

  const hitsLabel = server
    ? searching && forum
      ? T.hits(forum.matched_threads ?? 0, forum.matched_floors ?? 0)
      : ''
    : result
      ? T.hits(result.matched_threads, result.matched_floors)
      : '';
  const summary = !forum
    ? ''
    : server
      ? T.threadsSummary(forum.total_threads ?? 0, forum.total_posts ?? 0, forum.rounds, forum.ups, forum.downs, when(forum.last_vote))
      : T.threadsSummary(ix.threads.filter((t) => t.alive).length, forum.posts.filter((p) => p.alive).length, forum.rounds, forum.ups, forum.downs, when(forum.last_vote));
  const empty = !forum ? true : server ? (forum.total_posts ?? 0) === 0 : !forum.posts.length;
  const listTotal = server && forum ? (searching ? forum.matched_threads ?? 0 : forum.total_threads ?? 0) : rows.length;

  let body;
  if (loading && !data) body = <LoadingState label={T.loading} />;
  else if (error && !data) body = <p className="text-sm text-red-600">{T.loadFailed}：{error}</p>;
  else if (!data?.running) body = (
    <div className="space-y-2">
      <p className="text-sm text-ink-soft">{T.notRunning}</p>
      <Link to={params.get('embed') === 'desktop' ? '/gate?embed=desktop' : '/gate'} data-testid="forum-open-gate" className="inline-flex text-sm font-medium text-accent-text hover:underline">{T.openGate} →</Link>
    </div>
  );
  else if (data.error || !forum) body = <p className="text-sm text-red-600">{T.loadFailed}：{data.error}</p>;
  else if (empty) body = <div><p className="text-sm text-ink-soft">{T.noData}</p><OpenChannels /></div>;
  else if (open)
    body = (
      <>
        <button type="button" onClick={() => go('')} className="text-sm text-accent-text hover:underline">
          {T.back}
        </button>
        {server && !detailReady ? (
          <LoadingState label={T.loading} />
        ) : server && detail?.error ? (
          <p className="text-sm text-red-600">{T.loadFailed}：{detail.error}</p>
        ) : !cur ? (
          <p className="text-sm text-ink-soft">{T.threadMissing}</p>
        ) : (
          <>
            <div data-testid="forum-thread-head">
              <h2 className="text-lg font-semibold text-ink">{cur.title}</h2>
              {cur.desc && <p className="mt-1 text-sm text-ink-soft">{cur.desc}</p>}
              <p className="mt-1 text-xs text-ink-mute">
                {board && cur.board_title && (
                  <span title={cur.board} className="mr-1.5">
                    <Tag>{cur.board_title}</Tag>
                  </span>
                )}
                {board ? T.floors(liveFloors) : T.floors(cur.floors.length)}
                {board && !!cur.old && ` · ${T.oldN(cur.old)}`}
                {board && cur.date && ` · ${T.recent(cur.date)}`} · ▲ {cur.ups} ▼ {cur.downs}
              </p>
              {!!curHits?.length && (
                <label className="mt-1 flex items-center gap-1.5 text-xs text-ink-soft">
                  <input type="checkbox" checked={showAll} onChange={(e) => setShowAll(e.target.checked)} data-testid="forum-show-all" />
                  {onlyHits ? T.onlyHits(curHits.length, dq) + ' · ' : ''}
                  {T.showAll(cur.floors.length)}
                </label>
              )}
            </div>
            <div className="space-y-2">
              {mainPosts.map(({ p, k }) => {
                const tags = [T.floorNo(p.floor)];
                if (p.hist) tags.unshift(T.oldTag);
                if (!board && k === cur!.latest && cur!.floors.length > 1) tags.push(T.latest);
                return <Post key={k} p={p} rank={null} T={T} tags={tags} pinned={board && !!p.conclusion} />;
              })}
            </div>
            {oldPosts.length > 0 && (
              <details open={onlyHits} data-testid="forum-old">
                <summary className="cursor-pointer text-sm text-ink-soft">{T.oldN(oldPosts.length)}</summary>
                <div className="mt-2 space-y-2">
                  {oldPosts.map(({ p, k }) => (
                    <Post key={k} p={p} rank={null} T={T} tags={[T.oldTag, T.floorNo(p.floor)]} />
                  ))}
                </div>
              </details>
            )}
          </>
        )}
      </>
    );
  else
    body = (
      <>
        <div className="text-[13px] leading-relaxed text-ink-soft" data-testid="forum-summary">
          {summary}
          <br />
          {T.howRanked}
        </div>
        <input
          type="search"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder={T.search}
          autoFocus
          className="w-full rounded-card border border-hairline-strong bg-surface-raised px-3 py-2.5 text-base text-ink outline-none focus:ring-2 focus:ring-accent-text"
        />
        {hitsLabel && <div className="-mt-2 px-0.5 text-xs text-ink-mute" data-testid="forum-hits">{hitsLabel}</div>}
        {error && <p className="text-sm text-red-600">{T.loadFailed}：{error}</p>}
        <h2 className="text-base font-semibold text-ink">{T.posts}</h2>
        <div className="space-y-2">{live.map((r, i) => row(r, i + 1))}</div>
        {gone.length > 0 && (
          <details open={searching}>
            <summary className="cursor-pointer text-sm text-ink-soft">{T.gone(gone.length)}</summary>
            <div className="mt-2 space-y-2">{gone.map((r) => row(r, null))}</div>
          </details>
        )}
        {server && (
          <div className="flex items-center gap-3 text-xs text-ink-mute" data-testid="forum-shown">
            {T.shown(rows.length, listTotal)}
            {hasMore && (
              <Button variant="secondary" size="sm" onClick={loadMore} disabled={loadingMore} data-testid="forum-more">
                {loadingMore ? T.loading : T.loadMore}
              </Button>
            )}
          </div>
        )}
      </>
    );

  return (
    <div className="mx-auto max-w-4xl space-y-4">
      <PageHeader
        title={T.title}
        description={T.subtitle}
        icon={MessagesSquare}
        actions={
          <Button variant="secondary" size="sm" onClick={() => load(serverQ)} disabled={loading}>
            <RotateCw size={14} className={cn(loading && 'animate-spin')} /> {T.refresh}
          </Button>
        }
      />
      {body}
    </div>
  );
}
