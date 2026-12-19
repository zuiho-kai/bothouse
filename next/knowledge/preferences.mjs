import { UserError } from '../input.mjs'

const beverages = new Set(['绿茶', '咖啡', '牛奶', '热水', '红茶', '乌龙茶', '奶茶', '柠檬水', '可可', '花茶'])

function periodKey(period = '') {
  if (period === '早晨' || period === '明早') return '早上饮品'
  if (period === '今晚') return '晚上饮品'
  return period + '饮品'
}

export function drinkQuestion(text, now) {
  const [, period, rest] = text.match(/^我?(早上|早晨|明早|下午|晚上|今晚)?(.*)$/su)
  // A proposed drink can be out of date. Look up the period, not the proposal.
  const check = rest.match(/^(?:还是?喝|喝的还?是)(\p{L}+?)(?:吗[？?。]?|[？?])$/u)
  if (/^(?:喝什么|喝点什么|喝啥|喝哪种)呢?[？?。]?$/.test(rest) || check && beverages.has(check[1]))
    return period ? periodKey(period) : drinkKey(now())
}

// Only a complete instruction can edit memory. Never act on a recognisable
// fragment inside a question, a quotation, or a request to transform text.
export function editFromText(text, previousKeys, getFact) {
  const explicit = text.match(/^\/记住\s+([^=＝\n]{1,64})[=＝](.+)$/u)
  if (explicit) return { edits: [{ key: explicit[1].trim(), value: explicit[2].trim() }] }
  if (text.startsWith('/忘记 ')) return { forget: text.slice(4) }

  const statement = text.replace(/[。！!]$/u, '')
  // Check for questions before treating a final 吧 as part of a decision.
  const request = statement.replace(/[，,][ \t]*谢谢$/u, '')
  if (/是不是|是否|多少|什么|哪|几|(?:吗|呢|对吧|好吧|行吧|可以吧|对不对|好不好|行不行|可不可以)$/u.test(request)) return
  // A request to send a rewrite or ask for approval is not itself a decision.
  if (/发给?我|发给他|转发|请先|先问|先确认|等我|问过|再决定|(?:别|不要|不用|暂不|先不)(?:改|记|存|保存|更新)/u.test(statement)) return
  const forget = statement.match(/^请?忘记(?:我的)?([\p{L}\p{N}]{1,64}?)吧?$/u)
  if (forget) return { forget: forget[1] }
  const save = request.match(/^请?记住(?:[，,][ \t]*)?(?:我的)?([\p{L}\p{N}]{1,64}?)是([\p{L}\p{N}]+)$/u)
  if (save && !request.includes('不是') && !save[2].endsWith('吧'))
    return { edits: [{ key: save[1], value: save[2] }] }
  const change = request.match(/^请?(?:帮我)?把(?:我的)?([\p{L}\p{N}]{1,64}?)改成([\p{L}\p{N}]+?)(吧)?$/u)
  if (change) {
    const [, key, value, particle] = change
    if (/(?:[语文]|[大小]写|格式|语气|风格|[长短]句|说法|措辞|表达)(?:版|表达)?$/u.test(value)) return
    if (particle) return { edits: [{ key, value, existing: true }] }
    // A plain 把…改成… can also be a rewrite. Only resolve a known, exact subject.
    const prior = getFact(key)
    if (prior) return { edits: [{ key, value, existing: true, prior }] }
    return
  }

  const parts = statement.split(/[，,；;]/u)
  const edits = []
  for (const raw of parts) {
    const part = raw.trim()
    const drink = part.match(/^(请记住|记住|以后|从现在起|我以后|我平时)?我?(早上|早晨|下午|晚上)?(喜欢喝?|只喝|改喝|改成|换成|喝)(\p{L}+?)(?:吧|就好)?$/u)
    const later = edits.length && part.match(/^(\p{L}+)留到(早上|早晨|下午|晚上)$/u)
    if (!drink && !later) return
    const value = later ? later[1] : drink[4]
    if (!beverages.has(value)) return
    const period = later ? later[2] : drink[2]
    const key = periodKey(period)
    if (drink && /^(改成|换成|改喝)$/u.test(drink[3]) && !period) {
      if (parts.length !== 1) return
      const prior = previousKeys().filter(k => /^(早上|下午|晚上)?饮品$/.test(k))
      if (prior.length !== 1) throw new UserError('请说清想改哪一杯，比如“晚上改喝红茶”。')
      return { edits: [{ key: prior[0], value, existing: true }] }
    }
    if (!edits.length && !drink[1] && drink[3] === '喝') return
    if (edits.some(edit => edit.key === key)) return
    edits.push({ key, value, terms: ['饮品', '偏好'] })
  }
  return { edits }
}

export function drinkKey(when) {
  const hour = new Date(when).getHours()
  return (hour < 5 || hour >= 17 ? '晚上' : hour < 12 ? '早上' : '下午') + '饮品'
}

export function drinkFor(memory, owner, role, key) {
  return memory.recall(owner, role, '', { keys: [key, '饮品'], limit: 1 })[0]
}
