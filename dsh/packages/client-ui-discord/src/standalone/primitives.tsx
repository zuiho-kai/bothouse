/**
 * #2404: this package's own stand-in for what the channels page takes from
 * @deepseek-ai/dsh-client-ui-primitives (MarkdownText, mention-highlight.tsx), for the page bothouse
 * opens without DSH (src/standalone/main.tsx). tsdown.config.ts aliases that package to this file for
 * the standalone build only; the DSH plugin build keeps the host's MarkdownText (shiki, KaTeX).
 *
 * MarkdownText renders GFM from mdast (the same mdast-util-from-markdown + mdast-util-gfm the package
 * already parses with, softBreaks.ts) straight into React elements, synchronously, so
 * HighlightedMarkdown's layout effect finds the text nodes on the first paint and turns `@name` into
 * mention badges. No dangerouslySetInnerHTML: raw HTML shows as text (as the host renderer does), and
 * only absolute http(s)/mailto links become anchors.
 */
import { createElement, memo, useEffect, useRef, useState, type ReactNode } from 'react'
import { fromMarkdown } from 'mdast-util-from-markdown'
import { gfmFromMarkdown } from 'mdast-util-gfm'
import { gfm } from 'micromark-extension-gfm'
import { copyText } from '../client/clipboard.ts'
import css from './primitives.module.css'

/** Same shape as the host's MarkdownLabels (primitives lib/types/markdown/render.d.ts). */
export interface MarkdownLabels {
  code: { copyLabel: string; copiedLabel: string; toolbarLabels?: unknown }
  footnotes: string
}

// 沿用宿主：dsh-client-ui-primitives lib/index.js COPIED_FEEDBACK_MS = 1e3（「已复制」停留时长）
const COPIED_FEEDBACK_MS = 1000

interface MdNode {
  type: string
  value?: string
  depth?: number
  url?: string
  alt?: string | null
  lang?: string | null
  ordered?: boolean | null
  start?: number | null
  spread?: boolean | null
  checked?: boolean | null
  align?: ReadonlyArray<'left' | 'right' | 'center' | null> | null
  identifier?: string
  label?: string | null
  children?: MdNode[]
}

/** An anchor target this page will open: absolute http(s) or mailto. Anything else stays text. */
export function safeHref(url: string | undefined): string | undefined {
  if (url === undefined) return undefined
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'mailto:' ? parsed.href : undefined
  } catch { return undefined }
}

function CodeBlock({ code, lang, labels }: { code: string; lang: string | undefined; labels: MarkdownLabels['code'] }) {
  const [copied, setCopied] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])
  const copy = () => {
    void copyText(code).then(ok => {
      if (!ok) return
      setCopied(true)
      clearTimeout(timer.current)
      timer.current = setTimeout(() => setCopied(false), COPIED_FEEDBACK_MS)
    })
  }
  return (
    <div className={`${css.codeBlock} md-code-block`}>
      <div className={css.codeBar}>
        <span className={css.codeLang}>{lang ?? ''}</span>
        <button type="button" className={css.copy} onClick={copy}>{copied ? labels.copiedLabel : labels.copyLabel}</button>
      </div>
      <pre><code className={lang === undefined ? undefined : `language-${lang}`}>{code}</code></pre>
    </div>
  )
}

interface Ctx {
  labels: MarkdownLabels
  definitions: Map<string, MdNode>
  /** Inside a tight list item or table cell: paragraphs carry no <p> margins. */
  tight: boolean
}

function kids(node: MdNode, ctx: Ctx): ReactNode[] {
  return (node.children ?? []).map((child, i) => render(child, i, ctx))
}

function anchor(href: string | undefined, content: ReactNode[], key: number): ReactNode {
  return href === undefined
    ? <span key={key}>{content}</span>
    : <a key={key} href={href} target="_blank" rel="noopener noreferrer">{content}</a>
}

