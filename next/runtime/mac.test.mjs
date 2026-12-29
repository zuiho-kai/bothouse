import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { runInNewContext } from 'node:vm'
import { createNativeQueue } from './queue.mjs'

// The packager points this test at the actual application resource.
const core = process.env.NEXT_MAC_CORE
  ? await readFile(process.env.NEXT_MAC_CORE, 'utf8')
  : await (await import('../../scripts/next-mac-core.mjs')).buildCore()

function embedded(nativeDB) {
  const host = { nativeDB, nativeUUID: randomUUID,
    nativeSHA256: text => createHash('sha256').update(text).digest('hex') }
  runInNewContext(core, host)
  return request => JSON.parse(host.nextDispatch(JSON.stringify(request)))
}

test('the Mac bundle and Node queue read the same receipts and reject each other’s duplicate commands', () => {
  using db = new DatabaseSync(':memory:')
  const project = '试用🍵'
  const order = { op: 'command', project, platform: 'discord', session: 'room', user: 'alice',
    event: '一', agent: 'codex', text: '/后台 计算票数' }
  const node = createNativeQueue(db)
  const { id } = node(order)
  const mac = embedded(db)
  assert.equal(mac({ op: 'list', project }).rows[0].status, 'interrupted')
  assert.equal(mac(order).run, false)
  const revision = { ...order, event: '二', text: '/改口 #' + id.slice(0, 8) + ' 计算票款' }
  assert.equal(mac(revision).revision, 2)
  assert.equal(mac({ op: 'claim', project, id, revision: 1 }).run, false)
  assert.equal(mac({ op: 'claim', project, id, revision: 2 }).text, '计算票款')
  const finish = { op: 'finish', project, id, revision: 2, status: 'done', result: '369 元', usage: { input: 17, output: 4 } }
  assert.match(mac(finish).reply, /369 元/)
  const resumed = createNativeQueue(db)
  assert.equal(resumed(revision).run, false)
  assert.equal(resumed(finish).reply, undefined)
  const verdict = { ...order, event: '三', text: '/验收 #' + id + ' v2 通过 已核对' }
  assert.match(resumed(verdict).reply, /已通过/)
  const list = { op: 'list', project }
  assert.deepEqual(mac(list), JSON.parse(JSON.stringify(resumed(list))))
  assert.deepEqual(mac(list).rows[0].usage, finish.usage)
  const another = { ...order, event: '四', text: '/后台 计算余票' }
  assert.match(mac(another).id, /^[0-9a-f]{32}$/)
  assert.equal(resumed(another).run, false)
})

test('the packaged queue registers batches once and interrupts orphaned work on a fresh host', () => {
  using db = new DatabaseSync(':memory:')
  let mac = embedded(db)
  const events = ['chat', 'cron', 'shell'].map(kind => ({
    op: 'open', project: 'p', agent: 'codex', platform: 'discord', event: kind, kind,
  }))
  const batch = mac(events)
  assert.equal(batch.length, 3)
  assert.ok(batch.every(item => item.run))
  assert.equal(mac({ op: 'ping' }).stats.running, 3)
  mac = embedded(db)
  assert.ok(mac(events).every(item => item.run === false))
  const { rows } = mac({ op: 'list', project: 'p' })
  assert.equal(rows.length, 3)
  assert.ok(rows.every(job => job.status === 'interrupted'))
})
