import { setImmediate, setTimeout as delay } from 'node:timers/promises';

function privateBindings(platform, settings) {
  const entries = Object.entries(settings.bindings ?? {});
  if (!entries.length) throw new Error('im.' + platform + '.bindings 缺少私聊绑定');
  for (const [chatId, binding] of entries) {
    if (!/^[1-9]\d*$/.test(chatId) || !Number.isSafeInteger(Number(chatId)) ||
        typeof binding?.owner !== 'string' || !binding.owner.trim() ||
        typeof binding.role !== 'string' || !binding.role.trim()) {
      throw new Error('im.' + platform + '.bindings 需要数字 ID、owner 和 role');
    }
  }
  return new Map(entries);
}

function onebotText(message) {
  if (Array.isArray(message)) {
    return message.filter(s => s?.type === 'text' && typeof s.data?.text === 'string')
      .map(s => s.data.text).join('');
  }
  if (typeof message !== 'string') return '';
  // OneBot string messages carry CQ segments and HTML-escaped text.
  return message.replace(/\[CQ:[^\]]*\]/g, '').replaceAll('&#91;', '[')
    .replaceAll('&#93;', ']').replaceAll('&amp;', '&');
}

function onebotId(value) {
  if (typeof value === 'string' && /^-?\d+$/.test(value)) return Number(value);
  return typeof value === 'number' ? value : NaN;
}

export function createIM(config = {}, { receive, fetchImpl = fetch, log = console.warn }) {
  const { onebot: qq, telegram } = config;
  const bindings = new Map();
  let gateway;
  if (qq) {
    const url = URL.parse(qq.url);
    if (!url || !['http:', 'https:'].includes(url.protocol) ||
        !['localhost', '127.0.0.1', '[::1]'].includes(url.hostname) ||
        url.username || url.password || url.search || url.hash) {
      throw new Error('im.onebot.url 需要本机 HTTP 网关地址');
    }
    gateway = url.href.replace(/\/$/, '');
    bindings.set('onebot', privateBindings('onebot', qq));
  }
  if (telegram) {
    if (typeof telegram.token !== 'string' || !/^[\w:-]+$/.test(telegram.token)) {
      throw new Error('请配置 im.telegram.token');
    }
    bindings.set('telegram', privateBindings('telegram', telegram));
  }

  async function request(platform, method, body, signal = AbortSignal.timeout(15000)) {
    const headers = { 'Content-Type': 'application/json' };
    const url = platform === 'onebot' ? gateway : 'https://api.telegram.org/bot' + telegram.token;
    if (platform === 'onebot' && qq.token) headers.Authorization = 'Bearer ' + qq.token;
    let response, result;
    // Telegram embeds its token in the URL. Never propagate raw transport errors or response bodies.
    try {
      response = await fetchImpl(url + '/' + method, {
        method: 'POST', headers, body: JSON.stringify(body), redirect: 'error', signal,
      });
      result = await response.json();
    } catch {
      throw new Error(platform + ' ' + method + ' 请求失败');
    }
    const ok = platform === 'onebot'
      ? result?.status === 'ok' && result.retcode === 0
      : result?.ok === true;
    if (!response.ok || !ok) {
      throw new Error(platform + ' ' + method + ' 失败 (HTTP ' + response.status + ')');
    }
    return result.result;
  }

  async function send(source, text) {
    const { platform, chatId, owner } = source;
    const binding = bindings.get(platform)?.get(chatId);
    if (!binding || binding.owner !== owner) throw new Error('私聊绑定不存在或已变更');
    // Cut on code point boundaries, including when an emoji straddles a Telegram limit.
    const limit = platform === 'telegram' ? 4096 : 2000;
    for (let start = 0; start < text.length;) {
      let end = Math.min(start + limit, text.length);
      if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--;
      const part = text.slice(start, end);
      if (platform === 'onebot') {
        await request(platform, 'send_private_msg', { user_id: Number(chatId), message: part, auto_escape: true });
      } else if (part.trim()) {
        // Telegram rejects whitespace-only messages. Keep sending subsequent sections.
        await request(platform, 'sendMessage', { chat_id: Number(chatId), text: part });
      }
      start = end;
    }
  }

  async function dispatch(platform, chatId, messageId, text) {
    const binding = bindings.get(platform)?.get(chatId);
    if (!binding || !Number.isSafeInteger(messageId) || typeof text !== 'string' || !text.trim()) return false;
    const { owner, role } = binding;
    const source = { platform, chatId, owner };
    const id = [platform, chatId, messageId].join(':');
    const reply = await receive({ owner, role, source, text, id });
    if (reply) await send(source, reply);
    return true;
  }

  async function onebot(event) {
    if (event?.post_type !== 'message' || event.message_type !== 'private') return false;
    const userId = onebotId(event.user_id);
    if (!Number.isSafeInteger(userId) || userId === onebotId(event.self_id) ||
        (event.sender?.user_id != null && userId !== onebotId(event.sender.user_id))) return false;
    return dispatch('onebot', String(userId), onebotId(event.message_id), onebotText(event.message ?? event.raw_message));
  }

  let offset = 0;
  const pending = new Map();
  async function poll(signal) {
    while (!signal.aborted) {
      let updates;
      try {
        updates = await request('telegram', 'getUpdates', {
          offset, timeout: 25, allowed_updates: ['message'],
        }, AbortSignal.any([signal, AbortSignal.timeout(35000)]));
        if (!Array.isArray(updates)) throw new Error('telegram getUpdates 返回格式错误');
      } catch (error) {
        if (signal.aborted) return;
        log(error.message);
        try {
          await delay(3000, undefined, { signal });
        } catch (error) {
          if (!signal.aborted) throw error;
        }
        continue;
      }
      for (const update of updates) {
        if (signal.aborted) return;
        if (!Number.isSafeInteger(update?.update_id) || update.update_id < offset) continue;
        offset = update.update_id + 1;
        const message = update.message;
        if (message?.chat?.type !== 'private' || !Number.isSafeInteger(message.chat.id) || message.from?.is_bot ||
            message.from?.id !== message.chat.id) continue;
        const chatId = String(message.chat.id);
        const task = (pending.get(chatId) ?? Promise.resolve())
          .then(() => dispatch('telegram', chatId, message.message_id, message.text))
          .catch(() => log('telegram 私聊处理或回发失败'))
          .finally(() => {
            if (pending.get(chatId) === task) pending.delete(chatId);
          });
        pending.set(chatId, task);
      }
      // Let queued replies start before polling again, without waiting for slow devices.
      await setImmediate();
    }
  }

  let running;
  function start() {
    if (!telegram || running) return;
    const controller = new AbortController();
    running = { controller, task: poll(controller.signal) };
  }

  async function stop() {
    if (!running) return;
    running.controller.abort();
    await running.task;
    await Promise.all(pending.values());
    running = undefined;
  }

  return { start, stop, onebot, send };
}
