import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate as turn } from 'node:timers/promises'
import { compose } from '../app.mjs'

// Exercise the real coordinator, queue, event projection and inbox. Only the
// execution boundary and the outbound OneBot request are controlled by the test.
async function house(t) {
  const db = new DatabaseSync(':memory:')
  const me = { models: { Ana: {}, Bo: {} }, devices: { desk: { models: ['Remote'], token: 'fixture-hive-device' } } }
  const onebot = {
    url: 'http://127.0.0.1:3000', inboundToken: 'fixture-hive-onebot',
    bindings: { 101: { owner: 'me', role: 'yu' }, 102: { owner: 'me', role: 'xia' } },
  }
  let app, time = 100000
  const calls = [], sent = []
  async function open() {
    app = await compose(db, { life: false, users: { me }, im: { onebot } }, {
      now: () => time,
      execute: (job, config, signal) => new Promise((resolve, reject) => calls.push({ job, signal, resolve, reject })),
      fetchImpl: async (url, options) => {
        assert.equal(url, onebot.url + '/send_private_msg')
        sent.push(JSON.parse(options.body))
        return Response.json({ status: 'ok', retcode: 0 })
      },
    })
    app.start()
  }
  await open()
  t.after(async () => { await app.stop(); db.close() })
  const state = () => app.state('me')
  const group = () => state().hive.groups[0]
  const names = Object.fromEntries(state().hive.agents.map(a => [a.name, a.id]))
  const act = (op, data = {}) => app.handle('me', 'hive', { id: 'room', role: 'yu', op, ...data })
  const create = (mode = 'chat', goal = '', members = [names.Ana, names.Bo]) =>
    act('create', { title: '出行', mode, members, goal, requestId: 'new' })
  const notice = () => state().messages.filter(m => m.channel === 'hive' && m.from === 'notice')
  return {
    create, act, group, names, calls, sent, notice,
    link: data => app.handle('me', 'link', data),
    pair: data => app.pair(data),
    agents: () => state().hive.agents,
    accept: (device, op, body = {}) => app.accept({ owner: 'me', device }, op, body),
    chat: async text => (await app.handle('me', 'chat', { role: 'yu', text })).reply,
    remote: (op, body = {}) => app.accept({ owner: 'me', device: 'desk' }, op, body),
    im: (user_id, message_id, message) => app.onebot({ user_id, message_id, message, self_id: 999,
      post_type: 'message', message_type: 'private' }),
    async answer(n, text) {
      await t.waitFor(() => assert.ok(calls[n]))
      calls[n].resolve(text)
      await turn()
    },
    async restart(elapsed = 0) { await app.stop(); time += elapsed; await open(); await turn() },
  }
}

test('a user claim dispatches one job, retries are safe and unrelated pending work cannot hide the receipt', async t => {
  const { create, act, calls, names, notice, answer, restart } = await house(t)
  await create()
  await act('task', { taskId: 'one', title: '核对时间' })
  await act('task', { taskId: 'later', title: '暂不指派' })
  const request = { taskId: 'one', assignee: names.Ana, requestId: 'pick', revision: 1 }
  await act('claim', request)
  await answer(0, '19:00')
  await act('claim', request)
  await restart()
  assert.equal(calls.length, 1)
  assert.equal(notice().length, 1)
  assert.match(notice()[0].text, /19:00/)
})

test('a broadcast stays silent and a relayed reply reaches the user once, even across restart', async t => {
  const { create, act, calls, names, notice, answer, restart } = await house(t)
  await create()
  await act('message', { text: '@Ana 给大家看', to: 'all' })
  await turn()
  assert.equal(calls.length, 0)
  const ask = { role: 'xia', requestId: 'point', text: '请确认火车时间', to: names.Ana }
  await act('message', ask)
  await act('message', ask)
  await answer(0, '@Bo：核实一下车次')
  await answer(1, '20:00 出发')
  assert.match(calls[1].job.input.text, /请确认火车时间/)
  await restart()
  assert.equal(calls.length, 2)
  assert.deepEqual(notice().map(m => [m.role, m.text]), [['xia', '「出行」20:00 出发']])
})

