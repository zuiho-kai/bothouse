import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { compose } from '../app.mjs'
import { createTown } from '../town.mjs'

test('两位新住户都能从桌宠问起那次小聚，下一句普通聊天不带手记', async () => {
  using db = new DatabaseSync(':memory:')
  let clock = +new Date(2026, 11, 18, 18)
  const calls = []
  const me = { models: { fixture: {} }, defaultModel: 'fixture' }
  const app = await compose(db, { users: { me }, life: false }, {
    now: () => clock,
    generate(_, input) { calls.push(input); return '普通回复' },
  })
  const move = name => app.handle('me', 'roles', { name, description: '爱听爵士乐' })
  const ask = async (role, text) => (await app.handle('me', 'chat', { role, text, source: 'pet' })).reply
  const a = await move('花+茶')
  const b = await move('阿青')
  const c = await move('阿青山')
  await app.handle('me', 'town', { resident: a.id, action: 'visit', partner: b.id })
  clock += 60_000
  const event = app.state('me').town.journal[0]
  assert.equal(event.action, 'meet')
  assert.ok((await ask(b.id, '今天在小镇做了什么？')).includes(event.text))
  assert.ok((await ask(b.id, '你和花+茶在咖啡馆吃了什么？')).includes(event.text))
  assert.ok((await ask(a.id, '你们一起吃过什么？')).includes(event.text))
  clock += 14 * 3600_000
  assert.ok((await ask(a.id, '昨天和阿青一起吃了什么？')).includes(event.text))
  assert.ok((await ask(b.id, '你昨晚跟花+茶做了啥呀？')).includes(event.text))
  assert.ok((await ask(a.id, '昨天你们俩一起做了什么？')).includes(event.text))
  assert.ok((await ask(b.id, '最近你们一起干了什么？')).includes(event.text))
  assert.ok(!(await ask(c.id, '昨天你们做了什么？')).includes(event.text))
  assert.match(await ask(a.id, '昨天和阿青山一起吃了什么？'), /没有/)
  assert.match(await ask(c.id, '昨天和阿青一起吃了什么？'), /没有/)
  assert.equal(calls.length, 0)
  assert.equal(await ask(b.id, '写一首关于春天的诗'), '普通回复')
  assert.equal(calls.length, 1)
  assert.deepEqual(calls[0].history, [])
  assert.deepEqual(calls[0].facts, [])
  assert.ok(!JSON.stringify(calls[0]).includes(event.text))
})

const people = [{ id: 'a', name: '梨' }, { id: 'b', name: '苏' }, { id: 'c', name: '冬' }]

test('离线小聚按完成时间归属日期，只能查自己的共同手记，未成行不计入', () => {
  using db = new DatabaseSync(':memory:')
  const midnight = +new Date(2026, 11, 19)
  let clock = midnight - 60_000
  const town = createTown(db, () => clock)
  const visit = partner => town.act('me', people, { resident: 'a', action: 'visit', partner })
  visit('b')
  clock = midnight + 1000
  const entries = (role, options, owner = 'me') => town.eventsFor(owner, people, role, options)
  const [met] = entries('b')
  assert.equal(met.at, midnight)
  assert.deepEqual(met.participants, ['a', 'b'])
  assert.deepEqual(entries('a', { since: midnight }), [met])
  assert.deepEqual(entries('a', { before: midnight }), [])
  assert.deepEqual(entries('b', {}, 'other'), [])
  assert.deepEqual(entries('c'), [])
  visit('c')
  town.act('me', people, { resident: 'c', action: 'home' })
  clock += 60_000
  assert.deepEqual(entries('a'), [met])
  assert.deepEqual(entries('c'), [])
  visit('c')
  clock += 60_000
  const say = text => town.speak('me', people, 'a', text)
  assert.ok(say('上次和苏在咖啡馆做了什么？').includes(met.text))
  assert.match(say('昨天跟苏一起做了什么？'), /没有/)
  assert.match(say('你跟冬一起吃了啥？'), /冬/)
  assert.equal(entries('a', { limit: 1 })[0].text, entries('c')[0].text)
  const before = town.snapshot('me', people)
  for (const text of ['你吃了什么水果？', '你今天做了什么工作？', '明天和苏一起吃什么？',
    '翻译“你和苏在咖啡馆吃了什么？”', '我和苏一起吃了什么？', '和陌生人一起吃了什么？'])
    assert.equal(say(text), null, text)
  assert.deepEqual(town.snapshot('me', people), before)
})

test('同伴多次见面后按指定日期和双方身份回忆，不拿最新一条顶替', () => {
  using db = new DatabaseSync(':memory:')
  let clock = +new Date(2026, 11, 18, 13)
  const town = createTown(db, () => clock)
  const meet = () => {
    town.act('me', people, { resident: 'b', action: 'visit', partner: 'a' })
    clock += 60_000
    return town.snapshot('me', people).journal[0].text
  }
  const first = meet()
  clock += 24 * 3600_000
  const second = meet()
  const say = text => town.speak('me', people, 'a', text)
  assert.notEqual(first, second)
  assert.ok(say('你和苏昨天一起吃了什么？').includes(first))
  assert.ok(say('今天跟苏在咖啡馆做了什么？').includes(second))
  assert.ok(say('跟苏一起吃过什么？').includes(first))
  assert.match(say('昨晚和苏在咖啡馆做了什么？'), /没有/)
  const more = [...people, { id: 'd', name: '苏昨天' }]
  assert.match(town.speak('me', more, 'a', '昨天和苏昨天一起吃了什么？'), /没有/)
  const renamed = people.map(r => r.id === 'b' ? { ...r, name: '微风' } : r)
  assert.ok(town.speak('me', renamed, 'a', '昨天和微风做了什么？').includes(first))
})
