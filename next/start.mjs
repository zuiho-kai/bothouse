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

export async function start({ config = {}, data, port = 4876, preview = false, ...options }) {
  if (data) await mkdir(data, { recursive: true })
  const db = new DatabaseSync(data ? resolve(data, 'house.sqlite') : ':memory:', { timeout: 2000 })
  db.exec('PRAGMA journal_mode=WAL')
  const app = await compose(db, config, { ...options, createEngines, data })
  if (config.publicOrigin && !app.auth.requiresLogin) throw new Error('反向代理入口需要为每位用户配置 webToken')
  const server = createHttp(app, config)
  if (preview) server.prependListener('request', (_, res) => res.setHeader('X-BotHouse-Preview', '1'))
  server.listen(port, '127.0.0.1')
  try {
    await once(server, 'listening')
  } catch (error) {
    db.close()
    throw error
  }
  app.start()
  return {
    url: 'http://127.0.0.1:' + server.address().port,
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
