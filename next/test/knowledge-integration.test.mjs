import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { buildMessages } from '../adapters/models.mjs'

const place = '海风影展的集合地点是什么？'

async function house(t, beforeReply) {
  const db = new DatabaseSync(':memory:')
  const calls = [], queries = []
  const profile = id => ({ webToken: 'synthetic-test-owner-' + id, defaultModel: 'stub', legacyIntake:true,
    models: { stub: {} }, search: { baseUrl: 'https://search.invalid', auto: true } })
  const app = await compose(db, { life: false, users: { a: profile('a'), b: profile('b') } }, {
    async generate(_, input) {
      calls.push(buildMessages(input))
      if (beforeReply) await beforeReply()
      if (input.sources) return input.sources[0].text + ' [1]'
      return input.facts?.[0]?.value ?? '普通回答'
    },
    async fetchImpl(url) {
      queries.push(new URL(url).searchParams.get('q'))
      return Response.json({ results: [{ title: '公开资料', url: 'https://example.invalid/', content: '搜索摘要' }] })
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  const ask = async (text, role = 'gpt', owner = 'a', direct = false) => {
    await app.handle(owner, 'chat', { text, role, direct })
    return app.state(owner, role).messages.at(-1)
  }
  async function localClaim(text, postId, revision, answer, role = 'gpt') {
    const before = calls.length, searches = queries.length
    const reply = await ask(text, role)
    assert.equal(calls.length, before, text)
    assert.equal(queries.length, searches, text)
    assert.equal(reply.trace.mode, 'local', text)
    assert.equal(reply.trace.engine, undefined)
    const [piece, ...others] = reply.trace.pieces
    assert.equal(piece.source, 'forum')
    assert.equal(piece.postId, postId)
    assert.equal(piece.revision, revision)
    assert.equal(piece.sent, false)
    assert.equal(piece.text, answer)
    assert.ok(others.every(p => p.source === 'fact' && !p.sent))
    assert.equal(reply.text.split('\n')[0], answer + ' [1]', text)
    assert.ok(reply.text.includes('[1] ' + piece.file + ' · v' + revision + ' · '))
    return reply
  }
  const save = (location = '东门售票处') => app.handle('a', 'save-document', {
    name: '出行.md', topic: '海风影展', text: '# 海风影展\n集合地点是' + location + '。\n集合时间是九点。',
  })
  const forum = body => app.handle('a', 'forum', body)
  return { app, ask, localClaim, save, forum, calls, queries }
}

test('answer format requests do not change the search query or lose the original prompt', async t => {
  const {ask, save, forum, calls} = await house(t)
  await save()
  const {id} = await forum({op:'post',topic:'海风影展',title:'新入口',text:'维护中'})
  await forum({op:'confirm',id,text:'集合地点是北门大厅。'})
  const question = place+'请用一句话回答。'
  const reply = await ask(question)
  assert.equal(calls.length, 1)
  assert.equal(reply.trace.mode, 'model')
  assert.equal(reply.trace.pieces[0].sent, true)
  assert.equal(reply.trace.pieces[0].postId,id)
  assert.match(calls[0][0].content, /北门大厅/)
  assert.equal(calls.at(-1).at(-1).content,question)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /东门/)
})

test('raw forum quotes keep their prefix, while answering from multiple conclusions still calls the model', async t => {
  const { ask, forum, calls, queries } = await house(t)
  const topic = '海风影展'
  for (const text of ['集合地点是北门大厅。', '集合时间是九点。']) {
    const { id } = await forum({ op: 'post', topic, title: '行程', text: '未确认旧稿' })
    await forum({ op: 'confirm', id, text })
  }
  const raw = await ask('/论坛 海风影展 集合地点')
  assert.equal(raw.text.split('\n')[0], '[1] 集合地点是北门大厅。')
  assert.equal(raw.trace.mode, 'local')
  assert.equal(raw.trace.pieces[0].sent, false)
  assert.equal(calls.length, 0)
  const reply = await ask('海风影展？')
  assert.equal(calls.length, 1)
  assert.equal(reply.trace.mode, 'model')
  assert.deepEqual(reply.trace.pieces.map(p => [p.source, p.sent]), [['forum', true], ['forum', true]])
  assert.match(calls[0][0].content, /北门大厅/)
  assert.match(calls[0][0].content, /九点/)
  assert.doesNotMatch(calls[0][0].content, /未确认旧稿/)
  assert.deepEqual(queries, [])
})

test('automatic search keeps refusal, private terms and personal clauses local, including a time inside a key', async t => {
  const { app, ask, calls, queries, save } = await house(t)
  await save()
  await ask('/记住 青鹭计划价格=3900元')
  await ask('/记住 住址=蓝杉苑8栋')
  await ask('/记住 Bluebird price=synthetic')
  for (const text of ['只在本地查今天美元汇率是多少？', '不要搜索今天美元汇率是多少？', '不联网查今天美元汇率是多少？',
    '请不要在网上查青鹭计划最新价格是多少？', '青鹭计划今天的价格是多少？', '青鹭计划的最新价格是多少？',
    '青鹭计划今天的最新价格是多少？', '青鹭计划今天最新的价格是多少？', '青鹭计划现在的报价是多少？',
    'Please use only local notes for the latest version of ProjectBlue.', 'Latest version of ProjectBlue, offline only.',
    'What is the current price of Bluebird?', 'Bluebird current price', "What's Bluebird's current price?",
    'Please check the current price of Bluebird.',
    'What is our latest release?',
    '蓝杉苑8栋明天会下雨吗？', '我住在蓝杉苑8栋，明天会下雨吗？', '海风 影展的最新价格是多少？']) {
    await ask(text)
    assert.deepEqual(queries, [], text)
  }
  assert.equal(calls.length, 0)
  const q = '今天美元汇率是多少？'
  const english = 'What is the latest version of Node.js?'
  await ask(q)
  await ask(english)
  assert.deepEqual(queries, [q, english])
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /青鹭|海风|蓝杉/)
  await app.handle('a', 'search-auto', { enabled: false })
  await ask('今天美元汇率是多少？')
  await ask('/搜索 公开关键词')
  assert.deepEqual(queries, [q, english, '公开关键词'])
  assert.equal(calls.length, 2)
})

test('drafting with a named field reopens only that evidence, without extra model calls or public searches', async t => {
  const { ask, save, forum, calls, queries } = await house(t)
  await save()
  const { id } = await forum({ op: 'post', title: '校正', topic: '海风影展', text: '未确认的西门' })
  await forum({ op: 'confirm', id, text: '集合地点是北门。' })
  await ask('/记住 海风影展集合地点=旧私约')
  for (const text of ['请给参加海风影展的人写一句包含集合地点的提醒。', '把海风影展的集合地点写进给同事的提醒里。',
    '给海风影展负责人写一句包含集合地点的提醒。', '把海风影展集合地点写进给联系人的短信。',
    '能不能帮我写一句带上海风影展集合地点的提醒？', '写一封包含海风影展集合地点的邮件。']) {
    const before = calls.length
    const reply = await ask(text)
    assert.equal(calls.length, before + 1)
    assert.equal(reply.trace?.pieces[0]?.source, 'forum', text)
    assert.match(calls.at(-1)[0].content, /北门/)
    assert.equal(calls.at(-1).at(-1).content, text)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /东门|西门|九点|旧私约/)
  }
  await forum({ op: 'correct', id, text: '集合地点是南门。' })
  await ask('写一封包含海风影展集合地点的邮件。', 'claude')
  assert.match(calls.at(-1)[0].content, /南门/)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /北门|东门|旧私约/)
  await ask('请写一封不包含海风影展集合地点的通知。')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /南门|北门|东门|旧私约/)
  const before = calls.length
  await forum({ op: 'expire', id })
  assert.match((await ask('写一封包含海风影展集合地点的邮件。', 'claude')).text, /过期/)
  assert.equal(calls.length, before)
  assert.deepEqual(queries, [])
})

