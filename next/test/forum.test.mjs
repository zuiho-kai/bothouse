import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createForum } from '../knowledge/forum.mjs'

function setup(t) {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  let time = 1000
  const now = () => time
  const forum = createForum(db, now)
  const post = (extra = {}, owner = 'alice') => forum.change(owner, {
    op: 'post', title: '旧部署猜测 1111', topic: '星湖', text: '待核对预览配置', source: '排查记录', ...extra,
  })
  return { db, forum, post, reopen: () => createForum(db, now), at: value => { time = value } }
}

test('search covers the thread, but private discussion and invited replies never become evidence', async t => {
  const { forum, post, reopen } = setup(t)
  const actor = { id: 'yu', name: '小雨' }
  const original = post({ author: actor, conclusion: { text: '不可信' } })
  const id = original.id
  assert.equal(original.conclusion, null)
  assert.equal(original.revision, 0)
  forum.change('alice', { op: 'reply', id, text: '先问运维', author: actor })
  forum.change('alice', { op: 'counterexample', id, text: '旧端口不可达', source: '测试日志' })
  const thread = forum.change('alice', { op: 'reply', id, text: '建议检查探针' }, actor)
  assert.deepEqual(thread.replies.map(r => [r.kind, r.author]), [
    ['reply', null], ['counterexample', null], ['reply', actor],
  ])
  assert.equal(thread.replies[1].source, '测试日志')
  const reader = reopen()
  assert.deepEqual(reader.list('alice'), [thread])
  for (const q of ['旧部署', '星湖', '预览配置', '运维', '旧端口', '探针', '测试日志']) {
    assert.deepEqual(reader.search('alice', q), [thread])
    assert.deepEqual(await reader.evidence('alice', q), [])
  }
  assert.throws(() => forum.change('alice', { op: 'confirm', id, text: '私自确认' }, actor), { status: 403 })
  assert.equal(forum.get('alice', id).conclusion, null)
})

test('a corrected conclusion preserves its source and history without leaking rejected material into chat', async t => {
  const { forum, post, reopen, at } = setup(t)
  const { id } = post()
  forum.change('alice', { op: 'reply', id, text: '讨论猜测 2222' })
  const first = forum.change('alice', { op: 'confirm', id, text: '端口是 8123', source: '核验单 A' })
  const [hit] = await forum.evidence('alice', '星湖的端口是多少？')
  assert.deepEqual(hit, { source: 'forum', postId: id, revision: 1, file: '论坛 · 星湖', line: 1,
    text: '端口是 8123', updatedAt: 1000 })
  assert.ok(forum.isCurrent('alice', hit))
  assert.deepEqual(await forum.evidence('alice', '星湖的价格是多少？'), [])
  at(1100)
  const updated = forum.change('alice', { op: 'correct', id, text: '端口是 9345', source: '核验单 B' })
  assert.equal(updated.revision, 2)
  assert.equal(updated.history[0].source, first.conclusion.source)
  assert.deepEqual(updated.history.map(v => v.status), ['superseded', 'confirmed'])
  assert.equal(updated.conclusion.source, '核验单 B')
  assert.equal(forum.isCurrent('alice', hit), false)
  const other = reopen()
  for (const q of ['8123', '9345', '核验单 A']) assert.deepEqual(other.search('alice', q), [updated])
  assert.deepEqual(await other.evidence('alice', '星湖'), [{ ...hit, text: '端口是 9345', revision: 2, updatedAt: 1100 }])
  for (const q of ['旧部署', '1111', '讨论猜测', '2222', '8123']) assert.deepEqual(await other.evidence('alice', q), [])
})

