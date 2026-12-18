import { recentPaper, releaseQuestion, serviceQuestion } from './public.mjs'
import { normalize } from './sources.mjs'

export const time = /昨[天日]|前天|今[天日早晚]|明[天日早晚]|后天|周末|这周|上周|本周|下周|本月|上月|今年|最近|近期|实时|当前|现在|目前|最新/
export const weather = /天气|气温|[下降][雨雪]|带雨?伞|台风/
export const changing = /股价|价格|报价|行情|汇率|版本|最新版(?:本)?|新闻|新消息|发布|进展|公告|动态|变动|论文/
export const offline = /本地|离线|(?:不|别|禁止|勿|无需|拒绝|免).{0,12}(?:联网|上网|网上|搜|检索|外[查发]|发送|发到外|上传|查询)|\b(?:offline|local|locally|do not|don['’]t|without|never|no (?:web|internet|search))\b/i

const request = /^(?:请你?|麻烦你?)?(?:能否|可以|能不能)?(?:帮我|给我)?(?:联网|上网|在?网上|在线)?(?:(?:搜索|查询|检索)(?:一下)?|[搜查]一?下)\s*/
const webRequest = /^(?:请你?|麻烦你?)?(?:帮我|给我)?(?:联网|上网|在?网上|在线)(?:[查搜]|检索)|^(?:please\s+)?(?:search for|look up)\b/i
const question = /[吗呢?？]$|什么|多少|哪些|如何|怎么|是否|会不会|要不要|请问|告诉我/
const conversation = /^(?:那|最近|今天|昨天)?(?:你(?!知道)|他|她|咱们|刚才|上次|上一条)|^(?:I|we|you|he|she|they)\b|聊聊|聊一聊|\b(?:chat|talk) about\b/i
const english = /\b(?:latest (?:release|version|news)|current (?:price|weather|exchange rate))\b/i
export const calendar = /今天|今日|昨天|昨日|前天|这周|本周|上周|本月|上月|今年|\b(?:today|yesterday)\b/i

export function datedRelease(text) {
  return releaseQuestion.test(text) || calendar.test(text) && /版本|发版|\b(?:version|release[ds]?)\b/i.test(text)
}

// Require a request for information, not merely a time and a keyword.
// Local field questions already have a separate retrieval path.
export function wantsSearch(text, localField) {
  if (conversation.test(text)) return false
  if (releaseQuestion.test(text)) return true
  const requested = request.test(text)
  if (!localField && (webRequest.test(text) || requested && /是什么|什么是|是谁|谁是|消息|资讯/.test(text))) return true
  if (recentPaper(text) && (question.test(text) || requested || /哪篇|[查搜找]一?下|(?:本地|请)[查搜]|叫啥|\b(?:find|what|latest)\b/i.test(text))) return true
  if (datedRelease(text) && (question.test(text) || requested)) return true
  if (english.test(text))
    return offline.test(text) || /^(?:what|which|when|please|find|check|show)\b|[?？]$|\b(?:release|version|news|price|weather|exchange rate)$/i.test(text)
  if (!time.test(text)) return false
  if (!localField && serviceQuestion(text)) return true
  const attribute = text.match(weather) ?? text.match(changing)
  if (!attribute) return false
  if (requested || offline.test(text)) return true
  const tail = text.slice(attribute.index + attribute[0].length)
  if (question.test(text)) return /^(?:(?:分别)?(?:是|有)?(?:多少度?|什么|哪个|哪些|如何|怎么样|几度|怎样)|了没(?:有)?|了)?[吗呢]?[?？]?$/.test(tail)
  // Bare search terms such as “今日汇率” have no narrative around the keyword.
  const prefix = text.slice(0, attribute.index).split(time).join('').trim()
  return !tail && (!prefix || /^[a-z0-9._/-]+$/i.test(prefix))
}

// Chinese names survive spacing changes next to product names or numbers.
export function compact(text) {
  return normalize(text).replace(/(?<=\p{Script=Han}) +(?=[\p{L}\d])|(?<=[\p{L}\d]) +(?=\p{Script=Han})/gu, '')
}

// Check every named part of the question, not only the first one. Chinese
// has no word boundaries, so retain overlapping phrases inside long runs.
// Nothing derived here becomes either a search term or a source for the model.
const separators = new RegExp([time.source, changing.source, weather.source,
  '新版|消息|资讯|发了什么|有什么|哪些|是什么|什么是|是谁|谁是|是多少|怎么样|如何|[的和吗呢]',
  '\\b(?:please|check|search|for|what|is|the|latest|current|version|release|news|price|of|and)\\b'].join('|'))
export function privateMatcher(query) {
  const text = compact(query)
  const parts = text.replace(request, '').replace(releaseQuestion, '').split(separators)
  const terms = new Set()
  const service = serviceQuestion(query)
  if (service) terms.add(service.subject)
  for (const part of parts) {
    for (const word of part.match(/\p{Script=Han}{2,}|[a-z][a-z0-9_-]+/gu) ?? []) {
      if (/^[a-z]/.test(word)) terms.add('\\b' + word + '\\b')
      else if (word.length <= 4) terms.add(word)
      else for (const match of word.matchAll(/(?=(.{4}))/gu)) terms.add(match[1])
    }
  }
  if (terms.size) {
    const pattern = new RegExp([...terms].join('|'), 'u')
    return body => {
      const source = compact(body)
      if (pattern.test(source)) return true
      // Short field values such as “代号是白芷” are also identifiable when
      // the question wraps them in a longer phrase.
      for (const [, value] of source.matchAll(/(?:^|[是为叫在:=])(\p{Script=Han}{2,3})(?=$|[\p{P}\s])/gmu))
        if (text.includes(value)) return true
      return false
    }
  }
}
