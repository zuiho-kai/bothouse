import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function house(t) {
  const db = new DatabaseSync(':memory:')
  const queries = []
  const profile = id => ({ webToken: 'synthetic-test-owner-' + id, models: { stub: {} },
    defaultModel: 'stub', search: { baseUrl: 'https://search.invalid', auto: true } })
  const app = await compose(db, { life: false, users: { me: profile('me'), other: profile('other') } }, {
    generate: (_, input) => input.sources ? input.sources[0].title + ' [1]' : '普通回答',
    fetchImpl(url) {
      const request = new URL(url)
      assert.equal(request.origin, 'https://search.invalid')
      queries.push(request.searchParams.get('q'))
      return Response.json({ results: [{ title: '公开结果', url: 'https://source.invalid', content: '模拟摘要' }] })
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  const ask = async (text, direct = false) => (await app.handle('me', 'chat', { role: 'gpt', text, direct })).reply
  const forum = body => app.handle('me', 'forum', body)
  return { app, ask, forum, queries }
}

const requests = ['昨天 BotKit 发了什么版本？', '帮我搜一下 BotKit 最近的消息', '帮我查一下 Agent V 是什么']

test('configured automatic search receives only the original public question, once', async t => {
  const { ask, queries } = await house(t)
  await ask('刚才聊的是私人话题')
  for (const text of requests) await ask(text)
  assert.deepEqual(queries, requests)
})

test('changing the attribute of a remembered project cannot turn it into a public search', async t => {
  const { ask, queries } = await house(t)
  await ask('/记住 青叶内测版本=蓝蓝岛')
  for (const text of ['青叶内测现在新版发布了吗？', '青叶内测最近有什么进展？', '最近青叶内测还有什么重要进展？',
    '帮我查一下青叶内测是什么', '昨天青叶内测发了什么版本？', '帮我搜一下蓝蓝岛最近的消息']) {
    await ask(text)
    assert.deepEqual(queries, [], text)
  }
  await ask(requests[1])
  assert.deepEqual(queries, [requests[1]])
})

test('names in forum text stay private even when the topic is absent from the question', async t => {
  const { ask, forum, queries } = await house(t)
  const { id } = await forum({ op: 'post', topic: '盛夏计划', title: '代号', text: '讨论中' })
  await forum({ op: 'confirm', id, text: '项目代号是微风廊桥。' })
  for (const text of ['微风廊桥最新版本是多少？', '帮我查一下微风廊桥是什么', '昨天微风廊桥发了什么版本？',
    '微风 廊桥最近还有哪些重要进展？']) {
    await ask(text)
    assert.deepEqual(queries, [], text)
  }
  await forum({ op: 'expire', id })
  await ask('帮我搜一下微风廊桥最近的消息')
  assert.deepEqual(queries, [])
  await ask(requests[2])
  assert.deepEqual(queries, [requests[2]])
})

test('local checks respect owner and role boundaries and whole English names', async t => {
  const { app, ask, forum, queries } = await house(t)
  await ask('/记住 Blue price=合约价')
  const mine = 'What is the latest version of Blue?'
  const other = 'What is the latest version of Bluebird?'
  await ask(mine)
  await ask(other)
  assert.deepEqual(queries, [other])
  await app.handle('me', 'chat', { role: 'claude', text: mine })
  await forum({ op: 'post', topic: '盛夏计划', title: '代号', text: '项目代号是微风廊桥。' })
  const shared = '微风廊桥最新版本是多少？'
  await app.handle('me', 'chat', { role: 'claude', text: shared })
  assert.deepEqual(queries, [other, mine])
  await app.handle('other', 'chat', { role: 'gpt', text: shared })
  assert.deepEqual(queries, [other, mine, shared])
})

test('edits, local fields, direct messages and explicit opt-out remain local', async t => {
  const { app, ask, queries } = await house(t)
  for (const text of ['帮我翻译“昨天 BotKit 发了什么版本？”', '帮我查一下集合地点是什么',
    '帮我查一下刚才的回复是什么', '帮我查一下内部代号是什么', '只在本地查昨天 BotKit 发了什么版本？',
    'Agent V 是什么？', '昨天我发了一条消息。']) await ask(text)
  for (const text of requests) await ask(text, true)
  await app.handle('me', 'search-auto', { enabled: false })
  for (const text of requests) await ask(text)
  assert.deepEqual(queries, [])
  await ask('/搜索 公开关键词')
  assert.deepEqual(queries, ['公开关键词'])
})
