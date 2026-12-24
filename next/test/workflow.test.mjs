import test from 'node:test'
import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { compose } from '../app.mjs'

async function room(t) {
  const db = new DatabaseSync(':memory:')
  const devices = { studio: { models:['red','blue','gold'], token:'local-test-device-only' } }
  let app
  async function open() {
    app = await compose(db,{life:false, users:{me:{devices}}},{execute:assert.fail,generate:assert.fail})
    app.start()
  }
  await open()
  t.after(async()=>{ await app.stop(); db.close() })
  const hive = () => app.state('me','gpt','hive').hive
  const members = hive().agents.filter(a=>a.kind==='model').map(a=>a.id)
  const act = (op,body={}) => app.handle('me','hive',{op,id:'trip',role:'gpt',...body})
  const get = () => hive().groups[0]
  const worker = (op,body) => app.accept({owner:'me',device:'studio'},op,body)
  return { members, get, act, claim:()=>worker('claim',{}).job,
    finish:(job,result)=>assert.equal(worker('finish',{id:job.id,revision:job.revision,result}).accepted,true),
    reopen: async()=>{await app.stop();await open()},
    jobs:()=>db.prepare('SELECT model FROM work_jobs ORDER BY rowid').all().map(row=>row.model) }
}

test('the named author writes even when listed last, and only the owner can accept the current evidence',async t=>{
  const {members,get,act,claim,finish,reopen,jobs} = await room(t)
  const [reviewer,author]=members
  const criteria='列出两个城市与各自的出发时间'
  const spec={mode:'review',members:[reviewer,author],goal:'交付行程',workflow:{criteria,lead:author,limit:2},requestId:'begin'}
  const created=await act('create',spec)
  assert.deepEqual(jobs(),['blue'])
  assert.equal(created.workflow.used,1)
  await act('create',spec)
  assert.equal(get().workflow.used,1)
  const evaluate=(revision,status='accepted',note='已逐项核实两地的时间')=>act('evaluate',{revision,status,note})
  await assert.rejects(evaluate(created.workflow.revision),{status:409})
  const a=claim()
  assert.match(a.input.text,/列出两个城市/)
  assert.equal(claim(),null)
  finish(a,'城北 9:00')
  const b=claim()
  assert.equal(b.model,'red')
  assert.match(b.input.text,/城北 9:00/)
  finish(b,'缺少另一座城市，退回。')
  assert.equal(get().workflow.verdict,undefined)
  await assert.rejects(evaluate(created.workflow.revision),{status:409})
  const revision=get().workflow.revision
  await evaluate(revision,'rejected','还缺城南的时间')
  await assert.rejects(evaluate(revision),{status:409})
  await reopen()
  assert.equal(get().workflow.verdict.status,'rejected')
  assert.equal(get().workflow.used,2)
  await act('supplement',{taskId:'draft',revision:1,text:'增加城南'})
  assert.equal(get().workflow.verdict,undefined)
  assert.equal(get().workflow.blocked,true)
  assert.equal(claim(),null)
  await reopen()
  assert.equal(claim(),null)
  await act('extend',{revision:get().workflow.revision,limit:4})
  const revised=claim()
  assert.match(revised.input.text,/增加城南/)
  finish(revised,'城北 9:00，城南 10:00')
  finish(claim(),'两项均有')
  await evaluate(get().workflow.revision)
  assert.equal(get().workflow.verdict.status,'accepted')
  assert.deepEqual(jobs(),['blue','red','blue','red'])
  await assert.rejects(act('message',{to:author,text:'再做一次'}),/上限/)
  assert.equal(claim(),null)
})

test('two contributors receive distinct scopes and a third member only combines their work',async t=>{
  const {members,get,act,claim,finish,jobs}=await room(t)
  const [red,blue,gold]=members
  const spec={mode:'split',members,goal:'逐项比较两版',workflow:{
    criteria:'只给出可复核的差异',lead:gold,duties:{[red]:'核对票价',[blue]:'核对出发时间'},limit:3}}
  await assert.rejects(act('create',{...spec,workflow:{...spec.workflow,limit:2}}),/上限/)
  await assert.rejects(act('create',{...spec,workflow:{...spec.workflow,duties:{[red]:'缺一项'}}}),/分工/)
  assert.equal(get(),undefined)
  assert.deepEqual(jobs(),[])
  await act('create',spec)
  const fare=claim(), time=claim()
  assert.equal(claim(),null)
  assert.match(fare.input.text,/核对票价/)
  assert.doesNotMatch(fare.input.text,/核对出发时间|第 1\//)
  assert.match(time.input.text,/核对出发时间/)
  finish(time,'十点')
  assert.equal(claim(),null)
  finish(fare,'十元')
  const final=claim()
  assert.equal(final.model,'gold')
  assert.match(final.input.text,/十元/)
  assert.match(final.input.text,/十点/)
  finish(final,'十元，十点')
  assert.equal(get().workflow.used,3)
  assert.equal(get().workflow.blocked,false)
})

test('the owner can compare the two actual submissions without a third model call',async t=>{
  const {members,get,act,claim,finish,jobs,reopen}=await room(t)
  const [red,blue]=members
  const spec={mode:'proposals',goal:'两种办法供我决定',members:[red,blue],
    workflow:{lead:'user',criteria:'给出成本和能复查的步骤',limit:2}}
  await assert.rejects(act('create',{...spec,mode:'review'}),/负责人/)
  await assert.rejects(act('create',{...spec,workflow:{criteria:'写清依据',limit:3}}),/负责人/)
  assert.equal(get(),undefined)
  await act('create',spec)
  const a=claim(),b=claim()
  finish(a,'A 先做样品。')
  assert.equal(claim(),null)
  finish(b,'B 先收订单。')
  assert.equal(get().tasks.length,2)
  assert.equal(get().workflow.used,2)
  assert.equal(get().workflow.verdict,undefined)
  await act('evaluate',{revision:get().workflow.revision,status:'rejected',note:'两份都没给成本。'})
  await reopen()
  assert.equal(get().workflow.verdict.status,'rejected')
  assert.equal(claim(),null)
  assert.deepEqual(jobs(),['red','blue'])
})
