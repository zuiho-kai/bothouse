import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { createInterface } from 'node:readline'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { createGroups } from '../hive/groups.mjs'
import { createStreams } from '../hive/stream.mjs'
import { dispatchMcp } from '../hive/mcp.mjs'
import { UserError } from '../input.mjs'

const script = join(import.meta.dirname, '../hive/mcp.mjs')
const task = { groupId: 'g', taskId: 't', revision: 1 }
const initialize = {
  protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'hive-test', version: '1' },
}

// Talk only through the child's stdio. Notifications must not leave an extra line in the stream.
function client(t, url, token) {
  const child = spawn(process.execPath, [script], {
    windowsHide: true,
    env: { SystemRoot: process.env.SystemRoot, BOTHOUSE_HIVE_URL: url, BOTHOUSE_HIVE_TOKEN: token },
  })
  const closed = once(child, 'close')
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]()
  let stderr = ''
  child.stderr.setEncoding('utf8').on('data', text => { stderr += text })
  t.after(async () => {
    child.stdin.end()
    const [code] = await closed
    assert.equal(code, 0)
    assert.equal(stderr, '')
  })
  function send(data) {
    child.stdin.write((typeof data === 'string' ? data : JSON.stringify({ jsonrpc: '2.0', ...data })) + '\r\n')
  }
  async function read(id) {
    const { value } = await lines.next()
    const response = JSON.parse(value)
    assert.equal(response.jsonrpc, '2.0')
    assert.equal(response.id, id)
    return response
  }
  let n = 0
  async function request(method, params) {
    const id = n++
    send({ id, method, params })
    return read(id)
  }
  return { send, read, request, call: (name, args) => request('tools/call', { name, arguments: args }) }
}

test('stdio negotiates MCP, keeps notifications silent and recovers from malformed input', { timeout: 15000 }, async t => {
  const rpc = client(t, 'http://127.0.0.1:4876', randomUUID())
  assert.equal((await rpc.request('tools/list')).error.code, -32002)
  rpc.send('{')
  assert.equal((await rpc.read(null)).error.code, -32700)
  rpc.send({ id: null, method: 'ping' })
  assert.equal((await rpc.read(null)).error.code, -32600)
  assert.equal((await rpc.request('initialize', {})).error.code, -32602)
  const { result } = await rpc.request('initialize', { ...initialize, protocolVersion: 'future' })
  assert.equal(result.protocolVersion, '2025-11-25')
  assert.deepEqual(result.capabilities, { tools: {} })
  rpc.send({ method: 'notifications/initialized' })
  rpc.send({ method: 'notifications/cancelled', params: { requestId: 99 } })
  rpc.send({ id: 'ping-1', method: 'ping' })
  assert.deepEqual((await rpc.read('ping-1')).result, {})
  assert.equal((await rpc.request('private/read')).error.code, -32601)
  assert.equal((await rpc.call('approve', {})).error.code, -32602)
  assert.equal((await rpc.call('hive_view', [])).error.code, -32602)
  const { tools } = (await rpc.request('tools/list')).result
  assert.deepEqual(tools.map(t => t.name), ['hive_view', 'hive_send', 'hive_claim', 'hive_report', 'hive_finish'])
  assert.ok(tools.every(t => t.inputSchema.type === 'object' && !t.inputSchema.additionalProperties))
})