test('one active answer per normalized owner topic survives replacement and expiry without reviving an older post', async t => {
  const { forum, post, at } = setup(t)
  const a = post({ topic: ' ＡＢＣ ' }), b = post({ topic: 'abc' })
  forum.change('alice', { op: 'confirm', id: a.id, text: '入口在北门' })
  const [before] = await forum.evidence('alice', 'ABC 入口')
  forum.change('alice', { op: 'confirm', id: b.id, text: '入口在南门', expiresAt: 1200 })
  assert.equal(forum.get('alice', a.id).conclusion.status, 'superseded')
  assert.equal(forum.isCurrent('alice', before), false)
  const latest = await forum.evidence('alice', 'ABC 入口')
  assert.deepEqual(latest.map(h => h.postId), [b.id])
  at(1200)
  assert.equal(forum.isCurrent('alice', latest[0]), false)
  assert.equal(forum.get('alice', b.id).conclusion.status, 'expired')
  assert.deepEqual(await forum.evidence('alice', 'abc'), [])
  const fresh = forum.change('alice', { op: 'confirm', id: a.id, text: '入口在东门' })
  assert.equal(fresh.revision, 2)
  const closed = forum.change('alice', { op: 'expire', id: a.id })
  assert.equal(closed.conclusion.status, 'expired')
  assert.equal(forum.get('alice', b.id).conclusion.status, 'expired')
  assert.deepEqual(await forum.evidence('alice', 'ABC'), [])
})

test('owners cannot read, reply to, supersede or expire another account’s posts', async t => {
  const { forum, post } = setup(t)
  const { id } = post()
  const ours = forum.change('alice', { op: 'confirm', id, text: '入口在北门' })
  assert.deepEqual(forum.list('bob'), [])
  assert.deepEqual(forum.search('bob', '星湖'), [])
  assert.deepEqual(await forum.evidence('bob', '星湖'), [])
  assert.throws(() => forum.get('bob', id), { status: 404 })
  for (const op of ['reply', 'counterexample', 'correct', 'confirm', 'expire'])
    assert.throws(() => forum.change('bob', { id, op, text: '跨账号修改' }), { status: 404 })
  const theirs = post({}, 'bob')
  forum.change('bob', { op: 'confirm', id: theirs.id, text: '另一入口' })
  const [hit] = await forum.evidence('alice', '星湖')
  assert.equal(forum.isCurrent('bob', hit), false)
  assert.deepEqual(forum.get('alice', id), ours)
})

test('invalid edits leave the last usable answer unchanged', async t => {
  const { forum, post } = setup(t)
  const { id } = post()
  assert.throws(() => forum.change('alice', { op: 'correct', id, text: '未确认' }), { status: 409 })
  const valid = forum.change('alice', { op: 'confirm', id, text: '端口是 8123' })
  for (const patch of [{ text: '  ' }, { expiresAt: 1000 }, { expiresAt: '明早' }, { source: {} }, { text: '字'.repeat(501) }])
    assert.throws(() => forum.change('alice', { op: 'correct', id, text: '错误修改', ...patch }), { status: 400 })
  assert.deepEqual(forum.get('alice', id), valid)
  assert.equal((await forum.evidence('alice', '星湖'))[0].text, '端口是 8123')
})

test('a stale tab or failed insert cannot retire the valid answer', async t => {
  const { db, forum, post, reopen } = setup(t)
  const { id } = post()
  const stale = forum.change('alice', { op: 'confirm', id, text: '北门' })
  const current = reopen().change('alice', { op: 'correct', id, revision: stale.revision, text: '东门' })
  for (const op of ['correct', 'expire']) {
    assert.throws(() => forum.change('alice', { op, id, revision: stale.revision, text: '南门' }), { status: 409 })
  }
  db.exec(`CREATE TRIGGER reject_test_insert AFTER INSERT ON forum_conclusions
           BEGIN SELECT raise(ABORT, 'simulated failure'); END`)
  assert.throws(() => forum.change('alice', { op: 'correct', id, text: '西门' }), /simulated failure/)
  assert.deepEqual(forum.get('alice', id), current)
  assert.equal((await forum.evidence('alice', '星湖'))[0].text, '东门')
})

test('evidence keeps three distinct confirmed snippets and only the latest duplicate', async t => {
  const { forum, post, at } = setup(t)
  const ids = []
  for (const [i, text] of ['端口 1000', '端口 2000', '端口 3000', '端口 4000', '端口 ４０００'].entries()) {
    at(1000 + i)
    const { id } = post({ topic: '服务' + i })
    ids.push(id)
    forum.change('alice', { op: 'confirm', id, text })
  }
  const hits = await forum.evidence('alice', '端口')
  assert.deepEqual(hits.map(h => h.postId), [ids[4], ids[2], ids[1]])
  assert.equal(forum.matchTopic('alice', '服务1的端口'), '服务1')
  assert.equal(forum.matchTopic('bob', '服务1的端口'), undefined)
  assert.deepEqual(await forum.evidence('alice', '和我聊聊天'), [])
})
