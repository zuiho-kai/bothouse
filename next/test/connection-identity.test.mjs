import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createEngines } from '../adapters/engines.mjs'

async function setup(t) {
  const db=new DatabaseSync(':memory:')
  const held=Promise.withResolvers()
  const calls=[]
  const users={me:{parallel:1,defaultModel:'pilot',models:{pilot:{type:'chat',supportsTools:true},blue:{}}}}
  const start=async()=>{
    const app=await compose(db,{life:false,users},{
      createEngines,
      generate(_,turn) {
        return {tool:'propose_work',args:turn.text==='单项' ?
          {mode:'single',lead:'reviewer'} :
          {mode:'review',lead:'blue',assignments:[{model:'reviewer'}],criteria:'给出复现依据'}}
      },
      async execute(job,config) {
        const target=config.models[job.model]?.model ?? job.model
        calls.push(target)
        if (target==='blue') await held.promise
        return '回复 '+target
      },
    })
    app.start()
    return app
  }
  let app=await start()
  t.after(async()=>{held.resolve();await app.stop();db.close()})
  const engine=body=>app.handle('me','engine',body)
  const connect=model=>engine({op:'connect',name:'reviewer',provider:'compatible',auth:'none',baseUrl:'http://127.0.0.1:8000/v1',model})
  const replace=async()=>{
    await engine({op:'disconnect',name:'reviewer'})
    await connect('B')
  }
  await connect('A')
  const chat=async text=>(await app.handle('me','chat',{role:'gpt',text})).reply
  const confirm=async text=>chat((await chat(text)).match(/\/确认 [a-f0-9]{8}/)[0])
  return {calls,chat,confirm,replace,release:held.resolve,state:()=>app.state('me','gpt'),
    hive:(id,op,params)=>app.handle('me','hive',{role:'gpt',id,op,...params}),
    restart:async()=>{await app.stop();app=await start()}}
}

test('a new connection cannot collect a confirmed queued request under a reused name',async t=>{
  const {chat,calls,confirm,replace,release,state}=await setup(t)
  await chat('/后台 blue 等待')
  await t.waitFor(()=>assert.deepEqual(calls,['blue']))
  await confirm('单项')
  const job=state().jobs.find(j=>j.model==='reviewer')
  assert.equal(job.status,'queued')
  await replace()
  release()
  await t.waitFor(()=>assert.ok(state().jobs.every(j=>!['running','queued'].includes(j.status))))
  assert.deepEqual(calls,['blue'])
  assert.match(state().jobs.find(j=>j.id===job.id).error,/连接/)
  await chat('/后台 reviewer 主动交给新连接')
  await t.waitFor(()=>assert.deepEqual(calls,['blue','B']))
})

test('a replacement reviewer cannot inherit the pending review or private draft after restart',async t=>{
  const {calls,confirm,replace,release,state,restart,hive}=await setup(t)
  await confirm('reviewer 复核，blue 先写一份初稿')
  await t.waitFor(()=>assert.deepEqual(calls,['blue']))
  const group=()=>state().hive.groups[0]
  const previous=group().tasks[1].assignee
  await replace()
  release()
  await t.waitFor(()=>assert.equal(group().tasks[0].status,'done'))
  assert.deepEqual(calls,['blue'])
  assert.equal(group().workflow.used,1)
  assert.ok(state().messages.some(m=>m.text.includes('新建一轮验收')))
  const reviewer=()=>state().hive.agents.find(a=>a.model==='reviewer').id
  const current=reviewer()
  assert.notEqual(current,previous)
  await restart()
  assert.equal(reviewer(),current)
  assert.equal(group().workflow.used,1)
  assert.deepEqual(calls,['blue'])
  await assert.rejects(hive(group().id,'join',{members:[current]}),/新建一轮验收/)
  assert.deepEqual(calls,['blue'])
  await confirm('新的一轮。请让 reviewer 复核，blue 重新起草')
  await t.waitFor(()=>assert.equal(group().tasks[1].status,'done'))
  assert.deepEqual(calls,['blue','blue','B'])
  assert.equal(group().workflow.used,2)
})

test('automatic summary stays bound to the originally selected model',async t=>{
  const {calls,chat,replace,release,state}=await setup(t)
  await chat('/协作 reviewer+blue 核对活动安排')
  await t.waitFor(()=>assert.ok(state().jobs.some(j=>j.model==='reviewer' && j.status==='done')))
  await replace()
  release()
  await t.waitFor(()=>assert.ok(state().jobs.every(j=>!['running','queued'].includes(j.status))))
  assert.deepEqual(calls,['A','blue'])
  assert.ok(state().messages.some(m=>m.text.includes('原汇总模型不再可用')))
})