test('private answers follow the initiating room, not the group creator or the most recent speaker', async t => {
  const { im, group, names, act, sent, notice, answer, restart } = await house(t)
  await im(101, 1, '开个出行群，邀请 Ana 和 Bo')
  await im(102, 2, '私信出行群的 Ana：确认返程')
  await act('message', { id: group().id, role: 'yu', private: true, to: names.Bo, text: '本地提问' })
  await answer(1, '本地私信回答')
  await answer(0, '返程私信回答')
  await restart()
  assert.deepEqual(notice().map(m => m.role).sort(), ['xia', 'yu'])
  const answers = sent.filter(m => m.message.includes('私信回答'))
  assert.deepEqual(answers.map(m => [m.user_id, m.message]), [[102, '「出行」返程私信回答']])
  assert.ok(group().messages.every(m => m.private))
})

test('unqualified planning uses models only and focused progress follow-ups never generate another turn', async t => {
  const { chat, calls, group, answer, notice } = await house(t)
  await chat('开个出行群，分工写出周末活动安排，分别负责时间和地点')
  await turn()
  assert.equal(calls.length, 2)
  assert.ok(calls.every(c => c.job.kind === 'model'))
  assert.equal(group().tasks.length, 3)
  assert.match(await chat('出行群进度如何？'), /0\/3/)
  assert.match(await chat('现在进展呢？'), /0\/3/)
  await answer(1, '东门')
  assert.equal(notice().length, 0)
  await answer(0, '19:00')
  await answer(2, '19:00 在东门')
  assert.match(calls[2].job.input.text, /东门/)
  assert.match(calls[2].job.input.text, /19:00/)
  assert.match(await chat('有结果了吗？'), /19:00 在东门/)
  assert.equal(calls.length, 3)
  assert.equal(notice().length, 1)
  assert.match(notice()[0].text, /19:00 在东门/)
})

test('a review uses current requirements without inheriting private approval or superseded answers', async t => {
  const { create, act, calls, notice, answer, group } = await house(t)
  await create('review', '导出日历，格式等我选')
  await answer(0, '需要决定：CSV 还是 JSON？')
  assert.equal(notice().length, 1)
  await act('decide', { taskId: 'draft', revision: 1, text: '选 CSV，表头是中文' })
  await answer(1, '先前的导出')
  await t.waitFor(() => assert.equal(calls.length, 3))
  await act('supplement', { taskId: 'draft', revision: 2, text: '不含手机号码' })
  assert.ok(calls[2].signal.aborted)
  await answer(2, '迟到的复核')
  await answer(3, '交付日历文件')
  await answer(4, '核实了表头')
  const sent = calls[4].job.input.text
  assert.match(calls[3].job.input.text, /选 CSV，表头是中文/)
  assert.doesNotMatch(sent, /选 CSV，表头是中文|需要决定/)
  assert.match(sent, /不含手机号码/)
  assert.match(sent, /交付日历文件/)
  assert.doesNotMatch(sent, /先前的导出|迟到的复核/)
  assert.deepEqual(group().tasks[1].results.map(r => r.text), ['核实了表头'])
  assert.equal(notice().length, 2)
})

test('pause and revision cancel the original execution and decline any late result', async t => {
  const { create, act, names, calls, notice, answer, group } = await house(t)
  await create()
  await act('task', { taskId: 'one', title: '出发时间', assignee: names.Ana })
  await turn()
  await act('pause')
  assert.ok(calls[0].signal.aborted)
  await act('resume')
  await turn()
  await act('edit', { taskId: 'one', revision: 2, detail: '仅看周六' })
  assert.ok(calls[1].signal.aborted)
  await answer(0, '过期')
  await answer(1, '旧要求')
  await answer(2, '周六 19:00')
  assert.match(calls[2].job.input.text, /仅看周六/)
  assert.deepEqual(group().tasks[0].results.map(r => [r.revision, r.text]), [[3, '周六 19:00']])
  assert.equal(notice().length, 1)
})

