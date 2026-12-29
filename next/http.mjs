import { createServer } from 'node:http'
import { readFile } from 'node:fs/promises'
import { UserError } from './input.mjs'

const aliases = new Map([['/', 'index.html'], ['/pet', 'pet.html'], ['/live', 'live.html'], ['/favicon.ico', 'art/mark.svg']])
const mime = { html: 'text/html', mjs: 'text/javascript', css: 'text/css', svg: 'image/svg+xml', webp: 'image/webp' }

async function readBody(req) {
  if (!req.headers['content-type']?.startsWith('application/json')) throw new UserError('请输入 JSON', 415)
  let bytes = 0
  const chunks = []
  for await (const chunk of req) {
    bytes += chunk.length
    if (bytes > 400000) throw new UserError('内容太长', 413)
    chunks.push(chunk)
  }
  return Buffer.concat(chunks)
}

async function readJson(req) {
  const body = await readBody(req)
  let data
  try { data = JSON.parse(body.toString('utf8')) } catch { throw new UserError('JSON 格式错误') }
  if (!data || typeof data !== 'object' || Array.isArray(data)) throw new UserError('请提供 JSON 对象')
  return data
}

export function createHttp(app, { publicOrigin } = {}) {
  return createServer(async (req, res) => {
    const route = req.url.split('?')[0]
    res.setHeader('Content-Type', 'application/json; charset=utf-8')
    res.setHeader('Cache-Control', 'no-store')
    res.setHeader('X-Content-Type-Options', 'nosniff')
    res.setHeader('Content-Security-Policy', "default-src 'self'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
    const json = value => res.end(JSON.stringify(value))
    try {
      const host = req.headers.host
      const origin = req.headers.origin
      const local = /^(127\.0\.0\.1|localhost)(:\d+)?$/i.test(host)
      const proxied = publicOrigin && host === new URL(publicOrigin).host
      if ((!local && !proxied) || (origin && origin !== 'http://' + host && origin !== publicOrigin))
        throw new UserError('请从本机页面或已配置的入口访问', 403)
      if (req.method === 'GET') {
        if (route === '/stage') return json(app.readStage(new URL(req.url, 'http://localhost').searchParams.get('stage')))
        if (route === '/api/state') {
          const owner = app.auth.identify(req)
          const params = new URL(req.url, 'http://localhost').searchParams
          const view = params.get('view')
          if (view && !/^(?:desk|pet|forum|hive|progress|links|group\/[\w.-]{1,256})$/.test(view))
            throw new UserError('未知的视图')
          const role = params.get('role') ?? (view ? app.defaultRole(owner) : null)
          const tag = app.tag(owner, role, view)
          res.setHeader('ETag', tag)
          if (req.headers['if-none-match'] === tag) {
            res.statusCode = 304
            return res.end()
          }
          return json(app.state(owner, role, view))
        }
        if (route.startsWith('/api/avatar/')) {
          const image = app.avatar(app.auth.identify(req), route.slice('/api/avatar/'.length))
          res.setHeader('Content-Type', image.type)
          res.setHeader('Cache-Control', 'private, max-age=86400')
          res.setHeader('Vary', 'Cookie, Authorization')
          return res.end(image.bytes)
        }
        const path = aliases.get(route) || route.slice(1)
        if (!/^(art\/)?[a-z0-9-]+\.(html|css|mjs|svg|webp)$/.test(path)) throw new UserError('没有这个页面', 404)
        const data = await readFile(new URL('./web/' + path, import.meta.url))
        if (path.startsWith('art/')) res.setHeader('Cache-Control', 'public, max-age=3600')
        res.setHeader('Content-Type', mime[path.split('.').at(-1)] + '; charset=utf-8')
        return res.end(data)
      }
      if (req.method !== 'POST') throw new UserError('仅支持 GET 和 POST', 405)
      if (route === '/hive/pair') return json(app.pair(await readJson(req)))
      if (route === '/hive/mcp') return json(await app.mcp(req,await readJson(req)))
      if (route.startsWith('/worker/')) return json(app.accept(app.auth.worker(req), route.slice(8), await readJson(req)))
      if (route === '/im/onebot') {
        app.auth.checkOnebot(req)
        return json({ accepted: await app.onebot(await readJson(req)) })
      }
      if (route === '/im/feishu' && app.feishu) return json(app.feishu(await readBody(req),req.headers))
      if (route === '/api/login') {
        const session = app.auth.login((await readJson(req)).token)
        res.setHeader('Set-Cookie', 'bh_session=' + session + '; Path=/api; HttpOnly; SameSite=Strict')
        return json({ ok: true })
      }
      if (route === '/api/logout') {
        app.auth.logout(req)
        res.setHeader('Set-Cookie', 'bh_session=; Path=/api; HttpOnly; SameSite=Strict; Max-Age=0')
        return json({ ok: true })
      }
      if (!route.startsWith('/api/')) throw new UserError('没有这个入口', 404)
      const owner = app.auth.identify(req)
      const body = await readJson(req)
      const controller = new AbortController()
      res.once('close', () => { if (!res.writableFinished) controller.abort() })
      json(await app.handle(owner, route.slice(5), body, controller.signal))
    } catch (error) {
      if (res.destroyed) return
      if (error.code === 'ENOENT') error = new UserError('页面不存在', 404)
      res.statusCode = error instanceof UserError ? error.status : 500
      if (res.statusCode === 500) console.error('处理请求失败', error.name, error.code || '')
      json({ error: res.statusCode === 500 ? '服务没有完成这次操作' : error.message })
    }
  })
}