function render(node: MdNode, key: number, ctx: Ctx): ReactNode {
  switch (node.type) {
    case 'text': return node.value ?? ''
    // Raw HTML is never markup here: the source shows as written.
    case 'html': return node.value ?? ''
    case 'paragraph': return ctx.tight ? <span key={key}>{kids(node, ctx)}</span> : <p key={key}>{kids(node, ctx)}</p>
    case 'heading': return createElement(`h${node.depth ?? ''}`, { key }, ...kids(node, ctx))
    case 'blockquote': return <blockquote key={key}>{kids(node, { ...ctx, tight: false })}</blockquote>
    case 'thematicBreak': return <hr key={key} />
    case 'break': return <br key={key} />
    case 'strong': return <strong key={key}>{kids(node, ctx)}</strong>
    case 'emphasis': return <em key={key}>{kids(node, ctx)}</em>
    case 'delete': return <del key={key}>{kids(node, ctx)}</del>
    case 'inlineCode': return <code key={key}>{(node.value ?? '').replace(/\r?\n|\r/g, ' ')}</code>
    case 'code': {
      const lang = node.lang ? /^[\w-]+/.exec(node.lang)?.[0] : undefined
      return <CodeBlock key={key} code={node.value ?? ''} lang={lang} labels={ctx.labels.code} />
    }
    case 'list': {
      const tight = node.spread !== true && (node.children ?? []).every(item => item.spread !== true)
      const items = (node.children ?? []).map((item, i) => render(item, i, { ...ctx, tight }))
      return node.ordered === true
        ? <ol key={key} start={node.start ?? undefined}>{items}</ol>
        : <ul key={key}>{items}</ul>
    }
    case 'listItem': {
      const task = typeof node.checked === 'boolean'
      return (
        <li key={key} className={task ? 'task-list-item' : undefined}>
          {task && <><input type="checkbox" checked={node.checked === true} disabled readOnly />{' '}</>}
          {kids(node, ctx)}
        </li>
      )
    }
    case 'table': {
      const [head, ...body] = node.children ?? []
      const align = node.align ?? []
      const cellCtx = { ...ctx, tight: true }
      const row = (r: MdNode, tag: 'th' | 'td', rowKey: string) => (
        <tr key={rowKey}>{(r.children ?? []).map((cell, j) =>
          createElement(tag, { key: j, style: align[j] ? { textAlign: align[j] } : undefined }, ...kids(cell, cellCtx)))}</tr>
      )
      return (
        <div key={key} className={css.tableScroll}>
          <table>
            {head !== undefined && <thead>{row(head, 'th', 'head')}</thead>}
            {body.length > 0 && <tbody>{body.map((r, i) => row(r, 'td', `row-${i}`))}</tbody>}
          </table>
        </div>
      )
    }
    case 'link': return anchor(safeHref(node.url), kids(node, ctx), key)
    case 'linkReference': return anchor(safeHref(ctx.definitions.get((node.identifier ?? '').toUpperCase())?.url), kids(node, ctx), key)
    case 'image': case 'imageReference': {
      const url = node.type === 'image' ? node.url : ctx.definitions.get((node.identifier ?? '').toUpperCase())?.url
      return anchor(safeHref(url), [node.alt || url || ''], key)
    }
    case 'footnoteReference': return <sup key={key}>[{node.label ?? node.identifier}]</sup>
    case 'definition': case 'footnoteDefinition': return null
    // Anything else (a newer mdast node): its text, never dropped.
    default: return node.value ?? (node.children ? <span key={key}>{kids(node, ctx)}</span> : null)
  }
}

function collectDefinitions(node: MdNode, into: Map<string, MdNode>): Map<string, MdNode> {
  const id = node.identifier?.toUpperCase()
  if (node.type === 'definition' && id !== undefined && !into.has(id)) into.set(id, node)
  for (const child of node.children ?? []) collectDefinitions(child, into)
  return into
}

/** Parse GFM markdown into the mdast this file renders. */
export function parseMarkdown(text: string): MdNode {
  return fromMarkdown(text, { extensions: [gfm()], mdastExtensions: [gfmFromMarkdown()] }) as unknown as MdNode
}

function MarkdownTextImpl({ text, labels }: { text: string; labels: MarkdownLabels; streaming?: boolean; variant?: 'body' | 'compact' }) {
  const tree = parseMarkdown(text)
  const ctx: Ctx = { labels, definitions: collectDefinitions(tree, new Map()), tight: false }
  return <div className={css.markdown}>{kids(tree, ctx)}</div>
}

/** Render untrusted Markdown as React elements (stand-in for the host's MarkdownText). */
export const MarkdownText = memo(MarkdownTextImpl)
