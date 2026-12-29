import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { start } from '../start.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'
import { createStreams } from '../hive/stream.mjs'
import { createGroups } from '../hive/groups.mjs'
import { project } from '../hive/reducer.mjs'

async function house(t) {
  const user = () => ({ legacyIntake:true, webToken: randomUUID(), devices: { desk: { token: randomUUID(), models: ['writer'] } } })
  const users = { a: user(), b: user() }
  const server = await start({ port: 0, config: { life: false, users } })
  t.after(() => server.close())
  async function request(token, path, body, status = 200) {
    const response = await fetch(server.url + path, {
      method: body ? 'POST' : 'GET', body: JSON.stringify(body),
      headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
    })
    const result = await response.json()
    assert.equal(response.status, status, result.error)
    return result
  }
  const worker = token => ({
    claim: async () => (await request(token, '/worker/claim', {})).job,
    finish: async ({ id, revision }, result) =>
      assert.equal((await request(token, '/worker/finish', { id, revision, result })).accepted, true),
  })
  function client({ webToken, devices }) {
    const api = (name, body, status) => request(webToken, '/api/' + name, body, status)
    return {
      api, ...worker(devices.desk.token), state: () => api('state'),
      hive: (op, payload, status) => api('hive', { role: 'claude', op, ...payload }, status),
      chat: async (text, role = 'claude') => (await api('chat', { role, text })).reply,
      async external(name) {
        const { id, token } = await api('external', { op: 'register', name })
        return { id, call: (name, args) => request(token, '/hive/mcp', { name, arguments: args }) }
      },
      async pair(editable) {
        const { code } = await api('link', { op: 'issue', name: '书房' })
        const { token, device } = await request(null, '/hive/pair', { code, models: ['claude', 'codex'], editable })
        return { device, ...worker(token) }
      },
    }
  }
  return { a: client(users.a), b: client(users.b) }
}

test('only ordinary jobs consume the personal limit or contribute to prefix matches and history', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const work = createWork({ queue })
  const job = { role: 'claude', title: '普通任务', device: 'desk', kind: 'model', id: '12345678-a' }
  queue.create('a', job)
  const hive = { ...job, source: { hive: { group: 'g' } }, title: '私信', id: '12345678-b' }
  queue.create('a', hive)
  assert.equal(queue.list('a', 1)[0].id, hive.id)
  assert.equal(work.list('a', 1)[0].id, job.id)
  assert.equal(work.findByPrefix('a', '12345678').id, job.id)
  assert.equal(work.findByPrefix('a', hive.id), null)
  assert.equal(work.activeTargets('a', job.role, 'model').length, 1)
  assert.throws(() => work.get('a', hive.id), { status: 404 })
  assert.throws(() => work.getRevision('a', hive.id, 1), { status: 404 })
  assert.throws(() => work.listRevisions('a', hive.id), { status: 404 })
  work.cancelGroupJob('a', hive.id)
  assert.equal(queue.get('a', hive.id).status, 'cancelled')
})

test('same-name workers receive their own prompts, and private hive receipts stay out of personal queries', async t => {
  const { a, b } = await house(t)
  const writer = (await a.state()).hive.agents.find(agent => agent.name === 'writer').id
  const normal = await a.api('jobs', { role: 'gpt', kind: 'model', model: 'desk/writer', text: '普通委托' })
  await a.finish(await a.claim(), '普通回执')
  for (const [client, label] of [[a, '甲'], [b, '乙']]) {
    const { id } = await client.hive('create', { members: [writer], workspace: label + '目录' })
    await client.hive('message', { id, to: writer, private: true, text: label + '私信' })
  }
  const first = await a.claim()
  const second = await b.claim()
  assert.equal(first.input.workspace, '甲目录')
  assert.match(first.input.text, /甲私信/)
  assert.equal(second.input.workspace, '乙目录')
  assert.match(second.input.text, /乙私信/)
  await a.finish(first, '甲私密回执')
  await b.finish(second, '乙私密回执')
  const progress = await a.chat('/进度', 'gpt')
  assert.match(progress, /普通委托/)
  assert.doesNotMatch(progress, /私信/)
  assert.match(await a.chat('/结果 ' + normal.id.slice(0, 8), 'gpt'), /普通回执/)
  assert.doesNotMatch(await a.chat('/结果 ' + first.id.slice(0, 8), 'gpt'), /私密回执|私信/)
  const search = await a.api('explore', { role: 'gpt', query: '甲私密回执' })
  assert.equal(search.total, 0)
  const view = await a.state()
  assert.deepEqual(view.jobs.map(j => j.id), [normal.id])
  assert.match(JSON.stringify(view.hive), /甲私密回执/)
  assert.doesNotMatch(JSON.stringify(view), /乙私/)
  assert.doesNotMatch(JSON.stringify(await b.state()), /甲私/)
})

