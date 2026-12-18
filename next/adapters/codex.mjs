import { accessSync, constants, statSync } from 'node:fs'
import { mkdir } from 'node:fs/promises'
import { delimiter, join, resolve } from 'node:path'

// Use a native executable on Windows, never a .cmd or PowerShell wrapper.
export async function personalCodex(data, enabled = true) {
  const name = process.platform === 'win32' ? 'codex.exe' : 'codex'
  const command = process.env.PATH?.split(delimiter).filter(Boolean)
    .map(dir => resolve(dir, name))
    .find(file => {
      try {
        accessSync(file, constants.X_OK)
        return statSync(file).isFile()
      } catch {
        return false
      }
    })
  if (!command) {
    if (enabled) throw new Error(`未在 PATH 中找到 ${name}，请先安装 Codex CLI，或去掉 --codex 使用本地预览`)
    return { users: { me: {} } }
  }

  // Keep CLI project discovery out of the checkout and away from house.sqlite.
  const cwd = join(data, 'codex-work')
  await mkdir(cwd, { recursive: true })
  const args = [
    'exec', '--disable', 'plugins', '--disable', 'multi_agent', '--disable', 'shell_tool',
    '--disable', 'goals', '--sandbox', 'read-only', '--ephemeral', '--skip-git-repo-check', '-',
  ]
  const codex = { type: 'cli', command, args, cwd, activityFormat:'codex' }
  return { users: { me: { defaultModel: enabled ? 'codex' : '', models: { codex } } } }
}
