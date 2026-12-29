import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { resolve } from 'node:path'
import test from 'node:test'
import { buildMessages, generate } from '../adapters/models.mjs'

const turn = {
  persona: '你是舟舟',
  facts: [{ key: '饮料', value: '乌龙茶', source: 'message-19', version: 2 }],
  history: [{ role: 'user', content: '下午好' }, { role: 'assistant', content: '你好' }],
  text: '喝什么？',
}

test('each request includes one copy of the persona, facts, previous turns and current text', () => {
  const messages = buildMessages(turn)
  assert.deepEqual(messages, buildMessages(turn))
  assert.equal(messages[0].role, 'system')
  for (const part of [turn.persona, JSON.stringify(turn.facts)]) {
    assert.equal(messages[0].content.split(part).length, 2)
  }
  assert.deepEqual(messages.slice(1), [...turn.history, { role: 'user', content: turn.text }])
  assert.deepEqual(buildMessages({ text: '你好' }), [{ role: 'user', content: '你好' }])
})

test('model evidence keeps citations and publication dates without sending local record metadata', () => {
  const sources = [
    { source:'library', file:'星湖.md', line:2, text:'端口是 8123', id:'local-note', updatedAt:1797579345703 },
    { source:'forum', file:'论坛 · 影展', revision:2, text:'北门', postId:'local-post', updatedAt:1797579345703 },
    { title:'发布说明', url:'https://example.org/news', publishedAt:'2026-03-01', text:'第一版' },
  ]
  const [system] = buildMessages({ text:'核对一下', sources })
  const records = JSON.parse(system.content.split('\n').at(-1))
  assert.deepEqual(records, [
    { n:1, file:'星湖.md', line:2, text:'端口是 8123' },
    { n:2, file:'论坛 · 影展', revision:2, text:'北门' },
    { n:3, ...sources[2] },
  ])
})

const cli = { type: 'cli', command: process.execPath, cwd: resolve(import.meta.dirname, '..') }

test('CLI receives the turn on stdin and only the configured read-only flags on argv', async () => {
  const code = `
    const prompt = require('node:fs').readFileSync(0, 'utf8')
    console.error('progress')
    console.log(JSON.stringify({ argv: process.argv.slice(1), cwd: process.cwd(), prompt }))
  `
  const flags = ['exec', '--sandbox', 'read-only', '-']
  const args = ['-e', code, '--', ...flags]
  const result = JSON.parse(await generate({ ...cli, args }, turn))
  assert.equal(result.cwd, cli.cwd)
  assert.deepEqual(result.argv, flags)
  assert.deepEqual(JSON.parse(result.prompt.slice(result.prompt.indexOf('\n'))), buildMessages(turn))
  const text = '单轮\n" & $HOME | 日期'
  assert.equal(JSON.parse(await generate({ ...cli, args }, { text })).prompt, text)
})

test('CLI rejects empty output, hides stderr and argv, and reports a missing executable', async () => {
  await assert.rejects(generate({ ...cli, args: ['-e', 'console.log(" ")'] }, turn), /未返回文本/)
  const args = ['-e', 'console.error("private diagnostic"); process.exitCode = 7', 'private arg']
  await assert.rejects(generate({ ...cli, args }, turn), { message: '模型 CLI 执行失败（7）' })
  await assert.rejects(generate({ ...cli, command: resolve(cli.cwd, 'missing-test-cli') }, turn), /ENOENT/)
})

test('CLI honours timeouts and cancellation before and during a turn', async () => {
  const slow = { ...cli, args: ['-e', 'setTimeout(() => console.log("late"), 2000)'] }
  await assert.rejects(generate({ ...slow, timeoutMs: 25 }, turn), { name: 'TimeoutError' })
  const controller = new AbortController()
  const input = { ...turn, signal: controller.signal }
  const pending = generate(slow, input)
  controller.abort()
  await assert.rejects(pending, { name: 'AbortError' })
  await assert.rejects(generate(slow, input), { name: 'AbortError' })
})

async function localChat(t, handler) {
  const server = createServer(handler)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => {
    server.close()
    server.closeAllConnections()
  })
  return { type: 'chat', baseUrl: `http://127.0.0.1:${server.address().port}/v1/`, model: 'fake' }
}

test('chat posts a single turn, reads the key locally and never echoes it', async t => {
  const apiKeyEnv = 'BOTHOUSE_TEST_MODELS_' + crypto.randomUUID().replaceAll('-', '')
  const key = 'fixture-' + crypto.randomUUID()
  const requests = []
  const chat = await localChat(t, async (req, res) => {
    let body = ''
    req.setEncoding('utf8')
    for await (const chunk of req) body += chunk
    requests.push([req.method, req.url, req.headers.authorization, JSON.parse(body)])
    res.end(JSON.stringify({ choices: [{ message: { content: '  乌龙茶 ' + key + '\n' } }] }))
  })
  const config = { ...chat, apiKeyEnv }
  await assert.rejects(generate(config, turn), /环境变量未设置/)
  process.env[apiKeyEnv] = key
  t.after(() => { delete process.env[apiKeyEnv] })
  assert.equal(await generate(config, turn), '乌龙茶 [已隐藏]')
  assert.deepEqual(requests, [[
    'POST', '/v1/chat/completions', 'Bearer ' + key, { model: 'fake', messages: buildMessages(turn) },
  ]])
})

test('chat allows a local model without a key and keeps provider errors private', async t => {
  const replies = [[429, 'private details'], [200, 'private details'], [200, '{"choices":[]}']]
  const auth = []
  const config = await localChat(t, (req, res) => {
    auth.push(req.headers.authorization)
    const [status, body] = replies.shift()
    res.writeHead(status).end(body)
  })
  await assert.rejects(generate(config, turn), { message: '模型服务请求失败（HTTP 429）' })
  await assert.rejects(generate(config, turn), { message: '模型服务未返回有效 JSON' })
  await assert.rejects(generate(config, turn), /未返回文本/)
  assert.deepEqual(auth, [undefined, undefined, undefined])
})

test('a capped answer reports its partial text without passing it off as a complete receipt', async t => {
  let request
  const config = await localChat(t, async (req, res) => {
    let body = ''
    for await (const chunk of req) body += chunk
    request = JSON.parse(body)
    res.end(JSON.stringify({ choices: [{ finish_reason:'length', message:{content:'只写到第一段'} }] }))
  })
  await assert.rejects(generate({...config, maxTokens:384}, turn), /长度上限.*片段[\s\S]*只写到第一段/)
  assert.equal(request.max_tokens, 384)
})

test('chat timeout also covers the response body', async t => {
  const config = await localChat(t, (req, res) => res.write('{'))
  await assert.rejects(generate({ ...config, timeoutMs: 100 }, turn), { name: 'TimeoutError' })
})

test('a caller can cancel chat while a response is in progress', async t => {
  const controller = new AbortController()
  const config = await localChat(t, (req, res) => {
    res.write('{', () => controller.abort())
  })
  await assert.rejects(generate(config, { ...turn, signal: controller.signal }), { name: 'AbortError' })
})
