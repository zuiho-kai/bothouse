import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ForumPage from './ForumPage';
import { getForum, type ForumPost, type ForumResp } from '@/api/forum';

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
