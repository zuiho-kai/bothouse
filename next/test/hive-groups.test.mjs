import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createGroups } from '../hive/groups.mjs'
import { createStreams } from '../hive/stream.mjs'

const create = {
  op: 'create', id: 'room', requestId: 'new', title: '校对小组', mode: 'review', goal: '核对末班车时间',
  members: ['a', 'b'], workspace: 'notes',
}

function setup(t) {
  let at = 10
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  const streams = createStreams(db)
  const groups = createGroups(streams, { now: () => ++at })
  const act = (op, data = {}, actor) => groups.change('me', { id: 'room', op, ...data }, actor)
  groups.change('me', create)
  return { streams, groups, act }
}

test('only the owner manages groups; replaying requests cannot add duplicate tasks, messages or members', t => {
  const { streams, groups, act } = setup(t)
  const group = groups.change('me', create)
  assert.deepEqual(group.members, ['a', 'b'])
  assert.equal(group.mode, 'review')
  assert.equal(group.goal, create.goal)
  assert.equal(group.workspace, 'notes')
  assert.deepEqual(groups.list('other'), [])
  assert.deepEqual(groups.list('me', 'outsider'), [])
  assert.throws(() => groups.get('other', 'room'), { status: 404 })
  assert.throws(() => act('message', { text: '插话' }, 'outsider'), { status: 403 })
  assert.throws(() => act('join', { members: ['c'] }, 'a'), { status: 403 })
  assert.deepEqual(act('join', { members: ['b', 'c'] }).members, ['a', 'b', 'c'])
  assert.equal(act('workspace', { workspace: 'new' }).workspace, 'new')
  const item = { requestId: 'ticket', title: '核实时间' }
  act('task', item)
  const updated = act('task', item)
  assert.equal(updated.tasks.length, 1)
  assert.equal(updated.messages.filter(m => m.type === 'task').length, 1)
  assert.deepEqual(createGroups(streams).get('me', 'room'), updated)
  groups.change('other', { ...create, title: '别人的群' })
  assert.equal(groups.get('other', 'room').title, '别人的群')
  assert.equal(groups.get('me', 'room').title, create.title)
})

test('direct addressing alone can wake an agent; reply branches share a shrinking budget and cannot loop', t => {
  const { act } = setup(t)
  act('join', { members: ['c', 'd', 'e', 'f'] })
  const send = (requestId, from, to, replyTo) =>
    act('message', { requestId, to, replyTo, text: '@a 复核' }, from).messages.at(-1)
  assert.deepEqual(send('news', 'user', 'all').wake, [])
  assert.deepEqual(send('plain', 'a', 'b').wake, [])
  const first = send('first', 'user', 'a')
  const next = send('next', 'a', 'b', first.id)
  assert.deepEqual(first.wake, ['a'])
  assert.deepEqual(next.wake, ['b'])
  assert.equal(next.budget, Math.floor(first.budget / 2))
  assert.equal(send('sibling', 'a', 'c', first.id).budget, 2)
  assert.equal(send('third-child', 'a', 'd', first.id).budget, 1)
  assert.deepEqual(send('out-of-budget', 'a', 'e', first.id).wake, [])
  assert.deepEqual(send('back', 'b', 'a', next.id).wake, [])
  assert.deepEqual(send('spoof', 'c', 'b', first.id).wake, [])
  const c = send('third', 'b', 'c', next.id)
  const d = send('fourth', 'c', 'd', c.id)
  assert.deepEqual(send('fifth', 'd', 'e', d.id).wake, [])
  assert.deepEqual(send('final', 'b', 'user', next.id).wake, [])
  assert.throws(() => send('mistake', 'user', 'outsider'), { status: 400 })
  assert.throws(() => send('missing', 'user', 'a', 'does-not-exist'), { status: 404 })
})

test('private conversations and replies are visible only to their participants and the owner', t => {
  const { act, groups } = setup(t)
  const message = { requestId: 'private', text: '专属资料', to: 'a', private: true }
  act('message', message)
  act('message', message)
  act('message', { requestId: 'answer', text: '单独回复', replyTo: 'private', to: 'user' }, 'a')
  assert.deepEqual(act('message', { text: '收到', replyTo: 'answer' }).messages.at(-1).wake, [])
  assert.equal(groups.get('me', 'room', 'a').messages.filter(m => m.private).length, 3)
  assert.throws(() => act('message', { text: '引用', replyTo: 'private' }, 'b'), { status: 404 })
  assert.throws(() => act('message', { text: '转出', replyTo: 'private', to: 'b' }, 'a'))
  assert.throws(() => act('message', { text: '群发', private: true, to: 'all' }))
  for (const view of [groups.list('me', 'b'), groups.get('me', 'room', 'b'), act('message', { text: '您好' }, 'b')]) {
    assert.doesNotMatch(JSON.stringify(view), /专属资料|单独回复/)
  }
})

