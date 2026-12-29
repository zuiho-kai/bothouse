import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, readFile, readdir, writeFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cacheFile, launchLocalAI, prepareRuntime } from '../local-ai.mjs'

const temporary = () => mkdtemp(join(tmpdir(), 'BotHouse 本机 AI '))
const windows = process.platform === 'win32' && process.arch === 'x64'
const bytes = Buffer.from('synthetic test weights')
const asset = {
  url: 'https://example.invalid/model.gguf', bytes: bytes.length,
  sha256: createHash('sha256').update(bytes).digest('hex'),
}

test('only complete, verified bytes enter the cache and offline reuse rechecks the file', async t => {
  const log = t.mock.method(console, 'log', () => {})
  const cache = await temporary()
  await assert.rejects(cacheFile(cache, asset, undefined, null), /缺少本机 AI 缓存/)
  assert.deepEqual(await readdir(cache), [])
  const file = await cacheFile(cache, asset, undefined, async url => {
    assert.equal(url, asset.url)
    return new Response(bytes)
  })
  assert.equal(file, join(cache, 'model.gguf'))
  assert.deepEqual(await readFile(file), bytes)
  assert.equal(await cacheFile(cache, asset, undefined, assert.fail), file)
  assert.ok(log.mock.calls.some(c => c.arguments[0].includes('100%')))
  await writeFile(file, Buffer.alloc(bytes.length))
  await assert.rejects(cacheFile(cache, asset, undefined, assert.fail), /缓存 SHA-256/)
})

test('failed, truncated, oversized and wrong-digest responses never publish the asset', async t => {
  t.mock.method(console, 'log', () => {})
  const cache = await temporary()
  for (const response of [
    new Response(null, { status: 503 }), new Response(bytes.subarray(1)),
    new Response(Buffer.alloc(bytes.length + 1)), new Response(Buffer.alloc(bytes.length)),
  ]) {
    await assert.rejects(cacheFile(cache, asset, undefined, async () => response), /HTTP 503|文件大小|SHA-256/)
    assert.equal((await readdir(cache)).includes('model.gguf'), false)
  }
})

test('an offline download suggests the no-model entry, keeps the cause and respects an explicit stop', async t => {
  t.mock.method(console, 'log', () => {})
  const cache = await temporary()
  const failure = new TypeError('fetch failed')
  const broken = new ReadableStream({ start(controller) { controller.error(failure) } })
  for (const request of [async () => { throw failure }, async () => new Response(broken)]) {
    await assert.rejects(cacheFile(cache, asset, undefined, request), error => {
      assert.equal(error.cause, failure)
      assert.match(error.message, /model\.gguf[\s\S]*fetch failed[\s\S]*网络[\s\S]*Start-IM\.cmd/)
      return true
    })
  }
  const stop = new AbortController()
  await assert.rejects(cacheFile(cache, asset, stop.signal, async () => {
    stop.abort()
    throw failure
  }), error => error === stop.signal.reason)
})

test('a complete runtime stays untouched and an interrupted or damaged copy is restored', { skip: !windows }, async () => {
  const folder = () => mkdtemp(join(tmpdir(), '本机 AI 🌊 '))
  const src = await folder(), bin = await folder()
  const zip = join(src, 'runtime.zip')
  const server = join(bin, 'llama-server.exe'), dll = join(bin, 'ggml.dll')
  const expected = createHash('sha256').update('ggml.dll').update('lib').update('llama-server.exe').update('app').digest('hex')
  await writeFile(join(src, 'llama-server.exe'), 'app')
  await writeFile(join(src, 'ggml.dll'), 'lib')
  const packed = spawnSync(join(process.env.SystemRoot, 'System32', 'tar.exe'),
    ['-acf', 'runtime.zip', 'llama-server.exe', 'ggml.dll'], { cwd: src, windowsHide: true, encoding: 'utf8' })
  assert.equal(packed.status, 0, packed.stderr)

  await writeFile(server, 'app')
  const missing = join(src, 'missing.zip')
  await assert.rejects(prepareRuntime(bin, missing, expected), { code: 'ENOENT', path: missing })
  await prepareRuntime(bin, zip, expected)
  assert.equal(await readFile(dll, 'utf8'), 'lib')
  await prepareRuntime(bin, missing, expected) // A warm launch must not invoke tar.
  await writeFile(dll, 'bad')
  await prepareRuntime(bin, zip, expected)
  assert.equal(await readFile(dll, 'utf8'), 'lib')
  await writeFile(server, 'bad')
  await prepareRuntime(bin, zip, expected)
  assert.equal(await readFile(server, 'utf8'), 'app')
  await writeFile(join(bin, 'extra.DLL'), 'unexpected')
  await assert.rejects(prepareRuntime(bin, zip, expected), /推理程序 SHA-256/)
})