test('a draft can request an English field, while quoted edits and direct text stay untouched', async t => {
  const { ask, app, calls, queries } = await house(t)
  await app.handle('a', 'save-document', {
    name: 'note.md', topic: 'FilmFest', text: 'Meeting point: Main gate\nMeeting time: 10 am',
  })
  const draft = 'Write a reminder to the FilmFest contact including the meeting point.'
  await ask(draft)
  assert.match(calls.at(-1)[0].content, /Main gate/)
  assert.doesNotMatch(calls.at(-1)[0].content, /10 am/)
  for (const text of ['Rewrite "Write a reminder including the meeting point for FilmFest."',
    'Translate the FilmFest meeting point into English.', '写一首关于 FilmFest 的诗。',
    '请润色“把 FilmFest meeting point 写进通知”。', 'Write a FilmFest reminder without the meeting point.']) {
    const before = calls.length
    await ask(text)
    assert.equal(calls.length, before + 1)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /Main gate|10 am/)
  }
  await ask(draft, 'gpt', 'a', true)
  assert.deepEqual(calls.at(-1), [{ role: 'user', content: draft }])
  assert.deepEqual(queries, [])
})

test('the next question reopens the right field, and only identical current evidence reuses the answer', async t => {
  const { ask, save, calls } = await house(t)
  await save()
  const first = await ask(place)
  assert.equal(first.trace.mode, 'model')
  assert.equal(first.trace.pieces[0].line, 2)
  assert.equal(first.trace.pieces[0].cited, true)
  assert.equal(first.trace.pieces[0].sent, true)
  const second = await ask(place)
  assert.equal(second.trace.mode, 'reuse')
  assert.equal(second.trace.pieces[0].sent, false)
  assert.equal(second.trace.pieces[0].cited, true)
  assert.equal(calls.length, 1)
  await save('南门')
  assert.match((await ask(place)).text, /南门/)
  assert.equal(calls.length, 2)
  for (const q of ['海风影展在哪里集合？', '我们在哪集合？', '改到哪里了？'])
    assert.match((await ask(q)).text, /南门/, q)
  for (const q of ['那几点见？', '海风影展几点集合？', '我们什么时候集合？'])
    assert.match((await ask(q)).text, /九点/, q)
  assert.doesNotMatch(JSON.stringify(calls.slice(1)), /东门/)
})

