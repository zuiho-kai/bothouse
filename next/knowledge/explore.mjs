import { field, UserError } from '../input.mjs'
import { normalize } from './sources.mjs'

const status = { confirmed: '已确认', expired: '已过期', superseded: '已替代' }
const jobState = { queued: '等待中', running: '进行中', done: '已完成', failed: '未完成', interrupted: '已中断', cancelled: '已取消' }

export function createExplore({ home, memory, library, forum, town, work, searchWeb }) {
  return async function explore(owner, { role, query, scope = 'local' }, signal) {
    query = field(query, '搜索词', 256)
    role = field(role, '角色', 64)
    const actor = home.role(owner, role)
    if (scope === 'web') {
      // No conversation, private topic or search result is an input to a web request.
      const sources = await searchWeb(owner, query, signal)
      const items = sources.map(({ title, url, text, publishedAt }) =>
        ({ kind: 'web', id: url, title, url, text, publishedAt }))
      return { query, scope, items }
    }
    if (scope !== 'local') throw new UserError('请选择本地或联网搜索。')

    const needle = normalize(query)
    const matches = text => text && normalize(text).includes(needle)
    const items = []
    // Project only display fields. A task's input, delivery address, or the
    // source of a private agreement must not be part of the search index.
    function add(kind, id, title, text, at, detail) {
      const index = normalize(text).indexOf(needle)
      const inTitle = matches(title)
      if (index < 0 && !inTitle && !matches(detail)) return
      const start = Math.max(0, index - 56)
      const snippet = (start ? '…' : '') + text.slice(start, start + 340).toWellFormed() +
        (start + 340 < text.length ? '…' : '')
      items.push({ kind, id, title, text: snippet, at: new Date(at).getTime(), detail, inTitle })
    }
    for (const post of forum.search(owner, query)) {
      const conclusion = post.history.findLast(entry => matches(entry.text))
      const reply = post.replies.findLast(entry => matches(entry.text))
      const hit = conclusion ?? reply ?? post
      const label = conclusion ? status[conclusion.status] + ' · v' + conclusion.revision
        : reply ? (reply.kind === 'counterexample' ? '反例' : '跟帖') : '原帖'
      add('forum', post.id, post.title, hit.text, hit.createdAt, post.topic + ' · ' + label)
    }
    for (const doc of library.documents(owner)) {
      add('library', doc.id, doc.file, doc.text, doc.updatedAt, doc.topic)
    }
    for (const fact of memory.list(owner, role)) {
      add('memory', fact.key, fact.key, fact.value, fact.updatedAt, actor.name + ' · v' + fact.version)
    }
    const residents = home.residents(owner)
    const names = new Map(residents.map(r => [r.id, r.name]))
    for (const entry of town.snapshot(owner, residents).journal) {
      add('town', entry.id, names.get(entry.resident) + '的手记', entry.text, entry.at)
    }
    for (const job of work.list(owner, 80)) {
      add('jobs', job.id, job.title, job.result || job.error || '', job.updatedAt, jobState[job.status])
    }
    for (const message of home.messages(owner, role)) {
      if (message.from === 'notice') continue
      add('chat', message.id, actor.name + '的对话', message.text, message.at,
        message.from === 'user' ? '我' : actor.name)
    }
    items.sort((a, b) => Number(b.inTitle) - Number(a.inTitle) || b.at - a.at)
    return { query, scope, items: items.slice(0, 60).map(({ inTitle, ...item }) => item), total: items.length }
  }
}
