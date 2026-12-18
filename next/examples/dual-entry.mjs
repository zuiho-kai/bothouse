// A terminal and a browser can both play the same local OneBot peer. The
// exercise records only what this peer sends and receives, not the web history.
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { createInterface } from 'node:readline'
import { start } from '../start.mjs'

async function readJson(req) {
  let text = ''
  for await (const chunk of req.setEncoding('utf8')) {
    text += chunk
    if (text.length > 32_000) throw new Error('消息过长')
  }
  return JSON.parse(text)
}

export async function dualEntry(deliver, users) {
  const base = '/' + randomUUID() + '/'
  const html = await readFile(new URL('./dual/index.html', import.meta.url), 'utf8')
  const css = await readFile(new URL('./dual/chat.css', import.meta.url))
  const script = await readFile(new URL('./dual/chat.mjs', import.meta.url))
  const stream = new Set(), history = []
  function publish(from, text) {
    const event = 'id: ' + (history.length + 1) + '\ndata: ' + JSON.stringify({ from, text, at: Date.now() }) + '\n\n'
    history.push(event)
    for (const client of stream) client.write(event)
  }

  const gateway = createServer(async (req, res) => {
    res.setHeader('Cache-Control', 'no-store')
    res.setHeader('Referrer-Policy', 'no-referrer')
    res.setHeader('Content-Security-Policy', "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
    const { host, origin, authorization } = req.headers
    if ('http://' + host !== onebot.url || (origin && origin !== onebot.url)) return res.writeHead(403).end()
    const page = req.url.slice(base.length)
    if (req.method === 'GET' && req.url.startsWith(base)) {
      if (!page) return res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
        .end(html.replace('{{client}}', house.url + '/#chat/claude'))
      if (page === 'chat.css') return res.writeHead(200, { 'Content-Type': 'text/css' }).end(css)
      if (page === 'chat.mjs') return res.writeHead(200, { 'Content-Type': 'text/javascript' }).end(script)
      if (page === 'events') {
        res.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8' })
        res.write(': connected\n\n')
        for (const event of history.slice(Number(req.headers['last-event-id'] || 0))) res.write(event)
        stream.add(res)
        res.on('close', () => stream.delete(res))
        return
      }
    }
    const callback = req.url === '/send_private_msg'
    if (req.method !== 'POST' || (!callback && req.url !== base + 'send')) return res.writeHead(404).end()
    if (callback ? authorization !== 'Bearer ' + onebot.token : origin !== onebot.url) return res.writeHead(403).end()
    if (req.headers['content-type']?.split(';')[0] !== 'application/json') return res.writeHead(415).end()
    let body
    try { body = await readJson(req) } catch { return res.writeHead(400).end() }
    const text = body?.message
    if (typeof text !== 'string' || !text.trim() || text.length > 4000) return res.writeHead(400).end()
    if (callback) {
      publish('claude', text)
      deliver(body)
      return res.writeHead(200, { 'Content-Type': 'application/json' }).end('{"status":"ok","retcode":0}')
    }
    try {
      await send(text)
      res.writeHead(204).end()
    } catch {
      res.writeHead(502).end()
    }
  })
  gateway.listen(0, '127.0.0.1')
  await once(gateway, 'listening')
  const onebot = {
    url: 'http://127.0.0.1:' + gateway.address().port,
    inboundToken: randomUUID(), token: randomUUID(),
    bindings: { 101: { owner: 'me', role: 'claude' } },
  }
  const house = await start({
    port: 0, config: { users, life: false, im: { onebot } },
    fetchImpl(url, options) {
      if (url !== onebot.url + '/send_private_msg') throw new Error('演练只允许本机私聊')
      return fetch(url, options)
    },
  }).catch(error => { gateway.close(); throw error })

  let id = 0
  async function send(message, message_id = ++id) {
    publish('me', message)
    const response = await fetch(house.url + '/im/onebot', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + onebot.inboundToken },
      body: JSON.stringify({ post_type: 'message', message_type: 'private', user_id: 101, message_id, message }),
    })
    const result = await response.json()
    if (!result.accepted) throw new Error(result.error || '模拟 QQ 的消息没有被接收')
  }
  return {
    url: house.url, demoUrl: onebot.url + base, send,
    async close() {
      await house.close()
      // Chrome can leave a speculative connection idle while the popup is open.
      const stopped = once(gateway, 'close')
      gateway.close()
      gateway.closeAllConnections()
      await stopped
    },
  }
}

if (import.meta.main) {
  const room = await dualEntry(({ message }) => console.log('\nClaude · 模拟 QQ\n' + message))
  console.log('双入口演练  ' + room.demoUrl)
  console.log('客户端      ' + room.url + '/#chat/claude')
  console.log('这里模拟 QQ 私聊，只用本机工具。输入 /退出 后服务不保留演练数据。')
  console.log('① 在此输入「以后晚上喝绿茶」  ② 在网页问「今晚喝什么？」  ③ 回到这里输入 /盘点')
  const lines = createInterface({ input: process.stdin, output: process.stdout, prompt: '模拟 QQ › ' })
  if (lines.terminal) lines.prompt()
  try {
    for await (const text of lines) {
      if (text.trim() === '/退出') break
      if (text.trim()) await room.send(text).catch(error => console.error(error.message))
      if (lines.terminal && !lines.closed) lines.prompt()
    }
  } finally {
    lines.close()
    await room.close()
  }
}