test('a missing field still shows the current personal version locally and does not cross residents or owners', async t => {
  const { ask, save, calls } = await house(t)
  await save()
  await ask('/记住 海风影展联系人=小甲')
  const q = '海风影展的联系人是谁？'
  const original = await ask(q)
  assert.match(original.text, /个人约定.*\n海风影展联系人.*小甲/)
  assert.deepEqual(original.evidence, [{ key: '海风影展联系人', version: 1 }])
  assert.deepEqual(original.trace.pieces, [
    { source: 'fact', fact: '海风影展联系人', version: 1, sent: false, reused: false },
  ])
  assert.match((await ask('上次的约定呢？')).text, /小甲/)
  await ask('把海风影展联系人改成小乙')
  const updated = await ask(q)
  assert.match(updated.text, /小乙（v2）/)
  assert.doesNotMatch(updated.text, /小甲/)
  assert.doesNotMatch((await ask(q, 'claude')).text, /小甲|小乙/)
  await ask('/忘记 海风影展联系人')
  assert.equal((await ask(q)).trace.pieces.length, 0)
  assert.equal(calls.length, 0)
  await ask(q, 'gpt', 'b')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /小甲|小乙|东门/)
})

test('confirmed corrections are shared, an expired field cannot silently bring back an older note', async t => {
  const { ask, localClaim, save, calls, forum } = await house(t)
  await ask('/记住 海风影展集合地点=西门')
  await ask(place)
  assert.match(JSON.stringify(calls.at(-1)), /西门/)
  await save()
  const { id } = await forum({ op: 'post', title: '新安排', topic: '海风影展', text: '未核实的中庭' })
  await forum({ op: 'confirm', id, text: '集合地点是北门大厅。' })
  const confirmed = await localClaim(place, id, 1, '集合地点是北门大厅。')
  assert.match(confirmed.text, /北门大厅[\s\S]*西门/)
  assert.deepEqual(confirmed.trace.pieces.map(p => [p.source, p.sent]), [['forum', false], ['fact', false]])
  const translated = await ask('把刚才的集合地点翻译成英文')
  assert.equal(calls.length, 2)
  assert.equal(translated.trace.pieces[0].sent, true)
  assert.match(JSON.stringify(calls.at(-1)), /北门大厅/)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /西门|中庭|东门/)
  await forum({ op: 'correct', id, text: '集合地点是南门。' })
  const revised = await localClaim(place, id, 2, '集合地点是南门。', 'claude')
  assert.doesNotMatch(revised.text, /西门|北门|东门/)
  assert.match(revised.text, /南门/)
  await forum({ op: 'expire', id })
  const count = calls.length
  for (const q of [place, '我们在哪里集合？', '/论坛 海风影展 集合地点']) {
    const expired = await ask(q, 'claude')
    assert.match(expired.text, /过期/)
    assert.doesNotMatch(expired.text, /西门|东门|南门|北门|中庭/)
    assert.deepEqual(expired.trace.pieces, [])
  }
  assert.match((await ask('/资料 海风影展 集合地点')).text, /东门/)
  assert.equal(calls.length, count)
  assert.match((await ask('海风影展的集合时间是几点？')).text, /九点/)
})

