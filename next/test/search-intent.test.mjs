import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

async function house(t) {
  const db = new DatabaseSync(':memory:')
  const queries = [], prompts = []
  const profile = id => ({ webToken: 'synthetic-test-owner-' + id, models: { stub: {} },
    defaultModel: 'stub', search: { baseUrl: 'https://search.invalid', auto: true } })
  const app = await compose(db, { life: false, users: { me: profile('me'), other: profile('other') } }, {
    generate(_, input) {
      prompts.push(input)
      return input.sources ? input.sources[0].title + ' [1]' : '普通回答'
    },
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
  return { app, ask, forum, queries, prompts }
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

test('conversation, past statements and local-only requests never start a search', async t => {
  const { ask, queries } = await house(t)
  for (const text of ['你最近有什么进展？', '他最近有什么新消息吗？', '天气不错今天开心吗？',
    '今天天气好得让人想睡觉呢', '刚才聊的东西最近有什么进展？', '今天聊聊版本控制是什么？',
    '今天不想看新闻', '昨天看了个好玩的新闻', '最近在看论文', '昨天刚看完论文',
    '今天适合聊聊价格吗？', 'Can we chat about the latest news sometime?',
    'I read the latest news last night.', 'The latest version looks nice!', 'I love the latest release.']) {
    assert.equal(await ask(text), '普通回答', text)
  }
  for (const text of ['不要外查 BotKit 最近有什么进展？', '免联网查一下 BotKit 最近有什么进展？',
    '请在本地资料里查 BotKit 最新版本是多少？', '别把内容发到外面 BotKit 最近有什么进展？'])
    await ask(text)
  assert.deepEqual(queries, [])
})

test('each subject in a request is checked against current and historical private material', async t => {
  const { app, ask, forum, queries } = await house(t)
  const { id } = await forum({ op: 'post', topic: '盛夏计划', title: '代号', text: '早期方案' })
  await forum({ op: 'confirm', id, text: '项目代号是微风廊桥。' })
  await forum({ op: 'correct', id, text: '项目代号是星潮玉兰。' })
  await forum({ op: 'reply', id, text: '备用代号是浮月南桥。' })
  await forum({ op: 'reply', id, text: '旧称是白芷。' })
  await app.handle('me', 'save-document', { name: '蓝田.md', topic: '蓝田活动', text: '旧称是冬日朗读。' })
  await ask('/记住 GreenTea 内测版本=青空岛')
  for (const text of ['帮我搜一下 BotKit 和星潮玉兰最近的消息', '请查查微风廊桥最近有什么进展？',
    '想了解星潮玉兰最近有什么进展？', '你知道星潮玉兰最近有什么进展吗？', '你知道白芷最近有什么进展吗？',
    'Please check the latest release of 星潮玉兰.', '浮月南桥最新版本是多少？',
    'GreenTea内测最近有什么进展？', 'GreenTea内测的 latest version 是哪个？', '帮我查一下冬日朗读是什么']) {
    await ask(text)
    assert.deepEqual(queries, [], text)
  }
  const publicQuestions = ['请联网查一下 BotKit 的近况', '帮我在线检索 Agent V 的官方文档',
    'Please search for Agent V', '帮我搜一下 BotKit 和布谷南桥最近的消息']
  for (const text of publicQuestions) await ask(text)
  assert.deepEqual(queries, publicQuestions)
})

test('an explicit search, automatic lookup and direct chat preserve distinct payloads', async t => {
  const { app, ask, queries, prompts } = await house(t)
  await ask('之前的私人备注是蓝鲸折页')
  const text = '帮我查一下 Agent V 是什么'
  await ask(text)
  assert.deepEqual(queries, [text])
  assert.doesNotMatch(JSON.stringify(prompts.at(-1)), /蓝鲸折页/)
  await app.handle('me', 'search-auto', { enabled: false })
  await ask(text)
  await ask('/搜索 公开关键词')
  assert.equal(prompts.length, 2)
  const raw = '  /搜索  保留原文  '
  await ask(raw, true)
  assert.deepEqual(queries, [text, '公开关键词'])
  assert.deepEqual(Object.keys(prompts.at(-1)).sort(), ['signal', 'text'])
  assert.equal(prompts.at(-1).text, raw)
})
