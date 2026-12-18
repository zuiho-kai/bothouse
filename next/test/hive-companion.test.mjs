import assert from 'node:assert/strict'
import test from 'node:test'
import { companion } from '../hive/companion.mjs'

const agents = [
  { id: 'code', name: 'Codex', model: 'codex', device: 'local', status: 'busy' },
  { id: 'writer', name: 'Claude Code', model: 'claude', device: 'local', status: 'idle' },
  { id: 'reviewer', name: '小明', model: 'draft', device: 'desk', status: 'offline' },
]
const devices = [{ id: 'desk', name: '办公室', online: false, latency: 23 }]
const group = {
  id: 'abcd1234-2', title: '协议', members: ['writer', 'code'], mode: 'review',
  paused: false, goal: '核对通信协议', workspace: 'D:\\repo', messages: [],
  tasks: [
    { id: 'draft001-1', title: '写初稿', assignee: 'writer', status: 'done', revision: 2, results: [
      { id: 'old', from: 'writer', text: '旧版内容', revision: 1 },
      { id: 'r1', from: 'writer', text: '整理在 docs/protocol.md', revision: 2 },
    ] },
    { id: 'review02-2', title: '复核', assignee: 'code', status: 'waiting', revision: 1,
      blocker: '等用户确定协议版本', results: [] },
  ],
}
const other = { ...group, id: 'zzzz8888-3', title: '发布', tasks: [], members: ['code', 'reviewer'], paused: true }

function fixture(changes = {}) {
  const calls = []
  const ask = text => companion(text, {
    groups: [group, other], agents, devices,
    recentGroup: () => changes.focus,
    async act(payload) {
      calls.push(payload)
      return payload.op === 'create' ? { ...group, ...payload, id: 'new', title: payload.title || '新群' }
        : [group, other].find(g => g.id === payload.id)
    },
    ...changes,
  })
  return { ask, calls }
}

test('the companion stays out of ordinary chat, examples, questions and negative requests', async () => {
  const { ask, calls } = fixture({ focus: group.id })
  for (const text of ['今天吃什么？', '我喜欢 Claude Code', '写个脚本给我', '不要开群', '先别喊停',
    '“给协议群说：开始”是什么意思', '怎么新建一个群？', '我昨天建了个群', '我刚刚和 Claude 打了招呼', '继续讲故事', '协议群暂停？']) {
    assert.equal(await ask(text), null, text)
  }
  assert.deepEqual(calls, [])
  assert.equal(await fixture().ask('继续'), null)
  assert.equal(await fixture().ask('暂停'), null)
})

test('hive-wide and focused status answers cite current assignments and receipts without waking an agent', async () => {
  const { ask, calls } = fixture()
  const { reply } = await ask('简单看看蜂巢里面的家伙在干什么，都有谁，他们得任务进度！')
  for (const key of ['协议', '核对通信协议', '1/2', 'Claude Code', 'docs/protocol.md', 'Codex', '等用户确定协议版本', '发布', '暂停']) {
    assert.ok(reply.includes(key), key)
  }
  assert.doesNotMatch(reply, /旧版内容/)
  const answer = await ask('协议群卡在哪里，谁负责？')
  assert.equal(answer.groupId, group.id)
  assert.match(answer.reply, /review02/)
  assert.doesNotMatch(answer.reply, /发布/)
  assert.match((await ask('谁在忙？')).reply, /Codex/)
  assert.match((await ask('蜂巢里的成员有哪些？')).reply, /小明.*办公室.*离线/)
  assert.match((await ask('你可以如何帮我对蜂巢进行管理呢')).reply, /开群.*传话/s)
  assert.deepEqual(calls, [])
})

test('creating groups preserves role order, the requested folder, the task and its constraints', async () => {
  const { ask, calls } = fixture()
  const response = await ask('帮我建一个叫「重构」的群，工作目录是“D:\\Work Area\\repo”，交给 Claude Code 写登录页，再让 Codex 背靠背审阅，别改接口。')
  assert.equal(response.groupId, 'new')
  assert.equal(calls[0].op, 'create')
  assert.equal(calls[0].mode, 'review')
  assert.equal(calls[0].title, '重构')
  assert.equal(calls[0].workspace, 'D:\\Work Area\\repo')
  assert.deepEqual(calls[0].members, ['writer', 'code'])
  assert.match(calls[0].goal, /登录页.*别改接口/)
  await ask('让 Codex 和 Claude 分别出方案再汇总，目标是降延迟')
  await ask('在 /tmp/repo 下开群，让 Claude 和 Codex 分工做迁移')
  await ask('开个群，聊聊本周安排')
  assert.deepEqual(calls.map(c => c.mode), ['review', 'proposals', 'split', 'chat'])
  assert.equal(calls[2].workspace, '/tmp/repo')
  assert.deepEqual(calls[3].members, ['code', 'writer'])
})

