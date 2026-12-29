import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function house(t) {
  const db = new DatabaseSync(':memory:')
  const user = () => ({
    webToken: randomUUID(), devices: {
      desk: { token:randomUUID(), models:['codex','claude'] },
      laptop: { token:randomUUID(), models:['codex'] },
    },
  })
  const users = { a:user(), b:user() }
  let now = 100000
  const app = await compose(db,{users,life:false},{now:()=>now})
  app.start()
  t.after(async () => { await app.stop(); db.close() })
  const role = 'claude'
  function client(owner,device='desk') {
    const token = users[owner].devices[device].token
    const binding = app.auth.worker({headers:{authorization:'Bearer '+token}})
    const state = (view='desk') => app.state(owner,role,view).hive.agents
    const agent = (model='codex',view) => state(view).find(a=>a.model===device+'/'+model)
    return {
      state, agent, tag:()=>app.tag(owner,role,'desk'),
      act:(op,input)=>app.handle(owner,'hive',{role,op,...input}),
      submit:(model='codex')=>app.handle(owner,'jobs',model
        ? {role,kind:'model',model:device+'/'+model,text:'普通委托正文'}
        : {role,kind:'inventory',device}),
      claim:()=>app.accept(binding,'claim',{}).job,
      beat:({id,revision},activity)=>app.accept(binding,'heartbeat',{id,revision,activity}).accepted,
      finish:({id,revision})=>app.accept(binding,'finish',{id,revision,result:'完成'}).accepted,
    }
  }
  return { client, advance:ms=>{now+=ms} }
}

test('one member keeps all concurrent group and personal tools until each ends', async t => {
  const {client,advance} = await house(t)
  const a = client('a')
  const assignee = a.agent().id
  await a.submit()
  const personal = a.claim()
  assert.ok(a.beat(personal,'codex'))
  const tasks = []
  for (const [id,taskId] of [['alpha','draft'],['alpha','check'],['beta','draft']]) {
    if (taskId==='draft') await a.act('create',{id,members:[assignee]})
    await a.act('task',{id,taskId,assignee,title:'核实',detail:'保密内容'.repeat(500)})
    advance(10)
    const job = a.claim()
    tasks.push(job)
    assert.ok(a.beat(job,'search'))
  }
  const [first,second,third] = tasks
  const tag = a.tag()
  assert.ok(a.beat(second,'command'))
  assert.notEqual(a.tag(),tag)
  const expected = [
    [first.id,'alpha','draft','read',20],
    [second.id,'alpha','check','cli',10],
    [third.id,'beta','draft','read',0],
    [personal.id,undefined,undefined,'cli',30],
  ]
  for (const view of ['desk','forum','hive','group/alpha']) {
    const agent = a.agent('codex',view)
    assert.equal(agent.status,'busy')
    assert.equal(agent.activity.id,first.id)
    assert.deepEqual(agent.activities.map(j=>[j.id,j.group,j.task,j.mode,j.elapsedMs]),expected)
    assert.doesNotMatch(JSON.stringify(agent),/普通委托正文|保密内容/)
  }
  assert.ok(a.finish(second))
  assert.deepEqual(a.agent().activities.map(j=>j.id),[first.id,third.id,personal.id])
  await a.act('pause',{id:'alpha'})
  assert.equal(a.beat(first,'search'),false)
  assert.equal(a.agent().activity.id,third.id)
  assert.ok(a.finish(third))
  assert.equal(a.agent().activity.id,personal.id)
  assert.ok(a.finish(personal))
  assert.deepEqual(a.agent().activities,[])
  assert.equal(a.agent().activity,null)
  assert.equal(a.agent().status,'idle')
})

test('same-name devices stay isolated by owner and repeated snapshots never accumulate tool entries', async t => {
  const {client} = await house(t)
  const a = client('a'), b = client('b'), laptop = client('a','laptop')
  await b.submit()
  const other = b.claim()
  await laptop.submit()
  const away = laptop.claim()
  for (const model of ['codex','codex','claude',null,null,'codex']) await a.submit(model)
  const first = a.claim(), second = a.claim(), claude = a.claim(), scan = a.claim(), extra = a.claim()
  assert.ok(a.beat(first,'command'))
  assert.ok(a.beat(second,'command'))
  assert.ok(a.beat(claude,'read'))
  assert.ok(a.beat(scan,'inventory'))
  assert.ok(a.beat(extra,'inventory'))
  const live = a.state()
  const ids = agent=>agent.activities.map(j=>j.id)
  assert.deepEqual(ids(a.agent()),[first.id,second.id])
  assert.deepEqual(ids(a.agent('claude')),[claude.id])
  assert.deepEqual(ids(live.find(a=>a.id==='files-desk')),[scan.id,extra.id])
  assert.deepEqual(ids(b.agent()),[other.id])
  assert.deepEqual(ids(laptop.agent()),[away.id])
  assert.equal(live.flatMap(ids).length,6)
  for (let i=0;i<5;i++) {
    assert.ok(a.beat(first,'command'))
    assert.deepEqual(a.state(),live)
  }
  assert.ok(a.finish(first))
  assert.deepEqual(ids(a.agent()),[second.id])
  assert.equal(a.agent().activity.id,second.id)
  assert.deepEqual(ids(b.agent()),[other.id])
})

test('local parallel callbacks map to one member and disappear independently', async t => {
  const db = new DatabaseSync(':memory:')
  const running = []
  const app = await compose(db,{life:false, users:{me:{models:{writer:{}}}}},{
    execute(job,config,signal,report) {
      const {promise,resolve} = Promise.withResolvers()
      running.push({id:job.id,resolve})
      report('chat')
      return promise
    },
  })
  app.start()
  t.after(async () => { await app.stop(); db.close() })
  for (const text of ['第一条','第二条'])
    await app.handle('me','jobs',{kind:'model',model:'writer',role:'gpt',text})
  await t.waitFor(()=>assert.equal(running.length,2))
  const member = ()=>app.state('me','gpt','desk').hive.agents.find(a=>a.name==='writer')
  assert.deepEqual(member().activities.map(j=>[j.id,j.mode]),running.map(j=>[j.id,'api']))
  running[0].resolve('完成')
  await t.waitFor(()=>assert.equal(member().activity.id,running[1].id))
  running[1].resolve('完成')
  await t.waitFor(()=>assert.deepEqual(member().activities,[]))
})
