import { describe, expect, it } from 'vitest';
import type { ForumPost, ForumThread } from '@/api/forum';
import { buildIndex, parseQuery, searchForum, wordsOf } from './forumSearch';

const post = (id: string, o: Partial<ForumPost> = {}): ForumPost => ({
  id, title: '', rest: '', page: 'misc/p.md', page_title: '', page_desc: '', ups: 0, downs: 0, score: 0, folded: false,
  alive: true, pushed: 0, cited: 0, last: 0, voters: [], tid: '', floor: 1, ...o,
});
const run = (posts: ForumPost[], q: string, threads?: ForumThread[]) => searchForum(buildIndex(posts, threads), parseQuery(q));
const ids = (r: ReturnType<typeof run>) => r.threads.flatMap((h) => h.floors.map((f) => f.post.id));

describe('wordsOf', () => {
  it('splits camelCase, digits, hyphen and underscore', () => {
    expect([...wordsOf('InferRSI RSIModel h3-run self_improve')]).toEqual(
      expect.arrayContaining(['inferrsi', 'infer', 'rsi', 'rsimodel', 'model', 'h3', 'h', '3', 'run', 'self', 'improve']),
    );
  });
});

describe('searchForum', () => {
  it('InferRSI matches rsi, version does not', () => {
    const r = run([post('a', { title: '读 InferRSI 论文' }), post('b', { title: '查 version 号' }), post('c', { rest: 'versions' })], 'rsi');
    expect(ids(r)).toEqual(['a']);
  });

  it('page folders and page_desc do not match, file name and page title do', () => {
    const posts = [
      post('a', { title: 'x', page: 'refs/rsi/notes.md' }),
      post('b', { title: 'y', page_desc: '讲 rsi 的页' }),
      post('c', { title: 'z', page: 'refs/papers/rsi-loop.md' }),
      post('d', { title: 'w', page_title: 'RSI 实验' }),
    ];
    expect(ids(run(posts, 'rsi')).sort()).toEqual(['c', 'd']);
  });

  it('title hits rank above body hits, ties keep vote order', () => {
    const posts = [post('body1', { rest: '跑 rsi 实验' }), post('title1', { title: 'RSI 小结' }), post('body2', { rest: 'rsi' }), post('title2', { title: 'rsi 复盘' })];
    const r = run(posts, 'rsi');
    expect(ids(r)).toEqual(['title1', 'title2', 'body1', 'body2']);
    expect(r.threads.map((h) => h.score)).toEqual([2, 2, 1, 1]);
  });

  it('every word must hit; CJK by substring; #id by prefix', () => {
    const posts = [post('5a710e596f', { title: '模拟盘 账本' }), post('ff00000000', { title: '模拟盘' })];
    expect(ids(run(posts, '模拟盘 账本'))).toEqual(['5a710e596f']);
    expect(ids(run(posts, '#5a71'))).toEqual(['5a710e596f']);
    expect(ids(run(posts, '模拟'))).toEqual(['5a710e596f', 'ff00000000']);
  });

  it('thread title counts with one own word; only hit floors, thread ranked by best floor', () => {
    const a = post('a', { page: 'x/a.md', rest: '跑 h3 出视频', floor: 1 });
    const b = post('b', { page: 'x/b.md', rest: '别的事', floor: 2 });
    const c = post('c', { page: 'x/c.md', title: 'H3 视频', floor: 1 });
    const threads: ForumThread[] = [
      { tid: 't1', title: '视频生成', desc: '', floors: ['x/a.md#a', 'x/b.md#b'], top: 'x/b.md#b', latest: 'x/b.md#b', ups: 9, downs: 0, pushed: 0, last: 0, alive: true },
      { tid: 't2', title: '别的', desc: '', floors: ['x/c.md#c'], top: 'x/c.md#c', latest: 'x/c.md#c', ups: 0, downs: 0, pushed: 0, last: 0, alive: true },
    ];
    const r = run([a, b, c], 'h3 视频', threads);
    // both score 2 (视频 is in t1's title, H3 in c's title): gate order decides
    expect(r.threads.map((h) => h.thread.tid)).toEqual(['t1', 't2']);
    expect(r.threads[0].floors.map((f) => f.post.id)).toEqual(['a']);
    expect(r.threads[0].score).toBe(2);
    // a floor with no own word does not hit even under a matching thread title
    expect(ids(run([a, b, c], '视频', threads))).toEqual(['a', 'c']);
    expect([r.matched_threads, r.matched_floors]).toEqual([2, 2]);
  });

  it('deleted floors sort last', () => {
    const r = run([post('gone', { title: 'rsi', alive: false }), post('body', { rest: 'rsi' })], 'rsi');
    expect(ids(r)).toEqual(['body', 'gone']);
  });
});
