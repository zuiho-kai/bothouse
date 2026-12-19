import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { createTown } from '../town.mjs'
import { start } from '../start.mjs'

const roles = [{ id: 'a', name: '明月' }, { id: 'b', name: '清风' }]

function house(t) {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  let now = +new Date(2026, 11, 16, 23, 58, 30)
  const town = createTown(db, () => now)
  return {
    db, now: () => now,
    advance: seconds => { now += seconds * 1000 },
    read: () => town.snapshot('me', roles),
    act: (action, args = {}) => town.act('me', roles, { resident: 'a', action, ...args }),
    say: (text, resident = 'a') => town.speak('me', roles, resident, text),
  }
}

test('行程问答区分预计和实际到家时间，跨午夜也不把出发当成归来', t => {
  const h = house(t)
  h.say('去旅行')
  assert.match(h.say('什么时候回来？'), /还有3分钟。/)
  h.advance(30)
  const before = h.read()
  for (const question of ['你几点到家？', '你什么时候回来？', '还有多久回来？', '你回来了吗？', '你在做什么？'])
    assert.match(h.say(question), /白沙湾.*预计.*2026-12-17 00:01:30.*2分钟30秒/, question)
  assert.deepEqual(h.read(), before)
  assert.equal(h.say('什么时候到家？', 'b'), '清风在家里。')
  h.advance(150)
  assert.match(h.say('你回来了吗？'), /00:01:30.*到家/)
  assert.equal(h.read().residents[0].cards.length, 1)
  h.act('travel')
  h.advance(15)
  h.say('回家')
  assert.match(h.say('你什么时候回来的？'), /00:01:45.*到家/)
  assert.equal(h.read().residents[0].cards.length, 1)
})

test('在湖边散步没有收竿计划，散步回家才有到家时刻', t => {
  const h = house(t)
  h.read()
  h.advance(90 + 17 * 3600)
  assert.match(h.say('你在哪里？'), /湖边.*没有安排/)
  assert.match(h.say('什么时候能收竿？'), /没有在钓鱼/)
  assert.equal(h.say('钓什么鱼？'), null)
  h.advance(4 * 3600)
  assert.match(h.say('你几点到家的？'), /21:00:00.*到家/)
})

test('手记按发生顺序讲完同一次小聚，两人都能查到回家时间', t => {
  const h = house(t)
  h.act('visit', { partner: 'b' })
  assert.match(h.say('你在哪里？', 'b'), /和明月喝咖啡.*23:59:30/)
  h.advance(60)
  for (const id of ['a','b']) {
    assert.match(h.say('今天的小镇手记', id), /^23:58:30 .*约了.*\n23:59:30 .*第1次小聚/)
    assert.match(h.say('你到家了吗？', id), /23:59:30.*到家/)
  }
  assert.equal(h.read().journal[0].action, 'meet')
})

test('问钓到什么跟随这次收竿，卖掉或做饭后只有库存会清空', t => {
  const h = house(t)
  h.act('fish')
  h.advance(4)
  assert.match(h.say('什么时候能收竿？'), /6秒.*提前收竿/)
  h.advance(6)
  assert.match(h.say('钓到了吗？'), /还没收竿.*可以提前收竿/)
  h.advance(50)
  const [fish] = h.read().residents[0].fish
  h.act('sell', { item: fish.name })
  h.act('cook', { item: fish.name })
  for (const q of ['钓了几条鱼？','你钓到了什么鱼？','刚才钓到了什么？'])
    assert.ok(h.say(q).includes('2条' + fish.name), q)
  assert.match(h.say('鱼篓里有什么？'), /没有/)
  h.act('fish')
  assert.match(h.say('钓到了什么鱼？'), /还没收竿/)
  assert.ok(h.say('上次钓到了什么鱼？').includes('2条' + fish.name))
  assert.equal(h.read().residents[0].activity.action, 'fish')
  h.say('提前收竿')
  assert.match(h.say('钓了几条鱼？'), /空手/)
  assert.match(h.say('今天钓了几条鱼？'), /2条.*\n.*空手/)
  h.advance(30)
  assert.match(h.say('今天钓了几条鱼？'), /今天还没有收竿记录/)
  assert.match(h.say('上次钓了几条鱼？'), /空手/)
})

test('刚才回答最近一次实际收获，跨天、吃掉、空竿和其他住户都不会混在一起', t => {
  const h = house(t)
  h.act('plant')
  h.act('fish')
  h.advance(60)
  const fish = h.read().residents[0].fish[0].name
  h.advance(61)
  assert.ok(h.say('你刚才收获了什么？').includes(fish))
  assert.match(h.say('刚才有什么收获？', 'b'), /没有/)
  h.act('harvest')
  const crop = h.read().residents[0].crops[0].name
  assert.match(h.say('做顿饭'), /选/)
  h.act('cook', { item: crop })
  const recent = h.say('刚才收获了什么？')
  assert.ok(recent.includes(crop) && !recent.includes(fish))
  assert.ok(h.say('刚才钓到了什么鱼？').includes(fish))
  assert.ok(!h.say('我的收获有哪些？').includes(crop))
  h.act('fish')
  h.act('reel')
  assert.match(h.say('刚才钓到了什么？'), /空手/)
  assert.ok(h.say('刚才收了什么菜？').includes(crop))
})

