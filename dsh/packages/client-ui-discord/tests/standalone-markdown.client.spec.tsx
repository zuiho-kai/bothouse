// @vitest-environment jsdom
// #2404: the standalone page's own MarkdownText (src/standalone/primitives.tsx) — GFM to React, no raw HTML,
// safe links only, a copy button on code — and the channel page's @ badges still land on its text.
import { cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MarkdownText, safeHref } from '../src/standalone/primitives.tsx'
import type { ChannelMember } from '../src/client/channel-source.ts'
import css from '../src/client/ChannelsPage.module.css'

// The standalone build aliases the host primitives to this file (tsdown.config.ts); do the same here.
vi.mock('@deepseek-ai/dsh-client-ui-primitives', () => import('../src/standalone/primitives.tsx'))
const { HighlightedMarkdown } = await import('../src/client/mention-highlight.tsx')

afterEach(() => { cleanup(); vi.unstubAllGlobals() })

const labels = { code: { copyLabel: '复制', copiedLabel: '已复制' }, footnotes: '脚注' }
const md = (text: string) => render(<MarkdownText text={text} labels={labels} />).container

describe('standalone MarkdownText', () => {
  it('renders paragraphs, headings, bold, italic, strike and inline code', () => {
    const c = md('# 标题\n\n## 二级\n\n**粗** *斜* ~~删~~ `code`\n\n第二段')
    expect(c.querySelector('h1')?.textContent).toBe('标题')
    expect(c.querySelector('h2')?.textContent).toBe('二级')
    expect(c.querySelector('strong')?.textContent).toBe('粗')
    expect(c.querySelector('em')?.textContent).toBe('斜')
    expect(c.querySelector('del')?.textContent).toBe('删')
    expect(c.querySelector('p code')?.textContent).toBe('code')
    expect(c.querySelectorAll('p')).toHaveLength(2)
  })

  it('renders lists, task lists, quotes, rules and tables', () => {
    const c = md('- 一\n- 二\n\n1. 甲\n2. 乙\n\n* [x] 做完\n* [ ] 没做\n\n> 引用\n\n---\n\n| 左 | 右 |\n|:--|--:|\n| a | b |')
    expect([...c.querySelectorAll('ul')[0]!.querySelectorAll('li')].map(li => li.textContent)).toEqual(['一', '二'])
    expect(c.querySelector('ol')?.textContent).toBe('甲乙')
    const boxes = [...c.querySelectorAll<HTMLInputElement>('li.task-list-item input[type=checkbox]')]
    expect(boxes.map(b => b.checked)).toEqual([true, false])
    expect(boxes.every(b => b.disabled)).toBe(true)
    expect(c.querySelector('blockquote')?.textContent).toBe('引用')
    expect(c.querySelector('hr')).not.toBeNull()
    expect([...c.querySelectorAll('th')].map(th => th.textContent)).toEqual(['左', '右'])
    expect([...c.querySelectorAll('td')].map(td => td.textContent)).toEqual(['a', 'b'])
    expect(c.querySelectorAll('th')[1]!.style.textAlign).toBe('right')
  })

  it('code block shows its language and a copy button that copies the code', async () => {
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const c = md('```ts\nconst a = 1\n```')
    expect(c.querySelector('.md-code-block pre code.language-ts')?.textContent).toBe('const a = 1')
    const button = c.querySelector('button')!
    expect(button.textContent).toBe('复制')
    fireEvent.click(button)
    await vi.waitFor(() => expect(button.textContent).toBe('已复制'))
    expect(writeText).toHaveBeenCalledWith('const a = 1')
  })

  it('shows raw HTML as text, never as markup', () => {
    const c = md('<img src=x onerror="alert(1)">\n\n段里 <b>粗</b> 字')
    expect(c.querySelector('img')).toBeNull()
    expect(c.querySelector('b')).toBeNull()
    expect(c.textContent).toContain('<img src=x onerror="alert(1)">')
    expect(c.textContent).toContain('<b>粗</b>')
  })

  it('links open in a new tab; non-http links stay text', () => {
    const c = md('[站](https://example.com/a) [坏](javascript:alert(1)) <https://auto.example> [ref][r]\n\n[r]: https://ref.example')
    const links = [...c.querySelectorAll('a')]
    expect(links.map(a => a.getAttribute('href'))).toEqual(['https://example.com/a', 'https://auto.example/', 'https://ref.example/'])
    expect(links.every(a => a.target === '_blank' && a.rel.includes('noopener'))).toBe(true)
    expect(c.textContent).toContain('坏')
    expect(safeHref('javascript:alert(1)')).toBeUndefined()
    expect(safeHref('/relative')).toBeUndefined()
    expect(safeHref('mailto:a@b.c')).toBe('mailto:a@b.c')
  })
})

describe('HighlightedMarkdown over the standalone MarkdownText', () => {
  const members: ChannelMember[] = [
    { id: 'fish', name: '肥鱼', kind: 'bot', online: true },
    { id: 'gge', name: 'G哥', kind: 'bot', online: true },
  ]

  it('turns @name into a clickable badge, but not inside code', () => {
    const onMention = vi.fn()
    const { container } = render(
      <HighlightedMarkdown text={'**注意** @肥鱼 看下\n\n- 列表里 @G哥\n\n```\n@肥鱼 在代码里\n```'} labels={labels} members={members} className={css.text} onMention={onMention} />,
    )
    const badges = [...container.querySelectorAll<HTMLElement>(`.${css.mentionBadge}`)]
    expect(badges.map(b => b.dataset.mention)).toEqual(['fish', 'gge'])
    expect(container.querySelector('pre [data-mention]')).toBeNull()
    // the stand-in rendered it (its text copy button), not the host MarkdownText
    expect(container.querySelector('.md-code-block button')?.textContent).toBe('复制')
    fireEvent.click(badges[0]!)
    expect(onMention).toHaveBeenCalledWith(members[0])
  })
})
