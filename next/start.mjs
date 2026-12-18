import { DatabaseSync } from 'node:sqlite'
import { readFile, mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { homedir } from 'node:os'
import { parseArgs } from 'node:util'
import { once } from 'node:events'
import { execFile } from 'node:child_process'
import { compose } from './app.mjs'
import { createHttp } from './http.mjs'
import { personalCodex } from './adapters/codex.mjs'
import { localWorkspace } from './adapters/workspace.mjs'
import { createEngines } from './adapters/engines.mjs'

// https://fetch.spec.whatwg.org/#port-blocking — a successful OS bind can
// still be rejected by the browser and Node's fetch before any HTTP request.
const blockedPorts = new Set([
  1, 7, 9, 11, 13, 15, 17, 19, 20, 21, 22, 23, 25, 37, 42, 43, 53, 69, 77, 79, 87, 95,
  101, 102, 103, 104, 109, 110, 111, 113, 115, 117, 119, 123, 135, 137, 139, 143, 161, 179,
  389, 427, 465, 512, 513, 514, 515, 526, 530, 531, 532, 540, 548, 554, 556, 563, 587, 601,
  636, 989, 990, 993, 995, 1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060, 5061, 6000, 6566,
  6665, 6666, 6667, 6668, 6669, 6679, 6697, 10080,
])

export async function listenLocalWeb(server, port) {
  if (blockedPorts.has(Number(port))) throw new Error(`端口 ${port} 受浏览器限制，请换一个端口或使用 --port 0。`)
  // Sequential allocators may hand out the whole 6665–6669 range.
  for (let attempt = 0; attempt < 8; attempt++) {
    server.listen(port, '127.0.0.1')
    await once(server, 'listening')
    const assigned = server.address().port
    if (!blockedPorts.has(assigned)) return 'http://127.0.0.1:' + assigned
    const closed = once(server, 'close')
    server.close()
    await closed
  }
  throw new Error('系统分配的临时端口均受浏览器限制，请用 --port 指定其他端口。')
}

export async function start({ config = {}, data, port = 4876, preview = false, ...options }) {
  if (data) await mkdir(data, { recursive: true })
  const db = new DatabaseSync(data ? resolve(data, 'house.sqlite') : ':memory:', { timeout: 2000 })
  db.exec('PRAGMA journal_mode=WAL')
  const app = await compose(db, config, { ...options, createEngines, data })
  if (config.publicOrigin && !app.auth.requiresLogin) throw new Error('反向代理入口需要为每位用户配置 webToken')
  const server = createHttp(app, config)
  if (preview) server.prependListener('request', (_, res) => res.setHeader('X-BotHouse-Preview', '1'))
  let url
  try {
    url = await listenLocalWeb(server, port)
  } catch (error) {
    db.close()
    throw error
  }
  app.start()
  return {
    url,
    async close() {
      const close = once(server, 'close')
      server.close()
      await app.stop()
      await close
      db.close()
    },
  }
}

function openBrowser(url) {
  const win = process.platform === 'win32'
  const command = win ? 'rundll32.exe' : process.platform === 'darwin' ? 'open' : 'xdg-open'
  execFile(command, win ? ['url.dll,FileProtocolHandler', url] : [url], { windowsHide: true }, error => {
    if (error) {
      console.error('请在浏览器中打开 ' + url)
      process.exitCode = 1
    }
  })
}

export async function launch(args, open = openBrowser) {
  const { values } = parseArgs({ args, options: {
    port: { type: 'string', default: '4876' },
    data: { type: 'string', default: resolve(homedir(), '.bothouse-next') },
    config: { type: 'string' },
    workspace: { type: 'string' },
    codex: { type: 'boolean' },
    open: { type: 'boolean' },
  } })
  if (values.codex && values.config !== undefined) throw new Error('--codex 与 --config 不能同时使用')
  if (values.workspace !== undefined && values.config !== undefined)
    throw new Error('--workspace 与 --config 不能同时使用，请在配置文件中设置用户的 workspace')
  const data = resolve(values.data)
  const port = Number(values.port)
  const preview = !values.codex && values.config === undefined && values.workspace === undefined
  let config
  if (values.config !== undefined) {
    config = JSON.parse((await readFile(values.config, 'utf8')).replace(/^\uFEFF/, ''))
  } else {
    const local = localWorkspace(values.workspace)
    config = await personalCodex(data, !!values.codex)
    Object.assign(config.users.me, local)
  }
  let house
  try {
    house = await start({ config, data, port, preview })
  } catch (error) {
    if (error.code !== 'EADDRINUSE') throw error
    const url = 'http://127.0.0.1:' + port
    if (values.open && preview) {
      const res = await fetch(url, { redirect: 'manual', signal: AbortSignal.timeout(1500) }).catch(() => null)
      await res?.body?.cancel()
      if (res?.ok && res.headers.get('X-BotHouse-Preview') === '1') {
        console.log('本地预览已启动  ' + url)
        open(url)
        return
      }
    }
    throw new Error(`端口 ${port} 已被占用，请关闭原服务或使用 --port 指定其他端口`)
  }
  console.log('BotHouse 2.0  ·  ' + house.url + '\n桌宠  ' + house.url + '/pet  ·  数据  ' + data)
  if (values.codex) console.log('已启用本机 Codex，发送消息会使用当前 CLI 账号的额度。')
  if (preview && values.open) console.log('本地预览期间请保持此窗口开启，按 Ctrl+C 停止。')
  if (values.open) open(house.url)
  return house
}

if (import.meta.main) {
  try {
    const house = await launch(process.argv.slice(2))
    if (house) {
      for (const name of ['SIGINT', 'SIGTERM']) process.once(name, () => house.close())
    }
  } catch (error) {
    console.error('启动失败。' + (error instanceof SyntaxError ? '请检查配置文件的 JSON 格式' : error.message))
    process.exitCode = 1
  }
}