async function movedMeeting(t) {
  const h = await house(t)
  await h.save()
  const { id } = await h.forum({ op: 'post', topic: '海风影展', title: '出行', text: '待定' })
  await h.forum({ op: 'confirm', id, text: '集合地点是东门售票处。' })
  await h.forum({ op: 'correct', id, text: '集合地点是北门大厅。' })
  return { ...h, id }
}

test('one acknowledgement keeps a recent lookup available without replaying unrelated fact history', async t => {
  const { ask, localClaim, calls, queries, forum } = await house(t)
  await ask('/记住 集合地点=旧站台', 'claude')
  assert.match((await ask('集合地点在哪？', 'claude')).text, /旧站台/)
  const { id } = await forum({ op: 'post', topic: '海风影展', title: '集合', text: '待确认' })
  await forum({ op: 'confirm', id, text: '集合地点是东门。' })
  await localClaim(place, id, 1, '集合地点是东门。', 'claude')
  await forum({ op: 'correct', id, text: '集合地点是北门大厅。' })
  await localClaim('你刚才说的是哪个门？', id, 2, '集合地点是北门大厅。', 'claude')
  await ask('谢谢', 'claude')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /旧站台|东门|北门大厅/)
  const follow = await localClaim('那集合地点呢？', id, 2, '集合地点是北门大厅。', 'claude')
  assert.doesNotMatch(JSON.stringify(follow), /旧站台|东门|谢谢/)
  await ask('把刚才的集合地点翻译成英文', 'claude')
  assert.match(calls.at(-1)[0].content, /北门大厅/)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /旧站台|东门|谢谢/)
  await ask('好的！', 'claude')
  await forum({ op: 'expire', id })
  const count = calls.length
  const expired = await ask('那集合地点呢？', 'claude')
  assert.match(expired.text, /过期/)
  assert.doesNotMatch(expired.text, /旧站台|东门|北门/)
  assert.equal(calls.length, count)
  assert.match((await ask('/查 集合地点', 'claude')).text, /旧站台/)
  assert.deepEqual(queries, [])
})

