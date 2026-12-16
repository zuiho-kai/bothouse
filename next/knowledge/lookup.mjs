import { field, UserError } from '../input.mjs'
import { createSources, normalize } from './sources.mjs'

const fresh = /最新(?:版|进展|消息|价格|汇率|发布|论文|动态|公告|变动)|(?:今天|今日|实时|当前|现在).{0,20}(?:天气|股价|版本|汇率|行情|新闻|报价|发布了什么)|\b(?:latest (?:release|version|news)|current (?:price|weather|exchange rate))\b/i
export const transforming = /^(?:请|帮我)?(?:[把将].*)?(?:翻译|润色|改写|写一句|改成|转成|转为|转大写|转小写|复述|校对|translate|rewrite)/is

// The operator opts each person into folders and search separately. A failed private
// lookup never becomes a web query. Neither path receives a transcript or a persona.
export function createLookup({ knowledge, search }, searchWeb, { library, owner } = {}) {
  const local = createSources(knowledge?.directory)
  const topics = (knowledge?.topics || []).map(normalize).filter(Boolean)
  return function lookup(text, signal, previous) {
    const ask = text.match(/^\/(资料|搜索)(?:\s+(.+))?$/su)
    if (!ask && text.startsWith('/')) return
    let query = ask ? field(ask[2], '查询内容', 256) : text
    const normalized = normalize(query)
    let topic = library?.matchTopic(owner, normalized) ?? topics.find(name => normalized.includes(name))
    // Follow a local subject for one immediate question. Never reuse the answer
    // or turn a private follow-up into a web search.
    if (previous && !topic && !ask && /^那.{1,40}(?:呢|多少|什么|哪[里个])[？?]?$/.test(text)) {
      topic = previous.topic
      query = /^那(?:现在|目前|当前)?呢[？?]?$/.test(text) ? previous.query : topic + ' ' + text.slice(1)
    }
    const notes = ask ? ask[1] === '资料' : !!topic
    // Only explicit requests for a configured topic override the 把/将 edit shortcut.
    const fronted = text.match(/^(?:请|帮我)?[把将](.*)$/s)
    if (fronted) {
      const request = notes && fronted[1].match(/^(.+?)(?:告诉我|发给我)[吧吗。！？!?]*$/u)
      if (!request) return
      query = request[1].trim()
    }
    if (notes) {
      if (!knowledge?.directory && !library) throw new UserError('还没有配置本地资料目录。')
      if (query.length > 256) throw new UserError('请用 /资料 加上 256 字以内的关键词查询。')
      return local(query, library?.documents(owner))
        .then(items => ({ items, raw: !!ask, label: '本地资料', focus: topic && { topic, query } }))
        .catch(() => { throw new UserError('暂时读不到资料目录，无法核实这条信息。') })
    }
    if (!ask && !fresh.test(query)) return
    if (!search?.baseUrl) throw new UserError('这需要最新来源。当前没有配置联网搜索，我无法核实。')
    if (!ask && (!search.auto || query.length > 256))
      throw new UserError('这需要最新来源。可以用 /搜索 加公开关键词查询，不会带上对话历史。')
    return searchWeb(search.baseUrl, query, signal)
      .then(items => ({ items, raw: !!ask, label: '搜索摘要' }))
  }
}

export function citations(items) {
  return items.map((item, i) => {
    const source = item.file
      ? item.file + ' 第 ' + item.line + ' 行 · ' + new Date(item.updatedAt).toLocaleString('zh-CN')
      : item.title + (item.publishedAt ? ' · ' + item.publishedAt : ' · 日期未知') + '\n' + item.url
    return '[' + (i + 1) + '] ' + (item.source === 'library' ? '个人资料 · ' : '') + source
  }).join('\n')
}
