import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createMemory } from '../knowledge/memory.mjs'

async function setup(t, online = true) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const profile = online ? { defaultModel: 'test', models: { test: {} } } : {}
  const app = await compose(db, { users: { me: profile } }, {
    generate(_, input) { calls.push(input); return '模型回复' },
  })
  t.after(async () => { await app.stop(); db.close() })
  return {
    db, calls,
    chat: async (text, role = 'yu') => (await app.handle('me', 'chat', { role, text })).reply,
    facts: (role = 'yu') => app.state('me').facts[role],
  }
}

for (const text of [
  '晚上喝咖啡，会影响睡眠吗？',
  '运动后喝什么比较好？',
  '把下面的话翻译成英文：我喜欢喝咖啡，晚上喝绿茶。',
  '她说：“以后晚上喝牛奶，咖啡留到早上。”',
  '以后晚上喝牛奶，帮我润色这句话。',
  '我想喝牛奶。',
  '我晚上改喝牛奶好吗？',
  '以后晚上喝牛奶，晚上改喝红茶。',
  '把晚上饮品改成英文吧。',
  '记住我的生日是五月十日对吧',
  '记住我的生日是不是五月十日',
  '记住我的生日是几月几日',
]) {
  test('keeps the full request as chat without editing personal facts: ' + text, async t => {
    const { chat, calls, facts } = await setup(t)
    await chat('以后晚上喝绿茶')
    const before = facts()
    assert.equal(await chat(text), '模型回复')
    assert.deepEqual(calls.map(c => c.text), [text])
    assert.deepEqual(facts(), before)
  })
}

test('a legacy drink alias cannot turn advice into a preference answer without a model', async t => {
  const { chat, db } = await setup(t, false)
  createMemory(db).put('me', 'yu', { key: '晚上饮品', value: '绿茶', terms: ['饮品', '偏好', '喝什么'] })
  assert.doesNotMatch(await chat('运动后喝什么比较好？'), /绿茶|晚上饮品/)
  assert.match(await chat('我晚上喝什么？'), /绿茶/)
})

test('explicit facts, exact named edits and forgetting use real scoped records without model calls', async t => {
  const { chat, calls, facts } = await setup(t)
  await chat('记住我的生日是五月十日。')
  assert.match(await chat('/查 生日'), /五月十日/)
  await chat('/记住 集合地点=南门', 'xia')
  await chat('/记住 集合地点=北门')
  await chat('/记住 集合地点备选=西门')
  assert.match(await chat('把集合地点改成东门吧。'), /集合地点.*东门/)
  assert.match(await chat('/查 集合地点'), /东门/)
  assert.match(await chat('忘记集合地点吧。'), /移除|忘记/)
  assert.match(await chat('/查 集合地点'), /没有找到/)
  assert.match(await chat('把集合地点改成南门吧。'), /没找到/)
  assert.match(await chat('忘记集合地点吧。'), /没找到/)
  assert.deepEqual(facts().map(f => f.value), ['西门', '五月十日'])
  assert.deepEqual(facts('xia').map(f => f.value), ['南门'])
  assert.equal(calls.length, 0)
})

test('confirmation preserves provenance, version and context, questions and quotes cannot change it', async t => {
  const { chat, calls, facts } = await setup(t)
  await chat('记住我的生日是五月十日')
  await chat('以后晚上喝绿茶')
  const before = facts()
  assert.equal(before.length, 2)
  await chat('请帮我选一份礼物')
  await chat('记住我的生日是五月十日')
  await chat('以后晚上喝绿茶')
  const prompts = ['你记住我的生日是五月十日了吗？', '把生日改成六月一日吗？', '“忘记生日吧。”', '记住我的生日是哪一天？']
  for (const prompt of prompts) await chat(prompt)
  assert.deepEqual(facts(), before)
  assert.deepEqual(calls.map(c => c.text), ['请帮我选一份礼物', ...prompts])
  assert.equal(calls[1].history[0].content, '请帮我选一份礼物')
})

test('a short correction cannot create a preference without a unique recent drink', async t => {
  const { chat, calls, facts } = await setup(t)
  assert.match(await chat('改成红茶吧'), /哪一杯/)
  assert.deepEqual(facts(), [])
  assert.equal(calls.length, 0)
})