test('a change check, repeat or draft reopens the field even when the previous answer was corrected', async t => {
  const { ask, localClaim, calls, forum, id } = await movedMeeting(t)
  const questions = ['集合地点有变吗？', '地点改哪儿了？', '把刚才的地点再说一遍', '能再说一遍吗？',
    '海风影展的集合地点变了吗？']
  for (const text of questions) {
    await localClaim(place, id, 2, '集合地点是北门大厅。')
    const reply = await localClaim(text, id, 2, '集合地点是北门大厅。')
    assert.doesNotMatch(JSON.stringify(reply), /东门|九点/)
  }
  const draft = '帮我写一句带上刚才集合地点的提醒'
  const reply = await ask(draft)
  assert.equal(calls.length, 1)
  assert.equal(reply.trace.pieces[0].revision, 2)
  assert.equal(reply.trace.pieces[0].sent, true)
  assert.match(calls[0][0].content, /北门大厅/)
  assert.doesNotMatch(calls[0][0].content, /东门|九点/)
  assert.equal(calls[0].at(-1).content, draft)
  await ask('谢谢')
  await forum({ op: 'correct', id, text: '改在南门大厅碰头。' })
  await localClaim('能再说一遍吗？', id, 3, '改在南门大厅碰头。')
  await forum({ op: 'expire', id })
  const count = calls.length
  for (const text of [...questions, draft]) assert.match((await ask(text)).text, /过期/, text)
  assert.equal(calls.length, count)
})

test('a meeting follow-up wins over town location only while the meeting is in focus', async t => {
  const { ask, localClaim, calls, id } = await movedMeeting(t)
  await localClaim(place, id, 2, '集合地点是北门大厅。')
  await localClaim('在哪？', id, 2, '集合地点是北门大厅。')
  assert.match((await ask('你在哪？')).text, /在家里/)
  assert.match((await ask('在哪？')).text, /在家里/)
  for (const turns of [['聊点别的'], ['谢谢，聊点别的'], ['谢谢', '好'], ['说个笑话吧']]) {
    await ask(place)
    for (const text of turns) await ask(text)
    assert.doesNotMatch((await ask('那集合地点呢？')).text, /北门大厅|东门/)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /北门大厅|东门/)
  }
  await ask(place)
  await ask('谢谢')
  assert.doesNotMatch((await ask('那集合地点呢？', 'claude')).text, /北门大厅|东门/)
  await localClaim('那集合地点呢？', id, 2, '集合地点是北门大厅。')
})

test('a proposed old address never selects the old note, even after expiry', async t => {
  const { ask, localClaim, calls, forum, id } = await movedMeeting(t)
  const checks = ['海风影展的集合地点是东门售票处，对吗？', '海风影展东门？', '海风影展还在东门吗？',
    '海风影展不是在东门售票处集合吗？', '海风影展还是东门售票处吧？']
  for (const text of checks) {
    const reply = await localClaim(text, id, 2, '集合地点是北门大厅。')
    assert.match(reply.text, /北门大厅.*\[1\][\s\S]*论坛 · 海风影展 · v2/, text)
    assert.doesNotMatch(JSON.stringify(reply), /东门|九点/)
  }
  await forum({ op: 'expire', id })
  const count = calls.length
  for (const text of checks) assert.match((await ask(text)).text, /过期/, text)
  assert.match((await ask('/资料 海风影展 集合地点')).text, /东门售票处/)
  assert.equal(calls.length, count)
  assert.match((await ask('海风影展几点集合？')).text, /九点/)
})

test('address follow-ups reopen the field instead of replaying a matching personal agreement', async t => {
  const { ask, localClaim, calls, forum, id } = await movedMeeting(t)
  await ask('/记住 海风影展集合地点=东门售票处')
  const checks = ['还是东门售票处吗？', '那还是东门售票处吗？', '还是东门吗？', '还是西门吗？', '东门售票处？', '在哪？']
  for (const text of checks) {
    await localClaim('海风影展在哪集合？', id, 2, '集合地点是北门大厅。')
    const reply = await localClaim(text, id, 2, '集合地点是北门大厅。')
    assert.match(reply.text, /另有个人约定[\s\S]*东门售票处/)
    assert.doesNotMatch(JSON.stringify(reply.trace), /东门|西门|九点/)
  }
  await ask('帮我写一句带上刚才集合地点的提醒')
  assert.equal(calls.length, 1)
  assert.match(calls[0][0].content, /北门大厅/)
  assert.doesNotMatch(calls[0][0].content, /东门|西门|九点/)
  await forum({ op: 'expire', id })
  assert.match((await ask('还是东门售票处吗？')).text, /过期/)
  assert.doesNotMatch((await ask('还是东门售票处吗？', 'claude')).text, /北门|东门|过期/)
})

