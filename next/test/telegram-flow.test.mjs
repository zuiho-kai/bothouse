import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { createIM } from '../adapters/im.mjs'
import { compose } from '../app.mjs'

function update(id, chat, text) {
  return { update_id: id, message: {
    chat: { id: chat, type: 'private' }, from: { id: chat, is_bot: false }, message_id: id, text,
  } }
}

test('a Telegram device turn allows progress in both chats but keeps writes in order', async t => {
  using db = new DatabaseSync(':memory:')
  const config = {
    life: false,
    users: {
      alice: { webToken: 'test-telegram-alice', defaultModel: 'desk/draft',
        devices: { desk: { token: 'test-telegram-device', models: ['draft'] } } },
      bob: { webToken: 'test-telegram-bob' },
    },
    im: { telegram: { token: 'fixture', bindings: {
      41: { owner: 'alice', role: 'yu' }, 42: { owner: 'bob', role: 'yu' },
    } } },
  }
  const sent = [], offsets = []
  const batches = [
    [update(10, 41, '请设备帮我看一下'), update(11, 42, '/进度')],
    [update(12, 41, '/进度'), update(13, 42, '/记住 饮品=绿茶'),
      {...update(12, 41, '/进度'),update_id:14}, update(15, 41, '/提醒 30分钟 开会'), update(16, 41, '/进度')],
  ]
  const app = await compose(db, config, {
    async fetchImpl(url, { body, signal }) {
      const data = JSON.parse(body)
      if (url.endsWith('/sendMessage')) {
        sent.push(data)
        return Response.json({ ok: true })
      }
      offsets.push(data.offset)
      if (batches.length) return Response.json({ ok: true, result: batches.shift() })
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    },
  })
  app.start()
  try {
    await t.waitFor(() => assert.equal(sent[0]?.chat_id, 42), { timeout: 1500 })
    await t.waitFor(() => assert.ok(offsets.length === 3 && sent.length === 3))
    assert.deepEqual(offsets, [0, 12, 17])
    assert.equal(sent.filter(m=>m.chat_id===42).length,2)
    assert.match(sent[0].text, /委托/)
    assert.match(sent.findLast(m=>m.chat_id===42).text, /绿茶/)
    assert.match(sent.find(m=>m.chat_id===41).text,/委托/)
    assert.deepEqual(app.state('alice').messages.map(m => m.text), ['请设备帮我看一下','/进度','目前没有委托。'])
    assert.equal(app.state('alice').jobs.length,0)

    const device = { owner: 'alice', device: 'desk' }
    const { job } = app.accept(device, 'claim', { foreground: true })
    app.accept(device, 'finish', { foreground: true, id: job.id, result: '设备答复' })
    await t.waitFor(() => assert.equal(sent.length, 6))
    assert.deepEqual(sent.slice(3).map(m => m.chat_id), [41, 41, 41])
    assert.equal(sent[3].text, '设备答复\n\n对话回复 · 本轮未派工。')
    assert.match(sent[4].text, /开会/)
    assert.match(sent[5].text, /等待中.*开会/)
  } finally {
    await app.stop()
  }
})

test('Telegram does not insert a progress reply between parts of an answer already in transit', async t => {
  const first = Promise.withResolvers(), progress = Promise.withResolvers()
  const sent = []
  let polled
  const telegram = { token:'fixture', bindings:{41:{owner:'alice',role:'yu'}} }
  const im = createIM({telegram}, {
    receive:({text}) => text==='长回复' ? '甲'.repeat(4096)+'乙' : '当前进度',
    async fetchImpl(url,{body,signal}) {
      const data = JSON.parse(body)
      if (url.endsWith('sendMessage')) {
        sent.push(data.text[0])
        return sent.length===1 ? first.promise : Response.json({ok:true})
      }
      if (!data.offset) return Response.json({ok:true,result:[update(1,41,'长回复')]})
      if (data.offset===2) return progress.promise
      polled = true
      return new Promise((_,reject)=>signal.addEventListener('abort',()=>reject(signal.reason)))
    },
  })
  im.start()
  try {
    await t.waitFor(()=>assert.equal(sent.length,1))
    progress.resolve(Response.json({ok:true,result:[update(2,41,'/进度')]}))
    await t.waitFor(()=>assert.ok(polled))
    assert.deepEqual(sent,['甲'])
    first.resolve(Response.json({ok:true}))
    await t.waitFor(()=>assert.deepEqual(sent,['甲','乙','当']))
  } finally {
    first.resolve(Response.json({ok:true}))
    progress.resolve(Response.json({ok:true,result:[]}))
    await im.stop()
  }
})

