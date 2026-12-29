import { accessSync, constants, statSync } from 'node:fs'
import { mkdir, realpath, stat, writeFile } from 'node:fs/promises'
import { randomBytes } from 'node:crypto'
import { homedir } from 'node:os'
import { delimiter, join, resolve } from 'node:path'
import { createInterface } from 'node:readline'
import { parseArgs } from 'node:util'
import { runWorker } from '../work/worker.mjs'
import { pairedArgs } from '../work/worker-workspace.mjs'

// Discovery does not run a program, test an account or read an agent profile.
function installed() {
  const found = new Map()
  for (const name of ['codex', 'claude']) {
    for (const dir of (process.env.PATH || '').split(delimiter).filter(Boolean)) {
      const command = resolve(dir, process.platform === 'win32' ? name + '.exe' : name)
      try {
        accessSync(command, constants.X_OK)
        if (!statSync(command).isFile()) continue
      } catch { continue }
      found.set(name, { type:'cli', command, args:pairedArgs(name) })
      break
    }
  }
  return found
}

function address(value) {
  const url = URL.parse(value)
  const local = url && ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
  if (!url || url.username || url.password || url.pathname !== '/' || url.search || url.hash ||
      (url.protocol !== 'https:' && !(local && url.protocol === 'http:')))
    throw new Error('请填写小屋的 HTTPS 地址。本机测试可使用 http://127.0.0.1:端口')
  return url.origin
}

async function pair({ url, workspace, models, list, 'allow-edits':editable = false }) {
  const options = installed()
  console.log('检测到的本机 CLI：' + ([...options.keys()].join('、') || '无') + '（未检查登录）')
  if (list) return
  const lines = createInterface({ input:process.stdin, output:process.stdout })
  const input = lines[Symbol.asyncIterator]()
  async function ask(prompt) {
    process.stdout.write(prompt)
    const { value } = await input.next()
    if (value === undefined) throw new Error('配对已中止')
    return value.trim()
  }
  let code, selected
  try {
    url = address(url ?? await ask('小屋地址：'))
    workspace ??= await ask('授权盘点哪个文件夹？请填写本机目录：')
    if (!workspace || !(await stat(workspace).catch(() => null))?.isDirectory())
      throw new Error('请指定本机已有的目录。')
    workspace = await realpath(workspace)
    console.log('允许盘点顶层文件名：' + workspace + '。仅向自己的小屋回传结果。')
    if (options.size && models == null)
      models = await ask('自选 CLI（用英文逗号分隔，回车跳过）。调用会使用本机模型账号：')
    selected = [...new Set((models || '').split(',').map(s => s.trim()).filter(Boolean))]
    if (selected.some(name => !options.has(name))) throw new Error('请只选择上方检测到的 CLI。')
    if (editable && !selected.length) throw new Error('启用编辑须选择本机 Claude 或 Codex。')
    if (editable) console.log('已启用受限编辑。只有明确要求写入的任务才会开启该目录的编辑权限。')
    code = await ask('输入这台电脑的一次性配对码：')
  } finally { lines.close() }

  const directory = join(homedir(), '.bothouse-next', 'workers')
  await mkdir(directory, { recursive:true, mode:0o700 })
  const file = join(directory, 'desk-' + randomBytes(6).toString('hex') + '.json')
  const response = await fetch(url + '/hive/pair', {
    method:'POST', headers:{ 'Content-Type':'application/json' }, redirect:'error',
    body:JSON.stringify({ code, models:selected, ...(editable && { editable }) }), signal:AbortSignal.timeout(10_000),
  }).catch(() => { throw new Error('无法连接小屋，请确认服务地址和网络。') })
  if (!response.ok) {
    await response.body?.cancel()
    throw new Error('配对未成功（HTTP ' + response.status + '）。请核对服务地址和配对码，过期请重新生成。')
  }
  const { token } = await response.json()
  if (typeof token !== 'string' || token.length < 16) throw new Error('未收到有效的设备凭证。')
  const config = { paired:true, editable, token, url, workspace, models:Object.fromEntries(selected.map(n => [n, options.get(n)])) }
  try {
    await writeFile(file, JSON.stringify(config), { mode:0o600, flag:'wx' })
  } catch {
    throw new Error('无法保存本机凭证。请回到小屋移除本次配对后重试。')
  }
  console.log('\n配对成功。请保持窗口开启，按 Ctrl+C 停止。请勿分享设备配置文件。')
  console.log('以后在产品根目录重新连接：\nnode next/work/worker.mjs --config "' + file + '"')
  await runWorker(file)
}

if (import.meta.main) {
  try {
    const { values } = parseArgs({ options: {
      url:{ type:'string' }, workspace:{ type:'string' }, models:{ type:'string' }, list:{ type:'boolean' }, 'allow-edits':{ type:'boolean' },
    } })
    await pair(values)
  } catch (error) {
    console.error(error instanceof SyntaxError ? '服务响应格式错误。' : error.message)
    process.exitCode = 1
  }
}
