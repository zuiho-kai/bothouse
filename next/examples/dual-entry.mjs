// Run with node next/examples/dual-entry.mjs. The terminal is a loopback-only
// OneBot peer. Both the private chat and the web client use the normal service.
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { createInterface } from 'node:readline'
import { start } from '../start.mjs'

export async function dualEntry(deliver, users) {
  const gateway = createServer(async (req, res) => {
    if (req.method !== 'POST' || req.url !== '/send_private_msg') return res.writeHead(404).end()
    let body = ''
    for await (const chunk of req.setEncoding('utf8')) body += chunk
    let reply
    try { reply = JSON.parse(body) } catch { return res.writeHead(400).end() }
    deliver(reply)
    res.end('{"status":"ok","retcode":0}')
  })
  gateway.listen(0, '127.0.0.1')
  await once(gateway, 'listening')
  const onebot = {
    url: 'http://127.0.0.1:' + gateway.address().port,
    inboundToken: randomUUID(),
    bindings: { 101: { owner: 'me', role: 'claude' } },
  }
  let id = 0
  const house = await start({ port: 0, config: { users, life: false, im: { onebot } } })
    .catch(error => { gateway.close(); throw error })
  return {
    url: house.url,
    async send(message, message_id = ++id) {
      const response = await fetch(house.url + '/im/onebot', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + onebot.inboundToken },
        body: JSON.stringify({ post_type: 'message', message_type: 'private', user_id: 101, message_id, message }),
      })
      const result = await response.json()
      if (!result.accepted) throw new Error(result.error || '模拟 QQ 的消息没有被接收')
    },
    async close() {
      await house.close()
      await new Promise(resolve => gateway.close(resolve))
    },
  }
}

if (import.meta.main) {
  const room = await dualEntry(({ message }) => console.log('\nClaude · 模拟 QQ\n' + message))
  console.log('在浏览器打开 ' + room.url + '/#chat/claude')
  console.log('这里模拟 QQ 私聊，只用本机工具。输入 /退出 后清空演练数据。')
  console.log('① 在此输入「以后晚上喝绿茶」  ② 在网页问「今晚喝什么？」  ③ 回到这里输入 /盘点')
  const lines = createInterface({ input: process.stdin, output: process.stdout, prompt: '模拟 QQ › ' })
  lines.prompt()
  try {
    for await (const text of lines) {
      if (text.trim() === '/退出') break
      if (text.trim()) await room.send(text).catch(error => console.error(error.message))
      lines.prompt()
    }
  } finally {
    lines.close()
    await room.close()
  }
}