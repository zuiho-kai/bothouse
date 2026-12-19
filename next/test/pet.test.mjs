import test from 'node:test'
import assert from 'node:assert/strict'
import { createReader, deliveriesFor, newDeliveries } from '../web/pet.mjs'
import { createStatePoll } from '../web/state.mjs'

test('state polls reuse a validated ETag and skip empty 304 responses', async () => {
  const first = { owner: 'a', messages: [] }
  const notice = { id: 1, from: 'notice', role: 'yu' }
  const updated = { owner: 'a', messages: [notice] }
  const responses = [
    Response.json(first, { headers: { ETag: '"first"' } }),
    new Response(null, { status: 304 }),
    new Response(null, { status: 503 }),
    new Response(null, { status: 304 }),
    Response.json(updated, { headers: { ETag: 'W/"next"' } }),
    new Response(null, { status: 401 }),
  ]
  const sent = []
  const poll = createStatePoll(async (url, options) => {
    assert.equal(url, '/api/state')
    assert.equal(options.cache, 'no-store')
    sent.push(new Headers(options.headers).get('If-None-Match'))
    return responses.shift()
  })
  const history = await poll()
  assert.deepEqual(history.data, first)
  assert.deepEqual(await poll(), { status: 304 })
  assert.deepEqual(await poll(), { status: 503 })
  assert.deepEqual(await poll(), { status: 304 })
  const changed = await poll()
  assert.deepEqual(newDeliveries(history.data.messages, changed.data.messages), [notice])
  assert.deepEqual(await poll(), { status: 401 })
  assert.deepEqual(sent, [null, '"first"', '"first"', '"first"', '"first"', 'W/"next"'])
})

test('invalid JSON does not advance the validator and a successful untagged response clears it', async () => {
  const responses = [
    Response.json({}, { headers: { ETag: '"valid"' } }),
    new Response('{', { headers: { ETag: '"invalid"' } }),
    Response.json({}),
    Response.json({}),
  ]
  const sent = []
  const poll = createStatePoll(async (_, { headers }) => {
    sent.push(new Headers(headers).get('If-None-Match'))
    return responses.shift()
  })
  await poll()
  await assert.rejects(poll(), SyntaxError)
  await poll()
  await poll()
  assert.deepEqual(sent, [null, '"valid"', '"valid"', null])
})

test('opening, reopening and polling the pet do not read back old messages', () => {
  const history = [
    { id: '1', role: 'xia', from: 'assistant' },
    { id: '2', role: 'yu', from: 'notice' },
  ]
  assert.deepEqual(newDeliveries(undefined, history), [])
  assert.deepEqual(newDeliveries(history, structuredClone(history)), [])

  const reply = { id: '4', role: 'xia', from: 'assistant' }
  const notice = { id: '5', role: 'yu', from: 'notice' }
  const recent = [history[1], { id: '3', role: 'xia', from: 'user' }, reply, notice]
  assert.deepEqual(newDeliveries(history, recent), [reply, notice])
  assert.deepEqual(newDeliveries(undefined, recent), [])
})

test('scoped state uses alerts for unread roles and reads only full text from the active conversation', () => {
  const old = { id: 1, role: 'yu', from: 'assistant', text: '' }
  const before = { messages: [], alerts: [old] }
  const reply = { id: 2, role: 'xia', from: 'assistant', text: '完整的回答' }
  const notice = { id: 3, role: 'xia', from: 'notice', text: '一份完整的通知' }
  const away = { id: 4, role: 'yu', from: 'notice', text: '提醒' }
  const next = {
    alerts: [old, { ...reply, text: '' }, { ...notice, text: '一份' }, away],
    messages: [reply, notice, { id: 5, role: 'xia', from: 'user', text: '消息' }],
  }
  assert.deepEqual(deliveriesFor(before, next, 'xia', false), {
    unread: new Set(['yu']), speech: ['完整的回答', '一份完整的通知'],
  })
  assert.deepEqual(deliveriesFor(next, next, 'xia', false), { unread: new Set(), speech: [] })
  const switched = { messages: [old, away], alerts: next.alerts }
  assert.deepEqual(deliveriesFor(next, switched, 'yu', true), { unread: new Set(), speech: [] })
})

test('an account-wide snapshot still separates speech and unread roles without replaying history on switch', () => {
  const xia = { id: 1, role: 'xia', from: 'assistant', text: '当前回答' }
  const yu = { id: 2, role: 'yu', from: 'notice', text: '其他通知' }
  const state = { messages: [xia, yu] }
  assert.deepEqual(deliveriesFor({ messages: [] }, state, 'xia', false), {
    unread: new Set(['yu']), speech: ['当前回答'],
  })
  assert.deepEqual(deliveriesFor(undefined, state, 'xia', true), { unread: new Set(), speech: [] })
  assert.deepEqual(deliveriesFor(state, state, 'yu', true), { unread: new Set(), speech: [] })
})

class Utterance {
  constructor(text) { this.text = text }
}

test('interrupting speech cancels immediately and late audio events do not end the next reply', () => {
  const lines = []
  const changes = []
  let cancellations = 0
  const reader = createReader({
    speak: line => lines.push(line),
    cancel: () => cancellations++,
  }, Utterance, speaking => changes.push(speaking))

  reader.speak('第一条')
  assert.equal(lines[0].lang, 'zh-CN')
  reader.stop()
  reader.stop()
  assert.equal(cancellations, 1)
  assert.deepEqual(changes, [true, false])

  reader.speak('第二条')
  lines[0].onerror({ type: 'error' })
  assert.equal(lines[1].text, '第二条')
  assert.deepEqual(changes, [true, false, true])
  lines[1].onend({ type: 'end' })
  assert.deepEqual(changes, [true, false, true, false])
})

test('speech engine failures return the pet to idle and surface the failure', () => {
  let result
  const reader = createReader({
    speak: line => line.onerror({ type: 'error' }),
  }, Utterance, (speaking, failed) => { result = { speaking, failed } })
  reader.speak('测试')
  assert.deepEqual(result, { speaking: false, failed: true })
  reader.stop()
})
