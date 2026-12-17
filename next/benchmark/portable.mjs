// Windows x64, Node 24.5+. See portable.md. Never download assets or reuse a running server.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { readdir, writeFile } from 'node:fs/promises'
import { registerHooks } from 'node:module'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'
import { createInterface } from 'node:readline'
import { pathToFileURL } from 'node:url'
import { parseArgs } from 'node:util'

const cache = join(homedir(), '.bothouse-next', 'local-ai', 'cache')
const { values } = parseArgs({ options: {
  next: { type: 'string', default: 'next' }, cpu: { type: 'string', default: join(cache, 'llama-b13363') },
  qwen: { type: 'string', default: join(cache, 'qwen2.5-0.5b-instruct-q4_k_m.gguf') }, out: { type: 'string' },
} })
const cpu = resolve(values.cpu), qwen = resolve(values.qwen)
const runtime = createHash('sha256'), weights = createHash('sha256')
// b13363 Windows CPU archive: hash the sorted filenames and bytes of all DLLs and llama-server.exe.
for (const name of (await readdir(cpu)).sort()) {
  if (!name.endsWith('.dll') && name !== 'llama-server.exe') continue
  runtime.update(name)
  for await (const chunk of createReadStream(join(cpu, name))) runtime.update(chunk)
}
assert.equal(runtime.digest('hex'), 'd39266121c45a4341f3e14d608b96eb07c7022c25519de8c203731c0326738c4', 'Check b13363 CPU files')
for await (const chunk of createReadStream(qwen)) weights.update(chunk)
assert.equal(weights.digest('hex'), '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db', 'Check Qwen GGUF')

const entry = pathToFileURL(resolve(values.next, 'start.mjs'))
const root = new URL('.', entry).href, modules = {}
const hooks = registerHooks({ load(url, context, load) {
  const result = load(url, context)
  if (url.startsWith(root)) modules[url.slice(root.length)] = createHash('sha256').update(result.source).digest('hex')
  return result
} })
const { start } = await import(entry)
const model = 'qwen2.5-0.5b-instruct'
const prompts = ['把 abc 转大写，只输出结果。', '计算 12 + 7，只输出数字。', '提取订单编号 QX-73，只输出编号。']
const flags = ['--alias', model, '--host', '127.0.0.1', '--port', '0', '--offline', '--no-ui', '--no-agent',
  '--no-slots', '--cors-origins', 'localhost', '-ngl', '0', '-t', '2', '-tb', '2', '--threads-http', '2',
  '-c', '8192', '-np', '1', '--cache-ram', '0', '--temp', '0', '--seed', '42', '-n', '48']
const apiKeyEnv = 'BENCH_' + randomUUID(), key = randomUUID()
process.env[apiKeyEnv] = key
const child = spawn(join(cpu, 'llama-server.exe'), ['-m', qwen, ...flags], {
  cwd: cpu, windowsHide: true, stdio: ['ignore', 'ignore', 'pipe'],
  env: { SystemRoot: process.env.SystemRoot, TEMP: process.env.TEMP, USERPROFILE: cpu, LLAMA_API_KEY: key },
})
const ready = Promise.withResolvers()
const closed = new Promise(done => child.once('close', code => {
  ready.reject(new Error('llama-server stopped during startup: ' + code))
  done()
}))
child.once('error', ready.reject)
const stop = () => { if (child.exitCode === null && !child.killed) child.kill() }
for (const event of ['exit', 'SIGINT', 'SIGTERM', 'SIGBREAK']) process.once(event, stop)
const timer = setTimeout(() => ready.reject(new Error('llama-server startup timeout')), 90000)
createInterface({ input: child.stderr }).on('line', line => {
  const match = line.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)
  if (match) ready.resolve(match[1] + '/v1')
})

