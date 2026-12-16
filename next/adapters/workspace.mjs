import { spawnSync } from 'node:child_process'
import { statSync } from 'node:fs'
import { resolve } from 'node:path'

const root = resolve(import.meta.dirname, '..')

export function localWorkspace(directory) {
  const workspace = directory === undefined ? root : resolve(directory)
  if (directory === '' || !statSync(workspace, { throwIfNoEntry: false })?.isDirectory())
    throw new Error('--workspace 请指定本机已有的目录')

  // Always test the installed house. Never run test files from a selected workspace.
  const actions = {
    运行自检: {
      command: process.execPath,
      args: ['--test', '--test-reporter=' + import.meta.url, root.replaceAll('\\', '/') + '/test/*.test.mjs'],
    },
  }
  if (directory !== undefined) {
    actions['Git 工作区状态'] = { command: process.execPath, args: [import.meta.filename, 'status'] }
    actions['Git 最近提交'] = { command: process.execPath, args: [import.meta.filename, 'log'] }
  }
  return { workspace, actions }
}

// Node test reporter. Only the final aggregate may reach a persisted receipt.
export default async function* summary(events) {
  for await (const { type, data } of events) {
    if (type !== 'test:summary' || data.file) continue
    const { tests, passed, failed, skipped, cancelled, todo } = data.counts
    yield `小屋自检共 ${tests} 项，通过 ${passed} 项，失败 ${failed} 项，跳过 ${skipped} 项，取消 ${cancelled} 项，待办 ${todo} 项。`
  }
}

if (import.meta.main) {
  const status = process.argv[2] === 'status'
  const args = status
    ? ['status', '--branch', '--porcelain=v2', '-z', '--no-renames', '--ignore-submodules=all']
    : ['log', '-5', '--format=%h %cs %s', '--no-show-signature', '--no-notes', '--no-color']
  // Scope the query to this directory. Do not refresh the index or fetch missing objects.
  const result = spawnSync('git', [
    '-C', process.cwd(), '--no-optional-locks', '-c', 'core.fsmonitor=false', ...args, '--', '.',
  ], {
    cwd: root, windowsHide: true, encoding: 'utf8',
    env: {
      PATH: process.env.PATH, SystemRoot: process.env.SystemRoot,
      GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: '/dev/null', GIT_ALLOW_PROTOCOL: '',
      GIT_NO_LAZY_FETCH: '1', GIT_TERMINAL_PROMPT: '0',
    },
  })
  if (result.error?.code === 'ENOENT') {
    console.log('请先在本机安装 Git。')
  } else if (result.status !== 0) {
    console.log('无法读取 Git 信息，请确认选定目录属于本机 Git 仓库并已有提交。')
  } else if (status) {
    const lines = result.stdout.split('\0')
    const branch = lines.find(line => line.startsWith('# branch.head ')).slice(14)
    const staged = lines.filter(line => /^1 [^.]/.test(line)).length
    const unstaged = lines.filter(line => /^1 .[^.]/.test(line)).length
    const untracked = lines.filter(line => line.startsWith('? ')).length
    const conflicts = lines.filter(line => line.startsWith('u ')).length
    console.log(`分支 ${branch}\n已暂存 ${staged} 项，未暂存 ${unstaged} 项，未跟踪 ${untracked} 项，冲突 ${conflicts} 项。`)
  } else {
    console.log(result.stdout.trim().split('\n').map(line => line.slice(0, 140)).join('\n') || '该目录尚无提交。')
  }
}
