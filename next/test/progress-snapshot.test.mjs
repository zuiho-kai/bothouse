import assert from 'node:assert/strict'
import { once } from 'node:events'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHttp } from '../http.mjs'
import { createHome } from '../home.mjs'
import { createGroups } from '../hive/groups.mjs'
import { createStreams } from '../hive/stream.mjs'
import { createQueue } from '../work/queue.mjs'

test('progress shows a short result for finished work without transcripts, private rounds or full payloads', async () => {
  using db = new DatabaseSync(':memory:')
  const users = {
    alice: { webToken: 'synthetic-progress-alice', models: { Ana: {} } },
    bob: { webToken: 'synthetic-progress-bob' },
  }
  const app = await compose(db, { life: false, users })
  await using server = createHttp(app)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const get = (view, tag, owner = 'alice') => {
    const headers = { Authorization: 'Bearer ' + users[owner].webToken }
    if (tag) headers['If-None-Match'] = tag
    return fetch('http://127.0.0.1:' + server.address().port + '/api/state?view=' + view, { headers })
  }
  const role = 'claude'
  const home = createHome(db)
  const queue = createQueue(db)
  const groups = createGroups(createStreams(db))
  const agentId = app.state('alice', role, 'desk').hive.agents.find(a => a.name === 'Ana').id
  const session = await app.handle('alice', 'hive', { op: 'session', agentId, role })
  const id = 'weekend'
  const change = (op, payload) => groups.change('alice', { id, op, ...payload })
  const body = '只在详情里显示'.repeat(500)
  change('create', { title: '周末出行', members: [agentId], goal: body })
  change('message', { id: session.id, text: body, to: agentId, private: true })
  change('message', { text: body, to: 'all' })
  change('task', { title: '核对车次', detail: body, taskId: 'train', assignee: agentId })
  change('task', { title: '整理行程', taskId: 'plan', assignee: agentId, dependsOn: ['train'] })
  change('edit', { taskId: 'train', detail: body })
  change('claim', { taskId: 'train', assignee: agentId })
  change('progress', { taskId: 'train', progress: 45, detail: body })
  home.say('alice', role, 'user', body)
  const alert = home.say('alice', role, 'notice', body)
  queue.create('alice', { role, id: 'answer', title: '查询票价', device: 'local', kind: 'model',
    input: { text: body }, model: 'Ana', source: { round: 'round1', topic: body } })
  queue.claim('alice', 'local')
  queue.finish('alice', 'answer', 1, { result: body })
  await app.handle('alice', 'jobs', { role, kind: 'reminder', text: '买票', readyAt: 2000000000000 })
  queue.create('alice', { role, id: 'attempt', title: body, device: 'local', kind: 'model', source: { hive: { group: id } } })

  const first = await get('progress')
  assert.equal(first.status, 200)
  const tag = first.headers.get('etag')
  assert.ok(tag)
  assert.equal((await get('progress', tag)).status, 304)
  const compact = await first.text()
  const state = JSON.parse(compact)
  const complete = await (await get('hive', tag)).text()
  const full = JSON.parse(complete)
  assert.match(complete, /只在详情里显示/)
  assert.doesNotMatch(compact, /只在详情里显示|"messages"|"sessions"|"results"|"input"|"facts"|"documents"|"town"/)
  assert.ok(Buffer.byteLength(compact) < Buffer.byteLength(complete) / 10)
  assert.deepEqual(state.alerts, [{ id: alert, role, from: 'notice' }])
  for (const key of ['owner', 'stageId', 'devices', 'chatModels', 'defaultModel', 'channels', 'channelBindings', 'requiresLogin'])
    assert.deepEqual(state[key], full[key], key)
  assert.equal(state.knowledge.search, full.knowledge.search)
  assert.deepEqual(state.jobs.map(j => j.id), full.jobs.map(j => j.id))
  assert.equal(state.jobs.find(j => j.kind === 'reminder').readyAt, 2000000000000)
  assert.equal(state.jobs.find(j => j.id === 'answer').round, 'round1')
  assert.deepEqual(state.hive.groups.map(g => g.id), [id])
  const [group] = state.hive.groups
  assert.equal(group.title, '周末出行')
  assert.equal(group.paused, false)
  const [train, plan] = group.tasks
  assert.deepEqual(train, { id: 'train', title: '核对车次', assignee: agentId, status: 'running', progress: 45,
    updatedAt: full.hive.groups.find(g => g.id === id).tasks[0].updatedAt, revision: 2, dependsOn: [] })
  assert.deepEqual(plan.dependsOn, ['train'])
  const agent = state.hive.agents.find(a => a.id === agentId)
  assert.equal(agent.status, 'busy')
  assert.equal(state.hive.devices.find(d => d.id === agent.device).name, '这台电脑')
  change('block', { taskId: 'train', text: body })
  const updated = await get('progress', tag)
  assert.equal(updated.status, 200)
  const next = await updated.json()
  assert.equal(next.hive.groups[0].tasks[0].status, 'waiting')
  assert.doesNotMatch(JSON.stringify(next), /只在详情里显示/)
  queue.create('alice', { role, id: 'public', title: '路费', device: 'desk', kind: 'model',
    input: { text: body }, model: 'Ana', source: { platform: 'web' } })
  assert.equal(queue.claim('alice', 'desk').id, 'public')
  queue.finish('alice', 'public', 1, { result: '单程\n12 元。' + '详情'.repeat(80) + body })
  change('decide', { taskId: 'train', text:'选直达' })
  change('claim', { taskId: 'train', assignee: agentId })
  change('deliver', { taskId:'train', assignee:agentId, text:'八点直达' })
  const summary = await (await get('progress')).json()
  assert.equal(summary.hive.groups[0].tasks[0].preview,'八点直达')
  const preview = summary.jobs.find(j=>j.id==='public').preview
  assert.match(preview,/^单程 12 元。.*…$/)
  assert.equal(preview.length,96)
  assert.doesNotMatch(JSON.stringify(summary), /只在详情里显示/)
  const other = await (await get('progress', tag, 'bob')).json()
  assert.deepEqual([other.owner, other.hive.groups, other.jobs, other.alerts], ['bob', [], [], []])
  await app.stop()
})
