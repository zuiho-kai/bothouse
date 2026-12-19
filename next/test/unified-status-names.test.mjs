import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { hiveProgress } from '../unified-status.mjs'

test('the progress command distinguishes same-name workers only within their group, even after a failure or decision', async t => {
  const db = new DatabaseSync(':memory:')
  const device = name => ({name,token:randomUUID(),models:['codex']})
  const me = {devices:{desk:device('书房'),office:device('办公室')}}
  const app = await compose(db,{life:false,users:{me}},{generate:assert.fail,execute:assert.fail})
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  const role = 'claude'
  const ask = async () => (await app.handle('me','chat',{role,text:'/进度'})).reply
  const act = (op,body) => app.handle('me','hive',{role,op,...body})
  const worker = (device,op,body={}) => app.accept({owner:'me',device},op,body)
  const agents = app.state('me').hive.agents.filter(a=>a.name==='Codex')
  const [desk,office] = ['desk','office'].map(device=>agents.find(a=>a.device===device).id)
  await act('create',{id:'trip',title:'出行',mode:'split',members:[desk,office],goal:'核对车次'})
  const a = worker('desk','claim').job
  const b = worker('office','claim').job
  const running = await ask()
  assert.match(running,/执行中 · 「出行」分工 · Codex（书房）/)
  assert.match(running,/执行中 · 「出行」分工 · Codex（办公室）/)
  assert.match(running,/待开始 · 「出行」汇总交付 · Codex（书房）/)
  assert.doesNotMatch(running,/Codex · Codex|model-|desk|office/)
  assert.ok(worker('desk','finish',{...a,result:'需要决定：私密格式'}).accepted)
  assert.ok(worker('office','finish',{...b,error:'私人错误原因'}).accepted)
  const blocked = await ask()
  assert.match(blocked,/待决定 · 「出行」分工 · Codex（书房）.*\n失败 · 「出行」分工 · Codex（办公室）/)
  assert.doesNotMatch(blocked,/私密格式|私人错误原因/)
  await act('create',{id:'food',title:'餐费',members:[desk]})
  await act('task',{id:'food',title:'核算',assignee:desk})
  assert.match(await ask(),/待开始 · 「餐费」核算 · Codex$/m)
})

test('long device labels sharing a prefix leave the task number visible within the short report', () => {
  const devices = ['东','西'].map(id=>({id,name:'项目管理部合同核对小组的专用笔记本电脑'+id}))
  const agents = devices.map(({id})=>({id,name:'Codex',device:id}))
  const tasks = Array.from({length:8},(_,i)=>({
    id:'part-'+i, title:'📚'.repeat(60)+' · Codex', assignee:agents[i%2].id,
    status:'running', progress:90, updatedAt:1,
  }))
  const group = {members:['东','西'],title:'出行'.repeat(50),tasks}
  const report = hiveProgress({groups:[group],agents,devices})
  assert.match(report,/#part-0.*\n.*#part-1/)
  assert.match(report,/还有 2 项/)
  assert.doesNotMatch(report,/�/)
  assert.ok(report.length<600)
})
