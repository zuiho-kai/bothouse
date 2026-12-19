import { realpath, stat } from 'node:fs/promises'
import { isAbsolute, relative, resolve, sep } from 'node:path'

// A request can narrow the local grant, never select a new root.
export async function workingDirectory(root, requested) {
  if (typeof requested !== 'string' || !requested.trim() || !root)
    throw new Error('请填写已授权目录内的工作目录。')
  const denial = '工作目录须为本机授权目录或其真实子目录。'
  const base = await realpath(root).catch(() => null)
  if (!base) throw new Error(denial)
  const inside = path => {
    const rel = relative(base, path)
    return !isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + sep)
  }
  const path = resolve(base, requested)
  if (!inside(path)) throw new Error(denial)
  const target = await realpath(path).catch(() => null)
  if (!target || !inside(target) || !(await stat(target).catch(() => null))?.isDirectory())
    throw new Error(denial)
  return target
}

// The worker selects its command and arguments. The hub cannot supply either.
export function pairedArgs(name, edit = false) {
  if (name === 'codex') return [
    'exec', '--disable', 'plugins', '--disable', 'multi_agent', '--disable', 'shell_tool',
    '--disable', 'goals', '--sandbox', edit ? 'workspace-write' : 'read-only',
    '--ephemeral', '--skip-git-repo-check', '-',
  ]
  if (name === 'claude') return [
    '-p', '--disable-slash-commands', '--strict-mcp-config', '--no-session-persistence',
    '--tools', edit ? 'Read,Edit,Write' : '',
    ...(edit ? ['--permission-mode','acceptEdits'] : []),
  ]
  throw new Error('仅配对时选择的 Claude 或 Codex 支持编辑。')
}
