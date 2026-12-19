import assert from 'node:assert/strict'
import { once } from 'node:events'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHttp } from '../http.mjs'
import { createGroups } from '../hive/groups.mjs'
import { createStreams } from '../hive/stream.mjs'

async function house(t, name, secure = true) {
  const db = new DatabaseSync(':memory:')
  const token = 'synthetic-owner-' + name, other = 'synthetic-other-' + name
  const users = secure ? {
    me: { webToken: token, models: { Ana: {}, Bo: {} } }, other: { webToken: other },
  } : { me: {} }
  const jobs = []
  let app, server, port
  async function open() {
    app = await compose(db, { life: false, users }, {
      execute(job) {
        jobs.push(job)
        return job.title === '等待决定' ? '需要决定：内部选项' : '交付 ' + jobs.length
      },
    })
    server = createHttp(app)
    server.listen(port ?? 0, '127.0.0.1')
    await once(server, 'listening')
    port = server.address().port
    app.start()
  }
  async function close() {
    const done = once(server, 'close')
    server.close()
    await app.stop()
    await done
  }
  await open()
  t.after(async () => { if (server.listening) await close(); db.close() })
  const url = 'http://127.0.0.1:' + port
  async function request(path, body, auth = token, expected = 200) {
    const response = await fetch(url + '/api/' + path, {
      method: body ? 'POST' : 'GET',
      headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + auth },
      body: body ? JSON.stringify(body) : undefined,
    })
    const result = await response.json()
    assert.equal(response.status, expected, result.error)
    return result
  }
  const state = async auth => (await request('state', null, auth)).hive
  const act = (id, op, extra, status) => request('hive', { role: 'gpt', op, id, ...extra }, token, status)
  const sync = (body, status, auth) => request('sync', { kind: 'group', ...body }, auth, status)
  const send = (peer, id, extra, status) => sync({
    op: 'exchange', ids: [id], url: peer.url, token: peer.token, ...extra,
  }, status)
  const members = (await state()).agents.filter(a => a.kind === 'model').map(a => a.id)
  const create = id => act(id, 'create', { title: '公开群 ' + id, members, workspace: '本机专属路径' })
  // Drop only the first receive response, after the real server commits the page.
  function loseAck() {
    let requests = 0
    server.on('request', function drop(req,res) {
      if (req.url === '/api/sync' && ++requests === 2) {
        server.off('request',drop)
        res.end = () => res.destroy()
      }
    })
  }
  return { state, act, url, jobs, open, close, send, create, sync, token, other, members, loseAck, db }
}

test('two real HTTP nodes send selected group histories in either direction without dispatch on the mirror', async t => {
  const a = await house(t, 'alpha'), b = await house(t, 'beta')
  const id = 'trip'
  await a.create(id)
  await a.create('other-room')
  await a.act(id, 'pause')
  const notice = await a.act(id, 'message', { to: 'all', text: '先看周末' })
  assert.equal(notice.paused, true)
  assert.equal(a.jobs.length, 0)
  const address = { to: a.members[0], text: '请确认车次', requestId: 'wake-once' }
  assert.equal((await a.act(id, 'message', address)).paused, false)
  await a.act(id, 'message', address)
  await t.waitFor(async () => assert.equal((await a.state()).groups.find(g => g.id === id).messages.length, 3))
  assert.equal(a.jobs.length, 1)
  await a.act(id, 'task', { taskId: 'review', title: '检查线路', assignee: a.members[1] })
  const task = async () => (await a.state()).groups.find(g => g.id === id).tasks[0]
  await t.waitFor(async () => assert.equal((await task()).status, 'done'))
  await a.act(id, 'supplement', { taskId: 'review', revision: 1, text: '增加夜班' })
  await t.waitFor(async () => assert.equal((await task()).results.length, 2))
  for (let i = 0; i < 4; i++) await a.act(id, 'message', { to: 'all', text: i + '长'.repeat(30000) })
  const first = await a.send(b, id)
  assert.ok(first.sent > 10)
  assert.equal(first.received, 0)
  assert.deepEqual(await a.send(b, id), { sent: 0, received: 0 })
  const [copy] = (await b.state()).groups
  assert.equal(copy.mirror, true)
  assert.equal(copy.workspace, '')
  assert.deepEqual(copy.messages, (await a.state()).groups.find(g => g.id === id).messages)
  assert.deepEqual(copy.tasks[0].results.map(r => r.revision), [1, 2])
  assert.equal(copy.tasks[0].revision, 2)
  assert.equal((await b.state()).groups.length, 1)
  assert.deepEqual((await b.state(b.other)).groups, [])
  const groups = createGroups(createStreams(b.db))
  assert.deepEqual(groups.list('me', b.members[0]), [])
  assert.throws(() => groups.get('me', id, b.members[0]), { status: 403 })
  assert.doesNotMatch(JSON.stringify(copy), /本机专属路径|synthetic-owner|other-room/)
  await b.act(id, 'message', { text: '请在镜像执行', to: b.members[0] }, 409)
  await b.send(a, id, {}, 403)
  await b.create('return')
  await b.act('return', 'message', { text: '反向消息', to: 'all' })
  assert.equal((await b.send(a, 'return')).sent, 2)
  assert.equal((await a.state()).groups.find(g => g.id === 'return').messages[0].text, '反向消息')
  await b.close()
  await a.act(id, 'message', { text: '断线期间' })
  await a.send(b, id, {}, 502)
  await b.open()
  assert.deepEqual(await a.send(b, id), { sent: 1, received: 0 })
  assert.equal((await b.state()).groups.find(g => g.id === id).messages.at(-1).text, '断线期间')
  assert.deepEqual(b.jobs, [])
})

