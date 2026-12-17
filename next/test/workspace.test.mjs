import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdir, mkdtemp, readFile, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, relative, resolve } from 'node:path'
import test from 'node:test'
import { localWorkspace } from '../adapters/workspace.mjs'
import { launch } from '../start.mjs'
import { execute } from '../work/worker.mjs'

const temporary = () => mkdtemp(join(tmpdir(), '小屋 工作区 '))

async function job(t, house, body, expected = 'done') {
  const res = await fetch(house.url + '/api/jobs', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role: 'claude', ...body }),
  })
  assert.equal(res.status, 200)
  const { id } = await res.json()
  let current
  await t.waitFor(async () => {
    const state = await (await fetch(house.url + '/api/state')).json()
    current = state.jobs.find(item => item.id === id)
    assert.ok(['done', 'failed'].includes(current.status))
  }, { timeout: 10000 })
  assert.equal(current.status, expected, current.error)
  return current.status === 'failed' ? current.error : current.result
}

test('a Git action outside a repository produces a failed job and a failure receipt', async t => {
  const root = await temporary()
  const house = await launch(['--data', join(root, 'data'), '--workspace', root, '--port', '0'])
  t.after(() => house.close())
  for (const action of ['Git 工作区状态', 'Git 最近提交']) {
    const reason = await job(t, house, { kind: 'action', action }, 'failed')
    assert.match(reason, /Git 仓库|安装 Git/)
    const { messages } = await (await fetch(house.url + '/api/state')).json()
    const receipt = messages.find(m => m.text.includes(action))
    assert.match(receipt.text, /未完成/)
    assert.doesNotMatch(receipt.text, /已完成|fatal:|工作区 [a-zA-Z0-9]{6}/)
  }
})

test('a failed built-in check reports test counts without logs or exception text', async t => {
  const workspace = await temporary()
  const config = localWorkspace(workspace)
  const file = join(workspace, 'broken.test.mjs')
  await writeFile(file, 'console.error("private output"); throw Error("private failure")')
  config.actions.运行自检.args[2] = file
  // Only run this failing fixture, not the suite containing this test.
  const context = process.env.NODE_TEST_CONTEXT
  delete process.env.NODE_TEST_CONTEXT
  t.after(() => { if (context) process.env.NODE_TEST_CONTEXT = context })
  const request = { kind: 'action', input: { action: '运行自检' } }
  await assert.rejects(execute(request, config), {
    message: '小屋自检共 1 项，通过 0 项，失败 1 项，跳过 0 项，取消 0 项，待办 0 项。',
  })
})

test('a custom command with the same name cannot expose failure output', async () => {
  const workspace = await temporary()
  const command = process.execPath
  const args = ['-e', 'console.log("private result"); console.error("private error"); process.exitCode = 3']
  const actions = { 运行自检: { command, args } }
  await assert.rejects(execute({ kind: 'action', input: { action: '运行自检' } }, { workspace, actions }), {
    message: '动作执行失败（3）',
  })
})

test('the default inventory uses the house root and a workspace must already exist', async t => {
  const data = await temporary()
  const args = ['--port', '0', '--data', data]
  await assert.rejects(launch([...args, '--workspace', data, '--config', 'absent.json']), /--workspace 与 --config/)
  await assert.rejects(launch([...args, '--workspace', join(data, 'missing')]), /已有的目录/)
  await assert.rejects(launch([...args, '--workspace', import.meta.filename]), /已有的目录/)
  const house = await launch(args)
  t.after(() => house.close())
  const state = await (await fetch(house.url + '/api/state')).json()
  assert.deepEqual(state.devices[0].actions, ['运行自检'])
  assert.deepEqual(state.jobs, [])
  assert.match(await job(t, house, { kind: 'inventory' }), /start\.mjs/)
})

test('self-check runs only the built-in tests and reports counts without paths or logs', async () => {
  const workspace = await temporary()
  const { command, args } = localWorkspace(workspace).actions.运行自检
  assert.equal(command, process.execPath)
  assert.equal(args[0], '--test')
  assert.equal(args[2], resolve(import.meta.dirname, '*.test.mjs').replaceAll('\\', '/'))
  await mkdir(join(workspace, 'test'))
  await writeFile(join(workspace, 'test', 'memory.test.mjs'), 'throw Error("untrusted workspace")')
  // Run a subset to exercise the real reporter without recursively running this test.
  const result = execFileSync(command, [...args.slice(0, 2), args[2].replace('*.test', 'memory.test')], {
    cwd: workspace, encoding: 'utf8', windowsHide: true, timeout: 15000,
    env: { PATH: process.env.PATH, SystemRoot: process.env.SystemRoot, HOME: workspace, USERPROFILE: workspace },
  })
  assert.match(result, /^小屋自检共 [1-9]\d* 项，通过 [1-9]\d* 项，失败 0 项，跳过 0 项，取消 0 项，待办 0 项。$/)
})

test('explicit workspace actions read only local Git metadata and leave the index and files intact', async t => {
  const root = await temporary()
  const workspace = join(root, '工作资料')
  await mkdir(workspace)
  const options = {
    cwd: workspace, windowsHide: true, encoding: 'utf8',
    env: { PATH: process.env.PATH, SystemRoot: process.env.SystemRoot, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' },
  }
  if (spawnSync('git', ['--version'], options).error?.code === 'ENOENT') return t.skip('Git is not installed')
  const git = (...args) => execFileSync('git', args, options)
  git('init', '-q', '-b', 'example')
  const file = join(workspace, '私有文件.txt')
  await writeFile(file, 'first')
  git('add', '--', '私有文件.txt')
  git('-c', 'user.name=Test', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', '本地初稿')
  await writeFile(file, 'private content')
  await writeFile(join(workspace, '.env'), 'ignored')
  const index = join(workspace, '.git', 'index')
  const before = await readFile(index)
  const house = await launch([
    '--data', join(root, 'data'), '--workspace', relative(process.cwd(), workspace), '--port', '0',
  ])
  t.after(() => house.close())
  const state = await (await fetch(house.url + '/api/state')).json()
  assert.deepEqual(state.devices[0].actions, ['运行自检', 'Git 工作区状态', 'Git 最近提交'])
  assert.doesNotMatch(JSON.stringify(state), /私有文件|private content|本地初稿|工作资料/)
  const status = await job(t, house, { kind: 'action', action: 'Git 工作区状态' })
  assert.match(status, /分支 example\n已暂存 0 项，未暂存 1 项，未跟踪 1 项/)
  assert.doesNotMatch(status, /私有文件|private content|\.env/)
  const history = await job(t, house, { kind: 'action', action: 'Git 最近提交' })
  assert.match(history, /^[a-f0-9]+ \d{4}-\d\d-\d\d 本地初稿$/)
  assert.deepEqual(await readFile(index), before)
  assert.equal(await readFile(file, 'utf8'), 'private content')
  const inventory = await job(t, house, { kind: 'inventory' })
  assert.match(inventory, /私有文件\.txt/)
  assert.doesNotMatch(inventory, /private content|\.env/)
})
