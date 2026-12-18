import { createDecipheriv, createHash, randomUUID, timingSafeEqual } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'
import { UserError } from '../input.mjs'
import { privateTurns } from './private-turns.mjs'

const tokenURL = 'https://accounts.feishu.cn/oauth/v3/token'
const messagesURL = 'https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=open_id'
const filled = s => typeof s === 'string' && !!s.trim()
const hash = value => createHash('sha256').update(value).digest()
const matches = (a, b) => filled(a) && timingSafeEqual(hash(a), hash(b))

function unauthorized() {
  throw new UserError('飞书请求验证失败', 401)
}

// Feishu signs the exact bytes on the wire. The initial URL check can arrive unsigned.
function unpack(raw, headers, key) {
  let envelope
  try {
    envelope = JSON.parse(raw.toString('utf8'))
  } catch {
    throw new UserError('飞书请求格式错误')
  }
  if (!key) {
    if (envelope?.encrypt != null) unauthorized()
    return envelope
  }
  if (!filled(envelope?.encrypt)) unauthorized()
  const timestamp = headers['x-lark-request-timestamp']
  const nonce = headers['x-lark-request-nonce']
  const signature = headers['x-lark-signature']
  if (signature != null) {
    if (!filled(nonce) || !filled(timestamp) || !/^(?:\d{10}|\d{13})$/.test(timestamp)) unauthorized()
    const sentAt = Number(timestamp) * (timestamp.length === 10 ? 1000 : 1)
    if (Math.abs(Date.now() - sentAt) > 300_000) unauthorized()
    const expected = createHash('sha256').update(timestamp + nonce + key).update(raw).digest('hex')
    if (!matches(signature, expected)) unauthorized()
  }
  let data
  try {
    const bytes = Buffer.from(envelope.encrypt, 'base64')
    const cipher = createDecipheriv('aes-256-cbc', hash(key), bytes.subarray(0, 16))
    data = JSON.parse(Buffer.concat([cipher.update(bytes.subarray(16)), cipher.final()]).toString('utf8'))
  } catch {
    unauthorized()
  }
  if (!signature && data?.type !== 'url_verification') unauthorized()
  return data
}

// Independent queues allow slow chat turns and worker receipts to share one outbound lane.
function enqueue(queue, id, run) {
  const task = (queue.get(id) ?? Promise.resolve()).catch(() => {}).then(run).finally(() => {
    if (queue.get(id) === task) queue.delete(id)
  })
  queue.set(id, task)
  return task
}

