import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createQueue } from '../work/queue.mjs'

const task = {
  id: 'a', role: 'writer', title: '整理摘要', device: 'pc', kind: 'draft',
  input: { files: ['notes.md'] }, model: 'small', source: { room: 'team' },
}

test('creation is idempotent per owner, including after completion', () => {
  using db = new DatabaseSync(':memory:')
  const q = createQueue(db, () => 10)
  const first = q.create('alice', task)
  assert.deepEqual(first, {
    ...task, owner: 'alice', revision: 1, status: 'queued',
    result: null, error: null, createdAt: 10, updatedAt: 10, readyAt: 0,
  })
  assert.deepEqual(q.create('alice', { ...task, device: 'other' }), first)
  assert.equal(q.finish('alice', 'a', 1, { result: 'early' }), null)
  assert.equal(q.claim('alice', 'pc').status, 'running')
  assert.equal(q.get('bob', 'a'), null)
  assert.deepEqual(q.list('bob'), [])
  assert.equal(q.heartbeat('bob', 'a', 1), null)
  assert.equal(q.finish('bob', 'a', 1, { result: 'wrong' }), null)
  assert.equal(q.cancel('bob', 'a'), null)
  assert.equal(q.revise('bob', 'a', { title: 'wrong' }), null)
  assert.equal(q.create('bob', task).status, 'queued')
  const done = q.finish('alice', 'a', 1, { result: { path: 'summary.md' } })
  assert.equal(done.status, 'done')
  assert.deepEqual(done.result, { path: 'summary.md' })
  assert.equal(q.cancel('alice', 'a'), null)
  assert.equal(q.finish('alice', 'a', 1, { error: 'late' }), null)
  assert.deepEqual(q.create('alice', task), done)
  assert.deepEqual(q.list('alice'), [done])
  assert.deepEqual(q.events('alice', 1), [
    { seq: 2, jobId: 'a', revision: 1, status: 'running', at: 10 },
    { seq: 4, jobId: 'a', revision: 1, status: 'done', at: 10 },
  ])
  assert.deepEqual(q.events('bob'), [{ seq: 3, jobId: 'a', revision: 1, status: 'queued', at: 10 }])
})

test('independent connections claim once per device in FIFO order, even after reconnect', () => {
  const uri = 'file:queue-workers?mode=memory&cache=shared'
  using db = new DatabaseSync(uri)
  const q = createQueue(db, () => 10)
  q.create('alice', task)
  q.create('alice', { ...task, id: 'b', device: 'laptop' })
  q.create('alice', { ...task, id: 'c' })
  {
    using other = new DatabaseSync(uri)
    const worker = createQueue(other)
    assert.equal(worker.claim('bob', 'pc'), null)
    assert.equal(worker.claim('alice', 'laptop').id, 'b')
    assert.equal(worker.claim('alice', 'pc').id, 'a')
    assert.equal(q.claim('alice', 'pc').id, 'c')
  }
  using reconnected = new DatabaseSync(uri)
  const resumed = createQueue(reconnected)
  assert.equal(resumed.claim('alice', 'pc'), null)
  assert.equal(resumed.claim('alice', 'laptop'), null)
  assert.equal(resumed.get('alice', 'a').status, 'running')
  assert.deepEqual(resumed.events('alice'), q.events('alice'))
  assert.equal(resumed.events('alice').length, 6)
})

test('an event write failure rolls back the claim', () => {
  using db = new DatabaseSync(':memory:')
  const q = createQueue(db)
  const queued = q.create('alice', task)
  db.exec(`CREATE TRIGGER reject_event BEFORE INSERT ON work_events BEGIN
    SELECT RAISE(ABORT, 'event write failed');
  END;`)
  assert.throws(() => q.claim('alice', 'pc'), /event write failed/)
  assert.deepEqual(q.get('alice', 'a'), queued)
  assert.equal(q.events('alice').length, 1)
})

test('revising or cancelling refuses late receipts, even when the replacement is running', () => {
  using db = new DatabaseSync(':memory:')
  const q = createQueue(db)
  const original = q.create('alice', task)
  q.claim('alice', 'pc')
  const patch = { device: 'laptop', model: 'large', input: null, title: '改写摘要' }
  const revised = q.revise('alice', 'a', patch)
  assert.deepEqual(revised, { ...original, ...patch, revision: 2, updatedAt: revised.updatedAt })
  assert.equal(q.claim('alice', 'pc'), null)
  assert.equal(q.claim('alice', 'laptop').revision, 2)
  assert.equal(q.heartbeat('alice', 'a', 1), null)
  assert.equal(q.finish('alice', 'a', 1, { result: 'obsolete' }), null)
  assert.equal(q.cancel('alice', 'a').status, 'cancelled')
  assert.equal(q.finish('alice', 'a', 2, { result: 'late' }), null)
  assert.equal(q.cancel('alice', 'a'), null)
  q.revise('alice', 'a')
  assert.equal(q.cancel('alice', 'a').revision, 3)
  assert.equal(q.claim('alice', 'laptop'), null)
  assert.deepEqual(q.events('alice').map(e => [e.revision, e.status]), [
    [1, 'queued'], [1, 'running'], [2, 'queued'], [2, 'running'],
    [2, 'cancelled'], [3, 'queued'], [3, 'cancelled'],
  ])
})

test('heartbeat extends the deadline without event noise and only a revision retries interrupted work', () => {
  using db = new DatabaseSync(':memory:')
  let at = 10
  const q = createQueue(db, () => at)
  q.create('alice', task)
  q.claim('alice', 'pc')
  at = 19
  assert.equal(q.heartbeat('alice', 'a', 1).updatedAt, 19)
  at = 20
  assert.deepEqual(q.stale(10), [])
  at = 29
  assert.deepEqual(q.stale(10), [q.get('alice', 'a')])
  assert.equal(q.get('alice', 'a').status, 'interrupted')
  assert.equal(q.heartbeat('alice', 'a', 1), null)
  assert.equal(q.finish('alice', 'a', 1, { result: 'late' }), null)
  assert.deepEqual(q.stale(10), [])
  assert.equal(q.claim('alice', 'pc'), null)
  assert.deepEqual(q.events('alice').map(e => e.status), ['queued', 'running', 'interrupted'])
  q.revise('alice', 'a')
  assert.equal(q.claim('alice', 'pc').revision, 2)
  const failed = q.finish('alice', 'a', 2, { error: 'model unavailable' })
  assert.equal(failed.status, 'failed')
  assert.equal(failed.error, 'model unavailable')
  assert.equal(q.revise('alice', 'a').error, null)
  assert.deepEqual(q.revise('alice', 'a').input, task.input)
  assert.equal(q.claim('alice', 'pc').revision, 4)
  assert.equal(q.finish('alice', 'a', 4, { result: 'complete' }).result, 'complete')
  assert.equal(q.revise('alice', 'a').result, null)
})
