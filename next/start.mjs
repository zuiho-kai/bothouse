import { DatabaseSync } from 'node:sqlite'
import { readFile, mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { homedir } from 'node:os'
import { parseArgs } from 'node:util'
import { once } from 'node:events'
import { compose } from './app.mjs'
import { createHttp } from './http.mjs'

export async function start({ config = {}, data, port = 4876, ...options }) {
  if (data) await mkdir(data, { recursive: true })
  const db = new DatabaseSync(data ? resolve(data, 'house.sqlite') : ':memory:', { timeout: 2000 })
  db.exec('PRAGMA journal_mode=WAL')
  const app = await compose(db, config, options)
  if (config.publicOrigin && !app.auth.requiresLogin) throw new Error('反向代理入口需要为每位用户配置 webToken')
  const server = createHttp(app, config)
  server.listen(port, '127.0.0.1')
  await once(server, 'listening')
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

if (import.meta.main) {
  const { values } = parseArgs({ options: {
    port: { type: 'string', default: '4876' },
    data: { type: 'string', default: resolve(homedir(), '.bothouse-next') },
    config: { type: 'string' },
  } })
  const config = values.config ? JSON.parse((await readFile(values.config, 'utf8')).replace(/^\uFEFF/, '')) : {}
  const house = await start({ config, data: resolve(values.data), port: Number(values.port) })
  console.log('BotHouse 2.0  ·  ' + house.url + '\n桌宠  ' + house.url + '/pet  ·  数据  ' + resolve(values.data))
  for (const name of ['SIGINT', 'SIGTERM']) process.once(name, () => house.close())
}
