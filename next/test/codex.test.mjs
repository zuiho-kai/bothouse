import assert from 'node:assert/strict'
import { ChildProcess, spawnSync } from 'node:child_process'
import { mkdtemp, readFile, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import test from 'node:test'
import { personalCodex } from '../adapters/codex.mjs'
import { launch } from '../start.mjs'

const temporary = () => mkdtemp(join(tmpdir(), 'bothouse 小屋 '))
const state = async house => (await fetch(house.url + '/api/state')).json()

function isolatePath(t, data) {
  const path = process.env.PATH
  process.env.PATH = data
  t.after(() => { process.env.PATH = path })
  return join(data, process.platform === 'win32' ? 'codex.exe' : 'codex')
}

test('double launching only opens the existing local preview, with no models', async t => {
  const data = await temporary()
  isolatePath(t, data)
  const opened = []
  const open = url => opened.push(url)
  const args = ['--open', '--data', data, '--port']
  const house = await launch([...args, '0'], open)
  t.after(() => house.close())
  assert.equal((await state(house)).defaultModel, '')
  assert.deepEqual((await state(house)).devices[0].models, [])
  assert.equal(await launch([...args, new URL(house.url).port], open), undefined)
  assert.deepEqual(opened, [house.url, house.url])
})

test('default launch discovers Codex without starting it or routing ordinary chat to it', async t => {
  const data = await temporary()
  await writeFile(isolatePath(t, data), '', { mode: 0o700 })
  const spawn = t.mock.method(ChildProcess.prototype, 'spawn', () => assert.fail('unexpected process'))
  const house = await launch(['--data', data, '--port', '0'])
  t.after(() => house.close())
  const snapshot = await state(house)
  assert.equal(snapshot.defaultModel, '')
  assert.deepEqual(snapshot.chatModels, ['codex'])
  assert.deepEqual(snapshot.devices[0].models, ['codex'])
  assert.deepEqual(snapshot.jobs, [])
  const res = await fetch(house.url + '/api/chat', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role: 'gpt', text: '你好' }),
  })
  assert.match((await res.json()).reply, /GPT/)
  assert.equal(spawn.mock.callCount(), 0)
})

test('Codex is opt-in, uses a native executable and never overrides a config file', async t => {
  const data = await temporary()
  const args = ['--codex', '--data', data, '--workspace', import.meta.dirname, '--port', '0']
  const file = isolatePath(t, data)
  await assert.rejects(launch([...args, '--config', 'missing.json']), /--codex 与 --config/)
  await assert.rejects(launch(args), /PATH/)

  // This fixture only checks discovery. No installed CLI or account is used.
  await writeFile(file, '', { mode: 0o700 })
  const { codex } = (await personalCodex(data)).users.me.models
  assert.equal(codex.command, file)
  assert.equal(codex.cwd, join(data, 'codex-work'))
  assert.deepEqual(codex.args, [
    'exec', '--disable', 'plugins', '--disable', 'multi_agent', '--disable', 'shell_tool',
    '--disable', 'goals', '--sandbox', 'read-only', '--ephemeral', '--skip-git-repo-check', '-',
  ])
  const house = await launch(args)
  t.after(() => house.close())
  const snapshot = await state(house)
  assert.equal(snapshot.defaultModel, 'codex')
  assert.deepEqual(snapshot.devices[0].models, ['codex'])
  assert.ok(snapshot.devices[0].actions.includes('Git 工作区状态'))
  await assert.rejects(launch(['--open', '--data', data, '--port', new URL(house.url).port], assert.fail), /已被占用/)
})

test('an explicit UTF-8 config still drives a direct HTTP turn through the CLI adapter', async t => {
  const data = await temporary()
  const file = join(data, '模型 配置.json')
  await writeFile(isolatePath(t, data), '', { mode: 0o700 })
  const fixture = {
    type: 'cli', command: process.execPath, cwd: data,
    args: ['-e', 'process.stdout.write("收到 " + require("node:fs").readFileSync(0, "utf8"))'],
  }
  const me = { defaultModel: 'fixture', models: { fixture } }
  await writeFile(file, '\uFEFF' + JSON.stringify({ users: { me } }))
  const house = await launch(['--config', file, '--data', data, '--port', '0'])
  t.after(() => house.close())
  const snapshot = await state(house)
  assert.deepEqual(snapshot.chatModels, ['fixture'])
  assert.deepEqual(snapshot.devices[0].actions, [])
  const res = await fetch(house.url + '/api/chat', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role: 'claude', direct: true, text: '周末见' }),
  })
  assert.equal(res.status, 200)
  assert.deepEqual(await res.json(), { reply: '收到 周末见' })
})

test('Start.cmd handles a Windows directory with spaces and Chinese characters', {
  skip: process.platform !== 'win32',
}, async () => {
  const cwd = await temporary()
  const script = await readFile(new URL('../Start.cmd', import.meta.url), 'utf8')
  await writeFile(join(cwd, 'start.mjs'), 'console.log("本地预览", JSON.stringify(process.argv.slice(2)))')
  const { SystemRoot, ComSpec } = process.env
  const system = join(SystemRoot, 'System32')
  function run(label, path, status) {
    const result = spawnSync(ComSpec, ['/d', '/c', 'Start.cmd'], {
      cwd, windowsHide: true, encoding: 'utf8', input: '\n', timeout: 8000,
      env: { SystemRoot, ComSpec, PATH: path },
    })
    assert.equal(result.status, status, [label, result.error?.message, result.stderr, result.stdout].join('\n'))
    return result.stdout
  }
  // Source archives ship LF, a Windows Git checkout normally uses CRLF.
  for (const [label, eol] of [['LF', '\n'], ['CRLF', '\r\n']]) {
    await writeFile(join(cwd, 'Start.cmd'), script.replace(/\r?\n/g, eol))
    const output = run(label, dirname(process.execPath) + ';' + system, 0)
    assert.match(output, /本地预览 \["--open"\]/, label)
  }
  assert.match(run('missing node', system, 1), /Node\.js 24\.5/)
})
