import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'

const profiles = new Map([['me', {}]])
const task = { role: 'yu', kind: 'inventory', device: 'desk', title: 'inventory' }

test('bounded lists preserve order and literal prefixes find older jobs without crossing owners', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db, () => 50)
  const work = createWork({ profiles, queue })
  const first = queue.create('me', { ...task, id: 'case_%_a-1' })
  queue.create('me', { ...task, id: 'caseABCda-2' })
  queue.create('other', { ...task, id: 'case_%_a-2' })
  for (let n = 0; n < 100; n++) queue.create('me', { ...task, id: 'job-' + n })
  assert.equal(work.list('me').length, 102)
  assert.deepEqual(work.list('me', 2).map(j => j.id), ['job-99', 'job-98'])
  assert.deepEqual(queue.list('me', 0), [])
  assert.deepEqual(work.findByPrefix('me', 'case_%_a'), first)
  assert.equal(work.findByPrefix('me', 'CASE_%_a'), null)
  assert.equal(work.findByPrefix('me', 'job-9'), null)
  assert.equal(work.findByPrefix('me', 'missing'), null)
})

test('restart only delivers terminal revisions still missing from the local inbox', () => {
  using db = new DatabaseSync(':memory:')
  const seen = []
  const queue = createQueue(db, () => 50)
  const deliver = job => seen.push([job.id, job.revision, job.status])
  for (let i = 0; i < 100; i++) {
    const id = 'old-' + i
    queue.create('me', { ...task, id })
    queue.claim('me', 'desk')
    queue.finish('me', id, 1, { result: 'done' })
  }
  function restart() {
    const work = createWork({ profiles, queue: createQueue(db, () => 50), deliver })
    try { work.start() } finally { work.stop() }
  }
  restart()
  assert.equal(seen.length, 100)
  seen.length = 0
  queue.revise('me', 'old-1')
  queue.claim('me', 'desk')
  queue.finish('me', 'old-1', 2, { error: 'offline' })
  queue.revise('me', 'old-2')
  queue.claim('me', 'desk')
  queue.stale(0)
  restart()
  assert.deepEqual(seen.sort(), [['old-1', 2, 'failed'], ['old-2', 2, 'interrupted']])
  seen.length = 0
  restart()
  assert.deepEqual(seen, [])
})

test('an inbox write failure leaves the receipt pending without requeuing the job', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const work = createWork({ profiles, queue, deliver() { throw new Error('write failed') } })
  const device = { owner: 'me', device: 'desk' }
  queue.create('me', { ...task, id: 'lost' })
  const { job } = work.accept(device, 'claim', {})
  assert.throws(() => work.accept(device, 'finish', { ...job, result: 'done' }), /write failed/)
  assert.equal(queue.nextReceipt('me').result, 'done')
  assert.equal(work.accept(device, 'claim', {}).job, null)
})

test('an idle tick claims nothing and cursors track transitions per owner', () => {
  using db = new DatabaseSync(':memory:')
  let now = 100
  const queue = createQueue(db, () => now)
  assert.equal(queue.cursor('me'), 0)
  const reminder = { ...task, id: 'tea', device: 'clock', kind: 'reminder', input: { text: 'tea' }, readyAt: 150 }
  queue.create('me', reminder)
  queue.create('other', reminder)
  const seen = []
  const work = createWork({ profiles, queue, deliver: job => seen.push(job.result) })
  assert.equal(queue.cursor('me'), 1)
  assert.deepEqual(queue.dueOwners(), [])
  work.tick()
  assert.deepEqual(seen, [])
  now = 150
  work.tick()
  assert.deepEqual(seen, ['tea'])
  assert.equal(queue.nextReceipt('me'), null)
  assert.equal(queue.cursor('me'), 4)
  assert.equal(queue.cursor('other'), 2)
  assert.equal(queue.get('other', 'tea').status, 'queued')
})

test('local receipts mark truncated output and errors without splitting an emoji', async () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const text = 'x' + '🙂'.repeat(16001)
  const run = async job => {
    if (job.id === 'error') throw new Error(text)
    return text
  }
  const work = createWork({ profiles, queue, run, deliver() {} })
  for (const id of ['result', 'error']) queue.create('me', { ...task, id, device: 'local' })
  try {
    work.start()
    await Promise.resolve()
    for (const [key, limit] of [['result', 32000], ['error', 4000]]) {
      const value = work.get('me', key)[key]
      assert.ok(value.length <= limit)
      assert.ok(value.isWellFormed())
      assert.ok(value.endsWith('（已截断）'))
    }
  } finally { work.stop() }
})
