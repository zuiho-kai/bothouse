import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const app = await compose(db, { life:false, users:{ me:{ models:{ stub:{} }, defaultModel:'stub' } } }, {
    generate(_, input) {
      calls.push(input)
      return input.sources?.[0]?.text ?? '普通回答'
    },
    fetchImpl:assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  const ask = async text => (await app.handle('me', 'chat', { role:'gpt', text })).reply
  const forum = body => app.handle('me', 'forum', body)
  return { app, ask, forum, calls }
}

test('a topic ending in 集合 needs no repeated verb to retrieve the current meeting place', async t => {
  const { app, ask, forum, calls } = await setup(t)
  const topic = '白沙湾集合'
  const { id } = await forum({ op:'post', topic, title:'行程', text:'待定' })
  await forum({ op:'confirm', id, text:'集合地点是北栈桥V1。' })
  assert.match(await ask('白沙湾集合？'), /北栈桥V1/)
  await forum({ op:'correct', id, text:'集合地点是南栈桥V2。' })
  assert.match(await ask('白沙湾集合？'), /南栈桥V2/)
  const { id: time } = await forum({ op:'post', topic, title:'出发', text:'待定' })
  await forum({ op:'confirm', id:time, text:'集合时间是九点。' })
  const questions = ['白沙湾集合在哪？', '白沙湾集合在哪里？', '白沙湾集合在哪儿',
    '白沙湾集合点在哪？', '白沙湾的集合点在哪里？', '白沙湾碰头地点在哪？', '白沙湾碰头地点是什么？',
    '白沙湾集合的碰头地点在哪里？', '白沙湾集合的集合点还是北栈桥V1吗？',
    '白沙湾集合的碰头地点还是北栈桥V1吗？', '白沙湾集合在哪里碰头？']
  for (const text of questions) {
    assert.match(await ask(text), /南栈桥V2/, text)
    const [question, answer] = app.state('me','gpt').messages.slice(-2)
    assert.equal(question.text, text)
    assert.deepEqual(answer.trace.pieces.map(s => [s.postId, s.revision, s.text, s.sent]),
      [[id, 2, '集合地点是南栈桥V2。', false]])
    assert.equal(calls.length, 0)
  }
  await ask('白沙湾集合点在哪？请用一句话回答。')
  assert.deepEqual(calls.at(-1).sources.map(s => [s.postId, s.revision, s.text]), [[id, 2, '集合地点是南栈桥V2。']])
  assert.match(await ask('白沙湾集合几点集合？'), /九点/)
  const count = calls.length
  await forum({ op:'expire', id })
  for (const text of questions) assert.match(await ask(text), /过期/, text)
  assert.equal(calls.length, count)
})

test('forum aliases require a labelled place and leave literal document fields distinct', async t => {
  const { app, ask, forum } = await setup(t)
  const topic = '冬至活动'
  const { id } = await forum({ op:'post', topic, title:'注意', text:'待定' })
  await forum({ op:'confirm', id, text:'负责人会确认集合地点。' })
  await app.handle('me', 'save-document', {
    name:'安排.md', topic, text:'集合点是甲区。\n碰头地点是乙区。\n集合地点是丙区。'
  })
  assert.match(await ask('冬至活动集合点在哪？'), /甲区/)
  assert.match(await ask('冬至活动碰头地点在哪？'), /乙区/)
  assert.doesNotMatch(await ask('其他活动集合点在哪？'), /甲区|乙区|丙区/)
})
