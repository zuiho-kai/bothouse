import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const app = await compose(db, { life: false, users: {
    a: { webToken: 'synthetic-f-alice', defaultModel: 'default', models: {
      default: { model: 'paid-default' }, reader: { model: 'chosen-reader' },
    } },
    b: { webToken: 'synthetic-f-bobby', models: { other: { model: 'other-account' } } },
  } }, {
    generate(model, input) {
      calls.push({ model: model.model, input })
      return '集合地点是北门大厅。'
    },
    fetchImpl: assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  const discuss = body => app.handle('a', 'forum', body)
  const post = await discuss({ op: 'post', title: '集合安排', topic: '海风影展', text: '核对入口', source: '现场通知' })
  const invite = model => discuss({ op: 'invite', id: post.id, role: 'gpt', model })
  return { app, calls, post, invite, discuss }
}

test('an invitation without an explicit authorized model never invokes the paid default', async t => {
  const { app, calls, post, invite } = await setup(t)
  for (const model of ['', undefined, null, '  ', 'other', 'missing']) {
    await assert.rejects(invite(model), { status: 400 })
  }
  assert.deepEqual(calls, [])
  assert.deepEqual(app.state('a').forum, [post])
})

test('an invited author uses exactly the selected model and sees only the discussion', async t => {
  const { app, calls, post, invite, discuss } = await setup(t)
  await app.handle('a', 'remember', { role: 'gpt', key: '海风影展', value: '私人约定' })
  await discuss({ op: 'counterexample', id: post.id, text: '雨天改道', source: '雨天路线图' })
  const saved = await invite('reader')
  assert.deepEqual(calls.map(c => c.model), ['chosen-reader'])
  assert.match(calls[0].input.persona, /GPT/)
  for (const note of ['海风影展', '集合安排', '现场通知', '反例', '雨天改道', '雨天路线图'])
    assert.ok(calls[0].input.text.includes(note), note)
  assert.doesNotMatch(JSON.stringify(calls), /私人约定|synthetic-f-|paid-default/)
  assert.deepEqual(saved.replies.at(-1).author, { id: 'gpt', name: 'GPT' })
  assert.equal(saved.replies.at(-1).source, '受邀回复 · reader')
  assert.equal(saved.conclusion, null)
  assert.deepEqual(app.state('b').forum, [])
})
