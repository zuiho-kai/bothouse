import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createIM } from '../adapters/im.mjs'

const alice = '1234567890123456789'
const bob = '1234567890123456790'
const dm = '987654321012345678'
const token = 'fixture-only'
const discord = { token, bindings: {
  [alice]: { owner: 'alice', role: 'claude' },
  [bob]: { owner: 'bob', role: 'gpt' },
} }
const message = {
  author: { id: alice }, channel_id: dm, type: 0, content: '/盘点', id: '1234567890987654321',
}

// Real Node WebSocket client, uncompressed JSON gateway and HTTP API on one loopback port.
async function localGateway(t, firstAck) {
  const sent = [], paths = [], frames = [], sockets = [], urls = []
  const native = globalThis.WebSocket
  const server = createServer(async (req, res) => {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const body = Buffer.concat(chunks).toString()
    paths.push(req.url)
    const json = value => res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(value))
    if (req.headers.authorization !== 'Bot ' + token) return res.writeHead(401).end()
    if (!/^DiscordBot \(https:\/\/github\.com\/zuiho-kai\/bothouse, \d+\./.test(req.headers['user-agent']))
      return res.writeHead(403).end()
    if (req.url === '/api/v10/gateway/bot') return json({ url: 'wss://gateway.discord.gg' })
    if (req.url === '/api/v10/channels/' + dm) return json({ id: dm, type: 1, recipients: [{ id: alice }] })
    if (req.url === '/api/v10/channels/' + dm + '/messages' && req.method === 'POST') {
      sent.push(JSON.parse(body))
      if (firstAck && sent.length === 1) await firstAck
      return json({ id: '897654321000000001', channel_id: dm })
    }
    res.writeHead(404).end()
  })
  function push(frame) {
    const data = Buffer.from(JSON.stringify(frame))
    const header = data.length < 126 ? [129, data.length] : [129, 126, data.length >> 8, data.length & 255]
    sockets.at(-1).write(Buffer.concat([Buffer.from(header), data]))
  }
  server.on('upgrade', (req, socket) => {
    sockets.push(socket)
    const accept = createHash('sha1').update(req.headers['sec-websocket-key'] + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64')
    socket.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ' + accept + '\r\n\r\n')
    let pending = Buffer.alloc(0)
    socket.on('data', data => {
      pending = Buffer.concat([pending, data])
      while (pending.length >= 6) {
        const length = (pending[1] & 127) === 126 ? pending.readUInt16BE(2) : pending[1] & 127
        const start = length < 126 ? 6 : 8
        if (pending.length < start + length) return
        if ((pending[0] & 15) === 8) return socket.end(Buffer.from([136, 0]))
        const json = pending.subarray(start, start + length)
        for (let i = 0; i < json.length; i++) json[i] ^= pending[start - 4 + i % 4]
        pending = pending.subarray(start + length)
        const frame = JSON.parse(json.toString())
        frames.push(frame)
        if (frame.op === 1) push({ op: 11 })
      }
    })
    push({ op: 10, d: { heartbeat_interval: 45000 } })
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const host = '127.0.0.1:' + server.address().port
  t.after(() => {
    for (const socket of sockets) socket.destroy()
    server.close()
    server.closeAllConnections()
  })
  t.mock.method(globalThis, 'WebSocket', function(url) {
    urls.push(url)
    return new native('ws://' + host)
  })
  const fetchImpl = (url, options) => fetch('http://' + host + new URL(url).pathname, options)
  function ready() {
    push({ op: 0, t: 'READY', s: 1, d: { user: { id: '123' }, session_id: 'demo', resume_gateway_url: 'wss://gateway-us-east1-a.discord.gg' } })
  }
  return { sent, paths, frames, sockets, urls, push, ready, fetchImpl }
}

test('Discord Gateway and REST deliver one bound owner’s immediate answer and async receipt exactly once', async t => {
  using db = new DatabaseSync(':memory:')
  const mock = await localGateway(t)
  const config = { life: false, im: { discord }, users: {
    alice: { webToken: 'test-discord-alice' }, bob: { webToken: 'test-discord-bob' },
  } }
  const app = await compose(db, config, { fetchImpl: mock.fetchImpl })
  app.start()
  try {
    await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 2)), { timeout: 4000 })
    const identify = mock.frames.find(f => f.op === 2)
    assert.equal(identify.d.intents, 1 << 12)
    assert.equal(identify.d.token, token)
    assert.deepEqual(mock.urls, ['wss://gateway.discord.gg/?v=10&encoding=json'])
    mock.ready()
    let seq = 1
    for (const changes of [
      { guild_id: '88' }, { member: {} }, { channel_type: 3 }, { flags: 64 }, { type: 7 },
      { webhook_id: '12' }, { author: { id: '123' } }, { author: { id: alice, bot: true } },
      { author: { id: '1234567890123456788' } }, { author: { id: Number(alice) } },
      { channel_id: Number(dm) }, { id: Number(message.id) }, { content: '' },
      {}, {},
    ]) mock.push({ op: 0, t: 'MESSAGE_CREATE', s: ++seq, d: { ...message, ...changes } })
    mock.push({ op: 1 })
    await t.waitFor(() => {
      assert.equal(mock.sent.length, 2)
      assert.ok(mock.frames.some(f => f.op === 1 && f.d === seq))
    }, { timeout: 4000 })
    assert.match(mock.sent[0].content, /编号/)
    assert.match(mock.sent[1].content, /茶单\.md/)
    assert.ok(mock.sent.every(m => m.allowed_mentions.parse.length === 0))
    assert.deepEqual(mock.paths, ['/api/v10/gateway/bot', '/api/v10/channels/' + dm,
      ...Array(2).fill('/api/v10/channels/' + dm + '/messages')])
    const state = app.state('alice')
    assert.equal(state.jobs.length, 1)
    assert.equal(state.jobs[0].role, 'claude')
    assert.equal(state.messages.filter(m => m.from === 'user').length, 1)
    assert.doesNotMatch(JSON.stringify(state), /fixture-only|987654321012345678/)
    assert.deepEqual(app.state('bob').messages, [])
    assert.deepEqual(app.state('bob').jobs, [])
  } finally { await app.stop() }
  await t.waitFor(() => assert.ok(mock.sockets[0].destroyed))
})

