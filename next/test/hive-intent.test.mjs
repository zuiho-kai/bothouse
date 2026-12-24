import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

// Drive both chat and the group board through the local HTTP service. Only the
// foreground model and background executors are replaced.
async function house(t,extra={}) {
  const turns = [], calls = []
  const server = await start({
    port:0, config:{life:false,users:{me:{legacyIntake:true,models:{Ana:{},Bo:{}},defaultModel:'Ana',...extra}}},
    generate(_,input) { turns.push(input.text); return '普通回复 · '+input.text },
    execute(job,_,signal) {
      const {promise,resolve} = Promise.withResolvers()
      calls.push({job,signal,resolve})
      signal.addEventListener('abort',()=>resolve('取消的结果'))
      return promise
    },
  })
  t.after(()=>server.close())
  async function api(action,body) {
    const response = await fetch(server.url+'/api/'+action, body && {
      method:'POST', headers:{'content-type':'application/json'}, body:JSON.stringify({role:'claude',...body}),
    })
    const data = await response.json()
    assert.equal(response.status,200,data.error)
    return data
  }
  const state = () => api('state')
  const chat = async (text,opts) => (await api('chat',{text,...opts})).reply
  const act = (op,data) => api('hive',{op,...data})
  const agents = (await state()).hive.agents
  const ana = agents.find(a=>a.name==='Ana')?.id
  const room = async title => (await state()).hive.groups.find(g=>g.title===title)
  return {chat,act,ana,turns,calls,room,state,url:server.url}
}

test('ordinary conversation after a pause keeps short follow-ups out of the hive', async t => {
  const {chat,calls,turns,room} = await house(t)
  await chat('开个出行群，分工安排时间和地点')
  await t.waitFor(()=>assert.equal(calls.length,2))
  assert.match(await chat('暂停出行群'),/已暂停/)
  assert.ok(calls.every(c=>c.signal.aborted))
  const ordinary = ['写一篇短篇小说，先说开头','继续','请继续一下','恢复工作','暂停','补一句：阳光洒在海边']
  for (const text of ordinary) assert.equal(await chat(text),'普通回复 · '+text)
  assert.deepEqual(turns,ordinary)
  assert.equal((await room('出行')).paused,true)
  assert.equal(calls.length,2)
  assert.match(await chat('继续出行群'),/已恢复/)
  await t.waitFor(()=>assert.equal(calls.length,4))
  assert.match(await chat('暂停'),/已暂停/)
  assert.match(await chat('继续'),/已恢复/)
  await t.waitFor(()=>assert.equal(calls.length,6))
  assert.equal(turns.length,ordinary.length)
})

test('a personal job takes back progress follow-ups after a group discussion', async t => {
  const {chat,turns,calls} = await house(t)
  await chat('开个出行群，邀请 Ana 和 Bo')
  assert.match(await chat('进度呢？'),/出行/)
  await chat('/后台 Ana 整理会议资料')
  assert.match(await chat('进度呢？'),/整理会议资料/)
  assert.match(await chat('出行群进度如何？'),/出行/)
  assert.equal(calls.length,1)
  assert.equal(turns.length,0)
})

