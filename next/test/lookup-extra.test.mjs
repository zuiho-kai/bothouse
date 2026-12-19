import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createLibrary } from '../knowledge/library.mjs'
import { citations, createLookup } from '../knowledge/lookup.mjs'
import { createSources } from '../knowledge/sources.mjs'

test('a question about a field finds a line inside a differently titled note and follows the right edition', async () => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db, () => 1000)
  const lookup = createLookup({}, undefined, { library, owner: 'me' })
  const save = (owner, place) => library.put(owner, {
    name: '日程.md', topic: '海风影展', text: '# 出行\n集合地点是' + place + '。\n集合时间是八点。\n无关字段不进入回答。',
  })
  save('other', '另一个用户的住址')
  const original = save('me', '东门售票处')
  const hit = await lookup('集合地点是什么？')
  assert.deepEqual(hit.items, [
    { source: 'library', id: original.id, file: '日程.md', line: 2, text: '集合地点是东门售票处。', updatedAt: 1000 },
  ])
  assert.equal(hit.raw, false)
  assert.equal(hit.focus.topic, '海风影展')
  save('me', '北门大厅')
  const next = await lookup('那现在呢？', undefined, hit.focus)
  assert.deepEqual(next.items.map(i => i.text), ['集合地点是北门大厅。'])
  assert.deepEqual((await lookup('那集合时间呢？', undefined, next.focus)).items.map(i => i.text), ['集合时间是八点。'])
  for (const query of ['我们在哪里集合？', '集合地点在哪儿？', '集合地点在哪里？', '海风影展的集合地点在哪里？'])
    assert.deepEqual((await lookup(query)).items.map(i => i.line), [2], query)
  assert.equal(await lookup('天文馆的集合地点是什么？'), undefined)
  library.remove('me', original.id)
  assert.deepEqual((await lookup('那现在呢？', undefined, hit.focus)).items, [])
})

test('simple conversation, edits and general questions do not read document bodies or trigger confirmation searches', () => {
  const matchTopic = (_, query) => query.includes('影展') ? '影展' : undefined
  const library = { matchTopic, list: assert.fail, documents: assert.fail }
  const forum = { matchTopic, evidence: assert.fail }
  const lookup = createLookup({ search: { publicAuto: true } }, undefined, {
    owner: 'me', library, forum, publicSearch: assert.fail,
  })
  for (const text of ['你好', '在吗？', '你是谁？', '聊聊吧', '今天看影展真开心', '我喜欢影展',
    '版本控制是什么？', '可以帮我改写“影展最新消息”吗？', '请把集合地点翻译成英文', '把影展最新版本改成大写',
    '今天天气真好', '我喜欢这个影展的安排', '那现在端口是多少？', '请润色这段话', '/查 集合地点', '请帮我写一首关于影展的诗']) {
    assert.equal(lookup(text), undefined, text)
  }
})

test('forum evidence takes precedence, manual channels stay distinct and later turns read current confirmations', async () => {
  using db = new DatabaseSync(':memory:')
  const library = createLibrary(db)
  library.put('alice', { name: '星湖.md', text: '端口是 8123' })
  const find = createSources()
  let revision = 1
  const forum = {
    matchTopic: (_, query) => query.includes('星湖') ? '星湖' : undefined,
    async evidence(owner, query) {
      assert.equal(owner, 'alice')
      const rows = await find(query, [{ file: '星湖.txt', updatedAt: 1000, text: '端口是 ' + (revision === 1 ? '9345' : '9700') }])
      return rows.map(row => ({ ...row, source: 'forum', file: '论坛 · 星湖', postId: 'post', revision }))
    },
  }
  const lookup = createLookup({ search: { publicAuto: true } }, undefined, {
    owner: 'alice', library, forum, publicSearch: assert.fail,
  })
  const hit = await lookup('星湖端口是多少？')
  assert.deepEqual(hit.items.map(i => i.text), ['端口是 9345'])
  assert.equal(hit.items[0].source, 'forum')
  assert.equal(hit.items[0].postId, 'post')
  assert.equal(hit.focus.topic, '星湖')
  assert.match(citations(hit.items), /论坛.*星湖.*[v版]1/)
  revision++
  const follow = await lookup('那现在呢？', undefined, hit.focus)
  assert.deepEqual(follow.items.map(i => i.text), ['端口是 9700'])
  assert.equal(follow.items[0].revision, 2)
  const raw = await lookup('/论坛 星湖')
  assert.equal(raw.raw, true)
  assert.equal(raw.items[0].source, 'forum')
  assert.deepEqual((await lookup('/资料 星湖')).items.map(i => i.text), ['端口是 8123'])
  assert.deepEqual((await lookup('/论坛 星湖价格')).items, [])
})

test('a private topic with no confirmation and its follow-up never leave the machine', async () => {
  const forum = {
    matchTopic: (owner, query) => owner === 'me' && query.includes('私自建') ? '私自建' : undefined,
    evidence: async () => [],
  }
  const lookup = createLookup({ search: { publicAuto: true } }, undefined, { owner: 'me', forum, publicSearch: assert.fail })
  const first = await lookup('私自建最新版本是多少？')
  assert.deepEqual(first.items, [])
  assert.deepEqual((await lookup('最新价格呢？', undefined, first.focus)).items, [])
  assert.deepEqual((await lookup('/论坛 私自建')).items, [])
})

test('manual public search uses only the supplied keywords and signal, automatic public search requires its own opt-in', async t => {
  const profile = { search: { auto: true } }
  const sample = [{ title: '公告', text: '公开信息', url: 'https://example.test/', publishedAt: null }]
  const publicSearch = t.mock.fn(async () => sample)
  const signal = new AbortController().signal
  const lookup = createLookup(profile, assert.fail, { owner: 'me', publicSearch })
  const manual = await lookup('/搜索 公开关键词', signal, { topic: '私人项目', query: '保密' })
  assert.equal(manual.raw, true)
  assert.deepEqual(manual.items, sample)
  const question = '今天香港天气怎么样？'
  assert.throws(() => lookup(question), /搜索/)
  assert.equal(publicSearch.mock.callCount(), 1)
  profile.search.publicAuto = true
  assert.equal((await lookup(question, signal)).raw, false)
  profile.search.publicAuto = false
  assert.throws(() => lookup(question), /搜索/)
  assert.deepEqual(publicSearch.mock.calls.map(c => c.arguments), [['public', '公开关键词', signal], ['public', question, signal]])
  assert.throws(() => createLookup({})(question), /没有配置联网搜索/)
  assert.throws(() => lookup('/搜索'), /查询内容/)
})

test('automatic public search never forwards a private current question or a request to stay offline', async t => {
  const publicSearch = t.mock.fn(async () => [])
  const lookup = createLookup({ search: { publicAuto: true } }, undefined, { publicSearch })
  for (const text of ['我公司内部最新报价是多少？', '请不要联网，今天的汇率是多少？', 'API Key 为 secret，最新版本是什么？']) {
    assert.throws(() => lookup(text), /搜索|公开/)
  }
  assert.equal(publicSearch.mock.callCount(), 0)
})
