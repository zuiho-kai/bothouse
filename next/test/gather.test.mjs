import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

const users = {
  a:{ webToken:'synthetic-role-test-a', models:{small:{}, other:{}} },
  b:{ webToken:'synthetic-role-test-b', models:{small:{}} },
}
const round = {
  requestId:'spring', text:'周末去海边，你想带什么？',
  speakers:[{role:'claude',model:'small'},{role:'gpt',model:'other'}],
}
test('one explicit room question makes one call per speaker, with no private context or reply loop', async t => {
  const db = new DatabaseSync(':memory:')
  const calls = [], gate = Promise.withResolvers()
  const app = await compose(db,{users,life:false},{
    async execute(job) {
      calls.push(job)
      await gate.promise
      return job.model==='small' ? '相机' : '一本书'
    },
  })
  app.start()
  t.after(async()=>{gate.resolve();await app.stop();db.close()})
  await app.handle('a','remember',{role:'claude',key:'海边',value:'只在两人之间'})
  await app.handle('a','chat',{role:'gpt',text:'私人聊天'})
  const ids = await app.handle('a','gather',round)
  assert.deepEqual(await app.handle('a','gather',round),ids)
  assert.notEqual(ids[0].slice(0,8),ids[1].slice(0,8))
  await t.waitFor(()=>assert.equal(calls.length,2))
  assert.match(calls[0].input.persona,/Claude/)
  assert.doesNotMatch(calls[0].input.persona,/GPT/)
  assert.match(calls[1].input.persona,/GPT/)
  assert.doesNotMatch(JSON.stringify(calls),/私人聊天|只在两人之间|synthetic-role/)
  assert.equal((await app.handle('a','chat',{role:'claude',text:'/查 海边'})).reply,'海边 · 只在两人之间')
  assert.equal(app.state('b').jobs.length,0)
  gate.resolve()
  await t.waitFor(()=>assert.equal(app.state('a').jobs.filter(j=>j.status==='done').length,2))
  const { jobs, facts, messages } = app.state('a')
  assert.equal(jobs.length,2)
  assert.ok(jobs.every(j=>j.round==='spring'))
  assert.equal(messages.filter(m=>m.from==='notice').length,0, 'room replies stay out of private chats')
  assert.equal(facts.gpt.length,0)
  assert.equal(facts.claude.length,1)
})

test('invalid invites are rejected before any speaker runs', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await compose(db,{users})
  const guest = await app.handle('b','roles',{name:'访客',description:'隔壁的住户'})
  for (const invalid of [{role:'claude',model:'small'},{role:guest.id,model:'small'},{role:'gpt',model:'unknown'}]) {
    await assert.rejects(app.handle('a','gather',{...round,speakers:[round.speakers[0],invalid]}))
    assert.deepEqual(app.state('a').jobs,[])
  }
})