test('a named computer receives the draft in the documented independent review, with no edit grant', async t => {
  const token = 'fixture-worker-in-study'
  const {chat,state,url,turns,calls} = await house(t,{
    models:{claude:{},codex:{}},defaultModel:'claude',
    devices:{study:{name:'书房',models:['claude'],token}},
  })
  const request = '让书房电脑上的 Claude Code 写个日程导出工具，Codex 独立审一下。等我选导出格式，或者你们做完再叫我。'
  assert.match(await chat(request),/已建群.*独立审阅.*Claude Code（书房）.*Codex（这台电脑）/s)
  const {agents,groups} = (await state()).hive
  assert.equal(groups.length,1)
  assert.equal(groups[0].goal,request)
  assert.deepEqual(groups[0].members.map(id=>agents.find(a=>a.id===id).model),['study/claude','codex'])
  assert.equal(turns.length,0)
  assert.equal(calls.length,0)
  const worker = async (op,body={}) => (await fetch(url+'/worker/'+op,{
    method:'POST',headers:{Authorization:'Bearer '+token,'Content-Type':'application/json'},body:JSON.stringify(body),
  })).json()
  const {job} = await worker('claim')
  assert.equal(job.model,'claude')
  assert.equal(job.input.edit,undefined)
  assert.equal((await worker('finish',{id:job.id,revision:job.revision,result:'初稿已写'})).accepted,true)
  await t.waitFor(()=>assert.equal(calls.length,1))
  assert.equal(calls[0].job.model,'codex')
  assert.equal(calls[0].job.input.edit,undefined)
  assert.match(calls[0].job.input.text,/初稿已写/)
  calls[0].resolve('独立复核完成')
  await t.waitFor(async()=>{
    const notices = (await state()).messages.filter(m=>m.from==='notice')
    assert.equal(notices.length,1)
    assert.match(notices[0].text,/初稿已写.*独立复核完成/s)
  })
  assert.equal((await worker('claim')).job,null)
  assert.equal(calls.length,1)
  assert.equal(turns.length,0)
})

test('a private member receipt or a different role cannot control the only public group', async t => {
  const {chat,act,ana,calls,room} = await house(t)
  await chat('开个出行群，邀请 Ana 和 Bo')
  await chat('暂停出行群')
  assert.equal(await chat('继续',{role:'gpt'}),'普通回复 · 继续')
  await chat('讲故事',{direct:true})
  const {id} = await act('session',{agentId:ana})
  await act('message',{id,text:'核对这行'})
  await t.waitFor(()=>assert.equal(calls.length,1))
  calls[0].resolve('已核对')
  await t.waitFor(async()=>assert.equal((await room('Ana · 单独会话')).session.status,'idle'))
  assert.equal(await chat('继续'),'普通回复 · 继续')
  assert.equal((await room('出行')).paused,true)
  assert.equal(calls.length,1)
})

test('an incoming blocker identifies the correct group but cannot hijack a story continuation', async t => {
  const {chat,act,ana,calls,room} = await house(t)
  const {id} = await act('create',{title:'报表',members:[ana]})
  await act('task',{id,taskId:'table',title:'导出',assignee:ana})
  await t.waitFor(()=>assert.equal(calls.length,1))
  await chat('开个出行群，邀请 Ana 和 Bo')
  await chat('暂停出行群')
  await chat('讲一个故事')
  calls[0].resolve('需要决定：CSV 还是 JSON？')
  await t.waitFor(async()=>assert.equal((await room('报表')).tasks[0].status,'waiting'))
  assert.equal(await chat('继续'),'普通回复 · 继续')
  assert.equal((await room('出行')).paused,true)
  assert.match(await chat('报表群进度呢？'),/CSV/)
  assert.match(await chat('我决定：用 CSV'),/报表/)
  await t.waitFor(()=>assert.equal(calls.length,2))
  assert.match(calls[1].job.input.text,/用 CSV/)
})

test('a follow-up can answer a new group receipt while a different group was last discussed', async t => {
  const {chat,act,ana,calls,room,turns} = await house(t)
  const {id} = await act('create',{title:'报表',members:[ana]})
  await act('task',{id,title:'导出',assignee:ana})
  await t.waitFor(()=>assert.equal(calls.length,1))
  await chat('开个出行群，邀请 Ana 和 Bo')
  calls[0].resolve('需要决定：CSV 还是 JSON？')
  await t.waitFor(async()=>assert.equal((await room('报表')).tasks[0].status,'waiting'))
  assert.match(await chat('我决定：用 CSV'),/报表/)
  await t.waitFor(()=>assert.equal(calls.length,2))
  calls[1].resolve('导出完毕')
  await t.waitFor(async()=>assert.equal((await room('报表')).tasks[0].status,'done'))
  assert.match(await chat('有结果了吗？'),/导出完毕/)
  assert.equal(turns.length,0)
})