test('stdio sends all five tools through the Bearer endpoint with the bound actor and no private context',
  { timeout: 30000 }, async t => {
    const token = randomUUID()
    using db = new DatabaseSync(':memory:')
    const groups = createGroups(createStreams(db))
    const owner = 'private-owner'
    const change = (op, data) => groups.change(owner, { id: 'g', op, ...data })
    change('create', { members: ['dev', 'qa'], workspace: 'personal-path' })
    change('create', { id: 'other', members: ['qa'], title: 'sensitive-other' })
    groups.change('another', { id: 'g', op: 'create', members: ['dev'], title: 'sensitive-owner' })
    change('message', { requestId: 'q', text: '请确认', to: 'dev' })
    change('message', { requestId: 'hidden', text: 'sensitive-direct', to: 'qa', private: true })
    change('task', { taskId: 't', title: '复核', detail: '步骤' })
    let revoked = false
    const server = createServer(async (req, res) => {
      assert.equal(req.method, 'POST')
      assert.equal(req.url, '/hive/mcp')
      assert.equal(req.headers.authorization, 'Bearer ' + token)
      assert.equal(req.headers['content-type'], 'application/json')
      let json = ''
      for await (const chunk of req.setEncoding('utf8')) json += chunk
      const body = JSON.parse(json)
      res.setHeader('Content-Type', 'application/json')
      try {
        if (revoked) throw new UserError('令牌已撤销', 403)
        res.end(JSON.stringify(dispatchMcp({ groups, owner, agent: 'dev' }, body)))
      } catch (error) {
        if (!(error instanceof UserError)) throw error
        res.writeHead(error.status).end(JSON.stringify({ error: error.message }))
      }
    })
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
    t.after(() => server.close())
    const rpc = client(t, 'http://127.0.0.1:' + server.address().port, token)
    assert.equal((await rpc.request('initialize', initialize)).result.protocolVersion, initialize.protocolVersion)
    rpc.send({ method: 'notifications/initialized' })
    async function call(name, args, failed = false) {
      const { result } = await rpc.call(name, args)
      const [{ text, type }] = result.content
      assert.equal(type, 'text')
      assert.equal(result.isError, failed, text)
      assert.doesNotMatch(text, /sensitive|private-owner|personal-path/)
      assert.ok(!text.includes(token))
      return failed ? text : JSON.parse(text)
    }
    const list = await call('hive_view')
    assert.equal(list.agent, 'dev')
    assert.deepEqual(list.groups.map(g => g.id), ['g'])
    const [summary] = list.groups
    assert.equal(summary.tasks[0].title, '复核')
    assert.ok(!summary.messages && !summary.tasks[0].detail)
    const [detail] = (await call('hive_view', { groupId: 'g' })).groups
    assert.equal(detail.messages[0].text, '请确认')
    assert.equal(detail.tasks[0].detail, '步骤')
    await call('hive_view', { groupId: 'other' }, true)
    await call('hive_send', { groupId: 'g', text: '不可引用', replyTo: 'hidden' }, true)

    const message = { groupId: 'g', text: '复核一下？\n第二项 🧪', to: 'qa', replyTo: 'q', private: true, requestId: 'once' }
    await call('hive_send', message)
    const sent = (await call('hive_send', message)).group.messages.filter(m => m.id === 'once')
    assert.equal(sent.length, 1)
    assert.equal(sent[0].text, message.text)
    assert.equal(sent[0].from, 'dev')
    assert.deepEqual(sent[0].wake, ['qa'])
    const claimed = (await call('hive_claim', task)).group.tasks[0]
    assert.equal(claimed.assignee, 'dev')
    assert.equal(claimed.status, 'running')
    const progress = await call('hive_report', { ...task, action: 'progress', progress: 42, text: '开始' })
    assert.equal(progress.group.tasks[0].progress, 42)
    assert.equal(progress.group.tasks[0].update, '开始')
    await call('hive_report', { ...task, action: 'block', text: '等输入' })
    assert.equal(groups.get(owner, 'g').tasks[0].blocker, '等输入')
    change('decide', { taskId: 't', text: '使用样例' })
    await call('hive_claim', task, true)
    const revised = { ...task, revision: 2 }
    await call('hive_claim', revised)
    const done = await call('hive_finish', { ...revised, action: 'deliver', text: '通过' })
    assert.equal(done.group.tasks[0].status, 'done')
    assert.equal(done.group.tasks[0].results[0].text, '通过')

    change('task', { taskId: 'next', title: '再查' })
    const next = { ...task, taskId: 'next' }
    await call('hive_claim', next)
    const assigned = await call('hive_finish', { ...next, action: 'assign', assignee: 'qa' })
    assert.equal(assigned.group.tasks[1].assignee, 'qa')
    await call('hive_claim', { ...next, revision: 2 }, true)
    revoked = true
    assert.equal(await call('hive_view', {}, true), '令牌已撤销')
  })

test('direct HTTP adapter rejects extra identity, unsupported operations and malformed changes before dispatch', () => {
  const actor = { owner: 'o', agent: 'dev' }
  const view = { name: 'hive_view' }
  for (const agent of [undefined, '', 'user', 'all'])
    assert.throws(() => dispatchMcp({ ...actor, agent }, view), { status: 403 })
  for (const body of [
    null, { ...view, owner: 'x' }, { name: 'read_chat' }, { name: 'hive_view', arguments: { agent: 'qa' } },
    { name: 'hive_send', arguments: { groupId: 'g', text: 'x', from: 'user' } },
    { name: 'hive_claim', arguments: { ...task, assignee: 'qa' } },
    { name: 'hive_claim', arguments: { ...task, op: 'decide' } },
    { name: 'hive_claim', arguments: { ...task, revision: 0 } },
    { name: 'hive_report', arguments: { ...task, action: 'approve' } },
    { name: 'hive_report', arguments: { ...task, action: 'progress', progress: 101 } },
    { name: 'hive_report', arguments: { ...task, action: 'progress' } },
    { name: 'hive_report', arguments: { ...task, action: 'block' } },
    { name: 'hive_finish', arguments: { ...task, action: 'assign', text: '缺少接手人' } },
    { name: 'hive_finish', arguments: { ...task, action: 'deliver', text: '   ' } },
  ]) assert.throws(() => dispatchMcp(actor, body), UserError)
})

test('stdio refuses missing tokens and non-local cleartext destinations without printing credentials', () => {
  for (const [url, token] of [['http://localhost:4876', ''], ['http://remote.invalid', randomUUID()]]) {
    const { status, stdout, stderr } = spawnSync(process.execPath, [script], {
      encoding: 'utf8', windowsHide: true, timeout: 5000, input: '',
      env: { SystemRoot: process.env.SystemRoot, BOTHOUSE_HIVE_URL: url, BOTHOUSE_HIVE_TOKEN: token },
    })
    assert.equal(status, 1)
    assert.equal(stdout, '')
    assert.match(stderr, /BOTHOUSE_HIVE_(TOKEN|URL)/)
    if (token) assert.ok(!stderr.includes(token))
  }
})

test('stdio does not follow redirects or replay uncertain writes', { timeout: 15000 }, async t => {
  const requests = []
  const server = createServer((req, res) => {
    requests.push(req.url)
    req.resume()
    res.writeHead(307, { Location: '/other' }).end()
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  const rpc = client(t, 'http://127.0.0.1:' + server.address().port, randomUUID())
  await rpc.request('initialize', initialize)
  rpc.send({ method: 'notifications/initialized' })
  const { result } = await rpc.call('hive_send', { groupId: 'g', text: '一次' })
  assert.equal(result.isError, true)
  assert.match(result.content[0].text, /hive_view/)
  assert.deepEqual(requests, ['/hive/mcp'])
  assert.deepEqual((await rpc.request('ping')).result, {})
})