test('a Discord correction supersedes v1 while its worker is running', t => correctDuringAck(t, false))
test('a Discord correction supersedes v1 while its receipt is queued', t => correctDuringAck(t, true))

async function correctDuringAck(t, completed) {
  using db = new DatabaseSync(':memory:')
  const ack = Promise.withResolvers()
  const old = Promise.withResolvers()
  const mock = await localGateway(t, ack.promise)
  const runs = []
  const users = {
    alice: { webToken: 'fixture-discord-alice', models: { draft: {} } },
    bob: { webToken: 'fixture-discord-bob' },
  }
  const app = await compose(db, { life: false, users, im: { discord } }, {
    fetchImpl: mock.fetchImpl,
    execute(job) {
      runs.push(job.input.text)
      return job.revision === 1 ? old.promise : '41 张'
    },
  })
  app.start()
  try {
    await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 2)), { timeout: 4000 })
    mock.ready()
    const send = (s, content) => mock.push({ op: 0, t: 'MESSAGE_CREATE', s, d: { ...message, id: String(s), content } })
    send(2, '/后台 draft 计算上午票数')
    await t.waitFor(() => assert.equal(mock.sent.length, 1), { timeout: 4000 })
    const [, id] = mock.sent[0].content.match(/编号 ([0-9a-f]{8})/)
    if (completed) {
      old.resolve('17 张')
      await t.waitFor(() => assert.equal(app.state('alice').jobs[0].status, 'done'))
    }
    send(3, '/改口 ' + id + ' 计算全天票数')
    await t.waitFor(() => assert.equal(app.state('alice').jobs[0].revision, 2))
    assert.equal(mock.sent.length, 1)
    if (!completed) old.resolve('17 张')
    ack.resolve()
    await t.waitFor(() => assert.ok(mock.sent.some(m => m.content.includes('已更新到第 2 版')) &&
      mock.sent.some(m => m.content.includes('41 张'))), { timeout: 4000 })
    assert.deepEqual(runs, ['计算上午票数', '计算全天票数'])
    assert.deepEqual(mock.sent.slice(1).map(m => m.content), [
      '已更新到第 2 版。“计算全天票数”',
      'draft #' + id + ' · 计算全天票数 已返回，待核实\n41 张',
    ])
    // Keep completed versions in local history even when only the latest goes out.
    assert.equal(app.state('alice').messages.filter(m => m.from === 'notice').length, completed ? 2 : 1)
  } finally { old.resolve('17 张'); ack.resolve(); await app.stop() }
}