test('Telegram stop cancels polling and drains queued replies even after an earlier send fails', async t => {
  const first = Promise.withResolvers()
  const sent = [], logs = []
  let polling
  const telegram = { token: 'fixture', bindings: { 41: { owner: 'alice', role: 'yu' } } }
  const im = createIM({ telegram }, {
    receive: async ({ text }) => text,
    log: line => logs.push(line),
    async fetchImpl(url, { body, signal }) {
      const data = JSON.parse(body)
      if (url.endsWith('/sendMessage')) {
        sent.push(data.text)
        return sent.length === 1 ? first.promise : Response.json({ ok: true })
      }
      if (!data.offset) return Response.json({ ok: true, result: [update(7, 41, '甲'), update(8, 41, '乙')] })
      polling = signal
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    },
  })
  im.start()
  try {
    await t.waitFor(() => assert.ok(polling && sent.length === 1), { timeout: 1500 })
    const stopping = im.stop()
    assert.ok(polling.aborted)
    assert.equal(await Promise.race([stopping.then(() => 'stopped'), setImmediate('pending')]), 'pending')
    assert.deepEqual(sent, ['甲'])
    first.resolve(Response.json({ ok: false }))
    await stopping
    assert.deepEqual(sent, ['甲', '乙'])
    assert.equal(logs.length, 1)
  } finally {
    first.resolve(Response.json({ ok: true }))
    await im.stop()
  }
})

// Recompose against the same database at each simulated restart.
async function session(t, db, { text, now = 100_000, owner = 'alice', role = 'yu', execute, send }) {
  const sent = []
  let polling
  const config = {
    life: false,
    users: { alice: { webToken: 'test-telegram-alice' }, bob: { webToken: 'test-telegram-bob' } },
    im: { telegram: { token: 'fixture', bindings: {
      41: { owner: 'alice', role: 'yu' }, 42: { owner, role },
    } } },
  }
  const app = await compose(db, config, {
    now: () => now, execute,
    async fetchImpl(url, { body, signal }) {
      const data = JSON.parse(body)
      if (url.endsWith('/sendMessage')) {
        sent.push(data)
        return send?.(data.text, sent.length) ?? Response.json({ ok: true })
      }
      if (text && data.offset === 0) {
        return Response.json({ ok: true, result: [update(123, 42, text)] })
      }
      polling = signal
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    },
  })
  app.start()
  try {
    await t.waitFor(() => {
      assert.ok(polling)
      if (execute) assert.equal(app.state('alice').jobs[0]?.status, 'done')
    }, { timeout: 3000 })
  } finally {
    await app.stop()
  }
  assert.ok(polling.aborted)
  return { alice: app.state('alice'), bob: app.state('bob'), sent }
}

for (const rebind of [false, true]) {
  test(rebind ? 'a reassigned Telegram chat never receives a previous reminder'
    : 'an overdue Telegram reminder returns to the original chat once across restarts and redelivery', async t => {
    using db = new DatabaseSync(':memory:')
    const text = '/提醒 1分钟 回到书桌'
    const first = await session(t, db, { text })
    assert.equal(first.alice.jobs[0].status, 'queued')
    assert.deepEqual(first.sent.map(m => m.chat_id), [42])

    const owner = rebind ? 'bob' : 'alice'
    const due = await session(t, db, { now: 160_001, owner, text: rebind ? undefined : text })
    assert.deepEqual(due.alice.jobs.map(j => j.status), ['done'])
    const notices = due.alice.messages.filter(m => m.from === 'notice')
    assert.match(notices[0].text, /回到书桌/)
    if (rebind) {
      assert.deepEqual(due.sent, [])
      assert.match(notices[1].text, /私聊投递未确认/)
    } else {
      assert.deepEqual(due.sent, [{ chat_id: 42, text: notices[0].text }])
    }
    assert.deepEqual(due.bob.messages, [])
    assert.deepEqual(due.bob.jobs, [])
    const again = await session(t, db, { now: 200_000, owner })
    assert.deepEqual(again.sent, [])
    assert.deepEqual(again.alice.messages, due.alice.messages)
  })
}

