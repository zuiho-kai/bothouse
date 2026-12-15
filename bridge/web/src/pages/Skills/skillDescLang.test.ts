import { describe, expect, it } from 'vitest';
import { descForLang } from './skillDescLang';

describe('descForLang', () => {
  const both = '看视频：收到视频链接时跑 watchvid 再回答。Watch a video link before talking about it.';
  it('shows the Chinese half in Chinese', () => {
    expect(descForLang(both, 'zh')).toBe('看视频：收到视频链接时跑 watchvid 再回答。');
  });
  it('shows the English half in English', () => {
    expect(descForLang(both, 'en')).toBe('Watch a video link before talking about it.');
  });
  it('keeps a one-language description as it is', () => {
    expect(descForLang('搜网页、读网页正文，免费不要 key', 'en')).toBe('搜网页、读网页正文，免费不要 key');
    expect(descForLang('Free web search and page text.', 'zh')).toBe('Free web search and page text.');
  });
  it('does not split off a short trailing term', () => {
    const d = '连昇腾 A3：关键词：A3 开机、昇腾、HiDevLab';
    expect(descForLang(d, 'en')).toBe(d);
  });
});
