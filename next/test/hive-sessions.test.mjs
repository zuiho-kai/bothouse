import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate as turn } from 'node:timers/promises'
import { compose } from '../app.mjs'

const user = name => ({
  webToken: 'synthetic-web-token-' + name,
  models: { Ana: {}, Bo: {} },
  devices: { desk: { token: 'synthetic-worker-token-' + name, models: ['Remote'] } },
})

async function house(t) {
  const db = new DatabaseSync(':memory:')
  let app, time = 100000
  const calls = []
  async function start() {
    app = await compose(db, { life:false, users:{ me:user('me'), other:user('other') } }, {
      now: () => time,
      execute: (job, config, signal) => new Promise(resolve => calls.push({ job, signal, resolve })),
    })
    app.start()
  }
  await start()
  t.after(async () => { await app.stop(); db.close() })
  const hive = (owner='me') => app.state(owner).hive
  const act = (op, payload = {}, owner = 'me') =>
    app.handle(owner,'hive',{op, role:app.defaultRole(owner), ...payload})
  const agent = name => hive().agents.find(a => a.name === name).id
  return {
    calls, act, hive, agent, tag: () => app.tag('me'),
    open: (name, owner) => act('session',{agentId:agent(name)},owner),
    send: (id,text,requestId,owner) => act('message',{id,text,requestId},owner),
    remote: (op,body = {}) => app.accept({owner:'me',device:'desk'},op,body),
    external: data => app.handle('me','external',data),
    mcp: (token,name,args) => app.mcp({headers:{authorization:'Bearer '+token}},{name,arguments:args}),
    advance: ms => { time += ms },
    async restart() { await app.stop(); await start(); await turn() },
    async answer(n,text) { await turn(); calls[n].resolve(text); await turn() },
  }
}

test('opening a one-member private thread reuses its history but no other rooms, people or accounts', async t => {
  const f = await house(t)
  const ana = f.agent('Ana')
  const previous = await f.act('create',{title:'Ana · 单独会话',members:[ana]})
  await f.act('message',{id:previous.id,to:ana,private:true,text:'上次约在东门'})
  await f.answer(0,'记得东门')
  const shared = await f.act('create',{title:'另一个群',members:[ana,f.agent('Bo')]})
  await f.act('message',{id:shared.id,to:ana,private:true,text:'多人群内的私信'})
  await f.answer(1,'仅留在多人群')
  const current = await f.open('Ana')
  assert.equal(current.id,previous.id)
  assert.equal(current.session.status,'idle')
  assert.equal(f.calls.length,2)
  assert.equal(f.hive().agents.find(a=>a.id===ana).session.id,current.id)
  await f.send(current.id,'我们在哪集合？')
  await f.answer(2,'我们约在东门')
  assert.match(f.calls[2].job.input.text,/上次约在东门/)
  assert.match(f.calls[2].job.input.text,/记得东门/)
  assert.doesNotMatch(f.calls[2].job.input.text,/多人群/)
  const other = await f.open('Ana','other')
  assert.notEqual(other.id,current.id)
  await f.send(other.id,'什么时候？',undefined,'other')
  await f.answer(3,'还未约定')
  assert.doesNotMatch(f.calls[3].job.input.text,/东门|多人群/)
  await assert.rejects(f.act('join',{id:current.id,members:[f.agent('Bo')]}),{status:409})
  await assert.rejects(f.act('end-session',{id:shared.id}),{status:409})
  await assert.rejects(f.act('end-session',{id:current.id},'other'),{status:404})
})

