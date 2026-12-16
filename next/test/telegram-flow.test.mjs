import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

// Recompose against the same database at each simulated restart.
async function session(t, db, { text, now = 100_000, owner = 'alice', execute, send }) {
  const sent = []
  let polling
  const config = {
    life: false,
    users: { alice: { webToken: 'test-telegram-alice' }, bob: { webToken: 'test-telegram-bob' } },
    im: { telegram: { token: 'fixture', bindings: {
      41: { owner: 'alice', role: 'yu' }, 42: { owner, role: 'yu' },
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
        const message = { chat: { id: 42, type: 'private' }, from: { id: 42, is_bot: false }, message_id: 81, text }
        return Response.json({ ok: true, result: [{ update_id: 123, message }] })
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