test('一条鱼只能吃或卖一次，满腹不会阻止旅行，过期只改变一次轮询版本', t => {
  const h = house(t)
  h.act('fish')
  h.advance(60)
  const item = h.read().residents[0].fish[0].name
  const meal = h.act('cook', { item, requestId: 'cook1' }).residents[0].meal
  assert.equal(meal.ingredient, item)
  assert.equal(meal.full, true)
  assert.equal(meal.until, h.now() + 14400000)
  assert.equal(h.act('cook', { item, requestId: 'cook1' }).residents[0].fish[0].count, 1)
  assert.throws(() => h.act('cook', { item: '不存在', requestId: 'cook1' }), /请求编号/)
  h.act('travel')
  assert.throws(() => h.act('sell', { item }), /正在/)
  h.advance(180)
  h.act('sell', { item })
  assert.throws(() => h.act('cook', { item }), /没有/)
  assert.equal(h.read().residents[0].coins, 6)
  h.advance(4 * 3600 - 181)
  const before = h.read()
  assert.equal(before.residents[0].meal.full, true)
  h.advance(1)
  const after = h.read()
  assert.equal(after.residents[0].meal.full, false)
  assert.notEqual(before.version, after.version)
  assert.deepEqual(after, h.read())
  assert.equal(h.act('fish').residents[0].place, 'fish')
})

test('卖鱼和菜能攒钱，心愿只扣一次，取消和无效输入不会扣款', t => {
  const h = house(t)
  const goal = { name: '一把旅行伞', target: 10, requestId: 'umbrella' }
  const before = h.read()
  for (const target of [0, 1.2, 10000, '5']) assert.throws(() => h.act('goal', { ...goal, target }), /整数/)
  for (const name of [' ', '伞'.repeat(25)]) assert.throws(() => h.act('goal', { ...goal, name }), /心愿/)
  assert.deepEqual(h.read(), before)
  h.act('goal', goal)
  assert.throws(() => h.act('goal', { ...goal, target: 8 }), /请求编号/)
  h.act('plant')
  h.act('fish')
  h.advance(120)
  const { fish, crops } = h.act('harvest').residents[0]
  const sell = { item: fish[0].name, requestId: 'sell-fish' }
  h.act('sell', sell)
  assert.equal(h.act('sell', sell).residents[0].coins, 6)
  assert.throws(() => h.act('sell', { ...sell, item: crops[0].name }), /请求编号/)
  assert.throws(() => h.act('redeem'), /还差4枚/)
  assert.equal(h.read().residents[0].goal.done, false)
  assert.match(h.say('卖掉' + crops[0].name), /收到4枚/)
  assert.match(h.say('我的小镇币'), /10枚.*一把旅行伞.*攒够/)
  assert.equal(h.read().residents[0].goal.done, true)
  const paid = h.act('redeem', { requestId: 'paid' })
  assert.deepEqual(h.act('redeem', { requestId: 'paid' }), paid)
  assert.throws(() => h.act('redeem'), /还没有/)
  assert.deepEqual(paid.residents[0].lastRedeemed, { name: goal.name, target: 10, at: h.now() })
  assert.equal(paid.residents[0].coins, 0)
  assert.equal(paid.residents[0].goal, null)
  assert.equal(paid.journal.filter(e => e.action === 'redeem').length, 1)
  h.act('sell', { item: fish[0].name })
  h.act('goal', { name: '去海边', target: 12 })
  assert.equal(h.act('clear-goal').residents[0].coins, 6)
  assert.equal(h.read().residents[0].goal, null)
})

