import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const app = await compose(db, { life: false, users: { me: { models: { test: {} }, defaultModel: 'test' } } }, {
    generate(_, input) {
      calls.push(input)
      return input.sources?.[0]?.text ?? '普通对话'
    },
    fetchImpl: assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  const ask = async (text, role = 'gpt') => (await app.handle('me', 'chat', { role, text })).reply
  const forum = body => app.handle('me', 'forum', body)
  return { app, ask, forum, calls }
}

test('checking an old drink is a lookup for that period, never a new preference', async t => {
  const { ask, calls } = await setup(t)
  await ask('以后晚上喝绿茶，咖啡留到早上')
  await ask('晚上改喝牛奶')
  for (const text of ['我晚上还喝绿茶吗？', '今晚还是喝绿茶吗', '晚上喝的还是绿茶？']) {
    assert.match(await ask(text), /晚上饮品.*牛奶/, text)
  }
  assert.match(await ask('早上还喝绿茶吗？'), /早上饮品.*咖啡/)
  assert.doesNotMatch(await ask('我晚上还喝绿茶吗？', 'claude'), /牛奶|咖啡/)
  await ask('/忘记 晚上饮品')
  assert.match(await ask('我晚上还喝绿茶吗？'), /没有找到/)
  assert.equal(calls.length, 0)
  assert.equal(await ask('晚上还喝绿茶会影响睡眠吗？'), '普通对话')
  assert.equal(await ask('我晚上改喝绿茶好吗？'), '普通对话')
  assert.equal(calls.length, 2)
})

test('checking a former meeting place reopens the field instead of matching the old document', async t => {
  const { app, ask, forum, calls } = await setup(t)
  const topic = '湖畔读书会'
  await app.handle('me', 'save-document', { name: '安排.md', topic, text: '集合地点是杏花站。\n集合时间是九点。' })
  const { id } = await forum({ op: 'post', topic, title: '出行', text: '初稿' })
  await forum({ op: 'confirm', id, text: '集合地点是杏花站。' })
  await forum({ op: 'correct', id, text: '改在芦苇码头碰头。' })
  const checks = ['湖畔读书会还是在杏花站集合吗？', '我们还是在杏花站集合吗？', '湖畔读书会是在杏花站吗？',
    '湖畔读书会杏花站？', '湖畔读书会集合点在哪？', '湖畔读书会集合地点改到哪里了？']
  for (const text of checks) {
    assert.match(await ask(text), /芦苇码头/, text)
    const [prompt, reply] = app.state('me','gpt').messages.slice(-2)
    assert.deepEqual(reply.trace.pieces.map(s => [s.source, s.revision, s.sent]), [['forum', 2, false]])
    assert.doesNotMatch(JSON.stringify(reply), /杏花站|九点/)
    assert.equal(prompt.text, text)
    assert.equal(calls.length, 0)
  }
  await ask('湖畔读书会还是在杏花站集合吗？请用一句话回答。')
  assert.deepEqual(calls.at(-1).sources.map(s => [s.source, s.revision]), [['forum', 2]])
  assert.doesNotMatch(JSON.stringify(calls.at(-1).sources), /杏花站|九点/)
  assert.match(await ask('我们还是在杏花站集合吗？', 'claude'), /普通对话/)
  await forum({ op: 'expire', id })
  const count = calls.length
  for (const text of checks) assert.match(await ask(text), /过期/, text)
  assert.equal(calls.length, count)
  assert.match(await ask('湖畔读书会几点集合？'), /九点/)
  await app.handle('me', 'save-document', { name: '单独安排.md', topic: '冬至活动', text: '集合点是清溪商场。' })
  assert.match(await ask('冬至活动集合点在哪？'), /清溪商场/)
})

test('a bare former value can identify a different field but only within its named topic', async t => {
  const { ask, forum, calls } = await setup(t)
  const { id } = await forum({ op: 'post', topic: '秋分', title: '名单', text: '待定' })
  await forum({ op: 'confirm', id, text: '联系人是小陈。' })
  await forum({ op: 'correct', id, text: '联系人是小林。' })
  assert.match(await ask('秋分小陈？'), /小林/)
  assert.doesNotMatch(await ask('冬至小陈？'), /小林/)
  assert.equal(calls.at(-1).sources, undefined)
})