test('end interrupts only the selected execution; reopen and restart never repeat an unanswered message', async t => {
  const f = await house(t)
  const {id} = await f.open('Ana')
  const b = await f.open('Bo')
  await f.send(id,'只属于 Ana 的旧消息','first')
  await f.send(b.id,'只属于 Bo 的问题','second')
  await turn()
  assert.equal(f.hive().sessions.find(s=>s.id===id).status,'running')
  const ended = await f.act('end-session',{id})
  assert.equal(ended.session.status,'ended')
  assert.ok(f.calls[0].signal.aborted)
  assert.ok(!f.calls[1].signal.aborted)
  await f.answer(0,'迟到的旧回复')
  await f.answer(1,'Bo 的回复')
  await f.restart()
  assert.equal((await f.open('Ana')).session.status,'ended')
  await f.send(id,'只属于 Ana 的旧消息','first')
  await turn()
  assert.equal(f.calls.length,2)
  assert.equal(f.hive().sessions.find(s=>s.id===id).status,'ended')
  await f.send(id,'新问题','fresh')
  await f.answer(2,'新回复')
  assert.doesNotMatch(f.calls[2].job.input.text,/Bo 的|旧消息|迟到/)
  assert.equal((await f.open('Ana')).session.status,'idle')
  assert.deepEqual((await f.open('Ana')).messages.map(m=>m.text),['只属于 Ana 的旧消息','新问题','新回复'])
})

test('end-all cancels queued and active conversations, leaving normal groups and other accounts intact', async t => {
  const f = await house(t)
  const a = await f.open('Ana')
  const r = await f.open('Remote')
  const other = await f.open('Ana','other')
  const shared = await f.act('create',{title:'多人',members:[f.agent('Ana'),f.agent('Bo')]})
  await f.send(a.id,'会话 A')
  await f.send(r.id,'设备未领取')
  await f.send(other.id,'其他用户',undefined,'other')
  await f.act('message',{id:shared.id,to:f.agent('Bo'),text:'多人群提问'})
  await turn()
  assert.deepEqual(await f.act('end-all'),{ended:2})
  assert.ok(f.calls[0].signal.aborted)
  assert.ok(!f.calls[1].signal.aborted && !f.calls[2].signal.aborted)
  assert.equal(f.remote('claim').job,null)
  assert.deepEqual(await f.act('end-all'),{ended:0})
  await f.answer(1,'用户二完成')
  await f.answer(2,'普通群完成')
  await f.restart()
  assert.equal(f.remote('claim').job,null)
  assert.equal(f.calls.length,3)
})

test('idle expiry uses completed activity, updates validators and preserves context across restart', async t => {
  t.mock.timers.enable({apis:['setInterval']})
  const f = await house(t)
  const {id} = await f.open('Ana')
  const before = f.tag()
  assert.deepEqual(await f.act('session-timeout',{idleMinutes:1}),{idleMinutes:1})
  assert.notEqual(f.tag(),before)
  await assert.rejects(f.act('session-timeout',{idleMinutes:-1}),{status:400})
  await f.send(id,'谈谈三月的海风')
  await turn()
  f.advance(61000)
  assert.equal(f.hive().sessions[0].status,'running')
  await f.answer(0,'三月的海风还很凉')
  assert.equal(f.hive().sessions[0].status,'idle')
  const activeTag = f.tag()
  f.advance(61000)
  t.mock.timers.tick(1000)
  assert.equal(f.hive().sessions[0].status,'ended')
  assert.notEqual(f.tag(),activeTag)
  await f.restart()
  assert.equal(f.hive().idleMinutes,1)
  await f.send(id,'那时冷吗？')
  await f.answer(1,'会有点冷')
  assert.match(f.calls[1].job.input.text,/三月的海风还很凉/)
  await f.act('session-timeout',{idleMinutes:0})
})

test('inventory can be addressed as a tool but cannot stand in for a planning model or session', async t => {
  const f = await house(t)
  const files = f.agent('文件清单')
  await assert.rejects(f.open('文件清单'),/文件清单/)
  for (const mode of ['review','proposals','split']) {
    await assert.rejects(f.act('create',{goal:'写日程',mode,members:[files,f.agent('Ana')]}),/文件清单/)
  }
  assert.equal(f.hive().groups.length,0)
  const room = await f.act('create',{members:[files]})
  await f.act('message',{id:room.id,to:files,text:'盘点目录'})
  await f.answer(0,'清单')
  assert.equal(f.calls[0].job.kind,'inventory')
})

