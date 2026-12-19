import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createForum } from '../knowledge/forum.mjs'
import { compose } from '../app.mjs'

function setup(t) {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  let time = 1000
  const now = () => time
  const forum = createForum(db, now)
  const create = (title, owner = 'a', topic = '海风影展') => forum.change(owner, {
    op: 'post', topic, title, text: '讨论草案',
  }).id
  const confirm = (id, text, extra) => forum.change('a', { op: 'confirm', id, text, ...extra })
  return { db, forum, create, confirm, reopen: () => createForum(db, now), at: n => { time = n } }
}

test('different answers to the same topic survive replacement, correction, expiry and reopening', async t => {
  const { forum, create, confirm, reopen, at } = setup(t)
  const place = create('地点'), time = create('时间'), moved = create('地点有变')
  confirm(place, '集合地点北门')
  const [old] = await forum.evidence('a', '海风影展 集合地点')
  confirm(time, '集合时间九点')
  assert.ok(forum.isCurrent('a', old))
  const [hour] = await forum.evidence('a', '海风影展 集合时间')
  assert.equal(hour.postId, time)
  assert.deepEqual((await forum.evidence('a', '海风影展 集合地点')), [old])
  confirm(moved, '集合地点是南门')
  assert.equal(forum.get('a', place).conclusion.status, 'superseded')
  assert.equal(forum.isCurrent('a', old), false)
  assert.ok(forum.isCurrent('a', hour))
  const corrected = forum.change('a', { op: 'correct', id: moved, text: '集合地点东门', expiresAt: 1010 })
  assert.equal(corrected.revision, 2)
  assert.equal(corrected.conclusion.field, '集合地点')
  const reader = reopen()
  assert.deepEqual((await reader.evidence('a', '海风影展 集合地点')).map(hit => hit.text), ['集合地点东门'])
  at(1010)
  assert.equal(reader.get('a', moved).conclusion.field, '集合地点')
  assert.deepEqual(await reader.evidence('a', '海风影展 集合地点'), [])
  assert.equal(await reader.expiredTopic('a', '海风影展 集合地点'), '海风影展')
  assert.deepEqual(await reader.evidence('a', '海风影展'), [hour])
})

test('the chat handoff uses only a single explicit field from the current conclusion', t => {
  const { forum, create, confirm } = setup(t)
  const id = create('集合地点')
  assert.equal(confirm(id, '海风影展的集合时间是上午九点。').conclusion.field, '集合时间')
  for (const text of ['暂时未定。', '集合地点在东门，集合时间是上午九点。']) {
    const updated = forum.change('a', { op: 'correct', id, text })
    assert.equal(updated.conclusion.field, undefined)
  }
})

test('ambiguous conclusions need an explicit choice to keep both or replace a specific current revision', t => {
  const { forum, create, confirm } = setup(t)
  const first = create('待核实'), second = create('新安排'), third = create('对照')
  confirm(first, '北门')
  const replace = { id: first, revision: 1 }
  assert.throws(() => confirm(second, '九点'), { status: 409 })
  confirm(second, '九点', { replace: null })
  assert.equal(forum.get('a', first).conclusion.status, 'confirmed')
  forum.change('a', { op: 'correct', id: first, text: '南门' })
  assert.throws(() => confirm(third, '西门', { replace }), { status: 409 })
  const outside = create('别人的结论', 'b'), unrelated = create('其他主题', 'a', '展后聚餐')
  forum.change('b', { op: 'confirm', id: outside, text: '别人的安排' })
  confirm(unrelated, '不同活动')
  for (const id of [outside, unrelated]) {
    assert.throws(() => confirm(third, '西门', { replace: { id, revision: 1 } }), { status: 409 })
  }
  confirm(third, '西门', { replace: { id: first, revision: 2 } })
  assert.equal(forum.get('a', first).conclusion.status, 'superseded')
  assert.equal(forum.get('a', second).conclusion.status, 'confirmed')
})