test('a broadcast never wakes someone merely named inside its text, directed replies use one member', async () => {
  const { ask, calls } = fixture({ focus: other.id })
  await ask('给协议群说：先别动接口，让 Codex 等通知。')
  await ask('告诉协议群里的 Claude Code：保留 v1')
  await ask('给发布群补一句：只发中文版')
  await ask('跟小明说，先等一下')
  assert.deepEqual(calls, [
    { op: 'message', id: group.id, to: 'all', text: '先别动接口，让 Codex 等通知。' },
    { op: 'message', id: group.id, to: 'writer', text: '保留 v1' },
    { op: 'message', id: other.id, to: 'all', text: '只发中文版' },
    { op: 'message', id: other.id, to: 'reviewer', text: '先等一下' },
  ])
})

test('pause and resume use the explicit group or the remembered focus, with one action per message', async () => {
  const { ask, calls } = fixture({ focus: group.id })
  assert.match((await ask('把协议群喊停')).reply, /暂停.*点名.*继续/)
  await ask('继续发布群')
  await ask('补一句，输出 Markdown')
  await ask('跟 Claude 打个招呼 快速')
  assert.deepEqual(calls.map(c => [c.op, c.id]), [
    ['pause', group.id], ['resume', other.id], ['message', group.id], ['message', group.id],
  ])
  assert.equal(calls[2].to, 'all')
  assert.equal(calls[3].to, 'writer')
  assert.match(calls[3].text, /招呼|你好/)
})

test('directing a message resumes a paused group and broadcasts remain quiet', async () => {
  const { ask, calls } = fixture({ focus: other.id })
  assert.match((await ask('给发布群说：收到')).reply, /仍暂停/)
  assert.match((await ask('告诉发布群里的 Codex：按新版做')).reply, /已恢复/)
  assert.deepEqual(calls.map(p => [p.op, p.to]), [['message', 'all'], ['message', 'code']])
})

test('ambiguous or unknown targets ask for clarification without doing anything', async () => {
  const { ask, calls } = fixture()
  assert.match((await ask('喊停')).reply, /协议.*发布/s)
  assert.match((await ask('传话给 Codex：先别改')).reply, /协议.*发布/s)
  assert.match((await ask('告诉协议群的小明：改文档')).reply, /小明/)
  assert.match((await ask('给不存在的群说：改文档')).reply, /群/)
  assert.match((await ask('让 Claude 和不存在的助手 分别出方案再汇总')).reply, /成员/)
  assert.deepEqual(calls, [])
})

test('messages preserve quoted instructions, never turn negative statements into operations, and respect privacy', async () => {
  const { ask, calls } = fixture({ focus: group.id })
  await ask('私信 Claude Code：请和 Codex 打个招呼，先别动接口')
  await ask('发到协议群：Claude 和 Codex 分别出方案再汇总')
  await ask('传话给协议群的 Codex：如果做不到，就暂停')
  assert.deepEqual(calls, [
    { op: 'message', id: group.id, to: 'writer', private: true, text: '请和 Codex 打个招呼，先别动接口' },
    { op: 'message', id: group.id, to: 'all', text: 'Claude 和 Codex 分别出方案再汇总' },
    { op: 'message', id: group.id, to: 'code', text: '如果做不到，就暂停' },
  ])
  for (const text of ['协议群不要暂停', '建个群可以吗？', '我刚才想补一句怎么说', '如果要喊停', '给家人说了晚安', '我想继续']) {
    assert.equal(await ask(text), null, text)
  }
  assert.equal(calls.length, 3)
})

test('task decisions and supplements only affect an unambiguous current task revision', async () => {
  const { ask, calls } = fixture({ focus: group.id })
  await ask('我的决定是：采用 v2，保留兼容层')
  await ask('给协议群的复核任务补一句：覆盖断网重连')
  await ask('把协议群的工作目录改为 “D:\\Work Area”')
  assert.deepEqual(calls, [
    { op: 'decide', id: group.id, taskId: 'review02-2', revision: 1, text: '采用 v2，保留兼容层' },
    { op: 'supplement', id: group.id, taskId: 'review02-2', revision: 1, text: '覆盖断网重连' },
    { op: 'workspace', id: group.id, workspace: 'D:\\Work Area' },
  ])
  const waiting = { ...group, tasks: [group.tasks[1], { ...group.tasks[1], id: 'other', title: '草稿' }] }
  const many = fixture({ groups: [waiting], focus: waiting.id })
  assert.match((await many.ask('我的决定是：按原方案做')).reply, /复核.*草稿/s)
  assert.deepEqual(many.calls, [])
})

test('group aliases and duplicate agent names require a clear choice', async () => {
  const { ask, calls } = fixture({ groups: [group, { ...other, title: '协议' }] })
  assert.match((await ask('给协议群说：先停')).reply, /abcd1234.*zzzz8888/s)
  await ask('给 #abcd1234 说：先停')
  assert.equal(calls[0].id, group.id)
  const duplicate = fixture({ agents: [...agents, { ...agents[0], id: 'other', device: 'desk' }] })
  assert.match((await duplicate.ask('让 Claude 和 Codex 分别出方案再汇总')).reply, /成员/)
  assert.deepEqual(duplicate.calls, [])
})

