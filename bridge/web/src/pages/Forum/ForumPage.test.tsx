import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ForumPage from './ForumPage';
import { getForum, type ForumData, type ForumParams, type ForumPost, type ForumResp, type ForumThread } from '@/api/forum';

vi.mock('@/api/forum', () => ({ getForum: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'zh' } }) }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const post = (id: string, page: string, o: Partial<ForumPost>): ForumPost => ({
  id, title: '', rest: '', page, page_title: '', page_desc: '', ups: 0, downs: 0, score: 0, folded: false,
  alive: true, pushed: 0, cited: 0, last: 0, voters: [], tid: 't1', floor: 1, ...o,
});

const data: ForumResp = {
  running: true,
  forum: {
    on: true, rounds: 1, ups: 0, downs: 0, cited: 0, last_vote: 0,
    posts: [
      post('aaaaaaaaaa', 'p/top.md', { title: '最高票那楼：讲 version 号', ups: 9, floor: 1 }),
      post('bbbbbbbbbb', 'p/hit.md', { title: 'InferRSI 论文复现', floor: 2 }),
      post('cccccccccc', 'rsi/other.md', { title: '别的事', page_desc: 'rsi 页', tid: 't2' }),
    ],
    threads: [
      { tid: 't1', title: '自我改进', desc: '', floors: ['p/top.md#aaaaaaaaaa', 'p/hit.md#bbbbbbbbbb'], top: 'p/top.md#aaaaaaaaaa', latest: 'p/hit.md#bbbbbbbbbb', ups: 9, downs: 0, pushed: 0, last: 0, alive: true },
      { tid: 't2', title: '杂项', desc: '', floors: ['rsi/other.md#cccccccccc'], top: 'rsi/other.md#cccccccccc', latest: 'rsi/other.md#cccccccccc', ups: 0, downs: 0, pushed: 0, last: 0, alive: true },
    ],
  },
};

let root: ReturnType<typeof createRoot> | null = null;
afterEach(() => { act(() => root?.unmount()); document.body.innerHTML = ''; });

async function mount() {
  vi.mocked(getForum).mockResolvedValue(data as never);
  const el = document.createElement('div');
  document.body.appendChild(el);
  root = createRoot(el);
  await act(async () => { root!.render(<MemoryRouter><ForumPage /></MemoryRouter>); });
  return el;
}

async function type(el: HTMLElement, v: string) {
  const input = el.querySelector('input[type=search]') as HTMLInputElement;
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
  await act(async () => { set.call(input, v); input.dispatchEvent(new Event('input', { bubbles: true })); });
  await act(async () => { await new Promise((r) => setTimeout(r, 300)); }); // debounce 250ms
}

describe('ForumPage search', () => {
  it('labels threads and floors, shows the hit floor not the top one', async () => {
    const el = await mount();
    await type(el, 'rsi');
    expect(el.querySelector('[data-testid=forum-hits]')?.textContent).toBe('命中 1 个帖子（1 楼）');
    const rows = el.querySelectorAll('[data-testid=forum-thread]');
    expect(rows).toHaveLength(1);
    expect(rows[0].textContent).toContain('InferRSI 论文复现');
    expect(rows[0].textContent).not.toContain('最高票那楼');
    expect(rows[0].textContent).toContain('命中 1/2 楼');
  });

  it('opened thread lists only hit floors until 显示全部 is ticked', async () => {
    const el = await mount();
    await type(el, 'rsi');
    await act(async () => { (el.querySelector('[data-testid=forum-thread]') as HTMLButtonElement).click(); });
    expect(el.querySelectorAll('[data-testid=forum-post]')).toHaveLength(1);
    const box = el.querySelector('[data-testid=forum-show-all]') as HTMLInputElement;
    expect(box.parentElement?.textContent).toContain('显示全部 2 楼');
    await act(async () => { box.click(); });
    expect(el.querySelectorAll('[data-testid=forum-post]')).toHaveLength(2);
  });
});

// ---- server mode: the gate searches and pages (/forum?q=&offset=&limit=&t=)

const thread = (tid: string, floors: string[], o: Partial<ForumThread> = {}): ForumThread => ({
  tid, title: tid, desc: '', floors, n: floors.length, top: floors[0], latest: floors[floors.length - 1],
  ups: 0, downs: 0, pushed: 0, last: 0, alive: true, hits: [], ...o,
});
const base = { on: true, rounds: 3, ups: 1, downs: 0, cited: 0, last_vote: 0, total_threads: 2, total_posts: 3 };
const s1 = [post('1111111111', 'a/infer-rsi.md', { title: 'InferRSI 调度', tid: 's1', floor: 1, ups: 5 }), post('2222222222', 'a/infer-rsi.md', { title: '别的楼', tid: 's1', floor: 2 })];
const s2 = [post('3333333333', 'b/rsi-diffusion-refs.md', { title: 'RSI Diffusion 核心参考', tid: 's2', floor: 1 })];
const k = (p: ForumPost) => p.page + '#' + p.id;

