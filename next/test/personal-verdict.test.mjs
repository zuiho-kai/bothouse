import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { start } from '../start.mjs'
import { createQueue } from '../work/queue.mjs'

test('personal decisions stay on the reviewed receipt and do not schedule work, notify or write memory',async t=>{
  const token = randomUUID()
  const me = {webToken:randomUUID(),devices:{desk:{token,models:['solo']}}}
  const other = {webToken:randomUUID()}
  const house = await start({port:0,config:{life:false,users:{me,other}}})
  t.after(()=>house.close())
  const role = 'claude'
  async function request(path,body,status=200,key=me.webToken) {
    const headers = {'Content-Type':'application/json',Authorization:'Bearer '+key}
    const response = await fetch(house.url+path,{method:body?'POST':'GET',headers,body:JSON.stringify(body)})
    const data = await response.json()
    assert.equal(response.status,status,path+' '+data.error)
    return data
  }
  const worker = (op,body={})=>request('/worker/'+op,body,200,token)
  const chat = async text=>(await request('/api/chat',{role,text})).reply
  const state = ()=>request('/api/state?role='+role)
  await chat('/后台 desk/solo 请列出三笔开销和总数')
  const {job:{id}} = await worker('claim')
  const note = '核对后发现漏了材料费'
  const decision = {id,revision:1,op:'evaluate',patch:{status:'rejected',note}}
  const change = (body,code,key)=>request('/api/change',body,code,key)
  await change(decision,409)
  await worker('finish',{id,revision:1,result:'60 元'})
  await change(decision,404,other.webToken)
  await change({...decision,patch:{status:'accepted',note:' '}},400)
  await change({...decision,patch:{status:'done',note}},400)
  await change(decision)
  await change({...decision,patch:{status:'accepted',note}},409)
  assert.equal((await worker('claim')).job,null)
  const progress = await request('/api/state?view=progress')
  assert.equal(progress.jobs[0].verdict.status,'rejected')
  assert.ok(!JSON.stringify(progress).includes(note))
  assert.match(await chat('/进度'),/已退回/)
  await change({id,revision:1,op:'revise',patch:{text:'把材料费也列上'}})
  const revised = (await worker('claim')).job
  assert.deepEqual([revised.id,revised.revision,revised.input.text],[id,2,'把材料费也列上'])
  await worker('finish',{id,revision:2,result:'140 元'})
  await change(decision,409)
  assert.match(await chat('/进度'),/待核实/)
  await change({...decision,revision:2,patch:{status:'accepted',note:'已对照三张发票'}})
  assert.match(await chat('/结果 '+id.slice(0,8)),/已通过[\s\S]*140 元/)
  const {messages,facts,jobs} = await state()
  assert.deepEqual([jobs.length,jobs[0].verdict.status,facts[role].length],[1,'accepted',0])
  assert.equal(messages.filter(m=>m.from==='notice').length,2)
  assert.equal((await worker('claim')).job,null)
  assert.deepEqual((await request('/api/revisions',{id})).map(j=>[j.revision,j.verdict.note]),
    [[2,'已对照三张发票'],[1,note]])
})

test('only a finished standalone model task is eligible for a personal decision',async()=>{
  using db = new DatabaseSync(':memory:')
  const app = await compose(db,{life:false})
  const queue = createQueue(db)
  for (const [id,source] of Object.entries({group:{group:{}},summary:{references:[]},round:{round:'r'},inventory:{}})) {
    queue.create('me',{id,role:'claude',title:id,device:'desk',kind:id==='inventory'?'inventory':'model',source})
    queue.claim('me','desk')
    queue.finish('me',id,1,{result:'内容'})
    await assert.rejects(app.handle('me','change',{id,revision:1,op:'evaluate',patch:{status:'accepted',note:'核对'}}),{status:409})
  }
  await app.stop()
})