test('MCP presence invalidates the snapshot and revocation ends only that member session', async t => {
  const f = await house(t)
  const external = await f.external({op:'register',name:'外部伙伴'})
  const {id} = await f.open('外部伙伴')
  const before = f.tag()
  await f.mcp(external.token,'hive_view',{groupId:id})
  assert.notEqual(f.tag(),before)
  const online = f.tag()
  f.advance(91000)
  assert.notEqual(f.tag(),online)
  await f.send(id,'请帮忙')
  assert.equal(f.calls.length,0)
  const send = (text,to) => f.mcp(external.token,'hive_send',{groupId:id,text,...to && {to}})
  await assert.rejects(send('不得广播','all'),{status:409})
  await f.act('end-session',{id})
  await assert.rejects(send('不能自行重启'),{status:409})
  await f.send(id,'现在可以继续')
  const {group} = await send('回给用户')
  assert.ok(group.messages.every(m=>m.private))
  assert.equal(group.messages.at(-1).to,'user')
  await f.external({op:'revoke',id:external.id})
  assert.equal(f.hive().sessions[0].status,'ended')
  await assert.rejects(f.send(id,'不要发送给已撤销的成员'),{status:409})
  await assert.rejects(f.mcp(external.token,'hive_view',{groupId:id}),{status:401})
})

test('restart discards both a pending remote request and interrupted local work without clearing the transcript', async t => {
  const f = await house(t)
  const a = await f.open('Ana')
  const r = await f.open('Remote')
  await f.send(a.id,'尚在执行')
  const queued = await f.send(r.id,'尚未领取')
  assert.equal(queued.session.queued,true)
  await turn()
  await f.restart()
  assert.ok(f.calls[0].signal.aborted)
  assert.equal(f.calls.length,1)
  assert.equal(f.remote('claim').job,null)
  assert.equal((await f.open('Ana')).messages[0].text,'尚在执行')
  assert.ok(f.hive().sessions.every(s=>s.status==='ended'))
  await f.send(r.id,'只做这次')
  const job = f.remote('claim').job
  assert.doesNotMatch(job.input.text,/尚未领取/)
  await f.act('end-session',{id:r.id})
  assert.equal(f.remote('heartbeat',job).accepted,false)
  assert.equal(f.remote('finish',{...job,result:'迟到'}).accepted,false)
  assert.equal((await f.open('Remote')).messages.length,2)
})

test('short history stays bounded while the newest message can still use the full model budget', async t => {
  const f = await house(t)
  const {id} = await f.open('Bo')
  for (let i=0;i<6;i++) {
    await f.send(id,'问题'+i)
    await f.answer(i,'回复'+i)
  }
  const prompt = f.calls[5].job.input.text
  assert.doesNotMatch(prompt,/问题0|回复0/)
  assert.match(prompt,/回复1[\s\S]+回复4[\s\S]+问题5/)
  const large = '新'.repeat(31998)+'结束'
  await f.send(id,large)
  await f.answer(6,'收到了')
  assert.equal(f.calls[6].job.input.text,large)
})

test('directed group questions carry recent public requirements without other rooms, proposals or private messages', async t => {
  const f = await house(t)
  const members = [f.agent('Ana'),f.agent('Bo')]
  const other = await f.act('create',{members})
  await f.act('message',{id:other.id,text:'另一群的消息'})
  const {id} = await f.act('create',{members,mode:'proposals',goal:'制定春游计划'})
  await f.answer(0,'第一份独立提案')
  await f.answer(1,'第二份独立提案')
  await f.answer(2,'汇总方案')
  await f.act('message',{id,to:members[0],private:true,text:'私人地址'})
  await f.answer(3,'私人答复')
  await f.act('message',{id,text:'周六出发'})
  await f.act('message',{id,text:'每人最多两百'})
  await f.act('message',{id,to:members[1],text:'交通如何安排？'})
  await f.answer(4,'坐火车')
  const prompt = f.calls[4].job.input.text
  assert.match(prompt,/制定春游计划[\s\S]+周六出发[\s\S]+每人最多两百[\s\S]+交通如何安排/)
  assert.doesNotMatch(prompt,/私人|另一群|独立提案|汇总方案/)
})
