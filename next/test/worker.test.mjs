import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { lstat, unlink, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { execute } from '../work/worker.mjs'

const workspace = join(import.meta.dirname, '../work')
const actions = {
  check: { command: process.execPath, args: ['-e', 'console.log("checked")'] },
  large: { command: process.execPath, args: ['-e', 'console.log("x" + "🙂".repeat(16001))'] },
  fail: { command: process.execPath, args: ['-e', 'console.error("private");process.exit(3)'] },
  wait: { command: process.execPath, args: ['-e', 'setTimeout(() => {}, 30000)'] },
}

test('only local action names and model keys select executables', async () => {
  const config = { workspace, actions }
  const input = { action: 'check', command: 'ignored', args: ['ignored'], shell: true }
  assert.equal(await execute({ kind: 'action', input }, config), 'checked')
  await assert.rejects(execute({ kind: 'action', input: { action: 'constructor' } }, config), /未配置此动作/)
  await assert.rejects(execute({ kind: 'shell', input }, config), /不支持/)
  await assert.rejects(execute({ kind: 'model', model: 'remote', input }, config), /未配置此模型/)
  await assert.rejects(execute({ kind: 'action', input: { action: 'fail' } }, config), {
    message: '动作执行失败（3）',
  })
})

test('inventory lists top-level names only and omits the private config', async () => {
  const result = await execute({ kind: 'inventory' }, { workspace, configFile: join(workspace, 'worker.mjs') })
  assert.match(result, /queue\.mjs/)
  assert.doesNotMatch(result, /worker\.mjs|queue\.test\.mjs|export function/)
})

async function launch(t, server, configure) {
  const file = join(tmpdir(), `bothouse-worker-${randomUUID()}.json`)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const url = `http://127.0.0.1:${server.address().port}`
  const config = { token: 'fake', workspace, actions, ...configure?.(url) }
  await writeFile(file, JSON.stringify(config), { flag: 'wx', mode: 0o600 })
  const child = spawn(process.execPath, [join(workspace, 'worker.mjs'), '--url', url, '--config', file],
    { windowsHide: true })
  t.after(async () => {
    child.kill()
    server.close()
    assert.ok((await lstat(file)).isFile())
    t.diagnostic(`Removing temporary test configuration ${file}`)
    await unlink(file)
  })
  return child
}

for (const drop of ['request', 'response', 'request before revision']) {
  test('worker finish survives a lost ' + drop + ' without repeating the model call', { timeout: 15000 }, async t => {
    const db = new DatabaseSync(':memory:')
    const token = randomUUID()
    const devices = { desk: { token, models: ['sales'] } }
    const app = await compose(db, { life: false, users: { me: { devices } } })
    const chat = text => app.handle('me', 'chat', { role: 'gpt', text })
    await chat('/后台 desk/sales 统计上午销量')
    const { id } = app.state('me').jobs[0]
    const revised = drop === 'request before revision'
    const calls = [], attempts = [], accepted = []
    const idle = Promise.withResolvers()
    const server = createServer(async (req, res) => {
      let raw = ''
      for await (const chunk of req.setEncoding('utf8')) raw += chunk
      const body = JSON.parse(raw)
      const reply = value => res.end(JSON.stringify(value))
      if (req.url === '/chat/completions') {
        calls.push(body.messages.at(-1).content)
        const content = calls.length === 1 ? '17 张' : '41 张'
        return reply({ choices: [{ message: { content } }], usage: { prompt_tokens: 80, completion_tokens: calls.length } })
      }
      const route = req.url.slice('/worker/'.length)
      if (route === 'finish') {
        attempts.push(body.revision)
        if (attempts.length === 1 && drop !== 'response') {
          if (revised) await chat('/改口 ' + id.slice(0, 8) + ' 统计全天销量')
          return res.destroy()
        }
      }
      const result = app.accept(app.auth.worker(req), route, body)
      if (route === 'finish') {
        accepted.push(result.accepted)
        if (attempts.length === 1) return res.destroy()
      }
      if (route === 'claim' && !body.foreground && !result.job) idle.resolve()
      reply(result)
    })
    const child = await launch(t, server, baseUrl => ({ token, models: { sales: { type: 'chat', model: 'sales', baseUrl } } }))
    t.after(async () => { await app.stop(); db.close() })
    child.once('exit', code => idle.reject(new Error('worker exited ' + code)))
    await idle.promise
    const { jobs: [job], messages } = app.state('me')
    assert.equal(job.status, 'done')
    assert.equal(job.result, revised ? '41 张' : '17 张')
    assert.deepEqual(job.usage, { input: 80, output: revised ? 2 : 1 })
    assert.deepEqual(calls, revised ? ['统计上午销量', '统计全天销量'] : ['统计上午销量'])
    const notices = messages.filter(m => m.from === 'notice')
    assert.equal(notices.length, 1)
    assert.ok(notices[0].text.includes(job.result))
    assert.deepEqual(attempts, revised ? [1, 1, 2] : [1, 1])
    assert.deepEqual(accepted, revised ? [false, true] : drop === 'response' ? [true, false] : [true])
  })
}

test('CLI resumes polling after a dropped connection and HTTP 503 but exits on HTTP 401', { timeout: 10000 }, async t => {
  const routes = []
  const child = await launch(t, createServer((req, res) => {
    req.resume()
    routes.push(req.url)
    if (routes.length === 1) return res.destroy()
    res.writeHead(routes.length === 2 ? 503 : 401).end()
  }))
  let stderr = ''
  child.stderr.on('data', data => { stderr += data })
  const [code] = await once(child, 'close')
  assert.equal(code, 1)
  assert.deepEqual(routes, ['/worker/claim', '/worker/claim', '/worker/claim'])
  assert.match(stderr, /HTTP 401/)
})

test('CLI claims, reports success and failure, stops on a refused heartbeat and keeps polling',
  { timeout: 20000 }, async t => {
    const jobs = [
      { id: 'a', revision: 1, kind: 'action', input: { action: 'check' } },
      { id: 'b', revision: 2, kind: 'action', input: { action: 'missing' } },
      { id: 'c', revision: 3, kind: 'action', input: { action: 'wait' } },
      { id: 'long', revision: 1, kind: 'action', input: { action: 'large' } },
      { id: 'd', revision: 4, kind: 'inventory' },
    ]
    const calls = []
    const done = Promise.withResolvers()
    const server = createServer(async (req, res) => {
      let data = ''
      for await (const chunk of req) data += chunk
      calls.push([req.method, req.url, req.headers.authorization, JSON.parse(data)])
      res.setHeader('Content-Type', 'application/json')
      if (req.url === '/worker/claim') {
        const job = jobs.shift() ?? null
        res.end(JSON.stringify({ job }))
        if (!job) done.resolve()
      } else {
        res.end(JSON.stringify({ accepted: req.url === '/worker/finish' }))
      }
    })
    const child = await launch(t, server)
    let stderr = ''
    child.stderr.on('data', data => { stderr += data })
    child.once('error', done.reject)
    child.once('exit', code => done.reject(new Error(`worker exited ${code} ${stderr}`)))
    await done.promise

    for (const [method, route, auth, body] of calls) {
      assert.equal(method, 'POST')
      assert.equal(auth, 'Bearer fake')
      if (route === '/worker/claim') assert.deepEqual(body, {})
    }
    const reports = calls.filter(([, route]) => route !== '/worker/claim').map(([, route, , body]) => [route, body])
    assert.deepEqual(reports.slice(0, 3), [
      ['/worker/finish', { id: 'a', revision: 1, result: 'checked' }],
      ['/worker/finish', { id: 'b', revision: 2, error: '本机未配置此动作' }],
      ['/worker/heartbeat', { id: 'c', revision: 3 }],
    ])
    assert.equal(reports.length, 5)
    assert.equal(reports[3][0], '/worker/finish')
    assert.equal(reports[3][1].id, 'long')
    const output = reports[3][1].result
    assert.ok(output.length <= 32000, `worker reported ${output.length} characters`)
    assert.ok(output.length >= 31999)
    assert.ok(output.isWellFormed())
    assert.match(output, /已截断/)
    assert.equal(reports[4][0], '/worker/finish')
    assert.equal(reports[4][1].id, 'd')
    assert.match(reports[4][1].result, /worker\.mjs/)
  })
