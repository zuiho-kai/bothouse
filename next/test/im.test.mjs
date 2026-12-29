import assert from 'node:assert/strict';
import test from 'node:test';
import { createIM } from '../adapters/im.mjs';

const bindings = { 42: { owner: 'alice', role: 'assistant' } };
const onebot = { url: 'http://127.0.0.1:3000/', token: 'test', bindings };
const telegram = { token: 'test', bindings };
const qqEvent = {
  post_type: 'message', message_type: 'private', self_id: 88, user_id: 42,
  message_id: -7, message: '你好',
};
const telegramMessage = {
  chat: { id: 42, type: 'private' }, from: { id: 42, is_bot: false }, message_id: 77, text: '你好',
};

test('OneBot 私聊按绑定收发，异步结果可用 JSON 回发地址投递', async () => {
  const received = [], requests = [];
  const im = createIM({ onebot }, {
    receive: async input => { received.push(input); return '[CQ:face,id=1]'; },
    fetchImpl: async (url, options) => {
      requests.push({ url, ...options, body: JSON.parse(options.body) });
      return Response.json({ status: 'ok', retcode: 0 });
    },
  });
  const message = [
    { type: 'text', data: { text: '你' } },
    { type: 'image', data: { file: 'ignored' } },
    { type: 'text', data: { text: '好' } },
  ];
  assert.equal(await im.onebot({ ...qqEvent, message }), true);
  const source = { platform: 'onebot', chatId: '42', owner: 'alice', role: 'assistant' };
  assert.deepEqual(received, [{ owner: 'alice', role: 'assistant', source, text: '你好', id: 'onebot:42:-7' }]);
  assert.equal(requests[0].url, 'http://127.0.0.1:3000/send_private_msg');
  assert.equal(requests[0].method, 'POST');
  assert.equal(requests[0].headers.Authorization, 'Bearer test');
  assert.deepEqual(requests[0].body, { user_id: 42, message: '[CQ:face,id=1]', auto_escape: true });
  await im.send(JSON.parse(JSON.stringify(received[0].source)), '任务完成');
  assert.equal(requests[1].body.message, '任务完成');

  for (const bad of [{ owner: 'bob' }, { owner: undefined }, { role: 'other' }, { role: undefined },
    { chatId: '66' }, { platform: 'telegram' }]) {
    await assert.rejects(im.send({ ...source, ...bad }, '旧任务'), /绑定/);
  }
  assert.equal(requests.length, 2);
});

test('OneBot 忽略群聊、自发消息、无效事件与未绑定账号，空答复不发消息', async () => {
  const received = [];
  const im = createIM({ onebot }, {
    receive: async input => { received.push(input); return ''; },
    fetchImpl: assert.fail,
  });
  for (const change of [
    { message_type: 'group' }, { user_id: '66' }, { self_id: '42' }, { user_id: [42] },
    { sender: { user_id: 66 } }, { post_type: 'notice' }, { post_type: 'message_sent' },
    { message_id: null }, { message: ' ' }, { message: '[CQ:image,file=x]' },
    { message: [{ type: 'image' }], raw_message: 'ignored' },
  ]) {
    assert.equal(await im.onebot({ ...qqEvent, ...change }), false);
  }
  assert.equal(await im.onebot({ ...qqEvent, message: undefined, raw_message: '&#91;A&amp;B&#93;[CQ:face,id=1]' }), true);
  assert.deepEqual(received.map(item => item.text), ['[A&B]']);
});

test('OneBot 数字和十进制字符串形式的 ID 生成相同去重标识', async () => {
  const ids = [];
  const im = createIM({ onebot }, {
    receive: async event => { ids.push(event.id); return ''; },
    fetchImpl: assert.fail,
  });
  assert.equal(await im.onebot(qqEvent), true);
  assert.equal(await im.onebot({ ...qqEvent, user_id: '42', message_id: '-7' }), true);
  assert.deepEqual(ids, ['onebot:42:-7', 'onebot:42:-7']);
});