test('MCP readers see the task status but only the participant sees the question and the owner decision', async t => {
  const { a, b } = await house(t)
  const author = await a.external('作者')
  const observer = await a.external('复核')
  const unrelated = await b.external('作者')
  const { id } = await a.hive('create', { title: '甲群', members: [author.id, observer.id], workspace: '甲目录' })
  await a.chat('私信作者：私人备注')
  await a.hive('task', { id, taskId: 't', title: '查证', assignee: author.id })
  const task = { groupId: id, taskId: 't' }
  const read = async client => (await client.call('hive_view', { groupId: id })).groups[0]
  await author.call('hive_claim', task)
  await author.call('hive_report', { ...task, action: 'block', text: '单独问询' })
  assert.equal((await read(author)).tasks[0].blocker, '单独问询')
  const blocked = await read(observer)
  assert.equal(blocked.tasks[0].status, 'waiting')
  assert.doesNotMatch(JSON.stringify(blocked), /甲目录|私人备注|单独问询/)
  await a.chat('我决定：单独决定')
  assert.equal((await read(author)).tasks[0].decision, '单独决定')
  assert.equal((await a.state()).hive.groups[0].tasks[0].decision, '单独决定')
  const reply = await observer.call('hive_send', { groupId: id, text: '收到' })
  assert.doesNotMatch(JSON.stringify([reply, await read(observer)]), /私人备注|单独问询|单独决定/)
  assert.deepEqual((await unrelated.call('hive_view')).groups, [])
  await author.call('hive_finish', { ...task, action: 'assign', assignee: observer.id })
  const next = await read(observer)
  assert.equal(next.tasks[0].assignee, observer.id)
  assert.doesNotMatch(JSON.stringify(next), /单独问询|单独决定/)
})

test('a replay keeps the original participants of older decisions even after reassignment', () => {
  using db = new DatabaseSync(':memory:')
  const streams = createStreams(db)
  const groups = createGroups(streams)
  const change = (op, data, actor) => groups.change('a', { op, id: 'g', taskId: 't', ...data }, actor)
  change('create', { members: ['author', 'reader'] })
  change('workspace', { workspace: 'docs' })
  change('task', { title: '起草', assignee: 'author' })
  change('claim', {}, 'author')
  change('block', { text: '选择格式' }, 'author')
  change('decide', { text: '使用表格' })
  change('assign', { assignee: 'reader' })
  const events = streams.read('a', 'group', 'g')
  for (const event of events) {
    delete event.private
    if (event.type === 'decide') delete event.to
  }
  const group = project('g', events)
  const notes = group.messages.filter(m => m.private)
  assert.deepEqual(notes.map(m => [m.type, m.to]), [['block', 'user'], ['decide', 'author']])
  assert.equal(group.tasks[0].decision, '')
})

