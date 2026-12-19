import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createSources } from '../knowledge/sources.mjs'

async function house(t, auto = true) {
  const db = new DatabaseSync(':memory:')
  const queries = []
  const me = { knowledge: {}, search: { baseUrl: 'https://search.invalid', auto } }
  const app = await compose(db, { life: false, users: { me } }, {
    async fetchImpl(url) {
      queries.push(new URL(url).searchParams.get('q'))
      return Response.json({ results: [{ title: '公开来源', url: 'https://example.org', content: '模拟摘要' }] })
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  const save = version => app.handle('me', 'save-document', {
    name: '设置.md', topic: '星湖', text: '# 星湖\n端口是 8123\n版本是 ' + version,
  })
  await save('3.0')
  const chat = async text => (await app.handle('me', 'chat', { role: 'gpt', text })).reply
  return { chat, save, queries }
}

test('short follow-ups reuse the private subject and reread the current document', async t => {
  const { chat, save, queries } = await house(t)
  assert.match(await chat('星湖端口是多少？'), /8123/)
  await save('3.1')
  assert.match(await chat('版本呢？'), /版本是 3\.1/)
  assert.match(await chat('那端口呢？'), /8123/)
  assert.match(await chat('那现在用哪个版本？'), /版本是 3\.1/)
  assert.match(await chat('现在用哪个版本？'), /版本是 3\.1/)
  assert.match(await chat('最新版本呢？'), /版本是 3\.1/)
  assert.match(await chat('最新价格呢？'), /没有匹配/)
  assert.deepEqual(queries, [])
  assert.match(await chat('那今天美元汇率是多少？'), /模拟摘要/)
  assert.deepEqual(queries, ['那今天美元汇率是多少？'])
})

test('polite questions keep subject and attribute while missing private facts stay local', async t => {
  const { chat, queries } = await house(t)
  for (const question of ['能告诉我星湖的端口是多少吗？', '麻烦帮我查一下星湖的端口',
    '可以告诉我星湖目前的端口吗？', '请帮我查询一下星湖的端口']) {
    assert.match(await chat(question), /8123/)
  }
  assert.match(await chat('请问星湖的最新报价是多少？'), /没有匹配/)
  assert.deepEqual(queries, [])
})

test('fresh public questions check once each without forwarding earlier material or edits', async t => {
  const { chat, queries } = await house(t)
  await chat('星湖端口是多少？')
  const questions = ['那明天香港的天气呢？', '明天香港要带伞吗？', '今天有什么新消息',
    '帮我查一下最新的 Node.js 版本', '周末澳门会下雨吗？', '今日汇率']
  for (const question of questions) assert.match(await chat(question), /模拟摘要/)
  for (const text of ['请帮我翻译“明天香港要带伞吗？”', '可以帮我改写“今天有什么新消息”吗？',
    '请帮我把星湖最新版本改成大写', '今天晚上一起喝茶吧', '版本控制是什么？', '今天天气真好',
    '我明天要带伞', 'Please rewrite "latest release" in Chinese']) {
    assert.doesNotMatch(await chat(text), /模拟摘要|个人资料|没有匹配/)
  }
  assert.deepEqual(queries, questions)
})

test('freshness detection never enables automatic search by itself', async t => {
  const { chat, queries } = await house(t, false)
  assert.match(await chat('明天香港要带伞吗？'), /搜索/)
  assert.deepEqual(queries, [])
})

test('copies across files leave room for a conflicting snippet and cite the newest copy', async () => {
  const docs = ['端口是 9345', '端口是 8123', '端口是  ８１２３', '端口是 8123']
    .map((text, i) => ({ file: i + '.md', topic: '星湖', text, updatedAt: i }))
  for (const files of [docs, docs.toReversed()]) {
    const hits = await createSources()('星湖端口是多少？', files)
    assert.deepEqual(hits.map(h => [h.text, h.file]), [['端口是 8123', '3.md'], ['端口是 9345', '0.md']])
  }
})