test('explicit recipients keep the quoted command as text even without a recent group', async () => {
  const { ask, calls } = fixture()
  await ask('转告 Claude：我决定用蓝色')
  await ask('告诉协议群的 Claude：把工作目录改为 /tmp/report')
  assert.deepEqual(calls,[
    { op:'message', id:group.id, to:'writer', text:'我决定用蓝色' },
    { op:'message', id:group.id, to:'writer', text:'把工作目录改为 /tmp/report' },
  ])
})

test('natural creation accepts unquoted titles and an explicit roster without dropping a goal', async () => {
  const { ask, calls } = fixture()
  await ask('开个群叫发布复盘，成员是 Claude Code 和 Codex，目标是检查草稿')
  await ask('新建一个迁移群，让 Codex 和 Claude 分工做迁移')
  assert.equal(calls[0].title, '发布复盘')
  assert.deepEqual(calls[0].members, ['writer', 'code'])
  assert.match(calls[0].goal, /检查草稿/)
  assert.equal(calls[1].title, '迁移')
  assert.equal(calls[1].mode, 'split')
})

test('review wording respects explicit devices, duplicate names and missing executors', async () => {
  const extra = [
    { id:'desk-code', name:'Codex', model:'desk/codex', device:'desk' },
    { id:'lab-code', name:'Codex', model:'lab/codex', device:'lab' },
  ]
  const {ask,calls} = fixture({
    agents: [...agents,...extra],
    devices: [...devices,{id:'lab',name:'书房电脑'},{id:'local',name:'这台电脑'}],
  })
  for (const verb of ['独立审一下','审一审','再审核一下','复审一下']) {
    await ask('让书房电脑上的 Codex 写工具，办公室的 Codex '+verb)
    assert.deepEqual(calls.at(-1)?.members,['lab-code','desk-code'])
    assert.equal(calls.at(-1)?.mode,'review')
  }
  await ask('让本机的 Codex 起草，Claude 审一下')
  assert.deepEqual(calls.at(-1).members,['code','writer'])
  assert.equal(calls.length,5)
  for (const request of [
    '让 Codex 写工具，Claude 独立审一下',
    '让阳台电脑上的 Claude 写工具，书房电脑上的 Codex 复核',
    '让办公室电脑上的 Claude 写工具，书房电脑上的 Codex 复核',
    '让unknown/Claude 写工具，书房电脑上的 Codex 复核',
  ]) assert.match((await ask(request)).reply,/成员|设备/,request)
  assert.equal(await ask('让办公室的 Codex 写完，Claude 审一下吗？'),null)
  assert.equal(calls.length,5)
})

test('active group questions omit past work and distinguish progress from a returned result', async () => {
  const finished = {...group,id:'done',title:'旧群',tasks:[group.tasks[0]]}
  const current = {...group,tasks:[
    {...group.tasks[1],status:'running',blocker:'',progress:75,update:'还差两段'},
  ]}
  const {ask,calls} = fixture({groups:[finished,current,other]})
  const first = (await ask('还有哪些群在工作？')).reply
  assert.equal((await ask('哪些群在工作？')).reply,first)
  assert.match(first,/协议.*执行中 75%.*还差两段/s)
  assert.doesNotMatch(first,/旧群|发布|办公室|docs\/protocol/)
  current.tasks[0].progress=100
  assert.match((await ask('协议群进度呢？')).reply,/100%.*等待.*回复/)
  assert.deepEqual(calls,[])
})

test('progress qualifies duplicate members and their matching tasks only inside the affected group', async () => {
  const members = ['study','office','writer']
  const parts = members.slice(0,2).map((assignee,i)=>({
    id:'part-'+i,title:'分工 · Codex',assignee,status:'running',revision:1,results:[],
  }))
  const trip = { id:'trip',title:'出行',members,tasks:[...parts,{
    id:'summary',title:'汇总交付',assignee:'study',status:'open',revision:1,results:[],dependsOn:['part-0','part-1'],
  }] }
  const {ask,calls} = fixture({
    groups:[trip,group], devices:[...devices,{id:'lab',name:'书房'}],
    agents:[...agents,{id:'office',device:'desk',name:'Codex'},
      {id:'study',device:'lab',name:'Codex',activities:[{group:'trip'}]}],
  })
  const {reply} = await ask('出行群进度如何？')
  assert.match(reply,/Codex（书房）、Codex（办公室）、Claude Code\n/)
  assert.match(reply,/分工 · Codex（书房） #part-0 v1 · 执行中/)
  assert.match(reply,/分工 · Codex（办公室） #part-1 v1 · 执行中/)
  assert.match(reply,/汇总交付 #summary v1 · Codex（书房） · 等待前置任务「分工 · Codex（书房）」「分工 · Codex（办公室）」/)
  parts[0].status='done'
  const active = (await ask('哪些群在工作？')).reply
  assert.match(active,/等待前置任务「分工 · Codex（办公室）」/)
  assert.match(active,/Codex（书房） 正在回复/)
  assert.doesNotMatch((await ask('协议群进度呢？')).reply,/Codex（|Claude Code（/)
  assert.deepEqual(calls,[])
})