export function createFeishu(config, { receive, fetchImpl = fetch, log = console.warn }) {
  const { appId, appSecret, verificationToken, encryptKey } = config
  if (!filled(appId) || !filled(appSecret) || !filled(verificationToken) ||
      (encryptKey !== undefined && !filled(encryptKey))) {
    throw new Error('请检查 im.feishu 的 appId、appSecret、verificationToken 和可选的 encryptKey')
  }
  const bindings = new Map(Object.entries(config.bindings ?? {}))
  if (!bindings.size) throw new Error('im.feishu.bindings 缺少私聊绑定')
  for (const [openId, binding] of bindings) {
    if (!/^ou_[\w-]+$/.test(openId) || !filled(binding?.owner) || !filled(binding.role))
      throw new Error('im.feishu.bindings 需要应用内的 Open ID、owner 和 role')
  }

  const controller = new AbortController()
  const { signal } = controller
  const incoming = privateTurns(receive), outgoing = new Map(), nextSend = new Map(), seen = new Set()
  let token, expires = 0, refreshing

  async function post(url, headers, body) {
    let response, data
    try {
      response = await fetchImpl(url, {
        method: 'POST', headers, body, redirect: 'error',
        signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
      })
      data = await response.json()
    } catch {
      throw new Error('飞书请求失败')
    }
    if (!response.ok || data?.code !== 0) throw new Error('飞书接口未确认请求')
    return data
  }

  async function refresh() {
    const result = await post(tokenURL, { 'Content-Type': 'application/x-www-form-urlencoded' },
      new URLSearchParams({ grant_type: 'client_credentials', client_id: appId, client_secret: appSecret }))
    if (!filled(result.access_token) || !Number.isSafeInteger(result.expires_in) || result.expires_in <= 0)
      throw new Error('飞书凭证响应不完整')
    token = result.access_token
    expires = Date.now() + (result.expires_in - 60) * 1000
    return token
  }

  async function send(source, text) {
    const { chatId, owner, role } = source
    const binding = bindings.get(chatId)
    if (source.platform !== 'feishu' || source.appId !== appId || !binding ||
        binding.owner !== owner || binding.role !== role) throw new Error('飞书私聊绑定不存在或已变更')
    signal.throwIfAborted()
    return enqueue(outgoing, chatId, async () => {
      // Leave room for the nested JSON escaping and don't split surrogate pairs.
      for (let start = 0; start < text.length;) {
        let end = Math.min(start + 12000, text.length)
        if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--
        const part = text.slice(start, end)
        start = end
        if (!part.trim()) continue
        const wait = (nextSend.get(chatId) ?? 0) - Date.now()
        if (wait > 0) await delay(wait, undefined, { signal })
        signal.throwIfAborted()
        const access = Date.now() < expires ? token :
          await (refreshing ??= refresh().finally(() => { refreshing = undefined }))
        signal.throwIfAborted()
        nextSend.set(chatId, Date.now() + 210)
        const result = await post(messagesURL, {
          Authorization: 'Bearer ' + access, 'Content-Type': 'application/json',
        }, JSON.stringify({
          receive_id: chatId, msg_type: 'text', content: JSON.stringify({ text: part }), uuid: randomUUID(),
        }))
        if (!filled(result.data?.message_id)) throw new Error('飞书未确认消息送达')
      }
    })
  }

  function schedule({ sender, message } = {}) {
    const chatId = sender?.sender_id?.open_id
    const binding = bindings.get(chatId)
    if (!binding || sender.sender_type !== 'user' || message?.chat_type !== 'p2p' ||
        message.message_type !== 'text' || !filled(message.message_id) || !filled(message.content)) return
    let text
    try {
      text = JSON.parse(message.content)?.text
    } catch {
      return
    }
    if (!filled(text)) return
    const { owner, role } = binding
    const source = { platform: 'feishu', chatId, owner, role, appId }
    // One message may generate multiple deliveries with distinct event IDs.
    const id = ['feishu', appId, chatId, message.message_id].join(':')
    if (seen.has(id)) return
    if (seen.size >= 10000) seen.delete(seen.values().next().value)
    seen.add(id)
    incoming.enqueue(chatId, text, async accept => {
      if (signal.aborted) return
      const reply = text.length > 4000 ? '消息过长，请分成每条不超过 4000 个字符再发。' :
        await accept({ owner, role, text, source, id, signal })
      if (reply && !signal.aborted) await send(source, reply)
    }, () => {
      if (!signal.aborted) log('飞书私聊处理或回发失败')
    })
  }

  function event(raw, headers = {}) {
    if (signal.aborted) throw new UserError('飞书接收已停止', 503)
    const data = unpack(raw, headers, encryptKey)
    if (data?.type === 'url_verification') {
      if (!matches(data.token, verificationToken) || !filled(data.challenge)) unauthorized()
      return { challenge: data.challenge }
    }
    const header = data?.header
    if (data?.schema !== '2.0' || !matches(header?.token, verificationToken) || header.app_id !== appId)
      unauthorized()
    if (header.event_type === 'im.message.receive_v1' && data.event) schedule(data.event)
    return { code: 0 }
  }

  async function stop() {
    controller.abort()
    await Promise.allSettled([incoming.drain(), ...outgoing.values()])
  }

  return { event, send, stop }
}
