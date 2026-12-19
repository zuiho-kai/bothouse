import { UserError } from '../input.mjs'

const units = { 秒: 1000, 分钟: 60000, 小时: 3600000 }
const invalid = '提醒时间无效或已过去，请指定一个明确的未来时间。'

function number(word) {
  if (/^\d+$/.test(word)) return Number(word)
  const digits = '零一二三四五六七八九'
  if (/^零[一二三四五六七八九]$/u.test(word)) return digits.indexOf(word[1])
  if (word.length === 1 && word !== '十') return digits.indexOf(word === '两' ? '二' : word)
  const pair = word.match(/^([一二三四五六七八九]?)十([一二三四五六七八九]?)$/u)
  return pair ? digits.indexOf(pair[1] || '一') * 10 + digits.indexOf(pair[2] || '零') : NaN
}

function localTime([, day, period, hours, colon, points], now) {
  let hour = number(hours)
  const minute = colon ? Number(colon)
    : ({ 半: 30, 一刻: 15, 三刻: 45 }[points] ?? number(points?.replace(/分$/, '') || '0'))
  if (colon && colon.length !== 2) throw new UserError(invalid)
  if (period === '凌晨' && hour === 12) hour = 0
  const ranges = { 凌晨: [0, 6], 早上: [0, 11], 上午: [0, 11], 中午: [11, 13], 下午: [12, 18], 晚上: [17, 23] }
  const [first, last] = ranges[period] ?? [0, 23]
  if (hour > 0 && hour < first && hour < 12) hour += 12
  if (hour < first || hour > last) throw new UserError(invalid)

  // Calendar days can be 23 or 25 hours long at a daylight-saving transition.
  const date = new Date(now)
  date.setDate(date.getDate() + (day === '明天' ? 1 : day === '后天' ? 2 : 0))
  date.setHours(hour, minute, 0, 0)
  if (date.getHours() !== hour || date.getMinutes() !== minute || date <= now) throw new UserError(invalid)
  return date.getTime()
}

export function parseReminder(message, now) {
  if (/^\/提醒(?:\s|$)/u.test(message)) {
    const parts = message.match(/^\/提醒\s+([1-9]\d{0,5})(秒|分钟|小时)\s+(.+)$/su)
    if (!parts) throw new UserError('试试“/提醒 10分钟 休息一下”。')
    return { readyAt: now() + Number(parts[1]) * units[parts[2]], text: parts[3] }
  }

  // Only accept a direct, single instruction. Leave quoted or tentative requests in chat.
  if (!message.includes('提醒我') || /[\n?？“”‘’「」『』"'\x60]|(?:吗|呢|么|好不好|行不行)[。！!]*$/u.test(message)) return
  if (/是否|是不是|能不能|会不会|怎么|如何|什么意思|假设|只是(?:举例|问)/u.test(message)) return
  if (/不要|不用|不必|先别|先不|暂不|请勿|别(?:真的?|实际)?(?:做|设|提醒|执行|安排)|等我确认|先.{0,10}(?:方案|计划)/u.test(message)) return
  const [before, after, extra] = message.replace(/^(?:请|麻烦你)\s*/u, '').split('提醒我')
  if (extra !== undefined) return
  const prefix = before.trim().replace(/[,，]$/u, '').trim()
  const parsed = readTime(prefix || after.trim(), now)
  if (!parsed) return
  const { readyAt, rest } = parsed
  if (prefix && rest) return
  const text = prefix ? after.trim().replace(/^[,，]\s*/u, '') : rest
  if (!text) throw new UserError('请补充要提醒你的内容。')
  // A second clause can change the meaning of the first. Keep the whole turn
  // in chat. The explicit command above accepts arbitrary reminder text.
  if (multipleClauses(text)) return
  return { readyAt, text }
}

export function multipleClauses(text) {
  return /[，,；;。！!]|\.\s/u.test(text.replace(/[。！!]+$/u, ''))
}

export function readReminderTime(text, now) {
  const raw = text.replace(/吧?[。！!]?$/u, '').trim()
  // A day or period without a clock time cannot replace the subject.
  if (raw && /^(?:[今明][早晚]|(?:今天|明天|后天)?\s*(?:凌晨|早上|上午|中午|下午|晚上)?)$/u.test(raw))
    return { rest:raw }
  return readTime(raw, now)
}

function readTime(raw, now) {
  const when = raw.replace(/^(今|明)(早|晚)/u, '$1天$2上')
  const duration = when.match(/^(-?[\d零一二两三四五六七八九十半]+)\s*(秒|分钟|个?小时)\s*后/u)
  const time = duration || when.match(/^(今天|明天|后天)?\s*(凌晨|早上|上午|中午|下午|晚上)?\s*([\d零一二两三四五六七八九十]+)\s*(?:[:：](\d+)|点(?:钟|(半|一刻|三刻|\d+分?|[零一二两三四五六七八九十]+分))?)/u)
  if (!time) return
  const rest = when.slice(time[0].length).trim().replace(/^[,，]\s*/u, '')
  if (/^[:：]/u.test(rest)) throw new UserError(invalid)
  if (!duration) return { readyAt: localTime(time, now()), rest }
  const unit = duration[2].replace('个', '')
  const amount = duration[1] === '半' && unit === '小时' ? 0.5 : number(duration[1])
  if (!(amount > 0 && amount <= 999999)) throw new UserError(invalid)
  return { readyAt: now() + amount * units[unit], rest }
}

export function reminderTime(readyAt) {
  const date = new Date(readyAt)
  const day = date.getFullYear() + '年' + (date.getMonth() + 1) + '月' + date.getDate() + '日'
  const clock = date.toTimeString().slice(0, date.getSeconds() ? 8 : 5)
  return day + ' ' + clock
}

export function confirmation(job) {
  return '我会在 ' + reminderTime(job.readyAt) + ' 提醒你「' + job.input.text + '」。编号 ' + job.id.slice(0, 8)
}