function serverAnswer(p: ForumParams = {}): ForumResp {
  let f: ForumData;
  if (p.t === 's1')
    f = { ...base, q: p.q ?? '', matched_threads: 1, matched_floors: p.q ? 1 : 2, has_more: false, posts: s1,
      threads: [thread('s1', s1.map(k), { title: 'infer-rsi', hits: p.q ? [k(s1[0])] : [] })] };
  else if (p.q === 'rsi')
    f = { ...base, q: 'rsi', offset: 0, matched_threads: 2, matched_floors: 2, has_more: false, posts: [s1[0], s2[0]],
      threads: [thread('s1', s1.map(k), { title: 'infer-rsi', hits: [k(s1[0])] }), thread('s2', s2.map(k), { title: 'RSI Diffusion', hits: [k(s2[0])] })] };
  else if ((p.offset ?? 0) === 0)
    f = { ...base, q: '', offset: 0, limit: 1, matched_threads: 2, matched_floors: 3, has_more: true, posts: [s1[0]], threads: [thread('s1', s1.map(k), { title: 'infer-rsi' })] };
  else
    f = { ...base, q: '', offset: 1, limit: 1, matched_threads: 2, matched_floors: 3, has_more: false, posts: s2, threads: [thread('s2', s2.map(k), { title: 'RSI Diffusion' })] };
  return { running: true, forum: f };
}

async function mountServer() {
  vi.mocked(getForum).mockReset();
  vi.mocked(getForum).mockImplementation(async (p?: ForumParams) => serverAnswer(p) as never);
  const el = document.createElement('div');
  document.body.appendChild(el);
  root = createRoot(el);
  await act(async () => { root!.render(<MemoryRouter><ForumPage /></MemoryRouter>); });
  return el;
}
const calls = () => vi.mocked(getForum).mock.calls.map((c) => c[0]);
const titles = (el: HTMLElement) => [...el.querySelectorAll('[data-testid=forum-thread]')].map((r) => r.querySelector('.font-semibold')?.textContent);

describe('ForumPage server mode', () => {
  it('counts from total_*, pages with 加载更多', async () => {
    const el = await mountServer();
    expect(calls()[0]).toEqual({ q: '', offset: 0, limit: 50 });
    expect(el.querySelector('[data-testid=forum-summary]')?.textContent).toContain('2 个帖子');
    expect(titles(el)).toEqual(['infer-rsi']);
    expect(el.querySelector('[data-testid=forum-shown]')?.textContent).toContain('已显示 1 / 2 帖');
    await act(async () => { (el.querySelector('[data-testid=forum-more]') as HTMLButtonElement).click(); });
    expect(calls()[1]).toEqual({ q: '', offset: 1, limit: 50 });
    expect(titles(el)).toEqual(['infer-rsi', 'RSI Diffusion']);
    expect(el.querySelector('[data-testid=forum-more]')).toBeNull();
    expect(el.querySelector('[data-testid=forum-shown]')?.textContent).toContain('已显示 2 / 2 帖');
  });

  it('asks the gate once per settled query and uses matched_*', async () => {
    const el = await mountServer();
    const input = el.querySelector('input[type=search]') as HTMLInputElement;
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
    for (const v of ['r', 'rs']) await act(async () => { set.call(input, v); input.dispatchEvent(new Event('input', { bubbles: true })); });
    await type(el, 'rsi');
    expect(calls().map((c) => c?.q)).toEqual(['', 'rsi']);
    expect(el.querySelector('[data-testid=forum-hits]')?.textContent).toBe('命中 2 个帖子（2 楼）');
    expect(titles(el)).toEqual(['infer-rsi', 'RSI Diffusion']);
    expect(el.querySelector('[data-testid=forum-thread]')?.textContent).toContain('命中 1/2 楼');
  });

  it('opens a thread whole with t= and q=, hit floors first', async () => {
    const el = await mountServer();
    await type(el, 'rsi');
    await act(async () => { (el.querySelector('[data-testid=forum-thread]') as HTMLButtonElement).click(); });
    expect(calls()[calls().length - 1]).toEqual({ t: 's1', q: 'rsi' });
    expect(el.querySelector('[data-testid=forum-thread-head]')?.textContent).toContain('infer-rsi');
    expect(el.querySelectorAll('[data-testid=forum-post]')).toHaveLength(1);
    await act(async () => { (el.querySelector('[data-testid=forum-show-all]') as HTMLInputElement).click(); });
    expect(el.querySelectorAll('[data-testid=forum-post]')).toHaveLength(2);
  });
});

// ---- 集中帖 (11-30): conclusion pinned, live floors + date in the row, 旧说法 folded at the bottom

const b1 = [
  post('c000000001', 'ai/media-gen/engines/wan.md', { title: 'Wan2.2 用 ComfyUI 跑', tid: 'b1', floor: 3, conclusion: true, hist: false }),
  post('b000000001', 'ai/media-gen/engines/wan.md', { title: '首尾帧要 fp8', tid: 'b1', floor: 2, ups: 3, hist: false, conclusion: false }),
  post('o000000001', 'ai/media-gen/engines/wan.md', { title: '旧：H3 跑不动', tid: 'b1', floor: 1, hist: true, conclusion: false }),
];
const bk = b1.map(k);
const boardThread = (o: Partial<ForumThread> = {}) =>
  thread('b1', [bk[1], bk[0], bk[2]], {
    title: 'Wan 图生视频', n: 3, old: 1, board: 'ai/media-gen/engines', board_title: '生成引擎',
    conclusion: 'Wan2.2 用 ComfyUI 跑', conclusion_id: bk[0], date: '2026-11-29', ...o,
  });

