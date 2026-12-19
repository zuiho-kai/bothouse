import assert from 'node:assert/strict'
import { unlinkSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createTown } from '../town.mjs'

const people = [{ id: 'xia', name: '小夏' }, { id: 'yu', name: '小雨' }]
const local = (day, hour, min = 0) => +new Date(2026, 11, day, hour, min)

function setup(t, at = local(16, 9), path = ':memory:') {
  let clock = at
  let db = new DatabaseSync(path)
  let town = createTown(db, () => clock)
  t.after(() => {
    db.close()
    if (path !== ':memory:') unlinkSync(path)
  })
  return {
    snapshot: (owner = 'me', group = people) => town.snapshot(owner, group),
    act: (action, resident = 'xia', args = {}, owner = 'me') => town.act(owner, people, { resident, action, ...args }),
    say: (text, resident = 'xia') => town.speak('me', people, resident, text),
    advance: ms => { clock += ms },
    restart() {
      db.close()
      db = new DatabaseSync(path)
      town = createTown(db, () => clock)
    },
  }
}

test('a real database settles offline work at the due time once and keeps poll versions stable', t => {
  const path = join(tmpdir(), 'bh-town-' + randomUUID() + '.sqlite')
  const start = local(16, 9)
  const h = setup(t, start, path)
  const first = h.act('fish', 'xia', { requestId: 'cast' })
  h.advance(5000)
  assert.equal(h.snapshot().version, first.version)
  assert.deepEqual(h.snapshot().residents[0].fish, [])
  h.advance(90000)
  h.restart()
  const state = h.snapshot()
  assert.equal(state.journal[0].at, start + 60000)
  assert.equal(state.residents[0].activity, null)
  assert.equal(state.residents[0].fish[0].count, 2)
  assert.equal(state.journal.length, 2)
  assert.notEqual(state.version, first.version)
  assert.equal(h.act('fish', 'xia', { requestId: 'cast' }).version, state.version)
  assert.throws(() => h.act('travel', 'xia', { requestId: 'cast' }), /请求/)
  assert.deepEqual(h.snapshot(), state)
})

test('reeling early takes only earned fish, never a second automatic reward', t => {
  const h = setup(t)
  h.act('fish')
  h.advance(9000)
  assert.deepEqual(h.act('reel').residents[0].fish, [])
  h.act('fish')
  h.advance(10000)
  const reeled = h.act('reel', 'xia', { requestId: 'pull' })
  assert.equal(reeled.residents[0].fish[0].count, 1)
  h.advance(90000)
  assert.equal(h.act('reel', 'xia', { requestId: 'pull' }).version, reeled.version)
  assert.equal(h.snapshot().residents[0].fish[0].count, 1)
})

test('a garden grows while its owner travels, and ripe crops need a single harvest', t => {
  const h = setup(t)
  const seed = h.act('plant').residents[0].plant
  assert.equal(seed.ready, false)
  assert.throws(() => h.act('plant'), /已|先/)
  assert.throws(() => h.act('harvest'), /熟/)
  h.act('travel')
  h.advance(120000)
  const ripe = h.snapshot()
  assert.equal(ripe.residents[0].plant.ready, true)
  assert.equal(ripe.residents[0].place, 'station')
  assert.equal(ripe.residents[0].crops.length, 0)
  assert.throws(() => h.act('harvest'), /先|正在/)
  h.advance(60000)
  const result = h.act('harvest')
  assert.equal(result.residents[0].plant, null)
  assert.equal(result.residents[0].crops[0].name, seed.name)
  assert.equal(result.residents[0].souvenirs[0].count, 1)
  assert.throws(() => h.act('harvest'), /种/)
  assert.equal(result.journal.filter(e => e.action === 'ripe').length, 1)
  assert.equal(h.snapshot().version, result.version)
})

test('visits reserve both residents and either can leave, only completed visits count', t => {
  const h = setup(t)
  assert.throws(() => h.act('visit', 'xia', { partner: 'xia' }), /自己|另一/)
  assert.throws(() => h.act('visit', 'xia', { partner: 'missing' }), /住户/)
  const visit = h.act('visit', 'yu', { partner: 'xia' })
  assert.ok(visit.residents.every(r => r.activity?.action === 'visit' && r.place === 'cafe'))
  assert.throws(() => h.act('fish'), /先|正在/)
  assert.equal(h.act('home').residents[1].activity, null)
  h.advance(61000)
  assert.deepEqual(h.snapshot().residents[1].friends, [])
  assert.match(h.say('和小雨一起去咖啡馆'), /小夏.*小雨/)
  h.advance(60000)
  const met = h.snapshot()
  assert.equal(met.journal[0].resident, 'xia')
  assert.equal(met.journal[0].trigger, 'chat')
  assert.deepEqual(met.journal[0].participants, ['xia', 'yu'])
  assert.equal(met.residents[0].friends[0].count, 1)
  assert.equal(met.residents[1].friends[0].name, '小夏')
  assert.match(h.say('今天的手记', 'yu'), /小夏.*小雨/)
})

