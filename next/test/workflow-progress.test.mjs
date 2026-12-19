import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import test from 'node:test'
import { dualEntry } from '../examples/dual-entry.mjs'
import { hiveProgress } from '../unified-status.mjs'

test('progress tracks one review through rejection, a blocked revision and approval without exposing the brief', async t => {
  const token = randomUUID(), sent = []
  const desk = { token, models:['author','reviewer'] }
  const house = await dualEntry(m=>sent.push(m),{me:{devices:{desk}}})
  t.after(()=>house.close())
  async function api(path,body) {
    const headers = {'Content-Type':'application/json'}
    if (path.startsWith('/worker/')) headers.Authorization = 'Bearer '+token
    const response = await fetch(house.url+path,body && {method:'POST',headers,body:JSON.stringify(body)})
    const data = await response.json()
    assert.equal(response.status,200,data.error)
    return data
  }
  const role = 'claude', id = randomUUID()
  const state = view=>api('/api/state?view='+view)
  const act = (op,fields)=>api('/api/hive',{id,role,op,...fields})
  async function finish() {
    const {job} = await api('/worker/claim',{})
    assert.ok((await api('/worker/finish',{id:job.id,revision:job.revision,result:'保密交付正文'})).accepted)
  }
  async function check(status,label,used,limit) {
    const progress = await state('progress')
    assert.doesNotMatch(JSON.stringify(progress),/保密|criteria|verdict|note|preview/)
    const [group] = progress.hive.groups
    assert.equal(group.id,id)
    assert.deepEqual(group.workflow,{status,used,limit,blocked:status==='blocked'})
    const reply = (await api('/api/chat',{role,text:'/进度'})).reply
    assert.equal(reply,'蜂巢\n'+label+' · 「目标验收 #'+id.slice(0,8)+'」已派发 '+used+' / '+limit+' 次')
    assert.equal(hiveProgress(progress.hive),reply)
    assert.equal(hiveProgress((await state('desk')).hive),reply)
    await house.send('/进度')
    assert.deepEqual(sent.at(-1),{user_id:101,message:reply,auto_escape:true})
    return (await state('hive')).hive.groups[0].workflow.revision
  }
  const members = (await state('hive')).hive.agents.filter(a=>a.kind==='model').map(a=>a.id)
  await act('create',{mode:'review',members,goal:'保密原文'.repeat(30),workflow:{lead:members[0],criteria:'保密标准',limit:2}})
  await finish()
  await check('open','待开始',2,2) // The final allowed attempt is still queued.
  await finish()
  let revision = await check('pending','待验收',2,2)
  await act('evaluate',{revision,status:'rejected',note:'保密退回理由'})
  await check('rejected','已退回',2,2)
  await act('supplement',{taskId:'draft',revision:1,text:'保密补充说明'})
  revision = await check('blocked','已达上限',2,2)
  assert.equal((await api('/worker/claim',{})).job,null)
  await act('extend',{revision,limit:4})
  await finish()
  await finish()
  revision = await check('pending','待验收',4,4)
  await act('evaluate',{revision,status:'accepted',note:'保密验收说明'})
  await check('accepted','已通过',4,4)
})
