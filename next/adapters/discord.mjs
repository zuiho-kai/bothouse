import { setTimeout as delay } from 'node:timers/promises'
import pkg from '../package.json' with { type: 'json' }

// Discord snowflakes are unsigned 64-bit IDs serialized as decimal strings.
export function snowflake(value) {
  return typeof value === 'string' && /^[1-9]\d{0,19}$/.test(value) && BigInt(value) < 2n ** 64n
}

export function createDiscord(token, { fetchImpl, openSocket = url => new WebSocket(url), log, enqueue, handoff }) {
  if (typeof token !== 'string' || !token || /\s/.test(token)) throw new Error('请配置 im.discord.token')

  const superseded = Symbol('superseded')
  async function request(path, body, { signal = AbortSignal.timeout(15000), retry = true, isCurrent } = {}) {
    // Recheck immediately before every POST, including a retry after a Discord rate limit.
    if (isCurrent && !isCurrent()) return superseded
    let response, waitMs
    try {
      response = await fetchImpl('https://discord.com/api/v10' + path, {
        method: body ? 'POST' : 'GET',
        headers: {
          Authorization: 'Bot ' + token, 'Content-Type': 'application/json',
          'User-Agent': 'DiscordBot (https://github.com/zuiho-kai/bothouse, ' + pkg.version + ')',
        },
        body: JSON.stringify(body), signal, redirect: 'error',
      })
      if (response.ok) return await response.json()
      if (retry && response.status === 429) {
        const seconds = (await response.json().catch(() => null))?.retry_after
        if (Number.isFinite(seconds) && seconds >= 0 && seconds < 15) waitMs = Math.ceil(seconds * 1000)
      } else {
        await response.body?.cancel()
        if (retry && !body && response.status >= 500) waitMs = 250
      }
    } catch {
      if (retry && !body && !response) waitMs = 250
      else throw new Error('Discord 请求失败，请检查连接。')
    }
    // Share the original deadline. Only a definite 429 permits replaying a POST.
    if (waitMs !== undefined) {
      await delay(waitMs, undefined, { signal })
      return request(path, body, { signal, retry: false, isCurrent })
    }
    throw Object.assign(new Error('Discord 请求失败（HTTP ' + response.status + '）'), { status: response.status })
  }

  // A MESSAGE_CREATE without guild_id can also be an ephemeral or group message.
  // Verify the original channel once per binding, including after a process restart.
  const channels = new Map()
  async function verify(chatId, channelId) {
    if (!snowflake(channelId)) throw new Error('Discord 私聊地址无效')
    if (channels.get(chatId) === channelId) return
    const channel = await request('/channels/' + channelId)
    if (channel?.type !== 1 || channel.id !== channelId ||
        channel.recipients?.length !== 1 || channel.recipients[0]?.id !== chatId)
      throw new Error('Discord 私聊收件人不匹配')
    channels.set(chatId, channelId)
  }

  async function send(channelId, content, isCurrent) {
    const sent = await request('/channels/' + channelId + '/messages', {
      content, allowed_mentions: { parse: [] }, flags: 4,
    }, { isCurrent })
    if (sent === superseded) return false
    if (!snowflake(sent?.id) || sent.channel_id !== channelId) throw new Error('Discord 投递未确认')
    return true
  }

  function incoming(d, self) {
    if (d && d.guild_id == null && d.member == null && (d.channel_type == null || d.channel_type === 1) &&
        !d.webhook_id && !d.author?.bot && !d.author?.system && d.author?.id !== self &&
        !(d.flags & 64) && [0, 19].includes(d.type) && snowflake(d.author?.id) &&
        snowflake(d.id) && snowflake(d.channel_id)) {
      enqueue('discord', d.author.id, d.id, d.content, d.channel_id)
    }
  }

  // During a single-DM migration the existing gateway explicitly skips these
  // IDs. Only Discord supplies the message body. Never open a second socket.
  async function readHandoff(signal) {
    const { chatId, channelId, messageIds } = handoff
    try {
      for await (const id of messageIds(signal)) {
        if (signal.aborted) return
        if (!snowflake(id)) continue
        try {
          await verify(chatId, channelId)
          const d = await request('/channels/' + channelId + '/messages/' + id)
          if (d?.id === id && d.channel_id === channelId && d.author?.id === chatId) incoming(d)
        } catch {
          log('Discord 私聊交接取件失败，请核对原消息。')
        }
      }
    } catch {
      if (!signal.aborted) log('Discord 私聊交接已中断，请核对原入口。')
    }
  }

  // https://docs.discord.com/developers/events/gateway
  async function run(signal) {
    let gateway, session, seq = null
    while (!signal.aborted) {
      let code
      try {
        if (!gateway) {
          const info = await request('/gateway/bot', undefined, { signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]) })
          gateway = info.url
        }
        if (signal.aborted) return
        const url = new URL(session?.url || gateway)
        if (url.protocol !== 'wss:' || !/^gateway(?:-[a-z0-9-]+)?\.discord\.gg$/.test(url.hostname))
          throw new Error('Discord 网关地址无效')
        url.search = '?v=10&encoding=json'
        const ws = openSocket(url.href)
        code = await new Promise(resolve => {
          let timer, awaitingAck = false
          const stop = () => close(1000)
          function close(code) {
            clearTimeout(timer)
            signal.removeEventListener('abort', stop)
            ws.onmessage = ws.onerror = ws.onclose = null
            if (ws.readyState < 2) ws.close(code)
            resolve(code)
          }
          function transmit(op, d) {
            ws.send(JSON.stringify({ op, d }))
          }
          function beat() {
            transmit(1, seq)
            awaitingAck = true
          }
          signal.addEventListener('abort', stop, { once: true })
          ws.onclose = event => close(event.code)
          ws.onerror = () => close(4000)
          ws.onmessage = event => {
            let frame
            try { frame = JSON.parse(event.data) } catch { return close(4000) }
            if (!Number.isInteger(frame?.op)) return close(4000)
            const { op, d, s, t } = frame
            if (s != null) seq = s
            if (op === 10) {
              if (!(d?.heartbeat_interval > 0)) return close(4000)
              const interval = d.heartbeat_interval
              timer = setTimeout(function heartbeat() {
                if (awaitingAck) return close(4000)
                beat()
                timer = setTimeout(heartbeat, interval)
              }, interval * Math.random())
              if (session) transmit(6, { token, session_id: session.id, seq })
              else transmit(2, {
                token, intents: 1 << 12, // DIRECT_MESSAGES only
                properties: { os: process.platform, browser: 'bothouse', device: 'bothouse' },
              })
            } else if (op === 1) beat()
            else if (op === 11) awaitingAck = false
            else if (op === 7 || op === 9) close(op === 9 && !d ? 4009 : 4000)
            else if (op === 0 && t === 'READY') {
              if (!snowflake(d?.user?.id) || !d.session_id) return close(4000)
              session = { id: d.session_id, url: d.resume_gateway_url, self: d.user.id }
              log('Discord 私聊已连接')
            } else if (op === 0 && t === 'MESSAGE_CREATE' && session) incoming(d, session.self)
          }
        })
      } catch (error) {
        if (signal.aborted) return
        if (error.status === 401 || error.status === 403) return log('Discord 授权失败，请核对机器人令牌。')
        log('Discord 网关连接失败，稍后重连。')
      }
      if (signal.aborted) return
      if ([4004, 4010, 4011, 4012, 4013, 4014].includes(code))
        return log('Discord 网关拒绝连接，请检查令牌和应用设置（' + code + '）。')
      if ([1000, 1001, 4007, 4009].includes(code)) {
        session = undefined
        seq = null
      }
      try {
        await delay(session ? 1000 : 5000, undefined, { signal })
      } catch (error) {
        if (!signal.aborted) throw error
      }
    }
  }
  return { verify, send, run: handoff ? readHandoff : run }
}
