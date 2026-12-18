import { field, UserError } from '../input.mjs'
import { mentionsKey, mentionsValue } from './memory.mjs'
import { clockQuestion, createSources, normalize } from './sources.mjs'
import { recentPaper, releaseQuestion, serviceQuestion } from './public.mjs'
import { calendar, changing, compact, datedRelease, offline, privateMatcher, time, wantsSearch, weather } from './search-intent.mjs'

function fresh(text) {
  return wantsSearch(text, fields.test(text) || replyReference.test(text))
}
const editing = /^(?:请你?|麻烦你?)?(?:可以|能不能|能否|能)?(?:帮我|给我)?(?:[把将].*)?(?:翻译|润色|改写|扩写|缩写|改成|转成|转为|转大写|转小写|复述|校对|(?:please\s+)?(?:translate|rewrite|rephrase))(?!群的?(?:进度|进展|状态|结果|怎么样))|[？?，,。]\s*(?:请|帮我)?(?:翻译|改写|润色)/is
const drafting = /^(?:请你?|麻烦你?)?(?:可以|能不能|能否|能)?(?:帮我|给我)?(?:[给为把将][^。！？\n]{0,96})?(?:写一[句段首篇封]|写个|写作|写进|写入|起草|草拟)(?!群的?(?:进度|进展|状态|结果|怎么样))|^(?:(?:can you|could you)\s+)?(?:please\s+)?(?:write|compose|draft)\b/i
export const transforming = new RegExp(editing.source + '|' + drafting.source, 'is')

const replyReference = /刚才|上面|上一条|上一句|上次回答|上文|这段话|这句话/
export const refersToReply = new RegExp('^(?!.*[“「"：:]).*(?:' + replyReference.source + ')', 's')

// Only a subjectless location question about a recent meeting wins over
// the resident's location. “你在哪？” still asks the town.
export function meetingFollowUp(text, previous) {
  return previous?.query.includes('集合') && /^(?:那)?在哪[里儿]?[?？]?$/.test(text)
}