test('the dedicated entry rejects unrelated account options and invalid ports', async () => {
  for (const args of [['--config','me.json'], ['--codex'], ['--port','-1'], ['--port','65536']])
    await assert.rejects(launchLocalAI(args))
})

test('an occupied port leaves the listener and cache alone', { skip: !windows }, async t => {
  const root = await temporary()
  const server = createServer().listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  for (const [args, retry] of [
    [[], /local-ai\.mjs" --port 0 --open/],
    [['--duo'], /local-ai\.mjs" --duo --port 0 --open/],
    [['--duo','--tour'], /local-ai\.mjs" --duo --tour --port 0 --open/],
    [['--duo','--data',root], /保留.*--data.*--port 0/],
  ]) {
    await assert.rejects(launchLocalAI([...args,'--port',String(server.address().port),'--open'],
      { root, open: assert.fail }), error => {
        assert.match(error.message, /已被占用/)
        assert.match(error.message, retry)
        return true
      })
  }
  assert.equal(server.listening, true)
  assert.deepEqual(await readdir(root), [])
})

test('only the explicit duo entry selects the extra download', { skip: !windows }, async t => {
  const output = []
  t.mock.method(console, 'log', line => output.push(line))
  t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 503 }))
  for (const duo of [false, true]) {
    output.length = 0
    const args = ['--port', '0']
    if (duo) args.push('--duo')
    const root = await temporary()
    await assert.rejects(launchLocalAI(args, { root }), /HTTP 503/)
    assert.match(output[0], duo ? /784 MB/ : /519 MB/)
    assert.equal(output[1].includes('huggingface.co/openbmb/MiniCPM4'), duo)
  }
})

test('the optional Windows launcher handles spaces, Unicode, LF and CRLF', { skip: !windows }, async () => {
  const cwd = await temporary()
  const script = await readFile(new URL('../Start-Local-AI.cmd', import.meta.url), 'utf8')
  const duo = await readFile(new URL('../Start-Duo.cmd', import.meta.url), 'utf8')
  await writeFile(join(cwd, 'local-ai.mjs'), 'console.log(JSON.stringify(process.argv.slice(2)))')
  for (const eol of ['\n', '\r\n']) {
    await writeFile(join(cwd, 'Start-Local-AI.cmd'), script.replace(/\r?\n/g, eol))
    await writeFile(join(cwd, 'Start-Duo.cmd'), duo.replace(/\r?\n/g, eol))
    for (const [entry, flags] of [['Start-Local-AI.cmd', []], ['Start-Duo.cmd', ['--duo']]]) {
      const result = spawnSync('cmd.exe', ['/d', '/c', entry, '--port', '0'], {
        cwd, windowsHide: true, encoding: 'utf8', input: '', timeout: 8000,
      })
      assert.equal(result.status, 0, result.stderr + result.stdout)
      assert.deepEqual(JSON.parse(result.stdout.trim()), ['--open', ...flags, '--port', '0'])
    }
  }
})

// Explicit opt-in only. A missing cache fails locally instead of downloading during tests.
const root = process.env.BOTHOUSE_LOCAL_AI_TEST_DIR
test('offline Qwen handles an edited fact through the house and stops with it', {
  skip: !windows || !root,
}, async t => {
  const log = t.mock.method(console, 'log', () => {})
  const request = globalThis.fetch
  t.mock.method(globalThis, 'fetch', (url, options) => {
    assert.equal(new URL(url).hostname, '127.0.0.1')
    return request(url, options)
  })
  const data = await temporary()
  const opened = []
  const house = await launchLocalAI(['--port', '0', '--data', data, '--open'],
    { root, open: url => opened.push(url) })
  t.after(() => house.close())
  assert.match(log.mock.calls[0].arguments[0], /519 MB/)
  assert.match(log.mock.calls[1].arguments[0], /github\.com\/ggml-org[\s\S]+huggingface\.co\/Qwen/)
  assert.deepEqual(opened, [house.url])
  const state = await (await fetch(house.url + '/api/state')).json()
  assert.equal(state.defaultModel, 'Qwen-local')
  assert.equal(state.localAI, true)
  assert.equal(house.demoChatUrl, undefined)
  assert.deepEqual(state.channels, [])
  assert.deepEqual(state.chatModels, ['Qwen-local'])
  async function chat(text) {
    const response = await fetch(house.url + '/api/chat', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'gpt', text }),
    })
    assert.equal(response.status, 200)
    return (await response.json()).reply
  }
  for (const port of ['3100', '4287']) {
    await chat('/记住 星海端口=' + port)
    assert.equal(await chat('现在星海端口是多少？只回答数字。'), port)
  }
  await house.close()
  await assert.rejects(fetch(house.url + '/api/state'))
  assert.throws(() => process.kill(house.modelPid, 0), { code: 'ESRCH' })
})

