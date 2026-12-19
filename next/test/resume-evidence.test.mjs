import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHome } from '../home.mjs'

const question = '夏夜音乐节在哪集合？'

async function setup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const users = {
    me: { webToken:'a'.repeat(16), models:{ writer:{} }, defaultModel:'writer' },
    other: { webToken:'b'.repeat(16) },
  }
  const open = () => compose(db, { life:false, users }, {
    generate(_, request) { calls.push(request); return '收到。' },
    fetchImpl:assert.fail,
  })
  let app = await open()
  t.after(async () => { await app.stop(); db.close() })
  const forum = body => app.handle('me','forum',body)
  const { id } = await forum({ op:'post', topic:'夏夜音乐节', title:'入场地点', text:'等待确认' })
  await forum({ op:'confirm', id, text:'集合地点是老码头。' })
  return {
    calls, id, forum,
    async restart() { await app.stop(); app = await open() },
    async ask(text, source = 'web', owner = 'me', role = 'claude') {
      await app.handle(owner,'chat',{ role, text, source })
      return app.state(owner,role).messages.at(-1)
    },
  }
}

test('a pet follow-up after restart checks the current forum revision instead of locating the resident', async t => {
  const { ask, restart, forum, id, calls } = await setup(t)
  assert.match((await ask(question)).text, /老码头/)
  await restart()
  await forum({ op:'correct', id, text:'集合地点是码头书店。' })
  const answer = await ask('在哪？','pet')
  assert.match(answer.text, /码头书店/)
  assert.doesNotMatch(JSON.stringify(answer), /老码头/)
  assert.equal(answer.trace.pieces[0].revision, 2)
  await restart()
  await forum({ op:'expire', id })
  assert.match((await ask('在哪？')).text, /过期/)
  assert.equal(calls.length, 0)
})

test('one acknowledgement survives restart without putting old evidence in the model input', async t => {
  const { ask, restart, forum, id, calls } = await setup(t)
  await ask(question)
  await restart()
  await ask('谢谢')
  await restart()
  await forum({ op:'correct', id, text:'集合地点是码头书店。' })
  await ask('帮我写一句带上刚才集合地点的提醒','pet')
  assert.deepEqual(calls.at(-1).sources?.map(item => item.text), ['集合地点是码头书店。'])
  assert.doesNotMatch(JSON.stringify(calls), /老码头/)
})

test('another account, another resident or a change of subject cannot revive the old lookup', async t => {
  const { ask, restart } = await setup(t)
  await ask(question)
  await restart()
  assert.equal((await ask('在哪？','pet','other')).trace.mode, 'town')
  assert.equal((await ask('在哪？','pet','me','gpt')).trace.mode, 'town')
  assert.match((await ask('在哪？','pet')).text, /老码头/)
  await ask('谢谢')
  await restart()
  await ask('好')
  await restart()
  assert.equal((await ask('在哪？')).trace.mode, 'town')
  await ask(question)
  await ask('给我讲个笑话')
  await restart()
  assert.equal((await ask('在哪？')).trace.mode, 'town')
})

test('a notice preserves the last lookup and a new unanswered message ends it', t => {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  const home = createHome(db)
  const focus = { topic:'夏夜音乐节', query:'夏夜音乐节 集合地点' }
  const fact = { key:'夏夜音乐节集合地点', version:1 }
  const say = (sender, text, options) => home.say('me','claude',sender,text,options)
  const prompt = say('user', question)
  say('assistant','集合地点是老码头。',{ ref:'reply:' + prompt, evidence:[fact, {focus}] })
  assert.deepEqual(home.lastKeys('me','claude'), [fact.key])
  assert.deepEqual(home.messages('me','claude').at(-1).evidence, [fact])
  say('notice','后台任务已完成。')
  const next = say('user','在哪？')
  assert.deepEqual(home.lastFocus('me','claude',next), focus)
  const after = say('user','换个话题')
  assert.equal(home.lastFocus('me','claude',after), undefined)
})