test('Telegram 只接收绑定用户本人的私聊，推进 offset，停止时取消长轮询', { timeout: 2000 }, async t => {
  const updates = [
    { ...telegramMessage, chat: { type: 'group', id: 42 } },
    { ...telegramMessage, from: { id: 42, is_bot: true } },
    { ...telegramMessage, from: { id: 66 } },
    { ...telegramMessage, from: { id: 66 }, chat: { type: 'private', id: 66 } },
    { ...telegramMessage, text: undefined },
    telegramMessage,
  ].map((message, i) => ({ update_id: 10 + i, message }));
  updates.push({ update_id: 16, edited_message: telegramMessage });
  const received = [], requests = [], logs = [];
  const again = Promise.withResolvers();
  const im = createIM({ telegram }, {
    log: line => logs.push(line),
    receive: async input => { received.push(input); return '收到'; },
    fetchImpl: async (url, options) => {
      const body = JSON.parse(options.body);
      requests.push({ url, body });
      if (url.endsWith('/sendMessage')) return Response.json({ ok: true });
      if (!body.offset) return Response.json({ ok: true, result: updates });
      again.resolve(options.signal);
      return new Promise((_, reject) => options.signal.addEventListener('abort', () => reject(options.signal.reason)));
    },
  });
  t.after(() => im.stop());
  im.start();
  im.start();
  const signal = await again.promise;
  assert.deepEqual(received, [{
    owner: 'alice', role: 'assistant', source: { platform: 'telegram', chatId: '42', owner: 'alice', role: 'assistant' },
    text: '你好', id: 'telegram:42:77',
  }]);
  assert.deepEqual(requests, [
    { url: 'https://api.telegram.org/bottest/getUpdates', body: { offset: 0, timeout: 25, allowed_updates: ['message'] } },
    { url: 'https://api.telegram.org/bottest/sendMessage', body: { chat_id: 42, text: '收到' } },
    { url: 'https://api.telegram.org/bottest/getUpdates', body: { offset: 17, timeout: 25, allowed_updates: ['message'] } },
  ]);
  await im.stop();
  assert.equal(signal.aborted, true);
  assert.deepEqual(logs, []);
});

test('Telegram 超长回复分段保留 emoji，且每段只发往已绑定私聊', async () => {
  const parts = [];
  const im = createIM({ telegram }, {
    receive: assert.fail,
    fetchImpl: async (_, options) => {
      parts.push(JSON.parse(options.body));
      return Response.json({ ok: true });
    },
  });
  const text = 'a'.repeat(4095) + '🙂结束';
  await im.send({ platform: 'telegram', chatId: '42', owner: 'alice', role: 'assistant' }, text);
  assert.deepEqual(parts, [{ chat_id: 42, text: 'a'.repeat(4095) }, { chat_id: 42, text: '🙂结束' }]);
});

test('HTTP 200 仍检查平台返回码，传输错误和轮询日志不暴露地址、令牌、正文', { timeout: 2000 }, async () => {
  const im = createIM({ onebot, telegram }, {
    receive: async () => '收到',
    fetchImpl: async url => Response.json(url.endsWith('sendMessage')
      ? { ok: false, description: 'private' } : { status: 'failed', retcode: 100 }),
  });
  await assert.rejects(im.onebot(qqEvent), /onebot send_private_msg 失败/);
  const source = { platform: 'telegram', chatId: '42', owner: 'alice', role: 'assistant' };
  await assert.rejects(im.send(source, '结果'), { message: 'telegram sendMessage 失败 (HTTP 200)' });

  const logged = Promise.withResolvers();
  const broken = createIM({ telegram }, {
    receive: assert.fail, log: logged.resolve,
    fetchImpl: async url => { throw new Error(url + ' private'); },
  });
  await assert.rejects(broken.send(source, '结果'), { message: 'telegram sendMessage 请求失败' });
  broken.start();
  assert.equal(await logged.promise, 'telegram getUpdates 请求失败');
  await broken.stop();
});

test('未配置时不联网，拒绝通配绑定、非本机 OneBot 地址和缺失的 Telegram 令牌', async () => {
  const deps = { receive: assert.fail, fetchImpl: assert.fail };
  const im = createIM({}, deps);
  im.start();
  assert.equal(await im.onebot(qqEvent), false);
  await im.stop();
  assert.throws(() => createIM({ onebot: { ...onebot, url: 'https://example.org' } }, deps), /本机/);
  assert.throws(() => createIM({ onebot: { ...onebot, bindings: { '*': bindings[42] } } }, deps), /bindings/);
  assert.throws(() => createIM({ telegram: { bindings } }, deps), /token/);
});
