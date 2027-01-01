import { drinkFor, drinkKey } from './knowledge/preferences.mjs'

// A virtual day needs three wake-ups, independent of the number of residents.
// When the service was offline, only the current slot can be resumed.
export function startLife({ owners, home, memory, now = Date.now }) {
  const hours = [8, 12, 17]
  let timer
  function advance() {
    const date = new Date(now())
    const hour = hours.findLast(h => h <= date.getHours())
    if (hour !== undefined) {
      const start = new Date(date).setHours(hour, 0, 0, 0)
      const key = drinkKey(start)
      for (const owner of owners) {
        for (const { id, name } of home.residents(owner)) {
          const fact = drinkFor(memory, owner, id, key)
          if (!fact || Date.parse(fact.updatedAt) > start || home.actedSince(owner, id, start)) continue
          home.record(owner, id, 'routine', name + ' 记得你的习惯，给你留了一杯' + fact.value + '。')
        }
      }
    }
    const next = hours.find(h => h > date.getHours()) ?? 24 + hours[0]
    const due = new Date(date).setHours(next, 0, 0, 0)
    timer = setTimeout(advance, due - date.getTime())
  }
  advance()
  return () => clearTimeout(timer)
}
