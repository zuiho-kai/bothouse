import assert from 'node:assert/strict'
import test from 'node:test'
import { createIM } from '../adapters/im.mjs'

const chatId = '1234567890123456789'
const channelId = '9123456789012345678'
const source = { platform: 'discord', chatId, channelId, owner: 'alice', role: 'claude' }
const discord = { token: 'fake-secret', bindings: { [chatId]: { owner: 'alice', role: 'claude' } } }
const channel = { id: channelId, type: 1, recipients: [{ id: chatId }] }

test('missing Discord configuration never connects, and malformed bindings fail before transport starts', async () => {
  const deps = { receive: assert.fail, fetchImpl: assert.fail, openSocket: assert.fail }
  const absent = createIM({}, deps)
  absent.start()
  await absent.stop()
  await assert.rejects(absent.send(source, 'test'), /绑定/)
  for (const key of ['*', '00', '-1', '1e17', '18446744073709551616']) {
    const bindings = { [key]: discord.bindings[chatId] }
    assert.throws(() => createIM({ discord: { ...discord, bindings } }, deps), /bindings/)
  }
  assert.throws(() => createIM({ discord: { bindings: discord.bindings } }, deps), /token/)
  assert.throws(() => createIM({ discord: { token: discord.token } }, deps), /bindings/)
})

test('a persisted address cannot send across a changed user, owner, role or DM channel', async () => {
  const calls = []
  const im = createIM({ discord }, {
    receive: assert.fail,
    async fetchImpl(url, options) {
      calls.push([url, options.method])
      return Response.json(channel)
    },
  })
  for (const patch of [{ owner: 'bob' }, { role: 'gpt' }, { role: undefined }, { chatId: '1' },
    { chatId: Number(chatId) }, { channelId: '../other' }, { channelId: Number(channelId) }]) {
    await assert.rejects(im.send({ ...source, ...patch }, 'private'), /绑定|地址/)
  }
  assert.deepEqual(calls, [])
  const invalid = { ...source, channelId: '100' }
  await assert.rejects(im.send(invalid, 'private'), /收件人/)
  assert.deepEqual(calls, [['https://discord.com/api/v10/channels/100', 'GET']])
  for (const patch of [{ type: 3 }, { recipients: [] }, { recipients: [{ id: '200' }] },
    { recipients: [{ id: chatId }, { id: '200' }] }]) {
    const changed = createIM({ discord }, {
      receive: assert.fail, fetchImpl: async () => Response.json({ ...channel, ...patch }),
    })
    await assert.rejects(changed.send(source, 'private'), /收件人/)
  }
})

test('a restored Discord receipt rechecks its one-to-one channel and stops after a rejected API response', async () => {
  const calls = []
  const im = createIM({ discord }, {
    receive: assert.fail,
    async fetchImpl(url, options) {
      calls.push({ url, ...options })
      if (options.method === 'GET') return Response.json(channel)
      return Response.json({ message: 'fake-secret' }, { status: 403 })
    },
  })
  await assert.rejects(im.send(JSON.parse(JSON.stringify(source)), 'private'.repeat(400)),
    { message: 'Discord 请求失败（HTTP 403）' })
  assert.deepEqual(calls.map(c => c.method), ['GET', 'POST'])
  assert.ok(calls.every(c => c.redirect === 'error'))
  assert.equal(JSON.parse(calls[1].body).content.length, 2000)
  const refused = createIM({ discord }, {
    receive: assert.fail, fetchImpl: async () => { throw new Error('fake-secret') },
  })
  await assert.rejects(refused.send(source, 'private'), { message: 'Discord 请求失败，请检查连接。' })
  const wrongReply = createIM({ discord }, {
    receive: assert.fail, fetchImpl: async (_, { method }) => Response.json(
      method === 'GET' ? channel : { id: '1', channel_id: '99', content: 'private' }),
  })
  await assert.rejects(wrongReply.send(source, 'private'), { message: 'Discord 投递未确认' })
})

test('Discord recovers a temporary channel lookup and only retries the rate-limited fragment', async () => {
  const calls = [], delivered = []
  const im = createIM({ discord }, {
    receive: assert.fail,
    async fetchImpl(_, { method, body, signal }) {
      calls.push({ method, signal })
      if (calls.length === 1) return new Response(null, { status: 503 })
      if (method === 'GET') return Response.json(channel)
      if (calls.length === 4) return Response.json({ retry_after: 0.01 }, { status: 429 })
      delivered.push(JSON.parse(body).content)
      return Response.json({ id: '8', channel_id: channelId })
    },
  })
  await im.send(source, '字'.repeat(2000) + '终稿')
  assert.deepEqual(calls.map(c => c.method), ['GET', 'GET', 'POST', 'POST', 'POST'])
  assert.equal(calls[0].signal, calls[1].signal)
  assert.equal(calls[3].signal, calls[4].signal)
  assert.deepEqual(delivered, ['字'.repeat(2000), '终稿'])
})