test('an offline device waits once, recovers and cannot submit a stale result after interruption', async t => {
  const { create, act, names, remote, notice, group, restart } = await house(t)
  await create('chat', '', [names.Remote])
  await act('task', { taskId: 'r', title: '检查行程', assignee: names.Remote })
  await restart(62000)
  await restart()
  assert.equal(notice().length, 1)
  assert.match(notice()[0].text, /还没接单/)
  const job = remote('claim').job
  await restart(31000)
  assert.equal(group().tasks[0].status, 'failed')
  assert.equal(remote('finish', { ...job, result: '迟到' }).accepted, false)
  assert.equal(remote('claim').job, null)
  await act('supplement', { taskId: 'r', revision: 1, text: '已核对，请重试' })
  const latest = remote('claim').job
  assert.equal(remote('finish', { ...latest, result: '已恢复' }).accepted, true)
  assert.equal(remote('finish', { ...latest, result: '重复' }).accepted, false)
  assert.equal(notice().length, 3)
})

test('a device error is reported once and its text cannot transfer the conversation to another model', async t => {
  const { create, act, names, remote, notice, calls } = await house(t)
  await create('chat', '', [names.Remote, names.Ana])
  await act('message', { to: names.Remote, text: '检查远端' })
  const job = remote('claim').job
  remote('finish', { ...job, error: '@Ana：设备未安装依赖' })
  await turn()
  assert.equal(calls.length, 0)
  assert.equal(notice().length, 1)
  assert.match(notice()[0].text, /设备未安装依赖/)
})

test('a repeated pickup never replaces the pending authorized draft or grants writes to its reviewer', async t => {
  const { link, pair, agents, act, names, accept, calls, answer } = await house(t)
  const { code } = await link({ op: 'issue', name: '书房' })
  const { device } = pair({ code, models: ['codex'], editable: true })
  const author = agents().find(a => a.device === device && a.kind === 'model')
  await act('create', { members: [author.id, names.Ana], mode: 'review', goal: '修正文档', edit: true })
  await act('claim', { taskId: 'draft', assignee: author.id, revision: 1 })
  const job = accept(device, 'claim').job
  assert.equal(job.input.edit, true)
  accept(device, 'finish', { ...job, result: '文档已修改' })
  await answer(0, '复核完毕')
  assert.equal(calls[0].job.input.edit, undefined)
})

test('removing a device leaves an actionable notice and does not accept new assignments for it', async t => {
  const { link, pair, agents, create, act, names, notice, restart, answer } = await house(t)
  const { code } = await link({ op: 'issue', name: '已移除电脑' })
  const { device } = pair({ code, models: ['codex'] })
  const removed = agents().find(a => a.device === device && a.kind === 'model').id
  await create('chat', '', [removed, names.Ana])
  await act('task', { taskId: 'x', title: '读文档', assignee: removed })
  await link({ op: 'unlink', id: device })
  await restart()
  await restart()
  assert.equal(notice().length, 1)
  assert.match(notice()[0].text, /转派/)
  await assert.rejects(act('message', { to: removed, text: '请继续' }), { status: 409 })
  await act('assign', { taskId: 'x', revision: 1, assignee: names.Ana })
  await answer(0, '已核对')
  assert.equal(notice().length, 2)
})

test('a later independent job is not part of the original review digest', async t => {
  const { create, act, names, notice, answer } = await house(t)
  await create('review', '规划出行')
  await answer(0, '初稿')
  await answer(1, '复核')
  await act('task', { taskId: 'later', assignee: names.Ana, title: '查票价' })
  await answer(2, '20 元')
  assert.equal(notice().length, 2)
  assert.match(notice()[1].text, /20 元/)
  assert.doesNotMatch(notice()[1].text, /初稿|复核/)
})