function boardAnswer(p: ForumParams = {}): ForumResp {
  const head = { ...base, total_threads: 1, total_posts: 3, has_more: false };
  if (p.t === 'b1')
    return { running: true, forum: { ...head, q: p.q ?? '', posts: b1, threads: [boardThread({ hits: p.q ? [bk[2], bk[1]] : [] })] } };
  if (p.q)
    return { running: true, forum: { ...head, q: p.q, matched_threads: 1, matched_floors: 2, posts: [b1[2], b1[1]], threads: [boardThread({ hits: [bk[2], bk[1]] })] } };
  return { running: true, forum: { ...head, q: '', posts: [b1[0]], threads: [boardThread()] } };
}

async function mountBoard() {
  vi.mocked(getForum).mockReset();
  vi.mocked(getForum).mockImplementation(async (p?: ForumParams) => boardAnswer(p) as never);
  const el = document.createElement('div');
  document.body.appendChild(el);
  root = createRoot(el);
  await act(async () => { root!.render(<MemoryRouter><ForumPage /></MemoryRouter>); });
  return el;
}

describe('ForumPage 集中帖', () => {
  it('row: title, board tag, conclusion line, live floors and date', async () => {
    const el = await mountBoard();
    const row = el.querySelector('[data-testid=forum-thread]')!;
    expect(row.querySelector('.font-semibold')?.textContent).toBe('Wan 图生视频');
    expect(row.querySelector('[data-testid=forum-board]')?.textContent).toBe('生成引擎');
    expect(row.querySelector('[data-testid=forum-conclusion]')?.textContent).toBe('Wan2.2 用 ComfyUI 跑');
    expect(row.querySelector('[data-testid=forum-thread-meta]')?.textContent).toBe('2 楼 · 最近 2026-11-29');
  });

  it('row: gate-built "[版块] 对象" title shows no extra board tag', async () => {
    vi.mocked(getForum).mockReset();
    const t = boardThread({ title: '[生成引擎] Wan 图生视频', name: 'Wan 图生视频' });
    vi.mocked(getForum).mockImplementation(async () => ({ running: true, forum: { ...base, total_threads: 1, total_posts: 3, has_more: false, q: '', posts: [b1[0]], threads: [t] } }) as never);
    const el = document.createElement('div');
    document.body.appendChild(el);
    root = createRoot(el);
    await act(async () => { root!.render(<MemoryRouter><ForumPage /></MemoryRouter>); });
    const row = el.querySelector('[data-testid=forum-thread]')!;
    expect(row.querySelector('.font-semibold')?.textContent).toBe('[生成引擎] Wan 图生视频');
    expect(row.querySelector('[data-testid=forum-board]')).toBeNull();
  });

  it('thread: conclusion pinned, body next, 旧说法 folded at the bottom', async () => {
    const el = await mountBoard();
    await act(async () => { (el.querySelector('[data-testid=forum-thread]') as HTMLButtonElement).click(); });
    const posts = [...el.querySelectorAll('[data-testid=forum-post]')];
    expect(posts.map((p) => p.querySelector('[data-testid=forum-post-title]')?.textContent)).toEqual(['Wan2.2 用 ComfyUI 跑', '首尾帧要 fp8', '旧：H3 跑不动']);
    expect(posts[0].getAttribute('data-conclusion')).toBe('true');
    expect(posts[0].textContent).toContain('结论');
    const old = el.querySelector('[data-testid=forum-old]') as HTMLDetailsElement;
    expect(old.open).toBe(false);
    expect(old.querySelector('summary')?.textContent).toBe('旧说法 1 条');
    expect(old.querySelectorAll('[data-testid=forum-post]')).toHaveLength(1);
    expect(old.textContent).toContain('【旧】');
  });

  it('search hits: old claims tagged 【旧】 and last', async () => {
    const el = await mountBoard();
    await type(el, 'wan');
    const hits = el.querySelector('[data-testid=forum-row-hits]')?.textContent ?? '';
    expect(hits).toContain('首尾帧要 fp8');
    expect(hits.indexOf('【旧】')).toBeGreaterThan(hits.indexOf('首尾帧要 fp8'));
    expect(el.querySelector('[data-testid=forum-thread-meta]')?.textContent).toContain('命中 2/3 楼');
  });
});

describe('ForumPage old gate fields', () => {
  it('a thread without the new fields keeps the old row', async () => {
    const el = await mountServer();
    const row = el.querySelector('[data-testid=forum-thread]')!;
    expect(row.querySelector('[data-testid=forum-conclusion]')).toBeNull();
    expect(row.textContent).toContain('最高分');
  });
});