for (const legacy of [false, true]) {
  test((legacy ? 'legacy' : 'current') + ' Telegram reminders cannot follow a role change in the same account', async t => {
    using db = new DatabaseSync(':memory:')
    await session(t, db, { text: '/提醒 1分钟 回到书桌' })
    if (legacy) db.exec("UPDATE work_jobs SET source=json_remove(source,'$.role')")
    const { alice, sent } = await session(t, db, { now: 160_001, role: 'xia' })
    assert.deepEqual(sent, [])
    const notices = alice.messages.filter(m => m.from === 'notice')
    assert.deepEqual(notices.map(m => m.role), ['yu', 'yu'])
    assert.match(notices[0].text, /回到书桌/)
    assert.match(notices[1].text, /私聊投递未确认/)
  })
}

test('Telegram accepts a full 4096-character incoming message without dropping it', async t => {
  using db = new DatabaseSync(':memory:')
  const text = '字'.repeat(4096)
  const { alice, sent } = await session(t, db, { text })
  assert.equal(alice.messages.length, 2)
  assert.equal(alice.messages[0].text, text)
  assert.deepEqual(sent, [{ chat_id: 42, text: alice.messages[1].text }])
})

test('a long Telegram report arrives intact up to the local result limit, including at an emoji boundary', async t => {
  using db = new DatabaseSync(':memory:')
  const { alice, sent } = await session(t, db, { text: '/盘点', execute: async () => '字'.repeat(31_999) + '🙂' })
  const result = alice.jobs[0].result
  assert.ok(result.isWellFormed())
  assert.equal(result.length, 32_000)
  assert.ok(result.endsWith('（已截断）'))
  const parts = sent.slice(1)
  assert.ok(parts.every(p => p.chat_id === 42 && p.text.length <= 4096 && p.text.isWellFormed()))
  const report = parts.map(p => p.text).join('')
  assert.ok(report.endsWith(result))
  assert.equal(report, alice.messages.find(m => m.from === 'notice').text)
})

test('blank Telegram fragments do not prevent later report sections from arriving', async t => {
  using db = new DatabaseSync(':memory:')
  const { alice, sent } = await session(t, db, {
    text: '/盘点', execute: async () => '第一节' + '\n'.repeat(8192) + '最后一节',
    send(text) {
      if (!text.trim()) return Response.json({ ok: false, error_code: 400 }, { status: 400 })
    },
  })
  assert.ok(sent.at(-1).text.endsWith('最后一节'))
  assert.ok(sent.every(m => m.text.trim()))
  assert.equal(alice.messages.filter(m => m.from === 'notice').length, 1)
})

test('a rejected middle fragment stops Telegram delivery and leaves the full report in the house', async t => {
  using db = new DatabaseSync(':memory:')
  const result = '页'.repeat(12_500) + '报告完'
  const { alice, sent } = await session(t, db, {
    text: '/盘点', execute: async () => result,
    send(_, index) {
      if (index === 3) return Response.json({ ok: false, error_code: 429 }, { status: 429 })
    },
  })
  assert.deepEqual(sent.map(m => m.chat_id), [42, 42, 42])
  assert.equal(alice.jobs[0].result, result)
  assert.match(alice.messages.at(-1).text, /私聊投递未确认/)
  const next = await session(t, db, { text: '/盘点' })
  assert.deepEqual(next.sent, [])
  assert.deepEqual(next.alice.jobs, alice.jobs)
})