test('Discord stop waits for an outstanding reply POST even after its inbound turn ended', async t => {
  const ack = Promise.withResolvers()
  const mock = await localGateway(t, ack.promise)
  const im = createIM({ discord }, { fetchImpl: mock.fetchImpl, log: () => {}, receive: () => '已收到' })
  im.start()
  try {
    await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 2)), { timeout: 4000 })
    mock.ready()
    mock.push({ op: 0, t: 'MESSAGE_CREATE', s: 2, d: message })
    await t.waitFor(() => assert.equal(mock.sent.length, 1), { timeout: 4000 })
    let stopped = false
    const closing = im.stop().then(() => { stopped = true })
    await t.waitFor(() => assert.ok(mock.sockets[0].destroyed), { timeout: 4000 })
    assert.equal(stopped, false)
    ack.resolve()
    await closing
    assert.equal(stopped, true)
  } finally { ack.resolve(); await im.stop() }
})

test('Discord progress can pass a slow answer only in the verified DM and only once', async t => {
  using db = new DatabaseSync(':memory:')
  const mock = await localGateway(t)
  const gate = Promise.withResolvers()
  const prompts = []
  const users = {
    alice:{webToken:'fixture-discord-alice',models:{draft:{}},defaultModel:'draft'},
    bob:{webToken:'fixture-discord-bob'},
  }
  const app = await compose(db,{life:false,users,im:{discord}},{
    fetchImpl:mock.fetchImpl,
    generate(_,input) { prompts.push(input.text); return gate.promise },
  })
  app.start()
  try {
    await t.waitFor(()=>assert.ok(mock.frames.some(f=>f.op===2)),{timeout:4000})
    mock.ready()
    let seq=1
    const send=(id,content,patch)=>mock.push({op:0,t:'MESSAGE_CREATE',s:++seq,d:{...message,id,content,...patch}})
    send('77','长对话')
    send('78','/进度',{author:{id:bob}})
    send('79','/进度',{guild_id:'301'})
    send('80','/进度')
    send('80','/进度')
    send('81','/记住 地点=南门')
    await t.waitFor(()=>assert.equal(mock.sent.length,1),{timeout:4000})
    assert.match(mock.sent[0].content,/委托/)
    assert.deepEqual(prompts,['长对话'])
    assert.deepEqual(app.state('bob').messages,[])
    assert.deepEqual(app.state('alice').facts.claude,[])
    gate.resolve('已完成长对话')
    await t.waitFor(()=>assert.equal(mock.sent.length,3),{timeout:4000})
    assert.equal(mock.sent[1].content,'已完成长对话\n\n对话回复 · 本轮未派工。')
    assert.match(mock.sent[2].content,/南门/)
  } finally { gate.resolve('结束'); await app.stop() }
})

test('Discord resumes at the last sequence and keeps raw IDs, not numeric approximations', async t => {
  const mock = await localGateway(t)
  const received = []
  const im = createIM({ discord }, { fetchImpl: mock.fetchImpl, log: () => {},
    receive(input) { received.push(input); return '字'.repeat(1999) + '🙂结束' },
  })
  im.start()
  im.start()
  try {
    await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 2)), { timeout: 4000 })
    mock.ready()
    mock.push({ op: 0, t: 'MESSAGE_CREATE', s: 3, d: message })
    mock.push({ op: 7 })
    await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 6)), { timeout: 5000 })
    assert.deepEqual(mock.frames.find(f => f.op === 6).d, { token, session_id: 'demo', seq: 3 })
    assert.equal(mock.urls[1], 'wss://gateway-us-east1-a.discord.gg/?v=10&encoding=json')
    assert.deepEqual(mock.sent.map(m => m.content), ['字'.repeat(1999), '🙂结束'])
    assert.deepEqual(received, [{
      id: 'discord:' + alice + ':' + message.id, owner: 'alice', role: 'claude', text: '/盘点',
      source: { platform: 'discord', chatId: alice, channelId: dm, owner: 'alice', role: 'claude' },
    }])
  } finally { await im.stop() }
})