const request = globalThis.fetch, rows = [], calls = []
async function post(url, body, headers = {}) {
  const res = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json', ...headers },
    body: JSON.stringify(body), signal: AbortSignal.timeout(90000), redirect: 'error' })
  assert.ok(res.ok, 'HTTP ' + res.status)
  return res.json()
}
try {
  const baseUrl = await ready.promise
  clearTimeout(timer)
  const endpoint = baseUrl + '/chat/completions', auth = { Authorization: 'Bearer ' + key }
  const me = { knowledge: {}, defaultModel: 'local', models: { local: { type: 'chat', model, baseUrl, apiKeyEnv } } }
  const open = () => start({ port: 0, config: { users: { me }, life: false } })
  // Record the real outgoing JSON and observe the existing response parser exactly once.
  globalThis.fetch = async (url, options) => {
    assert.equal(new URL(url).hostname, '127.0.0.1')
    const res = await request(url, options)
    if (url !== endpoint) return res
    const call = { body: options.body }, parse = res.json.bind(res)
    calls.push(call)
    res.json = async () => {
      const data = await parse()
      Object.assign(call, { usage: data.usage, raw: data.choices[0].message.content, evaluated: data.timings?.prompt_n })
      return data
    }
    return res
  }
  async function run(house, arm, i, position) {
    const text = prompts[i], before = calls.length, t = performance.now()
    const reply = arm === 'api'
      ? (await post(endpoint, { model, messages: [{ role: 'user', content: text }] }, auth)).choices[0].message.content
      : (await post(house.url + '/api/chat', { role: 'claude', text, direct: arm === 'direct' })).reply
    const ms = +(performance.now() - t).toFixed(2)
    assert.equal(calls.length - before, 1, 'Expected one model request for ' + arm)
    rows.push({ arm, i, position, ms, reply, ...calls.at(-1) })
  }
  const house = await open()
  try {
    for (let p = 0; p < 9; p++) {
      const order = p % 2 ? ['direct', 'api'] : ['api', 'direct']
      for (const [j, arm] of order.entries()) await run(house, arm, p % prompts.length, j + 1)
    }
  } finally { await house.close() }

  for (const i of prompts.keys()) for (const n of [3, 100]) {
    const app = await open()
    try {
      for (let j = 3; j < n; j++) await post(app.url + '/api/roles', { name: '住户' + j, description: '独立角色' })
      const state = await (await fetch(app.url + '/api/state?role=claude')).json()
      assert.equal(state.roles.length, n)
      assert.equal(state.messages.length, 0)
      await run(app, 'ordinary' + n, i, n === 3 ? 1 : 2)
    } finally { await app.close() }
  }
} finally {
  clearTimeout(timer)
  globalThis.fetch = request
  hooks.deregister()
  delete process.env[apiKeyEnv]
  stop()
  await closed
  console.error('Stopped private model process', child.pid)
}

const summary = {}
function summarize(label, batch) {
  const sum = key => batch.reduce((s, r) => s + r.usage[key], 0)
  const times = batch.map(r => r.ms).sort((a, b) => a - b)
  summary[label] = { calls: batch.length, prompt: sum('prompt_tokens'), completion: sum('completion_tokens'),
    p50ms: times[Math.floor(times.length / 2)] }
}
for (const arm of ['api', 'direct', 'ordinary3', 'ordinary100']) summarize(arm, rows.filter(r => r.arm === arm))
// The same 18 measurements regrouped by position show the effect of the warm slot.
for (const position of [1, 2]) summarize('position' + position, rows.slice(0, 18).filter(r => r.position === position))
const pairs = rows.filter((_, j) => j % 2 === 0).map((a, i) => {
  const b = rows[2 * i + 1]
  return { first: a.arm, second: b.arm, i: a.i, body: a.body === b.body, raw: a.raw === b.raw,
    tokens: a.usage.prompt_tokens === b.usage.prompt_tokens, reply: a.reply === b.reply }
})
const report = { node: process.version, flags, modules, prompts, summary, pairs, rows }
if (values.out) await writeFile(values.out, JSON.stringify(report, null, 2) + '\n', { flag: 'wx' })
console.table(summary)
console.table(pairs)
