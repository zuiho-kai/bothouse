import { opendir, open } from 'node:fs/promises'
import { join } from 'node:path'

const stop = new Set('a an the is are was were how what which where when do does for of in on to my please find show me'.split(' '))
const normalize = text => text.normalize('NFKC').toLowerCase()

function terms(query) {
  const words = normalize(query)
    .replace(/请问|帮我|查一下|有哪些|有什么|什么|多少|哪里|怎么|如何|是否|现在|当前|[的是吗呢]/g, ' ')
    .match(/\p{Script=Han}{2,}|[a-z0-9]{2,}/gu) ?? []
  return [...new Set(words)].filter(word => !stop.has(word)).map(word => {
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
  return async function search(query) {
    if (!directory || query.length > 256) return []
    const groups = terms(query)
    if (!groups.length) return []
    const best = []
    let entries = 0, files = 0
    for await (const entry of await opendir(directory)) {
      if (++entries > 256 || files === 64) break
      const file = entry.name
      if (!entry.isFile() || file.startsWith('.') || !/\.(md|txt)$/i.test(file)) continue
      files++
      await using handle = await open(join(directory, file), 'r')
      const { size, mtimeMs } = await handle.stat()
      if (size > 128 * 1024) continue
      const lines = (await handle.readFile('utf8')).trimEnd().split(/\r?\n/)
      const headings = [normalize(file.slice(0, file.lastIndexOf('.')))]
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
        if (best.some(h => h.file === file && h.text === text)) continue
        best.push({ file, line: i + 1, updatedAt: mtimeMs, text, score: hit.score })
        best.sort((a, b) => b.score - a.score || b.updatedAt - a.updatedAt || a.file.localeCompare(b.file) || a.line - b.line)
        if (best.length > 3) best.pop()
      }
    }
    return best.map(({ score, ...hit }) => hit)
  }
}