test('no implicit exports, private notes, private decisions, cross-account writes or transfers to unrelated targets', async t => {
  const a = await house(t, 'origin'), b = await house(t, 'replica'), guest = await house(t, 'guest', false)
  await a.create('trip')
  const exchange = (patch, status) => a.send(b, 'trip', patch, status)
  await exchange({ ids: [] }, 400)
  await exchange({ ids: ['trip', 'second'] }, 400)
  await exchange({ token: 'wrong-synthetic-token' }, 401)
  await exchange({ token: b.other }, 403)
  await exchange({ url: 'https://example.invalid' }, 400)
  await exchange({ url: a.url, token: a.token }, 409)
  await exchange({ url: guest.url }, 403)
  await a.sync({ op: 'list' }, 403)
  await a.sync({ op: 'frames', id: 'trip' }, 403)
  await a.sync({ op: 'exchange' }, 401, 'unbound-synthetic')
  await guest.sync({ op: 'exchange' }, 403)
  await a.act('single', 'create', { title: '单聊', members: [a.members[0]] })
  await a.send(b, 'single', {}, 403)
  await a.act('trip', 'message', { private: true, text: '私密话题', to: a.members[0] })
  assert.match((await exchange({}, 403)).error, /私信/)
  await a.create('decision')
  await a.act('decision', 'task', { taskId: 'pick', title: '等待决定', assignee: a.members[0] })
  await t.waitFor(async () => {
    const group = (await a.state()).groups.find(g => g.id === 'decision')
    assert.equal(group.tasks[0].status, 'waiting')
  })
  await a.act('decision', 'decide', { taskId: 'pick', text: '内部决定' })
  assert.match((await a.send(b, 'decision', {}, 403)).error, /私密决定/)
  assert.deepEqual((await b.state()).groups, [])
  assert.deepEqual((await b.state(b.other)).groups, [])
  await b.create('occupied')
  await a.create('occupied')
  await a.send(b, 'occupied', {}, 409)
  assert.equal((await b.state()).groups[0].mirror, undefined)
})

test('the target resumes from a committed page after a lost acknowledgement and never accepts a later private note', async t => {
  const a = await house(t, 'sender'), b = await house(t, 'receiver')
  await a.create('paper')
  for (let i = 0; i < 5; i++) await a.act('paper', 'message', { text: i + '稿'.repeat(30000) })
  b.loseAck()
  await a.send(b, 'paper', {}, 502)
  const first = (await b.state()).groups[0]
  assert.ok(first.messages.length > 0 && first.messages.length < 5)
  await b.close()
  await b.open()
  assert.equal((await a.send(b, 'paper')).sent, 5 - first.messages.length)
  assert.deepEqual((await b.state()).groups[0].messages.map(m => m.text[0]), ['0','1','2','3','4'])
  await a.act('paper', 'message', { text: '还没有同步的公开内容' })
  await a.act('paper', 'message', { text: '私密话题', private: true, to: a.members[0] })
  await a.send(b, 'paper', {}, 403)
  assert.equal((await b.state()).groups[0].messages.length, 5)
})