test('offline duo uses one model for chat and two workers plus a lead for explicit collaboration', {
  skip: !windows || !root || process.env.BOTHOUSE_LOCAL_AI_TEST_DUO !== '1',
}, async t => {
  t.mock.method(console, 'log', () => {})
  const request = globalThis.fetch
  const calls = []
  t.mock.method(globalThis, 'fetch', (url, options) => {
    const target = new URL(url)
    assert.equal(target.hostname, '127.0.0.1')
    if (target.pathname === '/v1/chat/completions')
      calls.push({ port: target.port, model: JSON.parse(options.body).model })
    return request(url, options)
  })
  const house = await launchLocalAI(['--duo', '--port', '0', '--data', await temporary()], { root })
  t.after(() => house.close())
  assert.equal(new Set(house.modelPids).size, 2)
  const state = async () => (await fetch(house.url + '/api/state')).json()
  const send = async (action, body) => {
    const response = await fetch(house.url + '/api/' + action, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'gpt', ...body }),
    })
    assert.equal(response.status, 200)
    return response.json()
  }
  const { chatModels, defaultModel, channels } = await state()
  assert.equal(house.demoChatUrl, undefined)
  assert.deepEqual(channels, [])
  assert.deepEqual(chatModels, ['Qwen-local', 'MiniCPM-local'])
  assert.equal(defaultModel, 'Qwen-local')
  const { reply } = await send('chat', { text: '小屋的新端口是 4287。请只回答端口数字。' })
  assert.match(reply, /4287/)
  assert.deepEqual(calls.map(c => c.model), ['qwen2.5-0.5b-instruct'])
  await send('jobs', {
    kind: 'group', lead: 'Qwen-local',
    text: '星海试映时间是周六 19:00，地点在一楼大厅。请按分工提取信息，答一句话。',
    members: [{ model: 'Qwen-local', focus: '只写时间' }, { model: 'MiniCPM-local', focus: '只写地点' }],
  })
  await t.waitFor(async () => {
    const { jobs } = await state()
    assert.equal(jobs.length, 3)
    assert.ok(jobs.every(j => j.status === 'done' && j.result.trim()))
    assert.deepEqual(jobs.find(j => j.references)?.references.map(ref => ref.model), chatModels)
  }, { timeout: 150_000, interval: 200 })
  assert.equal(calls.length, 4)
  assert.equal(new Set(calls.map(c => c.port)).size, 2)
  assert.deepEqual(calls.slice(1, 3).map(c => c.model).sort(), ['MiniCPM4-0.5B-QAT-Int4', 'qwen2.5-0.5b-instruct'])
  assert.deepEqual(calls[3], calls[0])
  await house.close()
  for (const pid of house.modelPids) assert.throws(() => process.kill(pid, 0), { code: 'ESRCH' })
})

test('two offline duo tours share verified runtime files and close independently', {
  skip: !windows || !root || process.env.BOTHOUSE_LOCAL_AI_TEST_DUO !== '1',
}, async t => {
  const request = globalThis.fetch
  t.mock.method(globalThis, 'fetch', (url, options) => {
    assert.equal(new URL(url).hostname, '127.0.0.1')
    return request(url, options)
  })
  const args = ['--duo', '--tour', '--port', '0']
  const first = await launchLocalAI(args, { root })
  t.after(() => first.close())
  const second = await launchLocalAI(args, { root })
  t.after(() => second.close())
  assert.notEqual(first.url, second.url)
  assert.notEqual(first.demoChatUrl, second.demoChatUrl)
  assert.equal(new Set([...first.modelPids, ...second.modelPids]).size, 4)
  const state = async house => (await fetch(house.url + '/api/state?view=desk')).json()
  assert.equal((await state(second)).tour, true)
  await second.close()
  await assert.rejects(fetch(second.demoChatUrl))
  assert.equal((await fetch(first.demoChatUrl)).status, 200)
  assert.equal((await state(first)).tour, true)
  for (const pid of second.modelPids) assert.throws(() => process.kill(pid, 0), { code: 'ESRCH' })
  for (const pid of first.modelPids) assert.equal(process.kill(pid, 0), true)
})