test('旧存档里的旅行离线到站后只领一张卡，提前回家没有卡，旧库存和手记不变', t => {
  const h = house(t)
  h.act('travel')
  h.advance(179)
  assert.deepEqual(h.act('home').residents[0].cards, [])
  h.act('fish')
  h.advance(60)
  const { fish, activity } = h.act('travel').residents[0]
  const stored = h.db.prepare('SELECT data FROM town_state WHERE owner=?').get('me')
  const legacy = JSON.parse(stored.data).map(([id, { cards, coins, goal, meal, lastRedeemed, ...original }]) => [id, original])
  h.db.prepare('UPDATE town_state SET data=? WHERE owner=?').run(JSON.stringify(legacy), 'me')
  h.advance(179)
  assert.deepEqual(h.read().residents[0].cards, [])
  h.advance(601)
  const resumed = createTown(h.db, h.now)
  const state = resumed.snapshot('me', roles)
  const actor = state.residents[0]
  assert.deepEqual(actor.fish, fish)
  assert.equal(actor.coins, 0)
  assert.equal(actor.goal, null)
  assert.equal(actor.meal, null)
  assert.equal(actor.lastRedeemed, null)
  assert.deepEqual(actor.souvenirs, [{ name: activity.gift, count: 1 }])
  assert.equal(actor.cards.length, 1)
  const [card] = actor.cards
  assert.equal(card.at, activity.dueAt)
  assert.equal(card.destination, activity.destination)
  assert.equal(card.gift, activity.gift)
  assert.ok(card.text.length > 12 && h.say('看看明信片').includes(card.text))
  assert.ok(h.say('刚才带回了什么？').includes(card.gift))
  assert.ok(h.say('刚才钓到了什么？').includes(fish[0].name))
  assert.deepEqual(h.read(), state)
  for (let i = 0; i < 12; i++) {
    h.act('travel')
    h.advance(180)
  }
  const { cards } = h.read().residents[0]
  assert.equal(cards.length, 12)
  assert.equal(cards[0].at, h.now())
  assert.ok(cards.every(c => c.text && c.at > card.at))
})

test('聊天不会把引用、否定或询问当成做饭和卖出', t => {
  const h = house(t)
  h.act('fish')
  h.advance(60)
  const before = h.read()
  const item = before.residents[0].fish[0].name
  for (const s of ['不做饭', '提醒我做饭', '做顿饭？', '下厨吗？', '翻译“卖掉' + item + '”',
    '别卖' + item, '卖掉' + item + '？', '币', '用银行卡做饭']) assert.equal(h.say(s), null, s)
  assert.deepEqual(h.read(), before)
  assert.match(h.say('请用' + item + '做饭吧'), /吃得饱饱/)
  assert.match(h.say('吃饱了吗？'), /香煎.*很饱/)
  assert.ok(h.say('刚才有啥收获？').includes(item))
  assert.ok(h.say('刚刚钓到了啥？').includes(item))
})


test('HTTP 和聊天使用登录账号的实际手记、库存、钱包和明信片', async t => {
  let clock = +new Date(2026, 11, 16, 9)
  const users = { a: { webToken: 'synthetic-town-alice' }, b: { webToken: 'synthetic-town-bob' } }
  const api = await start({ port: 0, now: () => clock, config: { life: false, users } })
  t.after(() => api.close())
  async function request(owner, path, body, status = 200) {
    const headers = { 'Content-Type': 'application/json' }
    if (owner) headers.Authorization = 'Bearer ' + users[owner].webToken
    const res = await fetch(api.url + '/api/' + path, {
      headers, method: body ? 'POST' : 'GET', body: JSON.stringify(body),
    })
    const data = await res.json()
    assert.equal(res.status, status, path + ' ' + (data.error ?? ''))
    return data
  }
  const resident = 'claude'
  const action = (owner, action, extra, status) => request(owner, 'town', { resident, action, ...extra }, status)
  const read = async owner => (await request(owner, 'state')).town
  const ask = async (owner, text) => (await request(owner, 'chat', { role: resident, text })).reply
  await action(null, 'fish', {}, 401)
  await action('a', 'fish', { requestId: 'same' })
  clock += 60_000
  const state = await read('a')
  const item = state.residents.find(r => r.id === resident).fish[0].name
  assert.ok((await ask('a', '刚才收获了什么？')).includes(item))
  assert.match(await ask('b', '刚才收获了什么？'), /没有/)
  await action('b', 'sell', { owner: 'a', item }, 400)
  assert.deepEqual(await read('a'), state)
  await action('a', 'sell', { item })
  await action('a', 'goal', { name: '玻璃花房', target: 9 })
  await action('a', 'travel')
  clock += 180_000
  const [card] = (await read('a')).residents.find(r => r.id === resident).cards
  assert.ok((await ask('a', '旅行明信片')).includes(card.text))
  assert.match(await ask('a', '小镇币'), /6枚.*玻璃花房.*还差3枚/)
  assert.match(await ask('a', '/小镇 做顿饭'), /吃得饱饱/)
  assert.match(await ask('b', '旅行明信片'), /还没/)
  assert.match(await ask('b', '小镇币'), /0枚.*还没有/)
  assert.deepEqual((await read('b')).journal, [])
  await action('b', 'goal', { owner: 'a', name: '旅行箱', target: 20, requestId: 'same' })
  assert.match(await ask('b', '小镇币'), /旅行箱/)
  assert.match(await ask('a', '小镇币'), /玻璃花房/)
})
