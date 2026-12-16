import { field, UserError } from '../input.mjs'
import { createSources, normalize } from './sources.mjs'

const time = /今[天日早晚]|明[天日早晚]|后天|周末|本周|下周|最近|近期|实时|当前|现在|目前|最新/
const weather = /天气|气温|[下降][雨雪]|带雨?伞|台风/
const changing = /股价|价格|报价|行情|汇率|版本|最新版(?:本)?|新闻|新消息|发布|进展|公告|动态|变动|论文/
function fresh(text) {
  if (/\b(?:latest (?:release|version|news)|current (?:price|weather|exchange rate))\b/i.test(text)) return true
  if (!time.test(text)) return false
  const subject = text.match(weather) ?? text.match(changing)
  if (!subject) return false
  // Accept a question, a request or a short search phrase, not a personal update.
  return /[吗呢?？]$|什么|多少|哪些|如何|怎么|是否|会不会|要不要|请问|帮我|查一?下|告诉我/.test(text) ||
    (text.length <= 32 && text.endsWith(subject[0]) && !/[我你他她，。！]/.test(text))
}
export const transforming = /^(?:请你?|麻烦你?)?(?:可以|能不能|能否|能)?(?:帮我|给我)?(?:[把将].*)?(?:翻译|润色|改写|写一句|改成|转成|转为|转大写|转小写|复述|校对|(?:please\s+)?(?:translate|rewrite))/is

function followsLocalTopic(text) {
  if (text.length > 48 || weather.test(text)) return false
  // Only attribute-only questions inherit a private subject when the alternative
  // is a fresh public search. A named subject (e.g. 美元汇率) starts a new query.
  if (changing.test(text)) {
    const attribute = text.replace(/^(?:那(?:么)?)?它?(?:现在|目前|当前|最新)?的?/, '')
      .replace(/^(?:在?用的?|是)?(?:什么|哪一?个|多少)?/, '')
      .replace(/(?:是?多少|是?什么|如何|怎么样|呢|吗)?[？?]?$/, '')
    return /^(版本|价格|报价|进展|动态|公告|发布|变动)$/.test(attribute)
  }
  return /^那/.test(text) && /呢|多少|什么|哪|[？?]$/u.test(text) || /^[\p{Script=Han}a-zA-Z]{1,12}呢[？?]?$/u.test(text)
}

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
    if (previous && !topic && !ask && followsLocalTopic(text)) {
      topic = previous.topic
      const follow = text.replace(/^那(?:么)?/, '').replace(/呢[？?]?$/, '')
      query = /^(?:现在|目前|当前)?$/.test(follow) ? previous.query : topic + ' ' + follow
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
    if (!ask && !fresh(query)) return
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
