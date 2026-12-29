// Keep the bounds of the answer, not its text. A follow-up can then re-read
// the same person's records after midnight or a restart.
export function activityRange(time, at) {
  const date = new Date(at)
  if (time === '今天') return { since: date.setHours(0, 0, 0, 0), before: at + 1 }
  if (time !== '昨天' && time !== '昨晚') return { since: 0, before: at + 1 }
  const before = date.setHours(0, 0, 0, 0)
  date.setDate(date.getDate() - 1)
  return { since: date.setHours(time === '昨晚' ? 17 : 0), before }
}

export function townMemory({ home, town, owner, role, text, id, now, previous }) {
  const residents = home.residents(owner)
  const activity = text.match(/^(最近|昨天|昨晚|今天)?(我们|你们?)?(俩)?(最近|昨天|昨晚|今天)?(?:后来)?(一起)?([做干]了什么|干嘛了|在干嘛|有(?:哪些|什么)共同记录)[？?。]?$/u)
  const time = activity?.[1] || activity?.[4]
  if (text !== '/小屋' && !time) return town.respond(owner, residents, role, text, id, previous)

  const shared = !!activity && (activity[2]?.endsWith('们') || !!activity[3] || !!activity[5] || activity[6].endsWith('共同记录'))
  const range = activityRange(time, now())
  const events = home.eventsFor(owner, role, { ...range, shared })
    .concat(town.eventsFor(owner, residents, role, range)).sort((a, b) => b.at - a.at).slice(0, 3)
  const reply = events.map(e => new Date(e.at).toLocaleString('zh-CN') + '　' + e.text).join('\n') || '还没有我的活动记录。'
  return { reply, focus: { kind: 'town', ...range } }
}
