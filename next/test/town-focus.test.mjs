import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { createHome } from '../home.mjs'
import { createTown } from '../town.mjs'
import { townMemory } from '../town-memory.mjs'

function household(db) {
  let at = +new Date(2026, 11, 18, 18)
  const now = () => at
  const home = createHome(db, now)
  const town = createTown(db, now)
  for (const owner of ['me', 'other']) home.init(owner)
  const { id } = home.moveIn('me', { name: '木棉', description: '喜欢画风景' })
  const residents = home.residents('me')
  return {
    home, id,
    ask: (text, previous, role = 'gpt', owner = 'me') => townMemory({ home, town, text, previous, role, owner, now }),
    advance: hours => { at += hours * 3_600_000 },
    meet(partner = id) {
      town.act('me', residents, { resident: 'gpt', action: 'visit', partner })
      at += 60_000
      return town.snapshot('me', residents).journal[0].text
    },
  }
}

test('问昨天一起做了什么只查共同经历，换语序或隔日重读也不会追到今天的小聚', () => {
  using db = new DatabaseSync(':memory:')
  const h = household(db)
  const first = h.meet()
  h.advance(1)
  const note = '一起看了黄昏的云'
  h.home.album('me', [h.id, 'gpt'], note)
  h.advance(1)
  for (let n = 0; n < 3; n++) h.home.record('me', 'gpt', 'tea', '泡茶')
  h.advance(13)
  const second = h.meet()
  assert.notEqual(first, second)
  for (const q of ['昨天你们俩一起做了什么？', '你们昨天做了什么？', '你们俩昨晚干嘛了？']) {
    const { reply, focus } = h.ask(q)
    assert.ok(reply.includes(first) && reply.includes(note), q)
    assert.ok(!reply.includes(second) && !reply.includes('泡茶'), q)
    assert.equal(focus.kind, 'town')
    assert.ok(!JSON.stringify(focus).includes(first))
    for (const follow of ['那你们吃了什么？', '你们吃了什么？']) {
      const answer = h.ask(follow, JSON.parse(JSON.stringify(focus))).reply
      assert.ok(answer.includes(first) && !answer.includes(second), follow)
    }
    assert.ok(h.ask('你们今天做了什么？', focus).reply.includes(second))
  }
  assert.match(h.ask('昨天你做了什么？').reply, /泡茶/)
  assert.ok(h.ask('最近我们一起做了什么？').reply.includes(note))
  assert.ok(h.ask('最近我们有什么共同记录？').reply.includes(note))
  assert.ok(h.ask('/小屋').reply.includes(second))
  const { focus } = h.ask('昨天你们做了什么？', undefined, h.id)
  h.advance(24)
  assert.ok(h.ask('那你们吃了什么？', focus, h.id).reply.includes(first))
  assert.match(h.ask('那你们吃了什么？', focus, 'deepseek').reply, /没有/)
  assert.match(h.ask('那你们吃了什么？', focus, 'gpt', 'other').reply, /没有/)
})

test('指名同伴的追问保留双方和日期，新话题、命令和引用不会继承那次小聚', () => {
  using db = new DatabaseSync(':memory:')
  const h = household(db)
  const first = h.meet()
  const different = h.meet('claude')
  h.advance(14)
  const later = h.meet()
  const { focus } = h.ask('你昨天和木棉一起做了什么？')
  const answer = h.ask('那你们吃了什么？', focus)
  assert.ok(answer.reply.includes(first))
  assert.ok(!answer.reply.includes(different) && !answer.reply.includes(later))
  assert.ok(h.ask('那和Claude一起做了什么？', focus).reply.includes(different))
  assert.equal(h.ask('那你们吃了什么？'), undefined)
  for (const text of ['那去钓鱼', '翻译“你们昨天做了什么？”', '你们昨天做了什么工作？', '今天几点开会？'])
    assert.equal(h.ask(text, focus), undefined, text)
  assert.match(h.ask('你吃了什么？', focus).reply, /没做过饭/)
  assert.match(h.ask('你在哪里？', focus).reply, /家/)
  assert.match(h.ask('去钓鱼', focus).reply, /钓鱼/)
})