test('claim, progress, decision, reassignment, pause and failure respect ownership and task versions', t => {
  const { act } = setup(t)
  const step = (op, data, actor) => act(op, { taskId: 't', ...data }, actor).tasks[0]
  assert.equal(step('task', { title: '核实时间', detail: '只看周末' }).status, 'open')
  assert.equal(step('claim', {}, 'a').assignee, 'a')
  assert.throws(() => step('claim', {}, 'b'), { status: 409 })
  assert.throws(() => step('progress', { progress: 30 }, 'b'), { status: 403 })
  assert.throws(() => step('progress', { progress: 101 }, 'a'))
  assert.equal(step('progress', { progress: 40, detail: '核实中' }, 'a').progress, 40)
  assert.equal(step('block', { text: '哪一天？' }, 'a').blocker, '哪一天？')
  assert.throws(() => step('decide', { text: '周六' }, 'a'), { status: 403 })
  const approved = step('decide', { text: '周六' })
  assert.equal(approved.decision, '周六')
  assert.equal(approved.status, 'open')
  assert.equal(approved.blocker, '')
  assert.equal(step('assign', { assignee: 'b' }, 'a').assignee, 'b')
  const started = step('claim', {}, 'b')
  assert.throws(() => step('assign', { assignee: 'a' }, 'a'), { status: 403 })
  assert.throws(() => act('pause', {}, 'b'), { status: 403 })
  const paused = act('pause')
  assert.equal(paused.paused, true)
  assert.equal(paused.tasks[0].status, 'open')
  assert.throws(() => step('claim', {}, 'b'), { status: 409 })
  assert.deepEqual(act('message', { to: 'all', text: '先暂停' }).messages.at(-1).wake, [])
  assert.equal(act('resume').paused, false)
  step('claim', {}, 'b')
  assert.throws(() => step('deliver', { text: '中止前的结果', revision: started.revision }, 'b'), { status: 409 })
  assert.equal(step('fail', { text: '缺少车次表' }, 'b').status, 'failed')
  assert.equal(step('edit', { title: '只查直达车' }).status, 'open')
  assert.match(step('supplement', { text: '追加夜班车' }).detail, /追加夜班车/)
})

test('a paused group resumes once on a user address, not a broadcast, an agent relay or a replay', t => {
  const { act, streams } = setup(t)
  act('message', { requestId: 'start', to: 'a', text: '检查' })
  act('pause')
  assert.equal(act('message', { to: 'all', text: '通知 a' }).paused, true)
  const relay = act('message', { to: 'b', text: '补充', replyTo: 'start' }, 'a')
  assert.equal(relay.paused, true)
  assert.deepEqual(relay.messages.at(-1).wake, [])
  const send = { requestId: 'again', to: 'b', text: '核对新版' }
  const active = act('message', send)
  assert.equal(active.paused, false)
  assert.deepEqual(active.messages.at(-1).wake, ['b'])
  assert.deepEqual(createGroups(streams).get('me', 'room'), active)
  act('pause')
  assert.equal(act('message', send).paused, true)
})

test('the full review chain reopens on a new brief, retaining each previous receipt and rejecting late replies', t => {
  const { act } = setup(t)
  const step = (op, taskId, data = {}, actor) => act(op, { taskId, ...data }, actor).tasks.find(t => t.id === taskId)
  step('task', 'draft', { title: '起草', assignee: 'a' })
  step('task', 'review', { title: '复核', assignee: 'b', dependsOn: ['draft'] })
  step('task', 'final', { title: '汇总', assignee: 'a', dependsOn: ['review'] })
  assert.throws(() => step('claim', 'review', {}, 'b'), { status: 409 })
  assert.throws(() => step('task', 'bad', { title: '无效', dependsOn: ['missing'] }))
  for (const [id, who] of [['draft', 'a'], ['review', 'b'], ['final', 'a']]) {
    step('claim', id, {}, who)
    const done = step('deliver', id, { text: id + ' v1' }, who)
    assert.equal(done.status, 'done')
    assert.equal(done.progress, 100)
  }
  const changed = act('supplement', { taskId: 'draft', text: '周日也要算' })
  for (const t of changed.tasks) {
    assert.equal(t.status, 'open')
    assert.equal(t.revision, 2)
    assert.equal(t.results[0].text, t.id + ' v1')
    assert.equal(t.results[0].revision, 1)
  }
  assert.throws(() => step('deliver', 'final', { text: '作废的汇总', revision: 1 }, 'a'), { status: 409 })
  assert.throws(() => step('claim', 'final', {}, 'a'), { status: 409 })
})

test('independent deliveries survive merge, duplicate transport and restart without rolling back a newer brief', t => {
  const { act, streams } = setup(t)
  act('task', { title: '核实', taskId: 't' })
  act('task', { title: '复核', taskId: 'review', dependsOn: ['t'] })
  using second = new DatabaseSync(':memory:')
  const replica = createStreams(second)
  const remote = createGroups(replica)
  const send = (from, to) => to.receive('me', from.frames('me', 'group', 'room').frames)
  send(streams, replica)
  act('claim', { taskId: 't' }, 'a')
  remote.change('me', { id: 'room', op: 'claim', taskId: 't' }, 'b')
  const request = { id: 'room', taskId: 't', op: 'deliver', revision: 1, requestId: 'part-a', text: '周六' }
  act('deliver', request, 'a')
  act('deliver', request, 'a')
  remote.change('me', { ...request, requestId: 'part-b', text: '周日' }, 'b')
  send(replica, streams)
  send(replica, streams)
  send(streams, replica)
  const merged = createGroups(streams).get('me', 'room')
  assert.deepEqual(merged, remote.get('me', 'room'))
  assert.equal(merged.tasks[0].status, 'done')
  assert.deepEqual(merged.tasks[0].results.map(r => r.text).sort(), ['周六', '周日'])
  act('claim', { taskId: 'review' }, 'b')
  send(streams, replica)
  act('edit', { taskId: 't', title: '只看周一' })
  remote.change('me', { ...request, taskId: 'review', requestId: 'late', text: '旧复核' }, 'b')
  send(streams, replica)
  send(replica, streams)
  const latest = createGroups(streams).get('me', 'room')
  assert.deepEqual(latest, remote.get('me', 'room'))
  assert.equal(latest.tasks[1].status, 'open')
  assert.equal(latest.tasks[1].revision, 2)
  assert.equal(latest.tasks[1].results[0].text, '旧复核')
})
