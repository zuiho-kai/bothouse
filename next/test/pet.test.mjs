import test from 'node:test'
import assert from 'node:assert/strict'
import { createReader, newDeliveries } from '../web/pet.mjs'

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
