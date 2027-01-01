import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { access } from '../access.mjs'
import { createHive } from '../hive/coordinator.mjs'
import { createLinks } from '../hive/links.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'

function house(db) {
  let time = 1000
  const now = () => time
  const user = () => ({ webToken:randomUUID(), devices:{ desk:{token:randomUUID(),models:['codex']} } })
  const auth = access({users:{ a:user(), b:user() }})
  const { profiles } = auth
  const links = createLinks(db,{auth,now})
  const queue = createQueue(db,now)
  const work = createWork({profiles,queue,now,started:job=>hive.started(job),deliver:job=>hive.finish(job)})
  const hive = createHive(db,{ profiles,links,queue,work,now,home:{defaultRole:()=> 'claude'},notify() {} })
  const read = (view,owner='a') => hive.snapshot(owner,view)
  const act = (op,input,owner='a') => hive.change(owner,{op,...input})
  const external = name => {
    const {id,token} = hive.registry.change('a',{op:'register',name})
    const req = {headers:{authorization:'Bearer '+token}}
    return { id, call:(name,args)=>hive.mcp(req,{name,arguments:args}) }
  }
  const worker = (op,body={}) => {
    const binding = {owner:'a',device:'desk'}
    links.seen(binding)
    return work.accept(binding,op,body)
  }
  return {hive,read,act,external,worker,advance:ms=>{time+=ms}}
}

test('desk and forum use task headers, a group gets its own transcript, and only legacy reads duplicate events', async () => {
  using db = new DatabaseSync(':memory:')
  const {act,read,external,advance,hive} = house(db)
  const a = external('写手')
  const b = external('复核')
  const members = [a.id,b.id]
  act('create',{id:'first',title:'项目甲',goal:'保留原要求',workspace:'私有目录',members})
  act('message',{id:'first',to:a.id,private:true,text:'单独传话'})
  const task = {groupId:'first',taskId:'part'}
  act('task',{id:'first',taskId:'part',title:'工作内容',detail:'工作细则',assignee:a.id})
  await a.call('hive_claim',task)
  await a.call('hive_finish',{...task,action:'deliver',text:'完整交付'})
  advance(1)
  act('create',{id:'second',title:'项目乙',members})
  act('message',{id:'second',text:'乙的交流记录'})
  act('task',{id:'second',taskId:'wait',title:'补充细则',assignee:b.id})
  const wait = {groupId:'second',taskId:'wait'}
  await b.call('hive_claim',wait)
  await b.call('hive_report',{...wait,action:'block',text:'需选择格式'+'文件'.repeat(100)+'完整尾部'})
  const legacy = read()
  const full = read('hive')
  assert.deepEqual(legacy.groups,full.groups)
  assert.ok(legacy.events.some(e=>e.groupId==='first' && e.text==='完整交付'))
  assert.deepEqual(full.groups.map(g=>g.id),['second','first'])
  assert.equal(full.groups[1].tasks[0].results[0].text,'完整交付')
  const desk = read('desk')
  assert.deepEqual(desk,read('forum'))
  assert.deepEqual(desk.agents,full.agents)
  assert.equal(desk.agents.find(agent=>agent.id===b.id).status,'waiting')
  const blocked = desk.groups[0].tasks[0]
  assert.equal(blocked.status,'waiting')
  assert.equal(blocked.assignee,b.id)
  assert.match(blocked.blocker,/需选择格式/)
  assert.ok(blocked.blocker.length<=100)
  assert.equal(desk.groups[1].tasks[0].status,'done')
  assert.doesNotMatch(JSON.stringify(desk),/保留原要求|私有目录|单独传话|完整交付|乙的交流记录|工作细则|完整尾部/)
  const selected = read('group/first')
  assert.deepEqual(selected.groups[1],full.groups[1])
  assert.deepEqual(selected.groups[0],desk.groups[0])
  assert.deepEqual(read('group/missing'),desk)
  for (const view of [desk,full,selected]) assert.equal(Object.hasOwn(view,'events'),false)
  assert.equal(Object.hasOwn(desk.groups[1],'messages'),false)
  assert.equal(Object.hasOwn(desk.groups[1].tasks[0],'results'),false)
  const other = await b.call('hive_view',{groupId:'first'})
  assert.doesNotMatch(JSON.stringify(other),/单独传话|私有目录/)
  const progress = await hive.speak('a','claude','项目甲群的进度怎么样？',{})
  assert.match(progress.reply,/完整交付/)
})

test('a revision belongs to one owner, survives same-millisecond writes and reloads after restart', async t => {
  using db = new DatabaseSync(':memory:')
  let reads = 0
  const prepare = db.prepare.bind(db)
  t.mock.method(db,'prepare',sql=>{
    const query = prepare(sql)
    if (sql.includes('SELECT body FROM hive_records')) {
      const iterate = query.iterate.bind(query)
      t.mock.method(query,'iterate',(...args)=>{reads++; return iterate(...args)})
    }
    return query
  })
  const {act,read,hive} = house(db)
  for (const owner of ['a','b']) {
    act('create',{id:'room',members:['files-local']},owner)
    act('message',{id:'room',text:owner+' 的发言'},owner)
  }
  reads = 0
  assert.equal(read('hive').groups[0].messages[0].text,'a 的发言')
  const initial = reads
  assert.ok(initial>0)
  read('desk')
  read('forum')
  read('group/room')
  await hive.speak('a','claude','蜂巢里谁在忙',{})
  assert.equal(reads,initial)
  assert.equal(read('hive','b').groups[0].messages[0].text,'b 的发言')
  act('message',{id:'room',text:'第二句'},'b')
  const baseline = reads
  read('hive')
  assert.equal(reads,baseline)
  assert.equal(read('group/room','b').groups[0].messages.at(-1).text,'第二句')
  assert.equal(read('group/room').groups[0].messages.length,1)
  act('message',{id:'room',text:'同毫秒追加'})
  assert.equal(read('hive').groups[0].messages.at(-1).text,'同毫秒追加')
  hive.stop()
  const reopened = house(db)
  assert.deepEqual(reopened.read('hive').groups,read('hive').groups)
  assert.deepEqual(reopened.read('desk','b').groups,read('desk','b').groups)
})

test('device activity and session state refresh without a new group message', () => {
  using db = new DatabaseSync(':memory:')
  const {act,read,worker,advance} = house(db)
  const agentId = read('desk').agents.find(a=>a.kind==='model').id
  const {id} = act('session',{agentId})
  act('message',{id,text:'仅在打开会话时显示'})
  const before = read('desk')
  assert.equal(before.groups[0].session.queued,true)
  assert.equal(before.agents.find(a=>a.id===agentId).status,'offline')
  assert.doesNotMatch(JSON.stringify(before),/仅在打开会话/)
  const {job} = worker('claim')
  worker('heartbeat',{id:job.id,revision:job.revision,activity:'search'})
  const live = read('forum')
  const agent = live.agents.find(a=>a.id===agentId)
  assert.equal(agent.status,'busy')
  assert.equal(agent.activity.mode,'read')
  assert.equal(agent.session.queued,false)
  assert.equal(live.devices.find(d=>d.id==='desk').online,true)
  act('end-session',{id})
  const ended = read('group/'+id)
  assert.equal(ended.groups[0].session.status,'ended')
  assert.equal(ended.groups[0].messages[0].text,'仅在打开会话时显示')
  assert.equal(ended.agents.find(a=>a.id===agentId).activity,null)
  assert.equal(before.groups[0].session.status,'running')
  advance(16000)
  assert.equal(read('desk').devices.find(d=>d.id==='desk').online,false)
})