test('offline instructions constrain public lookup without becoming local evidence terms', async t => {
  const { ask, localClaim, queries, id } = await movedMeeting(t)
  for (const text of ['不要联网，海风影展在哪集合？', '只查本地，海风影展还在东门售票处集合吗？',
    '海风影展在哪集合？别联网', '海风影展集合地点？不要联网', '不联网，海风影展集合地点？']) {
    const reply = await localClaim(text, id, 2, '集合地点是北门大厅。')
    assert.doesNotMatch(JSON.stringify(reply), /东门/)
  }
  for (const text of ['不要联网，今天美元汇率是多少？', '今天美元汇率是多少？别联网']) await ask(text)
  assert.deepEqual(queries, [])
})

test('a verification stays inside the named topic and explicit field even when old values overlap', async t => {
  const { ask, localClaim, forum, id } = await movedMeeting(t)
  const posts = []
  for (const [topic, text] of [['海风影展分会', '集合地点是西门广场。'], ['海风影展', '集合时间是十点。']]) {
    const post = await forum({ op: 'post', topic, title: '出行', text: '待定' })
    await forum({ op: 'confirm', id: post.id, text })
    posts.push(post.id)
  }
  await localClaim('海风影展分会的集合地点是东门售票处，对吗？', posts[0], 1, '集合地点是西门广场。')
  const main = await localClaim('海风影展东门？', id, 2, '集合地点是北门大厅。')
  assert.deepEqual(main.trace.pieces.map(p => p.postId), [id])
  assert.doesNotMatch(JSON.stringify(main), /西门广场|十点|东门/)
  const time = await localClaim('那集合时间还是九点吗？', posts[1], 1, '集合时间是十点。')
  assert.doesNotMatch(JSON.stringify(time), /北门|西门|东门|九点/)
  await forum({ op: 'expire', id })
  assert.match((await ask('海风影展东门？')).text, /过期/)
  await localClaim('海风影展分会在哪集合？', posts[0], 1, '集合地点是西门广场。')
  await localClaim('海风影展几点集合？', posts[1], 1, '集合时间是十点。')
})

test('corrections can omit the original field without sending an obsolete note or swallowing a different field', async t => {
  const { ask, localClaim, save, forum, calls, queries } = await house(t)
  await save()
  const { id } = await forum({ op: 'post', title: '新安排', topic: '海风影展', text: '讨论中的南门' })
  await forum({ op: 'confirm', id, text: '集合地点是东门售票处。' })
  await localClaim(place, id, 1, '集合地点是东门售票处。')
  const verify = '海风影展的集合地点是东门售票处吗？'
  for (const text of ['集合地点改为北门大厅。', '改在北门大厅碰头。', '地点改为北门大厅。', '北门大厅。']) {
    const post = await forum({ op: 'correct', id, text })
    for (const q of [place, '海风影展在哪里集合？', verify, '海风影展还是东门售票处吗？']) {
      const reply = await localClaim(q, id, post.revision, text, 'claude')
      assert.doesNotMatch(JSON.stringify(reply), /东门|南门|九点/)
    }
    const before = calls.length
    const prompt = verify + '请用一句话回答。'
    const generated = await ask(prompt, 'claude')
    assert.equal(calls.length, before + 1)
    assert.equal(generated.trace.mode, 'model')
    assert.equal(generated.trace.pieces[0].postId, id)
    assert.equal(generated.trace.pieces[0].revision, post.revision)
    assert.equal(generated.trace.pieces[0].sent, true)
    assert.equal(calls.at(-1).at(-1).content, prompt)
    assert.ok(calls.at(-1)[0].content.includes(text))
    assert.doesNotMatch(calls.at(-1)[0].content, /东门|南门|九点/)
    assert.match((await ask('那几点见？', 'claude')).text, /九点/)
  }
  await forum({ op: 'expire', id })
  const count = calls.length
  for (const q of [place, verify, verify + '请用一句话回答。', '海风影展是东门售票处吗？'])
    assert.match((await ask(q)).text, /过期/, q)
  assert.equal(calls.length, count)
  assert.match((await ask('/资料 海风影展 集合地点')).text, /东门/)
  assert.deepEqual(queries, [])
})

