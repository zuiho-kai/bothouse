import { opendir, open } from 'node:fs/promises'
import { join } from 'node:path'

const stop = new Set('a an the is are was were how what which where when do does for of in on to my please find show me'.split(' '))
export const normalize = text => text.normalize('NFKC').toLowerCase()
export const clockQuestion = /是?几点钟?[呢吗]?[?？。!]*$/u

function terms(query) {
  const words = query
    .replace(/^(?:请问|麻烦你?|请你?)?[, ]*(?:可以|能不能|能否|能)?(?:帮我|给我)?(?:告诉我|说一下|查查|查下|查一下|查询|看看|核对|我想知道)(?:一下)?/, '')
    .replace(/请问|帮我|查一下|有哪些|有什么|什么|多少|哪里|哪个|哪一?种|怎么|如何|是否|现在|目前|当前|最新|[的是吗呢]/g, ' ')
    .match(/\p{Script=Han}+|[a-z0-9]{2,}/gu) ?? []
  if (words.length === 1 && /^\p{Script=Han}$/u.test(words[0])) return [[new RegExp(words[0], 'u')]]
  return [...new Set(words)].filter(word => word.length > 1 && !stop.has(word)).map(word => {
    if (/^[a-z0-9]/.test(word)) return [new RegExp('(?<![a-z0-9])' + word + '(?![a-z0-9])')]
    return Array.from(word.matchAll(/(?=(..))/gu), ([, pair]) => new RegExp(pair, 'u'))
  })
}

// Cover every query word. In 星湖端口 the join 湖端 may be missing if 星湖
// is in the heading and 端口 is on the line, but neither subject can disappear.
function match(groups, context, line) {
  let score = 0, first = Infinity
  for (const group of groups) {
    let gap = true
    for (const pattern of group) {
      const index = line.search(pattern)
      if (index >= 0) {
        score++
        first = Math.min(first, index)
      }
      const missing = index < 0 && !pattern.test(context)
      if (missing && gap) return
      gap = missing
    }
    if (gap) return
  }
  return { score, first }
}

export function createSources(directory) {
  return async function search(query, documents = [], matchedFiles) {
    if (query.length > 256) return []
    const text = normalize(query)
    // Keep topic and date qualifiers. “放映地点，集合时间” cannot answer “几点放映”.
    const clock = text.match(clockQuestion)
    const when = !clock && text.match(/(?:几点(?:钟)?|几时|何时|什么时候|什么时间)\s*(?:开始)?(\p{Script=Han}{2,6}?)(?:呢|呀|啊|吗)?[?。!]*$/u)
    const groups = terms(text.slice(0, (clock || when)?.index))
    if (when) groups.push([new RegExp(when[1] + '的?时间', 'u')])
    if (!groups.length) return []
    if (clock) groups.push([/\d{1,2}:\d\d|[一二三四五六七八九十两\d]+[点时]/u])
    const best = []

    function scan({ file, updatedAt, text: body, id, topic = '' }) {
      const lines = body.trimEnd().split(/\r\n?|\n/)
      const headings = [normalize(file.slice(0, file.lastIndexOf('.')) + ' ' + topic)]
      const markdown = /\.md$/i.test(file)
      let context = headings[0], lead = true
      for (let i = 0; i < lines.length; i++) {
        const raw = lines[i].trim()
        if (!raw) continue
        const heading = markdown && raw.match(/^(#{1,6})\s/)
        if (heading) {
          headings.length = heading[1].length
          headings.push(normalize(raw))
          context = headings.join(' ')
          lead = true
          if (i + 1 < lines.length) continue
        }
        // A title-only match returns just the first nonblank line in that section.
        const hit = match(groups, context, normalize(raw))
        const firstLine = lead
        lead = false
        if (!hit || (!hit.score && !firstLine)) continue
        const start = hit.score ? Math.max(0, hit.first - 120) : 0
        const text = raw.slice(start, start + 520).replace(/^[\uDC00-\uDFFF]|[\uD800-\uDBFF]$/g, '')
        // Equal snippets may belong to different subjects. Count them before deduplication.
        matchedFiles?.add(normalize(file))
        const key = normalize(text).replace(/\s+/g, ' ')
        const copy = best.findIndex(h => h.key === key)
        if (copy !== -1) {
          if (best[copy].updatedAt >= updatedAt) continue
          best.splice(copy, 1)
        }
        const item = { file, line: i + 1, updatedAt, text, key, score: hit.score }
        best.push(id ? { ...item, source: 'library', id } : item)
        best.sort((a, b) => b.score - a.score || b.updatedAt - a.updatedAt || a.file.localeCompare(b.file) || a.line - b.line)
        if (best.length > 3) best.pop()
      }
    }

    for (const document of documents) scan(document)
    if (directory) {
      let entries = 0, files = 0
      for await (const entry of await opendir(directory)) {
        if (++entries > 256 || files === 64) break
        const file = entry.name
        if (!entry.isFile() || file.startsWith('.') || !/\.(md|txt)$/i.test(file)) continue
        files++
        await using handle = await open(join(directory, file), 'r')
        const { size, mtimeMs } = await handle.stat()
        if (size > 128 * 1024) continue
        scan({ file, updatedAt: mtimeMs, text: await handle.readFile('utf8') })
      }
    }
    return best.map(({ score, key, ...hit }) => hit)
  }
}