for (const role of ['claude', 'gpt']) {
  test('Discord reminder after restart with the user now bound to ' + role, async t => {
    using db = new DatabaseSync(':memory:')
    const mock = await localGateway(t)
    const config = { life: false, im: { discord }, users: {
      alice: { webToken: 'test-discord-alice' }, bob: { webToken: 'test-discord-bob' },
    } }
    const first = await compose(db, config, { now: () => 100_000, fetchImpl: mock.fetchImpl })
    first.start()
    try {
      await t.waitFor(() => assert.ok(mock.frames.some(f => f.op === 2)), { timeout: 4000 })
      mock.ready()
      mock.push({ op: 0, t: 'MESSAGE_CREATE', s: 2, d: { ...message, content: '/提醒 1分钟 回到书桌' } })
      await t.waitFor(() => assert.equal(mock.sent.length, 1), { timeout: 4000 })
      assert.equal(first.state('alice').jobs[0].status, 'queued')
    } finally { await first.stop() }

    config.im.discord = { token, bindings: { [alice]: { owner: 'alice', role } } }
    const due = await compose(db, config, { now: () => 160_001, fetchImpl: mock.fetchImpl })
    due.start()
    try {
      await t.waitFor(() => assert.equal(due.state('alice').jobs[0].status, 'done'), { timeout: 4000 })
    } finally { await due.stop() }
    const notices = due.state('alice').messages.filter(m => m.from === 'notice')
    assert.match(notices[0].text, /回到书桌/)
    assert.deepEqual(due.state('bob').messages, [])
    const unchanged = role === 'claude'
    assert.equal(mock.paths.filter(path => path === '/api/v10/channels/' + dm).length, unchanged ? 2 : 1)
    assert.deepEqual(mock.sent.slice(1).map(m => m.content), unchanged ? [notices[0].text] : [])
    if (!unchanged) assert.match(notices[1].text, /私聊投递未确认/)
  })
}

test('one legacy DM hands off only skipped IDs, never opens a second gateway, and rejects late v1 after a revision', async t => {
  const db = new DatabaseSync(':memory:')
  const sent = [], paths = [], received = new Map()
  const binding = { [alice]: discord.bindings[alice] }
  const channel = '/api/v10/channels/' + dm
  const inbox = Promise.withResolvers()
  const handoff = { channelId: dm, async *messageIds(signal) {
    for (const id of ['bad/id', ...received.keys(), '70']) yield id
    const number = await Promise.race([inbox.promise, new Promise(resolve => signal.addEventListener('abort', resolve, {once:true}))])
    if (signal.aborted) return
    received.set('71', { content: '/改口 #' + number + ' 统计全天' })
    yield '71'
    yield '71'
  } }
  for (const [i, patch] of [
    { author: {id:bob} }, { author: {id:alice,bot:true} }, { channel_id:'99' }, { guild_id:'25' },
    { type:7 }, { id:'121' }, { webhook_id:'101' }, { flags:64 },
  ].entries()) received.set(String(i+1),patch)
  received.set('70', { content:'/后台 mac/codex 统计上午' })
  const config = { life:false, im:{discord:{token,bindings:binding,handoff}},
    users:{alice:{devices:{mac:{token:'fixture-worker-mac',models:['codex']}}}} }
  const app = await compose(db,config,{async fetchImpl(url,opts) {
    const path = new URL(url).pathname
    paths.push(path)
    if (path===channel) return Response.json({id:dm,type:1,recipients:[{id:alice}]})
    if (path===channel+'/messages' && opts.method==='POST') {
      sent.push(JSON.parse(opts.body).content)
      return Response.json({id:'91',channel_id:dm})
    }
    const id = path.split('/').at(-1)
    if (!received.has(id)) return new Response(null,{status:403})
    return Response.json({...message,id,...received.get(id)})
  }})
  const worker = (op,body={}) => app.accept({owner:'alice',device:'mac'},op,body)
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  await t.waitFor(()=>assert.equal(sent.length,1),{timeout:1800})
  const v1 = worker('claim').job
  assert.equal(v1.input.text,'统计上午')
  const number = v1.id.slice(0,8)
  assert.ok(sent[0].includes(number))
  inbox.resolve(number)
  await t.waitFor(()=>assert.equal(sent.length,2))
  assert.match(sent[1],/第 2 版/)
  const v2 = worker('claim').job
  assert.equal(v2.input.text,'统计全天')
  assert.equal(worker('finish',{...v1,result:'17 张'}).accepted,false)
  assert.equal(worker('finish',{...v2,result:'41 张',usage:{input:180,output:4}}).accepted,true)
  await t.waitFor(()=>assert.equal(sent.length,3))
  assert.equal(worker('claim').job,null)
  assert.equal(app.state('alice').jobs.length,1)
  assert.equal(app.state('alice').jobs[0].usage.input,180)
  assert.equal(app.state('alice').messages.filter(m=>m.from==='user').length,2)
  assert.match(sent[2],/41 张/)
  assert.doesNotMatch(sent.join('\n'),/17 张/)
  assert.ok(paths.every(p=>p===channel || p.startsWith(channel+'/messages')))
  assert.ok(!paths.some(p=>p.includes('bad')))
})