test('a review stays in its original workspace with only the first draft allowed to edit', async t => {
  const { a, b } = await house(t)
  const first = await a.pair(true)
  const other = await b.pair(false)
  const members = async (client, machine) => (await client.state()).hive.agents
    .filter(agent => agent.kind === 'model' && agent.device === machine.device).map(agent => agent.id)
  const review = { mode: 'review', title: '报告', goal: '编写并复核', workspace: 'alpha', edit: true }
  await b.hive('create', { ...review, members: await members(b, other) }, 403)
  const { id } = await a.hive('create', { ...review, members: await members(a, first) })
  assert.match(await a.chat('把报告群的工作目录改为 beta'), /新建群/)
  await a.hive('pause', { id })
  await a.hive('workspace', { id, workspace: 'beta' }, 409)
  await a.hive('resume', { id })
  const draft = await first.claim()
  assert.equal(draft.input.workspace, 'alpha')
  assert.equal(draft.input.edit, true)
  await first.finish(draft, '已提交')
  const reviewJob = await first.claim()
  assert.equal(reviewJob.input.workspace, 'alpha')
  assert.equal(reviewJob.input.edit, undefined)
  await first.finish(reviewJob, '已核实')
  assert.equal(await other.claim(), null)
})

test('unlink clears a paired default without changing another owner or moving old jobs to a new pairing', async t => {
  const { a, b } = await house(t)
  const first = await a.pair(false)
  const name = first.device + '/codex'
  await a.api('engine', { op: 'default', name })
  await b.api('engine', { op: 'default', name: 'desk/writer' })
  await a.api('jobs', { role: 'claude', kind: 'model', model: name, text: '配对任务' })
  await a.api('link', { op: 'unlink', id: first.device })
  const state = await a.state()
  assert.equal(state.defaultModel, '')
  assert.equal(state.engines.defaultModel, '')
  assert.equal(state.chatModels.includes(name), false)
  assert.equal((await b.state()).defaultModel, 'desk/writer')
  assert.match(await a.chat('你好'), /你好/)
  const replacement = await a.pair(false)
  assert.notEqual(replacement.device, first.device)
  assert.equal(await replacement.claim(), null)
})

test('a natural receipt question selects one ordinary task in the current role or asks for its number', async t => {
  const { a, b } = await house(t)
  const submit = (client, role, text) => client.api('jobs', { role, text, kind: 'model', model: 'desk/writer' })
  assert.match(await a.chat('任务结果呢？'), /没有后台任务/)
  const first = await submit(a, 'claude', '核对路程')
  assert.match(await a.chat('刚才的任务结果是什么？'), /等待中/)
  await a.finish(await a.claim(), '甲路线回执')
  await submit(a, 'gpt', '其他角色的任务')
  await a.finish(await a.claim(), '其他角色回执')
  await submit(b, 'claude', '另一人的任务')
  await b.finish(await b.claim(), '乙路线回执')
  const writer = (await a.state()).hive.agents.find(agent => agent.name === 'writer').id
  const { id } = await a.hive('create', { members: [writer] })
  await a.hive('message', { id, to: writer, private: true, text: '单独传话' })
  await a.finish(await a.claim(), '蜂巢私信答复')
  await a.api('jobs', { role: 'claude', kind: 'reminder', text: '休息', readyAt: Date.now() + 60000 })
  for (const question of ['刚才的任务结果是什么？', '任务结果呢？', '刚才任务的回执是什么？', '刚才的任务回执呢？']) {
    const answer = await a.chat(question)
    assert.match(answer, /已返回，待核实[\s\S]*甲路线回执/)
    assert.doesNotMatch(answer, /蜂巢私信|其他角色|乙路线|休息/)
  }
  assert.doesNotMatch(await a.chat('翻译“任务结果呢？”'), /甲路线回执/)
  const second = await submit(a, 'claude', '核对车次')
  await a.finish(await a.claim(), '车次回执')
  const ambiguous = await a.chat('任务结果呢？')
  assert.match(ambiguous, /\/结果/)
  for (const task of [first, second]) assert.ok(ambiguous.includes(task.id.slice(0, 8)))
  assert.doesNotMatch(ambiguous, /甲路线回执|车次回执|其他角色|单独传话/)
})
