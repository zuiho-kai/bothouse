// A terminal and a browser can both play the same local OneBot peer. The
// exercise records only what this peer sends and receives, not the web history.
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { parseArgs } from 'node:util'
import { start } from '../start.mjs'

async function readJson(req) {
  let text = ''
  for await (const chunk of req.setEncoding('utf8')) {
    text += chunk
    if (text.length > 32_000) throw new Error('消息过长')
  }
  return JSON.parse(text)
}

export function dualEntry(deliver, users, onLastWindowClosed) {
  return startDualEntry({ deliver, users, onLastWindowClosed })
}

export async function startDualEntry({ users, port = 0, tour = false, deliver, onLastWindowClosed }) {
  const base = '/' + randomUUID() + '/'
  const html = await readFile(new URL('./dual/index.html', import.meta.url), 'utf8')
  const css = await readFile(new URL('./dual/chat.css', import.meta.url))
  const script = await readFile(new URL('./dual/chat.mjs', import.meta.url))
  const stream = new Set(), history = []
  let exitTimer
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
        clearTimeout(exitTimer)
        stream.add(res)
        res.on('close', () => {
          stream.delete(res)
          // Give a reloaded page time to reconnect before closing the demo.
          if (onLastWindowClosed && !stream.size) exitTimer = setTimeout(onLastWindowClosed, 5000).unref()
        })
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
      deliver?.(body)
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
  const demoChatUrl = onebot.url + base
  function loopbackOnly(url, options) {
    if (url !== onebot.url + '/send_private_msg') throw new Error('演练只允许本机私聊')
    return fetch(url, options)
  }
  const house = await start({
    port, demoChatUrl, tour, localAI: tour,
    config: { users, life: tour, im: { onebot } },
    // Keep the tour's normal model and search transports. Its only IM is this local gateway.
    fetchImpl: tour ? undefined : loopbackOnly,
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
    url: house.url, demoUrl: demoChatUrl, send,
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

function openWindow(url) {
  let child
  if (process.platform === 'win32') {
    const dirs = [process.env.ProgramFiles, process.env['ProgramFiles(x86)'], process.env.LOCALAPPDATA].filter(Boolean)
    const browser = dirs.flatMap(dir => [join(dir, 'Google/Chrome/Application/chrome.exe'),
      join(dir, 'Microsoft/Edge/Application/msedge.exe')]).find(path => existsSync(path))
    child = browser
      ? spawn(browser, ['--app=' + url, '--window-size=420,720'], { stdio:'ignore' })
      : spawn(join(process.env.SystemRoot, 'System32/rundll32.exe'), ['url.dll,FileProtocolHandler', url], { stdio:'ignore' })
  } else {
    child = spawn(process.platform === 'darwin' ? 'open' : 'xdg-open', [url], { stdio:'ignore' })
  }
  child.once('error', () => console.error('未能打开模拟 QQ，请在浏览器打开 ' + url))
  child.unref()
}

export async function runDemo({ open, input = process.stdin, output = process.stdout } = {}) {
  const print = text => output.write(text + '\n')
  const room = await dualEntry(({ message }) => print('\nClaude · 模拟 QQ\n' + message),
    undefined, open && (() => lines.close()))
  const lines = createInterface({ input, output, prompt: '模拟 QQ › ' })
  print('双入口演练  ' + room.demoUrl)
  print('客户端      ' + room.url + '/#chat/claude')
  print('这里模拟 QQ 私聊，只用本机工具。输入 /退出 后服务不保留演练数据。')
  print('① 在此输入「以后晚上喝绿茶」  ② 在网页问「今晚喝什么？」  ③ 回到这里输入 /盘点')
  try {
    if (open) {
      print('点击模拟 QQ 右上角「在客户端接着聊」。关闭所有模拟 QQ 窗口 5 秒后自动退出。')
      open(room.demoUrl + '#popup')
    }
    if (lines.terminal) lines.prompt()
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

if (import.meta.main) {
  const { values } = parseArgs({ options: { open: { type: 'boolean' } } })
  await runDemo({ open: values.open ? openWindow : undefined })
}
