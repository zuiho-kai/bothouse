import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { buildMessages } from '../adapters/models.mjs'

test('a citation keeps its own file identity and an in-flight answer cannot outlive an edit', async () => {
  using db = new DatabaseSync(':memory:')
  const entered = Promise.withResolvers(), finish = Promise.withResolvers()
  const config = { users: { me: { defaultModel:'local', models:{ local:{} } } } }
  const app = await compose(db, config, {
    now:()=>100,
    generate: (_,input) => { entered.resolve(input); return finish.promise },
  })
  const note = text => app.handle('me','save-document',{name:'星湖.md',text})
  const chat = text => app.handle('me','chat',{role:'gpt',text})
  const original = await note('# 发布\n端口是 8123')
  await chat('/资料 星湖端口')
  const citation = app.state('me','gpt').messages.at(-1).documents[0]
  assert.deepEqual(citation, { docId: original.id, index:0, line:2, updatedAt:100 })
  const pending = chat('星湖端口是多少？')
  assert.match((await entered.promise).sources[0].text, /8123/)
  const updated = await note('端口是 9345')
  assert.ok(updated.updatedAt > original.updatedAt)
  finish.resolve('8123')
  const stale = await pending
  assert.match(stale.reply, /已更新/)
  assert.doesNotMatch(stale.reply, /8123/)
  await app.handle('me','remove-document',{id:original.id})
  const other = await note('端口是 4411')
  assert.notEqual(citation.docId, other.id)
  assert.match((await chat('/资料 星湖端口')).reply,/4411/)
})

test('a private agreement and a conflicting current source are visible without sending the old value again', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await compose(db, { users:{ me:{ defaultModel:'writer',models:{writer:{}} } } }, {
    // The local revision timestamp contains the same digits as the private port.
    now: () => 1797579345703,
    generate: (_,input) => {
      assert.doesNotMatch(JSON.stringify(buildMessages(input)), /9345/)
      return '资料记录为 8123'
    },
  })
  await app.handle('me','remember',{role:'gpt', key:'星湖端口', value:'9345'})
  await app.handle('me','save-document',{name:'星湖.md',text:'端口是 8123'})
  const ask = async role => (await app.handle('me','chat',{ role, text:'星湖的端口是多少？' })).reply
  assert.match(await ask('gpt'), /8123[\s\S]*约定[\s\S]*9345/)
  await app.handle('me','remember',{role:'gpt', key:'星湖端口', value:'812'})
  assert.match(await ask('gpt'), /8123[\s\S]*约定[\s\S]*812（v/)
  assert.doesNotMatch(await ask('claude'), /9345/)
})

test('a precise edit without a sentence-final particle updates the next natural question', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await compose(db)
  const ask = async text => (await app.handle('me','chat',{ role:'claude',text })).reply
  await ask('/记住 集合地点=北门')
  await ask('把集合地点改成东门。')
  assert.match(await ask('我们在哪里集合？'),/东门/)
})

test('the task form can preview the same date as chat without scheduling anything', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await compose(db, {}, {now:()=>123456})
  const text = '半小时后提醒我回电话'
  const preview = await app.handle('me','reminder-preview',{text})
  assert.deepEqual(preview,{readyAt:123456+1800000,text:'回电话'})
  assert.deepEqual(await app.handle('me','reminder-preview',{text:'盘点工作目录'}),{})
  assert.deepEqual(app.state('me').jobs,[])
  const {reply} = await app.handle('me','chat',{text,role:'gpt'})
  assert.deepEqual(app.state('me').jobs,[])
  await app.handle('me','chat',{text:reply.match(/\/确认 [a-f0-9]{8}/)[0],role:'gpt'})
  const job = app.state('me').jobs[0]
  assert.equal(job.readyAt,preview.readyAt)
  assert.equal(job.input.text,preview.text)
})

test('an edited portrait refreshes across views without moving the conversation to a different resident', async () => {
  using db = new DatabaseSync(':memory:')
  const users = {a:{webToken:'synthetic-profile-owner1'},b:{webToken:'synthetic-profile-owner2'}}
  const app = await compose(db,{users})
  const old = {name:'青禾',description:'喜欢海风',avatar:'data:image/png;base64,YQ=='}
  const {id} = await app.handle('a','roles',old)
  await app.handle('a','chat',{ role:id,text:'你好' })
  const portrait = () => app.state('a',id).roles.at(-1).avatar
  const original = portrait()
  const edit = { role:id, name:'阿禾',description:'喜欢夜航',avatar:'data:image/png;base64,Yg==' }
  await assert.rejects(app.handle('b','edit-role',edit),{status:404})
  await app.handle('a','edit-role',edit)
  assert.notEqual(portrait(),original)
  assert.equal(app.avatar('a',id).bytes.toString(),'b')
  assert.match(app.state('a',id).messages.at(-1).text,/青禾/)
  await app.handle('a','edit-role',{...edit,avatar:undefined})
  assert.equal(app.avatar('a',id).bytes.toString(),'b')
  assert.equal(app.state('a',id).roles.at(-1).name,'阿禾')
  await assert.rejects(app.handle('a','edit-role',{...edit,name:'GPT'}),/同名/)
})

test('the notice and a saved fact lead back to the precise revision, scoped to its owner', async t => {
  const db = new DatabaseSync(':memory:')
  const users = {a:{webToken:'synthetic-receipt-owner1'},b:{webToken:'synthetic-receipt-owner2'}}
  const app = await compose(db,{users},{execute:job=>'结果 ' + job.revision})
  app.start()
  t.after(async()=>{await app.stop();db.close()})
  const {id} = await app.handle('a','jobs',{role:'gpt',kind:'inventory'})
  await t.waitFor(()=>assert.equal(app.state('a','gpt').messages.length,1))
  const {task} = app.state('a','gpt').messages[0]
  assert.deepEqual(task,{id,revision:1})
  await app.handle('a','save-result',{...task,role:'gpt',key:'清单',value:'结果 1'})
  await app.handle('a','change',{...task,op:'revise'})
  assert.equal((await app.handle('a','revision',task)).result,'结果 1')
  assert.deepEqual((await app.handle('a','revisions',{id})).map(v=>v.revision),[2,1])
  await assert.rejects(app.handle('b','revision',task),{status:404})
})