test('ordinary chat uses only the speaker’s real inventory and never acts on questions or quotations', t => {
  const h = setup(t)
  const before = h.snapshot()
  for (const s of ['别去钓鱼', '去钓鱼吗？', '翻译“去钓鱼”', '提醒我去钓鱼', '明天去旅行', '告诉我怎么种菜', '去钓鱼，先别做', '我想看看旅行攻略'])
    assert.equal(h.say(s), null, s)
  assert.deepEqual(h.snapshot(), before)
  assert.match(h.say('去钓鱼吧'), /小夏.*钓/)
  h.advance(61000)
  const state = h.snapshot()
  const item = state.residents[0].fish[0]
  assert.ok(h.say('我的收获有哪些？').includes(item.name))
  assert.ok(!h.say('我的收获有哪些？', 'yu').includes(item.name))
  assert.ok(h.say('鱼篓里有什么？').includes(item.name))
  assert.equal(h.snapshot().version, state.version)
  assert.throws(() => h.act('fish', 'not-here'), /住户/)
  assert.equal(h.snapshot('other').journal.length, 0)
  assert.deepEqual(h.snapshot('other').residents[0].fish, [])
  assert.equal(h.snapshot().version, state.version)
})

test('autonomous walks skip occupied residents and long absences never mint a backlog of rewards', t => {
  const h = setup(t, local(16, 7, 59))
  h.act('travel')
  h.advance(60000)
  const morning = h.snapshot()
  assert.equal(morning.journal[0].trigger, 'auto')
  assert.equal(morning.journal[0].resident, 'yu')
  assert.equal(morning.residents[0].place, 'station')
  assert.deepEqual(h.snapshot(), morning)
  h.advance(12 * 86_400_000 + 14 * 3600_000)
  const later = h.snapshot()
  assert.equal(later.date, '2026-12-28')
  assert.equal(later.journal.length, 4)
  assert.ok(later.journal.every(e => e.trigger === 'auto' && e.at >= local(28, 0)))
  assert.equal(later.residents[0].souvenirs[0].count, 1)
  assert.deepEqual(later.residents[1].souvenirs, [])
  assert.deepEqual(h.snapshot(), later)
})

test('wishes require the corresponding real outcome and reset at the local day boundary', t => {
  const h = setup(t, local(16, 23, 55))
  const wish = h.snapshot().residents[0].wish
  assert.equal(wish.done, false)
  const begun = h.act(wish.action, 'xia', { partner: 'yu' })
  assert.equal(begun.residents[0].wish.done, wish.action === 'plant')
  h.advance(180000)
  const fulfilled = h.snapshot()
  assert.equal(fulfilled.residents[0].wish.done, true)
  assert.match(h.say('今天的心愿'), /实现/)
  h.advance(120000)
  const tomorrow = h.snapshot()
  assert.notEqual(tomorrow.version, fulfilled.version)
  assert.equal(tomorrow.residents[0].wish.done, false)
  assert.deepEqual(tomorrow.journal, [])
})

test('replaying chat commands is scoped by owner and never steals another person’s resident', t => {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  let time = local(16, 18)
  const town = createTown(db, () => time)
  const first = town.speak('a', people, 'xia', '去钓鱼', 'same')
  const second = town.speak('b', people, 'xia', '去旅行', 'same')
  assert.match(second, /坐上了/)
  time += 120000
  assert.equal(town.speak('a', people, 'xia', '去钓鱼', 'same'), first)
  assert.equal(town.snapshot('a', people).journal.length, 2)
  const other = town.snapshot('b', people)
  assert.deepEqual(other.residents[0].fish, [])
  assert.equal(other.residents[0].activity.action, 'travel')
  assert.equal(other.journal.length, 1)
  assert.equal(town.speak('a', people, 'xia', '我晚上喝什么？'), null)
  assert.match(town.speak('a', people, 'xia', '看看我的鱼篓'), /× 2/)
  assert.match(town.speak('a', people, 'xia', '去种菜'), /种下了/)
  assert.match(town.speak('a', people, 'xia', '收菜'), /没成熟/)
  time += 120000
  assert.match(town.speak('a', people, 'xia', '收菜'), /收获了/)
  assert.equal(town.snapshot('b', people).residents[0].souvenirs[0].count, 1)
})

test('long trips can be interrupted and completed fish are not charged twice by a late reel', t => {
  const h = setup(t)
  h.act('travel')
  h.advance(10000)
  h.act('home')
  h.advance(180000)
  assert.deepEqual(h.snapshot().residents[0].souvenirs, [])
  h.act('fish')
  h.advance(60000)
  const state = h.act('reel')
  assert.equal(state.residents[0].fish[0].count, 2)
  assert.equal(state.journal.filter(e => e.action === 'reel').length, 1)
  assert.deepEqual(h.snapshot().residents, state.residents)
})

test('a new resident has no past routine, and polling an unchanged town performs no writes', t => {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  let at = local(16, 7)
  const town = createTown(db, () => at)
  town.snapshot('me', [people[0]])
  at = local(16, 18)
  const state = town.snapshot('me', people)
  assert.equal(state.journal.length, 3)
  assert.ok(state.journal.every(e => e.resident === 'xia'))
  const changes = () => db.prepare('SELECT total_changes() AS n').get().n
  const before = changes()
  for (let i = 0; i < 10; i++) {
    at += 2500
    assert.equal(town.snapshot('me', people).version, state.version)
  }
  assert.equal(changes(), before)
})

test('explicit chat dispatch targets the named resident and no one else', t => {
  const h = setup(t)
  assert.equal(h.say('让小雨去钓鱼吗？'), null)
  assert.equal(h.say('不要让小雨去钓鱼'), null)
  assert.match(h.say('请让小雨去钓鱼'), /小雨.*钓鱼/)
  assert.equal(h.snapshot().journal[0].resident, 'yu')
  assert.equal(h.snapshot().journal[0].trigger, 'chat')
  h.advance(60000)
  assert.match(h.say('我的收获有哪些？', 'yu'), /× 2/)
  assert.doesNotMatch(h.say('我的收获有哪些？'), /× 2/)
})