test('legacy topic keys, expired posts and a failed replacement keep their original history', async t => {
  const { db, forum, create, confirm, reopen, at } = setup(t)
  const old = create('最初地点'), time = create('时间'), other = create('改地点')
  db.prepare(`INSERT INTO forum_conclusions VALUES (?, 1, 'a', '海风影展', '集合地点北门', '', 1000, NULL, NULL)`).run(old)
  const reader = reopen()
  confirm(time, '集合时间九点')
  assert.equal(reader.get('a', old).conclusion.status, 'confirmed')
  confirm(other, '集合地点西门')
  assert.equal(reader.get('a', old).conclusion.status, 'superseded')
  at(1001)
  forum.change('a', { op: 'expire', id: other })
  at(1002)
  confirm(old, '集合地点南门', { replace: null })
  const replace = { id: old, revision: 2 }
  db.exec(`CREATE TRIGGER reject_reopen AFTER INSERT ON forum_conclusions WHEN NEW.text = '失败'
    BEGIN SELECT raise(ABORT, 'simulated failure'); END`)
  assert.throws(() => confirm(other, '失败', { replace }), /simulated failure/)
  assert.equal(reader.get('a', old).conclusion.status, 'confirmed')
  assert.equal(reader.get('a', other).conclusion.status, 'expired')
  confirm(other, '集合地点东门', { replace })
  assert.deepEqual(reader.get('a', other).history.map(c => c.status), ['expired', 'confirmed'])
  assert.equal(reader.get('a', old).conclusion.status, 'superseded')
  assert.equal(reader.get('a', time).conclusion.status, 'confirmed')
  assert.equal(await reader.expiredTopic('a', '海风影展 集合地点'), undefined)
})

test('a replaced post keeps its field after reopening, without using old values as search terms', async t => {
  const { forum, create, confirm, reopen } = setup(t)
  const first = create('初版'), second = create('场地调整'), third = create('同值另一个字段')
  confirm(first, '集合地点是中庭。')
  confirm(second, '改在大堂碰头。', { replace: { id: first, revision: 1 } })
  const reader = reopen()
  const [hit] = await reader.evidence('a', '海风影展 集合地点')
  assert.equal(hit.postId, second)
  assert.equal(hit.text, '改在大堂碰头。')
  assert.equal(reader.fieldForValue('a', '海风影展', '中庭'), '集合地点')
  assert.equal(reader.fieldForValue('b', '海风影展', '中庭'), undefined)
  assert.deepEqual(await reader.evidence('a', '中庭'), [])
  assert.deepEqual(await reader.evidence('a', '海风影展 集合时间'), [])
  confirm(third, '会议室是中庭。', { replace: null })
  assert.equal(reader.fieldForValue('a', '海风影展', '中庭'), undefined)
  forum.change('a', { op: 'correct', id: second, text: '集合时间是下午四点。' })
  assert.deepEqual(await reader.evidence('a', '海风影展 集合地点'), [])
})

test('home briefs match the full forum order and statuses but omit discussions, history and long text', t => {
  const { forum, create, confirm, at } = setup(t)
  const check = () => {
    const expected = forum.list('a').map(({ id, title, topic, updatedAt, revision, conclusion, replies }) => ({
      id, title, topic, updatedAt, revision, replyCount: replies.length,
      conclusion: conclusion && { status: conclusion.status, text: [...conclusion.text].slice(0, 100).join('') },
    }))
    assert.deepEqual(forum.briefs('a'), expected)
  }
  create('仅供另一个账号', 'b')
  check()
  const first = create('首帖'), second = create('后续'), pending = create('待确认')
  check()
  at(1001)
  confirm(first, '入口在东门')
  at(1002)
  confirm(second, '入口在西门')
  at(1003)
  forum.change('a', { op: 'correct', id: second, text: '入口在北门' + '🌊'.repeat(120), expiresAt: 1010 })
  at(1004)
  for (const op of ['reply', 'counterexample']) forum.change('a', { op, id: pending, text: '未核实内容' })
  check()
  at(1010)
  check()
  at(1011)
  confirm(first, '入口在南门')
  forum.change('a', { op: 'expire', id: first })
  check()
})

async function chatSetup(t) {
  const db = new DatabaseSync(':memory:')
  const calls = []
  const app = await compose(db, { life: false, users: { a: { models: { test: {} }, defaultModel: 'test' } } }, {
    generate(_, { sources }) { calls.push(sources); return sources[0].text },
    fetchImpl: assert.fail,
  })
  t.after(async () => { await app.stop(); db.close() })
  const forum = body => app.handle('a', 'forum', body)
  const ask = async text => {
    await app.handle('a', 'chat', { role: 'gpt', text })
    return app.state('a', 'gpt').messages.at(-1)
  }
  return { app, forum, ask, calls }
}

