import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function open(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const users = { me: { models: { local:{} }, defaultModel:'local' } }
  const start = () => compose(db, { life:false, users }, {
    generate(_, input) { calls.push(input); return '普通对话' },
    fetchImpl:assert.fail,
  })
  let app = await start()
  t.after(async () => { await app.stop(); db.close() })
  const forum = body => app.handle('me','forum',body)
  async function confirm(topic, text) {
    const { id } = await forum({ op:'post', topic, title:'新公告', text:'待核实' })
    await forum({ op:'confirm', id, text })
    return id
  }
  const topic = '雾岬工坊'
  await app.handle('me','save-document',{ topic, name:'旧版.md', text:'报名上限是60人。' })
  const id = await confirm(topic, '报名上限是40人。')
  return {
    calls, forum, id, confirm,
    async restart() { await app.stop(); app = await start() },
    async ask(text, role = 'gpt') {
      await app.handle('me','chat',{ role, text })
      return app.state('me',role).messages.at(-1)
    },
  }
}

const question = '雾岬工坊的报名上限？'
const follow = '那报名上限呢？'

test('a brief reply and restart preserve the lookup, never an old source or answer', async t => {
  const { ask, calls, forum, id, restart } = await open(t)
  assert.match((await ask(question)).text, /40人/)
  await ask('谢谢你哦')
  await forum({ op:'correct', id, text:'改为24人。' })
  await restart()
  assert.equal((await ask(follow, 'claude')).text, '普通对话')
  const answer = await ask(follow)
  assert.match(answer.text, /24人.*\[1\][\s\S]*雾岬工坊 · v2/)
  assert.deepEqual(answer.trace.pieces.map(p => [p.source,p.postId,p.revision,p.sent]), [['forum',id,2,false]])
  await ask('Merci !')
  await forum({ op:'expire', id })
  await restart()
  const expired = await ask(follow)
  assert.match(expired.text, /过期/)
  assert.deepEqual(expired.trace.pieces, [])
  assert.doesNotMatch(JSON.stringify(calls), /60人|40人|24人/)
})

test('a topic change or a second intervening turn breaks continuity', async t => {
  const { ask, restart } = await open(t)
  for (const gap of [['换个话题，聊聊音乐。'], ['谢谢你哦','辛苦了'], ['想听故事'], ['换个话题']]) {
    await ask(question)
    for (const text of gap) await ask(text)
    await restart()
    assert.equal((await ask(follow)).text, '普通对话', gap.join(' / '))
  }
})

test('ordinary conversation can resume after a lookup without inheriting its sources', async t => {
  const { ask, calls } = await open(t)
  await ask('我最近在学小提琴。')
  await ask(question)
  await ask('我们继续聊刚才的乐器吧。')
  assert.equal(calls.at(-1).history[0]?.content, '我最近在学小提琴。')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /40人|60人/)
})

test('a shared field follows the named topic for each resident, never a failed multi-topic lookup', async t => {
  const { ask, confirm, forum, id, restart } = await open(t)
  const other = await confirm('青沙夏令营', '报名上限是40人。')
  await ask(question)
  await ask('谢谢。')
  await ask('青沙夏令营的报名上限？','claude')
  await ask('辛苦啦','claude')
  await forum({ op:'correct', id, text:'改为24人。' })
  await forum({ op:'correct', id:other, text:'改为18人。' })
  await restart()
  assert.equal((await ask(follow)).trace.pieces[0].postId, id)
  assert.equal((await ask(follow,'claude')).trace.pieces[0].postId, other)
  const unclear = await ask('雾岬工坊和青沙夏令营的报名上限？')
  assert.deepEqual(unclear.trace.pieces, [])
  await ask('谢谢。')
  assert.doesNotMatch((await ask(follow)).text, /24人|18人|40人|60人/)
})

test('identical answers in different topics do not pick a subject for later corrections', async t => {
  const { ask, calls, confirm, forum, restart } = await open(t)
  const first = await confirm('麋鹿讲堂', '集合地点是西门。')
  const second = await confirm('三色放映', '集合地点是西门。')
  const initial = await ask('集合地点？')
  assert.match(initial.text, /主题/)
  assert.equal(calls.length, 0)
  await ask('谢谢你哦')
  await forum({ op:'correct', id:first, text:'改在北岸。' })
  await forum({ op:'correct', id:second, text:'改在南岸。' })
  await restart()
  assert.doesNotMatch((await ask('那集合地点呢？')).text, /北岸|南岸|西门/)
  assert.match((await ask('麋鹿讲堂的集合地点？')).text, /北岸/)
})