test('Discord does not replay an uncertain send or retry a rate limit indefinitely', async () => {
  for (const [response, expected] of [
    [() => { throw new Error('fake-secret') }, 1],
    [() => new Response(null, { status: 503 }), 1],
    [() => Response.json({ retry_after: 60 }, { status: 429 }), 1],
    [() => Response.json({ retry_after: 0.01 }, { status: 429 }), 2],
  ]) {
    let posts = 0
    const im = createIM({ discord }, {
      receive: assert.fail,
      async fetchImpl(_, { method }) {
        if (method === 'GET') return Response.json(channel)
        posts++
        return response()
      },
    })
    await assert.rejects(im.send(source, '终稿'), /^Error: Discord 请求失败(，请检查连接。|（HTTP (503|429)）)$/)
    assert.equal(posts, expected)
  }
})

test('shutdown cancels a rate-limited gateway lookup before the second request', async () => {
  const logs = [], started = Promise.withResolvers()
  let calls = 0
  const im = createIM({ discord }, {
    receive: assert.fail, openSocket: assert.fail, log: text => logs.push(text),
    async fetchImpl() {
      calls++
      started.resolve()
      return Response.json({ retry_after: 5 }, { status: 429 })
    },
  })
  im.start()
  await started.promise
  await new Promise(resolve => setImmediate(resolve))
  await im.stop()
  assert.equal(calls, 1)
  assert.deepEqual(logs, [])
})

test('a fast receipt cannot overtake an acknowledgement still being delivered in the same DM',async () => {
  const started = Promise.withResolvers(), release = Promise.withResolvers()
  const received = []
  const im = createIM({discord}, {
    receive: assert.fail,
    async fetchImpl(_, {method,body}) {
      if (method === 'GET') return Response.json(channel)
      const {content} = JSON.parse(body)
      if (content === '编号') {
        started.resolve()
        await release.promise
      }
      received.push(content)
      return Response.json({id:'1',channel_id:channelId})
    },
  })
  const ack = im.send(source,'编号')
  await started.promise
  const receipt = im.send({...source},'结果')
  await new Promise(resolve=>setImmediate(resolve))
  release.resolve()
  await Promise.all([ack,receipt])
  assert.deepEqual(received,['编号','结果'])
})

test('Discord gateway authentication failures do not open sockets or log secrets', async t => {
  const logs = []
  let sockets = 0
  const im = createIM({ discord }, {
    receive: assert.fail, log: text => logs.push(text), openSocket: () => sockets++,
    fetchImpl: async () => Response.json({ message: 'fake-secret' }, { status: 401 }),
  })
  im.start()
  await t.waitFor(() => assert.equal(logs.length, 1))
  await im.stop()
  assert.equal(sockets, 0)
  assert.match(logs[0], /授权失败/)
  assert.doesNotMatch(logs[0], /fake-secret/)
})

test('shutdown interrupts pending gateway discovery without a reconnect or a misleading error', async () => {
  const logs = []
  let active
  const im = createIM({ discord }, { receive: assert.fail, log: text => logs.push(text),
    fetchImpl(_, { signal }) {
      active = signal
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    },
  })
  im.start()
  await im.stop()
  assert.equal(active.aborted, true)
  assert.deepEqual(logs, [])
})

test('Discord stop closes the socket and finishes the accepted reply before returning', async t => {
  const reply = Promise.withResolvers()
  let received = false
  const calls = []
  const ws = { readyState: 1, send() {}, close(code) { calls.push(code) } }
  const im = createIM({ discord }, {
    receive() { received = true; return reply.promise },
    openSocket: () => ws, log: () => {},
    async fetchImpl(url, { method, body }) {
      if (url.endsWith('/gateway/bot')) return Response.json({ url: 'wss://gateway.discord.gg' })
      if (method === 'GET') return Response.json(channel)
      calls.push(JSON.parse(body).content)
      return Response.json({ id: '88', channel_id: channelId })
    },
  })
  im.start()
  try {
    await t.waitFor(() => assert.equal(typeof ws.onmessage, 'function'))
    const push = frame => ws.onmessage({ data: JSON.stringify(frame) })
    push({ op: 10, d: { heartbeat_interval: 45000 } })
    push({ op: 0, t: 'READY', s: 1, d: { session_id: 'demo', user: { id: '7' } } })
    push({ op: 0, t: 'MESSAGE_CREATE', s: 2, d: {
      author: { id: chatId }, channel_id: channelId, id: '8', type: 0, content: '你好',
    } })
    await t.waitFor(() => assert.ok(received))
    const stop = im.stop()
    assert.deepEqual(calls, [1000])
    reply.resolve('已收到')
    await stop
    assert.deepEqual(calls, [1000, '已收到'])
  } finally {
    reply.resolve('')
    await im.stop()
  }
})

test('a revised Discord receipt cannot retry a rate-limited fragment or post further parts', async () => {
  const posts = []
  let current = true
  const im = createIM({ discord }, {
    receive: assert.fail,
    async fetchImpl(_, { method, body }) {
      if (method === 'GET') return Response.json(channel)
      posts.push(JSON.parse(body).content)
      if (posts.length === 1) {
        current = false
        return Response.json({ retry_after: 0.001 }, { status: 429 })
      }
      return Response.json({ id: '8', channel_id: channelId })
    },
  })
  await im.send(source, '旧'.repeat(2000) + '旧稿末行', 'claude', { isCurrent: () => current })
  await im.send(source, '新版', 'claude', { isCurrent: () => true })
  assert.deepEqual(posts.map(s => s.slice(0, 3)), ['旧旧旧', '新版'])
})