test('a second field in the same forum topic never revives an old library answer', async t => {
  const { app, forum, ask, calls } = await chatSetup(t)
  const topic = '海风影展'
  await app.handle('a', 'save-document', { name: '旧资料.md', topic, text: '集合地点是东门。\n集合时间是八点。' })
  const ids = []
  for (const text of ['集合地点是北门。', '集合时间是九点。']) {
    const { id } = await forum({ op: 'post', topic, title: text, text })
    await forum({ op: 'confirm', id, text })
    ids.push(id)
  }
  const questions = ['海风影展在哪里集合？', '那几点见？']
  for (const [i, text] of questions.entries()) {
    const { trace } = await ask(text)
    assert.equal(trace.mode, 'local')
    assert.deepEqual(trace.pieces.map(p => [p.source, p.postId, p.revision, p.sent]), [['forum', ids[i], 1, false]])
  }
  assert.equal(calls.length, 0)
  for (const text of questions) await ask(text + '请用一句话回答。')
  assert.deepEqual(calls.map(items => items.map(item => [item.source, item.text])), [
    [['forum', '集合地点是北门。']], [['forum', '集合时间是九点。']],
  ])
})

test('a terse correction keeps an open-ended field ahead of the old document until expiry', async t => {
  const { app, forum, ask, calls } = await chatSetup(t)
  const topic = '松灯渡轮', question = '松灯渡轮末班船？'
  await app.handle('a', 'save-document', { name: '旧时刻表.md', topic, text: '末班船是20:40。' })
  const { id } = await forum({ op: 'post', topic, title: '冬季调班', text: '以新安排为准' })
  await forum({ op: 'confirm', id, text: '末班船是19:30。' })
  assert.match((await ask(question)).text, /19:30/)
  await forum({ op: 'correct', id, text: '改到18:50。' })
  const { trace } = await ask(question)
  assert.deepEqual(trace.pieces.map(p => [p.source, p.postId, p.revision, p.text, p.sent]),
    [['forum', id, 2, '改到18:50。', false]])
  assert.equal(calls.length, 0)
  await ask(question + '请用一句话回答。')
  assert.deepEqual(calls.map(items => items.map(p => [p.postId, p.revision, p.text])), [[[id, 2, '改到18:50。']]])
  await forum({ op: 'expire', id })
  assert.match((await ask(question)).text, /过期/)
  assert.equal(calls.length, 1)
})

test('an inherited label stays in its legacy owner and answer chain, never copying a retired value', async t => {
  const { db, forum, create, reopen } = setup(t)
  const id = create('修订'), other = create('另一个账号', 'b')
  const insert = db.prepare(`INSERT INTO forum_conclusions VALUES (?, 1, ?, '海风影展', ?, '', 1000, NULL, NULL)`)
  insert.run(id, 'a', '海风影展的底片规格：旧规格。')
  insert.run(other, 'b', '银幕材质：旧材质。')
  forum.change('a', { op: 'correct', id, text: '改用中画幅。' })
  forum.change('a', { op: 'correct', id, text: '改用大画幅。' })
  forum.change('b', { op: 'correct', id: other, text: '换成白幕。' })
  const reader = reopen()
  const query = '海风影展 底片规格'
  assert.deepEqual((await reader.evidence('a', query)).map(p => [p.revision, p.text]), [[3, '改用大画幅。']])
  assert.deepEqual(await reader.evidence('b', query), [])
  for (const q of ['旧规格', '中画幅', '银幕材质']) assert.deepEqual(await reader.evidence('a', q), [])
  forum.change('a', { op: 'correct', id, text: '放映制式是数字。' })
  forum.change('a', { op: 'correct', id, text: '改成胶片。' })
  assert.deepEqual(await reader.evidence('a', query), [])
  assert.deepEqual((await reader.evidence('a', '放映制式')).map(p => p.text), ['改成胶片。'])
  forum.change('a', { op: 'correct', id, text: '音轨是单声道，画幅是宽屏。' })
  forum.change('a', { op: 'correct', id, text: '以现场为准。' })
  for (const q of ['音轨', '画幅', '放映制式']) assert.deepEqual(await reader.evidence('a', q), [])
})
