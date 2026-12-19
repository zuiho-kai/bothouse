import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { dualEntry } from '../examples/dual-entry.mjs'

test('a failed and a successful private check with the same title identify the right executor and number', async t=>{
  const command=process.execPath, sent=[]
  const models={
    previous:{type:'cli',command,args:['-e','process.exitCode=1']},
    current:{type:'cli',command,args:['-e','console.log("2/2")']},
  }
  const room=await dualEntry(event=>sent.push(event.message),{me:{models}})
  t.after(()=>room.close())
  const ids=[]
  for (const [i,name] of Object.keys(models).entries()) {
    await room.send('/后台 '+name+' 复验私聊分工')
    await t.waitFor(()=>assert.equal(sent.length,(i+1)*2))
    const id=sent[i*2].match(/编号 ([a-f0-9]{8})/)[1]
    ids.push(id)
    const result=sent[i*2+1]
    assert.ok(result.includes(name+' #'+id),result)
    assert.match(result,i===0 ? /未完成.*执行失败/ : /待核实\n2\/2/)
    await room.send('/结果 '+id)
    assert.equal(sent.pop(),result)
  }
  await room.send('/进度')
  const lines=sent.at(-1).split('\n')
  assert.ok(lines.some(l=>l.startsWith(ids[0]) && l.includes('未完成 · previous')))
  assert.ok(lines.some(l=>l.startsWith(ids[1]) && l.includes('待核实 · current')))
})

test('the same personal task on two computers keeps each number and device through progress and receipts', async t => {
  t.mock.timers.enable({apis:['setInterval']})
  const db = new DatabaseSync(':memory:')
  const device = name => ({name,token:randomUUID(),models:['codex']})
  const users = {
    alice:{webToken:randomUUID(),devices:{desk:device('书房'),office:device('办公室')}},
    bob:{webToken:randomUUID(),devices:{desk:device('客厅')}},
  }
  let now = 100000
  const app = await compose(db,{life:false,users},{now:()=>now,execute:assert.fail,generate:assert.fail})
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  const role = 'gpt'
  const chat = async (text,owner='alice') => (await app.handle(owner,'chat',{role,text})).reply
  const notices = (owner='alice') => app.state(owner,role).messages.filter(m=>m.from==='notice')
  const rows = []
  for (const [owner,user] of Object.entries(users)) for (const [id,{name}] of Object.entries(user.devices)) {
    const ack = await chat('/后台 '+id+'/codex 核对车次',owner)
    const worker = (op,body={}) => app.accept({owner,device:id},op,body)
    const {job} = worker('claim')
    const number = job.id.slice(0,8)
    assert.ok(ack.includes(number))
    rows.push({owner,name,worker,job,number})
  }
  const progress = await chat('/进度')
  for (const {name,number} of rows.slice(0,2)) {
    const line = progress.split('\n').find(row=>row.startsWith(number))
    assert.ok(line.includes('codex（'+name+'）'),line)
    assert.match(line,/正在执行.*核对车次/)
  }
  assert.equal(await chat('/进度','bob'),rows[2].number+' · 正在执行 · 核对车次')
  for (let i=0;i<3;i++) {
    now+=20000
    t.mock.timers.tick(1000)
    for (const {worker,job} of rows) assert.ok(worker('heartbeat',{...job,activity:'search'}).accepted)
  }
  assert.equal(notices().length,2)
  for (const {worker,job,name} of rows.toReversed())
    assert.ok(worker('finish',{...job,result:name+'核对完毕'}).accepted)
  assert.equal(notices().length,4)
  const choices = await chat('刚才的任务结果是什么？')
  for (const {name,job,number} of rows.slice(0,2)) {
    const option = choices.split('\n').find(row=>row.startsWith(number))
    assert.ok(option.includes('codex（'+name+'）'),option)
    const [update,receipt] = notices().filter(m=>m.task.id===job.id)
    for (const message of [update,receipt]) {
      assert.ok(message.text.includes(number),message.text)
      assert.ok(message.text.includes('codex（'+name+'）'),message.text)
    }
    assert.match(update.text,/接单已满 1 分钟.*Codex 搜索/)
    assert.ok(receipt.text.endsWith(name+'核对完毕'))
    assert.equal(await chat('/结果 '+number),receipt.text)
  }
  assert.deepEqual(notices('bob').map(m=>m.text),[
    '“核对车次” · codex 接单已满 1 分钟，仍在等待回复。 · 最近活动 Codex 搜索',
    'codex · 核对车次 已返回，待核实\n客厅核对完毕',
  ])
})

test('one collaboration update identifies each computer and the lead returns the numbered summary', async t => {
  t.mock.timers.enable({apis:['setInterval']})
  const db = new DatabaseSync(':memory:')
  const devices = {desk:{token:randomUUID(),models:['codex']},office:{token:randomUUID(),models:['codex']}}
  let now = 100000
  const app = await compose(db,{life:false,users:{me:{devices}}},{now:()=>now,execute:assert.fail,generate:assert.fail})
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  const chat = text => app.handle('me','chat',{role:'gpt',text})
  const notices = () => app.state('me','gpt').messages.filter(m=>m.from==='notice')
  const worker = (device,op,body={}) => app.accept({owner:'me',device},op,body)
  await chat('/协作 desk/codex+office/codex 核对车次')
  const parts = Object.keys(devices).map(device=>({device,job:worker(device,'claim').job}))
  for (let i=0;i<3;i++) {
    now+=20000
    t.mock.timers.tick(1000)
    for (const {device,job} of parts) assert.ok(worker(device,'heartbeat',job).accepted)
  }
  assert.equal(notices().length,1)
  for (const {device,job} of parts) {
    assert.ok(notices()[0].text.includes('codex（'+device+'） #'+job.id.slice(0,8)))
    assert.ok(worker(device,'finish',{...job,result:'时间一致'}).accepted)
  }
  const handoff = notices()[1]
  assert.match(handoff.text,/已收到 2 份回复.*汇总已排队.*codex（desk）.*接单/)
  assert.equal(app.state('me','gpt').jobs.find(j=>j.id===handoff.task.id).status,'queued')
  const lead = worker('desk','claim').job
  assert.deepEqual(handoff.task,{id:lead.id,revision:lead.revision})
  for (let i=0;i<3;i++) {
    now+=20000
    t.mock.timers.tick(1000)
    assert.ok(worker('desk','heartbeat',lead).accepted)
  }
  assert.match(notices()[2].text,/接单已满 1 分钟/)
  assert.ok(worker('desk','finish',{...lead,result:'九点出发'}).accepted)
  assert.ok(notices()[3].text.startsWith('codex（desk） #'+lead.id.slice(0,8)+' 汇总了 2 份结果'))
  assert.deepEqual(notices().slice(1).map(m=>m.task),[handoff.task,handoff.task,handoff.task])
})