test('single DM rollback drains the last Next reply before the legacy receiver resumes', async t => {
  const replies = [], ack = Promise.withResolvers()
  let posting = false
  const legacy = id => replies.push('legacy ' + id)
  const handoff = { channelId:dm, async *messageIds(signal) {
    yield '72'
    if (!signal.aborted) await once(signal, 'abort')
    yield '73'
  } }
  const im = createIM({ discord:{ token, bindings:{[alice]:discord.bindings[alice]}, handoff } }, {
    log:()=>{}, receive:()=> 'Next 72',
    async fetchImpl(url,opts) {
      if (url.endsWith('/'+dm)) return Response.json({id:dm,type:1,recipients:[{id:alice}]})
      if (url.endsWith('/messages')) {
        posting = true
        await ack.promise
        replies.push(JSON.parse(opts.body).content)
        return Response.json({id:'94',channel_id:dm})
      }
      return Response.json({...message,id:url.split('/').at(-1)})
    },
  })
  legacy('71')
  im.start()
  try {
    await t.waitFor(()=>assert.ok(posting))
    const closing = im.stop().then(()=>legacy('73'))
    await new Promise(resolve=>setImmediate(resolve))
    assert.deepEqual(replies,['legacy 71'])
    ack.resolve()
    await closing
    assert.deepEqual(replies,['legacy 71','Next 72','legacy 73'])
  } finally { ack.resolve(); await im.stop() }
})

test('a delayed queue notice is suppressed after a Discord revision', async t => {
  using db = new DatabaseSync(':memory:')
  const ack = Promise.withResolvers(), change = Promise.withResolvers()
  const sent = []
  let now = 1000000
  const handoff = {channelId:dm, async *messageIds() {
    yield '70'
    await change.promise
    yield '71'
  }}
  const app = await compose(db,{life:false,
    users:{alice:{devices:{mac:{token:'fixture-worker-mac',models:['draft']}}}},
    im:{discord:{token,bindings:{[alice]:discord.bindings[alice]},handoff}},
  },{
    now:()=>now,
    async fetchImpl(url,{method,body}) {
      if (url.endsWith('/'+dm)) return Response.json({id:dm,type:1,recipients:[{id:alice}]})
      if (method==='POST') {
        sent.push(JSON.parse(body).content)
        if (sent.length===1) await ack.promise
        return Response.json({id:'91',channel_id:dm})
      }
      const id=url.split('/').at(-1)
      const content=id==='70'?'/后台 mac/draft 算上午票数':'/改口 #'+await change.promise+' 算全天票数'
      return Response.json({...message,id,content})
    },
  })
  app.start()
  try {
    await t.waitFor(()=>assert.equal(sent.length,1))
    now+=65000
    await t.waitFor(()=>assert.ok(app.state('alice').messages.some(m=>m.text.includes('仍在排队'))),{timeout:4000})
    change.resolve(app.state('alice').jobs[0].id.slice(0,8))
    await t.waitFor(()=>assert.equal(app.state('alice').jobs[0].revision,2))
    ack.resolve()
    await t.waitFor(()=>assert.ok(sent.some(m=>m.includes('第 2 版'))))
    assert.equal(sent.length,2)
  } finally { change.resolve('00000000'); ack.resolve(); await app.stop() }
})