test('an old value is a question, not a constraint on the answer, and only in its own topic', async t => {
  const { ask, localClaim, forum, app, calls } = await house(t)
  const { id } = await forum({ op: 'post', title: '换端口', topic: '星湖', text: '测试 7000' })
  await forum({ op: 'confirm', id, text: '端口是 8311。' })
  await forum({ op: 'correct', id, text: '换成 9001 了。' })
  await app.handle('a', 'save-document', { name: '月湖.md', topic: '月湖', text: '端口是 8311。' })
  const checked = await localClaim('星湖的端口现在是 8311 吗？', id, 2, '换成 9001 了。')
  assert.doesNotMatch(checked.text, /8311|7000/)
  assert.match((await ask('月湖的端口现在是 8311 吗？')).text, /8311/)
  assert.doesNotMatch(calls.at(-1)[0].content, /9001/)
  await ask('星湖的预算是 8311 吗？')
  assert.equal(calls.length, 1)
  assert.match((await ask('/论坛 8311')).text, /没有匹配/)
  for (const q of ['用星湖的端口写一个请求示例', '请按星湖的端口生成一条启动命令']) {
    const before = calls.length
    const reply = await ask(q)
    assert.match(reply.text, /9001/)
    assert.equal(calls.length, before + 1)
    assert.equal(reply.trace.pieces[0].sent, true)
    assert.equal(calls.at(-1).at(-1).content, q)
    assert.doesNotMatch(calls.at(-1)[0].content, /8311|7000/)
  }
  for (const q of ['用星湖的端口写一个请求示例，不要用之前的记录', '翻译“用星湖的端口写一个请求示例”']) {
    await ask(q)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /9001|8311|7000/)
  }
})

test('a group name can begin with an editing verb, while a quoted rewrite and direct input stay single turns', async t => {
  const { ask, calls, queries, save } = await house(t)
  await save()
  await ask('开个校对群，让 stub 讨论海风影展')
  const status = await ask('校对群进度如何？')
  assert.match(status.text, /校对/)
  assert.ok(status.group)
  await ask('开个写作群，让 stub 讨论海风影展')
  assert.ok((await ask('写作群进度如何？')).group)
  assert.equal(calls.length, 0)
  await ask('/记住 安静约定=合成门卡号')
  await ask('安静约定是什么？')
  assert.match(JSON.stringify(calls.at(-1)), /合成门卡号/)
  for (const q of ['翻译“校对群进度如何？”', '把海风影展的集合地点翻译成英文', '今天美元汇率是多少？请翻译成英文。']) {
    const before = calls.length
    await ask(q)
    assert.equal(calls.length, before + 1)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /东门|九点|搜索摘要|合成门卡号/)
  }
  const text = '  海风影展的集合地点是什么？\n'
  await ask(text, 'gpt', 'a', true)
  assert.deepEqual(calls.at(-1), [{ role: 'user', content: text }])
  assert.deepEqual(queries, [])
})

test('new, corrected and expired conclusions invalidate the source answer already in flight', async t => {
  let change
  const { ask, save, forum, calls } = await house(t, () => forum(change))
  await save()
  const { id } = await forum({ op: 'post', title: '新安排', topic: '海风影展', text: '等待核实' })
  for (change of [{ op: 'confirm', id, text: '集合地点是北门。' },
    { op: 'correct', id, text: '集合地点是南门。' }, { op: 'expire', id }]) {
    const question = place + '请用一句话回答。'
    const response = await ask(question)
    assert.equal(calls.at(-1).at(-1).content, question)
    assert.match(calls.at(-1)[0].content, { confirm: /东门/, correct: /北门/, expire: /南门/ }[change.op])
    assert.match(response.text, /丢弃旧回答/)
    assert.doesNotMatch(response.text, /东门|北门|南门/)
    assert.equal(response.trace, undefined)
  }
  assert.equal(calls.length, 3)
})
