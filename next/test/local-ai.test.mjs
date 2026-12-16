import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, readFile, readdir, writeFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cacheFile, launchLocalAI } from '../local-ai.mjs'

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

test('the dedicated entry rejects unrelated account options and invalid ports', async () => {
  for (const args of [['--config','me.json'], ['--codex'], ['--port','-1'], ['--port','65536']])
    await assert.rejects(launchLocalAI(args))
})

test('an occupied port leaves the listener and cache alone', { skip: !windows }, async t => {
  const root = await temporary()
  const server = createServer().listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  await assert.rejects(launchLocalAI(['--port', String(server.address().port), '--open'],
    { root, open: assert.fail }), /已被占用/)
  assert.equal(server.listening, true)
  assert.deepEqual(await readdir(root), [])
})

test('the optional Windows launcher handles spaces, Unicode, LF and CRLF', { skip: !windows }, async () => {
  const cwd = await temporary()
  const script = await readFile(new URL('../Start-Local-AI.cmd', import.meta.url), 'utf8')
  await writeFile(join(cwd, 'local-ai.mjs'), 'console.log(JSON.stringify(process.argv.slice(2)))')
  for (const eol of ['\n', '\r\n']) {
    await writeFile(join(cwd, 'Start-Local-AI.cmd'), script.replace(/\r?\n/g, eol))
    const result = spawnSync('cmd.exe', ['/d', '/c', 'Start-Local-AI.cmd', '--port', '0'], {
      cwd, windowsHide: true, encoding: 'utf8', input: '', timeout: 8000,
    })
    assert.equal(result.status, 0, result.stderr + result.stdout)
    assert.deepEqual(JSON.parse(result.stdout.trim()), ['--open', '--port', '0'])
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
  assert.deepEqual(state.chatModels, ['Qwen-local'])
  async function chat(text) {
    const response = await fetch(house.url + '/api/chat', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'yu', text }),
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
