import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHome } from '../home.mjs'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const models = { writer: { baseUrl: 'https://unused.invalid' }, editor: {} }
  const app = await compose(db, { life: false, users: { me: { models, defaultModel: 'writer' } } }, {
    async generate(_, input) {
      calls.push(input)
      if (input.text === '调用失败') throw new Error('暂不可用')
      if (input.text === '约定有变')
        await app.handle('me', 'remember', { role: 'gpt', key: '接头点', value: '山顶' })
      return input.sources?.[0]?.text ?? input.facts?.[0]?.value ?? '收到'
    },
    fetchImpl: assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  async function ask(text, options) {
    await app.handle('me', 'chat', { role: 'gpt', text, ...options })
    return app.state('me', 'gpt', 'desk').messages.at(-1)
  }
  return { app, ask, calls, db }
}

test('ordinary and direct replies retain their own engine without forwarding it to later turns', async t => {
  const { ask, calls, db } = await setup(t)
  const a = await ask('今天的计划')
  const b = await ask('/进度', { direct: true, model: 'editor' })
  assert.equal(a.engine, 'writer')
  assert.equal(b.engine, 'editor')
  assert.equal(b.channel, 'direct')
  assert.equal(a.trace, undefined)
  assert.equal(b.trace, undefined)
  assert.deepEqual(a.evidence, [])
  const saved = db.prepare('SELECT evidence FROM conversations WHERE id=?').get(a.id)
  assert.deepEqual(JSON.parse(saved.evidence), [{ engine: 'writer' }])
  await ask('再说一句', { model: 'editor' })
  assert.deepEqual(calls.at(-1).history.map(m => m.content), ['今天的计划', '收到'])
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /writer|unused\.invalid/)
  const rows = createHome(db).messages('me', 'gpt')
  assert.deepEqual(rows.map(m => m.engine), [undefined, 'writer', undefined, 'editor', undefined, 'editor'])
})

test('trace engines identify generated answers only, never local, failed or reused replies', async t => {
  const { ask, calls, app, db } = await setup(t)
  await app.handle('me', 'save-document', { name: '日程.md', topic: '湖畔活动', text: '集合地点是花园。' })
  const q = '湖畔活动在哪里集合？'
  const first = await ask(q)
  assert.equal(first.engine, first.trace.engine)
  assert.equal(first.engine, 'writer')
  const reuse = await ask(q)
  assert.equal(reuse.trace.mode, 'reuse')
  assert.equal(reuse.trace.engine, undefined)
  assert.equal(reuse.engine, undefined)
  assert.equal(calls.length, 1)
  for (const text of ['/资料 湖畔活动', '/进度', '/记住 接头点=松林', '/查 接头点'])
    assert.equal((await ask(text)).engine, undefined)
  assert.equal(calls.length, 1)
  const fact = await ask('我的接头点在哪？', { model: 'editor' })
  assert.equal(fact.engine, 'editor')
  assert.equal(fact.trace.engine, 'editor')
  assert.equal((await ask('我的接头点在哪？')).engine, 'writer')
  assert.deepEqual(calls.at(-1).facts, [])
  assert.doesNotMatch(JSON.stringify(calls.at(-1).history), /editor/)
  for (const direct of [false, true]) assert.equal((await ask('调用失败', { direct })).engine, undefined)
  assert.equal((await ask('你好', { model: '' })).engine, undefined)
  const discarded = await ask('约定有变')
  assert.match(discarded.text, /丢弃/)
  assert.equal(discarded.engine, undefined)
  for (const reply of [first, fact]) {
    const saved = db.prepare('SELECT evidence FROM conversations WHERE id=?').get(reply.id)
    assert.equal(saved.evidence.match(/"engine"/g).length, 1)
  }
})

test('existing rows only inherit a known engine from an actual model trace', async t => {
  const { db } = await setup(t)
  const home = createHome(db)
  home.say('me', 'gpt', 'assistant', '旧聊天')
  for (const mode of ['model', 'reuse']) home.say('me', 'gpt', 'assistant', mode, {
    evidence: [{ trace: { mode, engine: 'old', pieces: [] } }],
  })
  const [unlabelled, model, reuse] = home.messages('me', 'gpt')
  assert.equal(unlabelled.engine, undefined)
  assert.equal(model.engine, 'old')
  assert.equal(reuse.engine, undefined)
  assert.equal(reuse.trace.engine, undefined)
})