function followsLocalTopic(text) {
  if (text.length > 48 || weather.test(text)) return false
  if (releaseQuestion.test(text) && /^(?:那(?:么)?)?它?$/.test(text.replace(releaseQuestion, '').trim())) return true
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

// A release, paper or service update needs dated evidence for the requested period. Treat
// date-only metadata as a local calendar date, including across DST changes.
function datedEvidence(query, items, configured) {
  const paper = recentPaper(query)
  const service = serviceQuestion(query)
  if (!paper && !service && !datedRelease(query)) return items
  // The upstream latest-release endpoint is authoritative even for a slow
  // project. A generic web snippet cannot establish that an old tag is latest.
  if (!paper && !configured && !calendar.test(query) && !/最近|近期|刚刚/.test(query)) return items
  const end = new Date()
  const start = new Date(end.getFullYear(), end.getMonth(), end.getDate())
  const day = /昨天|昨日|\byesterday\b/i.test(query) ? 1 : /前天/.test(query) ? 2 : 0
  if (day || /今天|今日|\btoday\b/i.test(query)) {
    start.setDate(start.getDate() - day)
    if (day) end.setTime(new Date(start.getFullYear(), start.getMonth(), start.getDate() + 1).getTime() - 1)
  } else if (/本周|这周|上周/.test(query)) {
    start.setDate(start.getDate() - (start.getDay() + 6) % 7)
    if (query.includes('上周')) {
      end.setTime(start.getTime() - 1)
      start.setDate(start.getDate() - 7)
    }
  } else if (/本月|上月/.test(query)) {
    start.setDate(1)
    if (query.includes('上月')) {
      end.setTime(start.getTime() - 1)
      start.setMonth(start.getMonth() - 1)
    }
  } else if (query.includes('今年')) start.setMonth(0, 1)
  else start.setDate(start.getDate() - 30)

  const words = text => normalize(text).match(/[a-z0-9]+|\p{Script=Han}+/gu) || []
  const subject = query.replace(releaseQuestion, '')
    .replace(/发(?:布)?了?(?:什么|哪些|哪一?个)?(?:新?版本|版)|版本|\b(?:version|release|did)\b/gi, ' ')
    .replace(/今天|今日|昨天|昨日|前天|最新|最近|近期|刚刚?|本周|这周|上周|本月|上月|今年/g, ' ')
    .replace(/请问|请|帮我|[查搜找]一?下|查询|搜索|关于|发表|发布|公开|的|论文|预印本|叫什么|叫啥|是什么|有哪些|有没有|标题|名字|哪篇|吗|呢/g, ' ')
    .replace(/\b(?:a|the|of|on|about|what|was|is|are|which|find|please|today|yesterday|latest|recent|published|released|papers?|preprints?)\b/gi, ' ')
  const names = words(subject)
  return items.filter(hit => {
    const date = hit.publishedAt
    if (!/^\d{4}-\d\d-\d\d(?:[T ]|$)/.test(date)) return false
    const at = Date.parse(/^\d{4}-\d\d-\d\d$/.test(date) ? date + 'T00:00:00' : date)
    if (!(at >= start && at <= end)) return false
    const text = hit.title + ' ' + hit.text
    if (service) return configured && text.includes(service.subject) && service.status.test(text)
    if (!configured) return true
    if (paper) {
      if (!/论文|预印本|\b(?:paper|preprint|abstract|arxiv)\b/i.test(text) &&
          !/(^|\.)(?:arxiv\.org|openreview\.net|doi\.org|aclanthology\.org)$/.test(new URL(hit.url).hostname)) return false
    } else if (!/发版|发布|版本|\breleases?\b|\bv?\d+\.\d+/i.test(text)) return false
    const terms = words(text)
    return names.every(name => /^\p{Script=Han}/u.test(name) ? text.includes(name) : terms.includes(name))
  })
}

const fields = /集合地点|集合时间|地点|地址|时间|日期|负责人|联系人|电话|编号|票价|费用|预算|人数|端口|域名|链接|入口|截止|日程|安排|会议室|开放日|报名方式|集合点|交付物|代号|\b(?:meeting (?:point|location|time)|deadline|address|venue|contact|port)\b/i
const fieldName = new RegExp('(?:' + fields.source + ')$', 'i')
const assertion = new RegExp('^的?\\s*(' + fields.source + ')?\\s*(?:现在|目前|当前)?(?:是不是|还?是|还?在)\\s*([^,。?!]{1,48}?)(?:[吗呢]\\??|\\?)$', 'i')
const instruction = new RegExp('^的?\\s*(' + fields.source + ')\\s*(?:写|生成|创建|制作|起草|发送|整理)', 'i')
const presentation = /[，,。？?！!]\s*(?:请)?(?:只需?|直接|简要|简短)?(?:用)?(?:一两?句(?:话)?|\d+字以?内|中文|英文|数字|表格)?(?:回答|回复|说明|告诉我|作答|概括)(?:即可|就好|就行)?[。！!]*$/u
const compose = /(?:写|生成|创建|制作|起草|整理|汇总|概括|解释|分析|对比|比较|总结|为什么|怎么|翻译|表格|英文|中文|\b(?:why|explain|summari[sz]e|draft|write|compare|translate)\b)/i
const question = /[吗呢?？]$|什么|多少|哪|几[点号]|谁|何时|如何|怎么|是否|请问|查[询查下一]|告诉我|核对/
const localOnly = /^(?:请)?(?:(?:不要?|别|勿|无需)(?:联网|上网)|(?:只|仅)(?:在|查|搜)?本地(?:资料)?)[，,。；;！!]?$/u
const replyQuestion = new RegExp(
  '^(?:那)?你?(?:' + replyReference.source + ')(?:你|的回答|的回复)?[里中]?(?:说|写|提到|回答)?的?(?:具体)?' +
  '(' + fields.source + ')?[是在]?(?:什么|哪[里儿]?|哪个门|几[点号]|多少|谁|何时)?[呢吗]?[？?]?$', 'i')
const repeat = new RegExp('^(?:请|能|可以|能不能)?(?:把(?:' + replyReference.source + ')的?(' + fields.source +
  ')?)?(?:再说|重复)(?:一遍|一下)[吗呢]?[?？。]?$', 'i')
const changed = new RegExp('^(?:那)?的?(' + fields.source + ')(?:有(?:没有)?变(?:动|化)?|变了|改到?哪[儿里]?了?)[吗呢]?[?？]?$', 'i')

// A new rendering or an explanation still needs a model. Asking what was
// written last time is a lookup, even though the question contains “写”.
export function quoteConclusion(text, items) {
  return items.length === 1 && items[0].source === 'forum' && items[0].text.length <= 240 &&
    !presentation.test(text) && (replyQuestion.test(text) || !compose.test(text))
}

// In “给负责人写一句包含集合地点的提醒”, 负责人 is the recipient.
// Only the object of the inclusion request selects evidence.
function draftField(text) {
  if (editing.test(text) || /[“「"]|不要|不用|不含|不包|无需|别写|\b(?:without|exclude|omit|not)\b/i.test(text)) return
  const verb = text.match(/写进|写入|写明|包含|带上|注明|附上|\b(?:include|including|mention|with)\b/i)
  if (!verb) return
  const object = ['写进', '写入'].includes(verb[0])
    ? text.slice(0, verb.index) : text.slice(verb.index + verb[0].length)
  return object.match(fields)?.[0]
}

// Without a named topic only look inside bodies for a concrete field question.
// Keep the subject ("天文馆的集合地点") intact so a different event cannot match.
function fieldQuestion(text) {
  if (text.length > 96 || /^(?:那|它|刚才|之前)/.test(text)) return
  const place = text.match(/^(?:我们|咱们)?在(?:哪里|哪儿|何处|什么地方)(\p{Script=Han}{2,8}?)(?:呢)?[?？]?$/u)
  if (place) return place[1] + '地点'
  if (!question.test(text)) return
  if (text.search(clockQuestion) >= 2 && !/现在|目前|当前|[我你他她]/.test(text)) return text
  const key = text.replace(/(?:是|在)?(?:什么(?:时候)?|多少|谁|几[点号]|哪[里儿]?|何时)?[呢吗]?[?？]?$/, '')
  if (fieldName.test(key)) return key
}

const privateText = /内网|内部|私有|私密|私人|保密|我|住址|手机号|密[钥码]|口令|验证码|凭据|账号|[^\s@]+@[^\s@]+|api[ _-]?key|\b(?:my|our|private|internal|personal|confidential|token|password|secret)\b|\d{7,}|[\r\n，,。；;：:“”"]/i

// Compare both the literal query and the underlying subject + attribute to local
// agreements. These alternate forms must never become the outbound search text.
function agreementQuery(query) {
  const plain = normalize(query).split(time).join('').replace(/\b(?:latest|current|today|tomorrow)\b/g, '')
    .replace(/\byesterday\b/g, '')
    .replace(/['’]s\b/g, '').replace(/\s+/g, ' ').replace(/[?.! ]+$/, '')
  const subjectFirst = plain.replace(/\b(price|release|version) (?:of|for) (.+)$/, '$2 $1')
  const alternate = plain.replace(/报价|价格/g, word => word === '报价' ? '价格' : '报价')
  const release = plain.replace(releaseQuestion, '版本')
  return [...new Set([query, plain, subjectFirst, alternate, release])].join('\n')
}

// A remembered name may have an attribute attached, while a forum name can
// appear solely in the body of a post. Keep these comparisons local.
const memoryField = new RegExp('(?:' + changing.source + '|' + fields.source + '|\\b(?:version|release|news|price))$', 'i')

// A private miss never becomes an external query. Public search receives only
// this turn's query; opting into a configured server does not authorize a public one.
export function createLookup(profile, searchWeb, { library, owner, forum, publicSearch, memory } = {}) {
  const { knowledge } = profile
  const local = createSources(knowledge?.directory)
  const topics = (knowledge?.topics || []).map(normalize).filter(Boolean)

  function privateSubject(query, role) {
    if (memory?.recall(owner, role, agreementQuery(query), { limit: 1 }).length) return true
    const text = compact(query)
    if (memory?.list(owner, role).some(({ key, value, terms }) => {
      const name = compact(key).replace(memoryField, '').trim().replace(/的$/, '')
      return name.length >= 2 && mentionsKey(text, name) ||
        [value, ...terms].some(term => mentionsValue(text, compact(term)))
    })) return true
    const matches = privateMatcher(query)
    if (!matches) return false
    if (forum?.containsPrivate?.(owner, matches)) return true
    if (library) for (const doc of library.documents(owner)) {
      if (matches(doc.topic) || matches(doc.text)) return true
    }
    return false
  }

  function online(query, signal, raw, role) {
    const { search } = profile
    const base = search?.baseUrl
    if (!base && !publicSearch) throw new UserError('这需要最新来源。当前没有配置联网搜索，我无法核实。')
    const auto = base ? search.auto : search?.publicAuto
    // Automatic search accepts a standalone public question, never a personal
    // statement or a term from this resident's agreements. Manual search is explicit.
    if (!raw && (auto !== true || query.length > 256 || offline.test(query) ||
        privateText.test(query.replace(/帮我|给我|告诉我/g, '')) ||
        privateSubject(query, role)))
      throw new UserError('这需要最新来源。可以用 /搜索 加公开关键词查询，不会带上对话历史。')
    return (base ? searchWeb(base, query, signal) : publicSearch('public', query, signal))
      .then(items => ({ items:datedEvidence(query, items, !!base), raw, label: '搜索摘要' }))
  }

  async function privateLookup(query, topic, command) {
    if (query.length > 256) throw new UserError('请用 /资料 加上 256 字以内的关键词查询。')
    const raw = !!command
    if (command !== '资料' && forum) {
      const matchedTopics = !topic && !raw ? new Set() : undefined
      const items = await forum.evidence(owner, query, topic, matchedTopics)
      if (matchedTopics?.size > 1) throw new UserError('多个主题都有这项资料，请说明你指的是哪个主题。')
      if (items.length) {
        return { items, raw, label: '论坛已确认结论', focus: focus(topic, query, items) }
      }
      const expired = await forum.expiredTopic?.(owner, query, topic)
      if (expired || command === '论坛') return {
        items, raw, label: '论坛已确认结论', expired: !!expired, focus: focus(topic ?? expired, query, items),
      }
    }
    if (command === '论坛') throw new UserError('当前没有可查的论坛。')
    if (command === '资料' && !knowledge?.directory && !library) throw new UserError('还没有配置本地资料目录。')
    const items = await local(query, library?.documents(owner))
      .catch(() => { throw new UserError('暂时读不到资料目录，无法核实这条信息。') })
    if (!items.length && !topic && !command) return
    return { items, raw, label: '本地资料', focus: focus(topic, query, items) }
  }

  // An inferred subject must survive edits and deletion. Keep only the search
  // terms for the next turn, never the retrieved line or the prior answer.
  function focus(topic, query, items) {
    if (topic) return { topic, query }
    const first = items[0]
    if (!first || items.some(item => item.file !== first.file)) return
    if (first.source === 'forum') topic = first.file.replace(/^论坛 · /, '')
    else if (first.source === 'library') topic = library.list(owner).find(d => d.id === first.id)?.topic
    else topic = first.file.replace(/\.[^.]+$/, '')
    if (topic) return { topic, query: topic + ' ' + query }
  }

  return function lookup(text, signal, previous, role) {
    const ask = text.match(/^\/(资料|论坛|搜索)(?:\s+(.+))?$/su)
    if (ask) {
      const query = field(ask[2], '查询内容', 256)
      if (ask[1] === '搜索') return online(query, signal, true)
      const normalized = normalize(query)
      const topic = ask[1] === '论坛' ? forum?.matchTopic(owner, normalized)
        : library?.matchTopic(owner, normalized) ?? topics.find(name => normalized.includes(name))
      return privateLookup(query, topic, ask[1])
    }
    if (text.startsWith('/')) return
    // Drop a trailing presentation request from retrieval, never from the
    // prompt itself. Keep privacy restrictions attached to the question.
    if (!offline.test(text)) text = text.replace(presentation,
      match => /[？?]/.test(match[0]) ? match[0] : '')
    // A request to write *with* a field needs its current value. Quoted edits
    // and plain writing tasks take the cheap path without looking up any topic.
    let requestedField
    if (transforming.test(text)) {
      requestedField = draftField(text)
      if (!requestedField) {
        if (previous && refersToReply.test(text)) return privateLookup(previous.query, previous.topic)
        return
      }
    }
    // Keep the search policy attached to the original request. A standalone
    // offline instruction is not part of a local topic or field.
    const searchText = text
    if (offline.test(text)) text = text.split(/(?<=[，,。；;？?！!])/)
      .filter(part => !localOnly.test(part.trim())).join('').trim().replace(/[，,；;]$/, '') || text
    const normalized = normalize(text).replace(/(?:,\s*(?:对|是))?[吗吧]\??$/, '?')
    const subject = normalized + '\n' + compact(text)
    const topic = forum?.matchTopic(owner, subject) ?? library?.matchTopic(owner, subject) ??
      topics.find(name => subject.includes(name))
    if (requestedField) {
      const name = topic ?? (refersToReply.test(text) && previous?.topic)
      if (name) return privateLookup(name + ' ' + requestedField, name)
      return
    }
    // Re-read the current field, including when the user asks to repeat it.
    // Only a reference without a new topic can inherit the previous field.
    const subjectName = topic ?? previous?.topic
    const rest = topic && normalized.startsWith(normalize(topic)) ? normalized.slice(topic.length) : normalized
    const reference = subjectName && (rest.match(changed) ||
      (!topic && (text.match(repeat) || question.test(text) && text.match(replyQuestion))))
    if (reference) {
      const key = reference[1] ?? (text.includes('几点') ? '集合时间' : '')
      const samePlace = !topic && /^(?:集合地点|地点|地址|集合点)$/.test(key) &&
        /地点|地址|集合点/.test(previous.query.replace(previous.topic, ''))
      return privateLookup(!key || samePlace ? previous.query : subjectName + ' ' + key, subjectName)
    }
    const fronted = text.match(/^(?:请|帮我)?[把将](.*)$/s)
    if (fronted) {
      const request = fronted[1].match(/^(.+?)(?:告诉我|发给我)[吧吗。！？!?]*$/u)
      if (!request) return
      text = request[1].trim()
    }
    const meeting = rest.match(/^(?:那(?:么)?)?(?:我们|咱们)?(在?哪[里儿]?|在何处|几点|什么时候)(?:集合|见面|见|碰头)(?:呢|吗)?\??$/u)
    const implicit = !topic && meetingFollowUp(rest, previous)
    if (meeting || implicit) {
      const key = meeting && /几点|什么时候/.test(meeting[1]) ? '集合时间' : '集合地点'
      const name = topic ?? previous?.topic
      return privateLookup(name ? name + ' ' + key : key, name)
    }
    const venue = forum?.meetingTopic?.(owner, normalized, subjectName)
    if (venue) return privateLookup(venue + ' 集合地点', venue)
    const claimField = subjectName && forum?.claimField?.(owner, subjectName, normalized)
    if (claimField) return privateLookup(subjectName + ' ' + claimField, subjectName)
    // A proposed value identifies what the user wants checked. Only the
    // subject and field may select evidence, including on a short follow-up.
    if (subjectName) {
      const check = topic ? rest.trim() : normalized.replace(/^那(?:么)?/, '')
      const claim = check.match(assertion)
      if (claim && !fields.test(claim[2])) {
        const key = claim[1] || forum?.fieldForValue?.(owner, normalize(subjectName), claim[2].trim()) ||
          (!topic && check.startsWith('还') && previous.query.replace(subjectName, '').match(fields)?.[0])
        if (key) return privateLookup(subjectName + ' ' + key, subjectName)
      }
    }
    if (topic) {
      const name = normalize(topic)
      const request = normalized.match(/^(?:请)?(?:帮我)?(?:按(?:照)?|用|根据)\s*(.+)$/)
      if (request?.[1].startsWith(name) && !/不要|不用|不含|[“「"]/.test(text)) {
        const key = request[1].slice(name.length).trim().match(instruction)?.[1]
        if (key) return privateLookup(topic + ' ' + key, topic)
      }
      const shortName = normalized.startsWith(name) && text.length <= name.length + 8 && fieldName.test(text)
      if (fronted || normalized === name || shortName || question.test(text) || fresh(text))
        return privateLookup(fieldQuestion(text) ?? text, topic)
      return
    }
    if (previous && /^(?:那)?(?:改到哪[里儿]?了?|几点)(?:呢)?[？?]?$/.test(text))
      return privateLookup(text.includes('几点') ? previous.topic + ' 集合时间' : previous.query, previous.topic)
    if (previous && followsLocalTopic(text)) {
      const follow = text.replace(/^那(?:么)?/, '').replace(/呢[？?]?$/, '')
      const query = /^(?:现在|目前|当前)?$/.test(follow) ? previous.query : previous.topic + ' ' + follow
      return privateLookup(query, previous.topic)
    }
    if (!fronted && (fresh(searchText) || (text !== searchText && serviceQuestion(text))))
      return online(searchText, signal, false, role)
    const key = fieldQuestion(text)
    if (key && (knowledge?.directory || forum || library?.list(owner).length)) return privateLookup(key)
  }
}

export function citations(items) {
  return items.map((item, i) => {
    const source = item.file
      ? item.file + (item.source === 'forum' ? ' · v' + item.revision : ' 第 ' + item.line + ' 行') +
        ' · ' + new Date(item.updatedAt).toLocaleString('zh-CN')
      : item.title + (item.publishedAt ? ' · ' + item.publishedAt : ' · 日期未知') + '\n' + item.url
    return '[' + (i + 1) + '] ' + (item.source === 'library' ? '个人资料 · ' : '') + source
  }).join('\n')
}