test('a review reports outstanding prerequisites and actual replies, never inferred acceptance', async t => {
  const {create,chat,notice,answer,calls,group} = await house(t)
  await create('review','核对收支金额')
  await turn()
  const status = await chat('出行群进度如何？')
  assert.match(status,/独立复核.*等待前置.*完成初稿/)
  assert.doesNotMatch(status,/待接单|执行中 0%/)
  await answer(0,'无法访问原文件，尚未生成结果。')
  assert.equal(notice().length,0)
  await answer(1,'复核未通过，找不到原始文件。')
  const report = await chat('出行群结果呢？')
  for (const text of [notice()[0].text,report]) {
    assert.match(text,/已收到 2\/2 .*回复.*待你核对/)
    assert.match(text,/完成初稿.*#draft v1/)
    assert.match(text,/独立复核.*#review-0 v1/)
    assert.match(text,/无法访问原文件.*复核未通过/s)
    assert.doesNotMatch(text,/已完成|已通过|#receipt-/)
    for (const task of group().tasks) assert.ok(text.includes('#'+task.results[0].id.slice(8,16)))
  }
  assert.equal(calls.length,2)
})

test('failures on the same executor identify the task, and a retry reports the new revision once', async t => {
  const {create,act,names,notice,calls,answer} = await house(t)
  await create()
  for (const [taskId,title] of [['tax','整理发票'],['cash','核算现金']])
    await act('task',{taskId,title,assignee:names.Ana})
  await turn()
  calls[0].reject(new Error('缺少资料'))
  calls[1].reject(new Error('缺少资料'))
  await turn()
  assert.equal(notice().length,2)
  assert.match(notice()[0].text,/整理发票.*#tax v1.*缺少资料/s)
  assert.match(notice()[1].text,/核算现金.*#cash v1.*缺少资料/s)
  await act('supplement',{taskId:'tax',revision:1,text:'按新资料重试'})
  await answer(2,'需要决定：请选格式')
  assert.match(notice()[2].text,/整理发票.*#tax v2.*请选格式/s)
  await act('decide',{taskId:'tax',revision:2,text:'使用 CSV'})
  await answer(3,'新资料已整理')
  assert.match(notice()[3].text,/已收到.*整理发票.*#tax v3.*新资料已整理/s)
  assert.equal(notice().length,4)
})

test('unclaimed work names the device and task once, with no private message content', async t => {
  const {link,pair,agents,create,act,notice,restart} = await house(t)
  const {code} = await link({op:'issue',name:'书房电脑'})
  const {device} = pair({code,models:['codex']})
  const agent = agents().find(a=>a.device===device && a.kind==='model').id
  await create('chat','',[agent])
  await act('task',{taskId:'audit',title:'核对订单',assignee:agent})
  await act('message',{to:agent,private:true,text:'私信内容不应出现在未领取提醒'})
  await restart(63000)
  await restart(63000)
  assert.equal(notice().length,2)
  assert.ok(notice().some(m=>/核对订单.*#audit v1/.test(m.text)))
  for (const {text} of notice()) {
    assert.match(text,/书房电脑.*还没接单/)
    assert.ok(!text.includes(device))
    assert.doesNotMatch(text,/私信内容/)
  }
})

test('active groups include a live reply without printing its message or an earlier broadcast', async t => {
  const {create,act,names,chat,answer,calls} = await house(t)
  await create()
  await act('message',{to:'all',text:'早先的通知'})
  await act('message',{to:names.Ana,private:true,text:'仅供本人核对'})
  await turn()
  const reply = await chat('还有哪些群在工作？')
  assert.match(reply,/出行.*Ana.*正在回复/s)
  assert.doesNotMatch(reply,/早先的通知|仅供本人核对/)
  await answer(0,'收到')
  assert.match(await chat('还有哪些群在工作？'),/^没有/)
  assert.equal(calls.length,1)
})
