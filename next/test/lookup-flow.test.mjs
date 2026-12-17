import assert from 'node:assert/strict'
import test from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { mkdtemp, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { compose } from '../app.mjs'
import { buildMessages } from '../adapters/models.mjs'

const defaultModel = { defaultModel: 'draft', models: { draft: {} } }

async function open(t, profile, results = []) {
  const db = new DatabaseSync(':memory:')
  const queries = [], calls = []
  const app = await compose(db, { users: { me: profile } }, {
    fetchImpl: async url => {
      queries.push(new URL(url).searchParams.get('q'))
      return Response.json({ results })
    },
    generate: (_, input) => {
      calls.push(buildMessages(input))
      return '回答 [1]'
    },
  })
  app.start()
  t.after(async () => { await app.stop(); db.close() })
  return { calls, queries, app, chat: async (text, extra) =>
    (await app.handle('me', 'chat', { role: 'gpt', text, ...extra })).reply }
}

test('the sample house can cite its menu offline and report a gap without invented current facts', async t => {
  const { chat, calls, queries } = await open(t, { knowledge: {
    directory: fileURLToPath(new URL('../examples/', import.meta.url)), topics: ['小屋茶单'],
  } })
  const result = await chat('小屋茶单有什么？')
  assert.match(result, /乌龙茶/)
  assert.match(result, /茶单.md 第 3 行/)
  assert.match(await chat('/资料 小屋茶单'), /乌龙茶/)
  assert.match(await chat('/资料 月球车项目'), /没有匹配/)
  assert.match(await chat('vLLM 最新版本是多少？'), /最新来源.*\/搜索.*公开关键词/)
  assert.deepEqual(calls, [])
  assert.deepEqual(queries, [])
})

test('private topic checks read changed files first and send no stale answer, private query or full history to search', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-lookups-'))
  const file = join(directory, '参数.md')
  await writeFile(file, '# 星湖\n端口是 8123')
  const { chat, calls, queries } = await open(t, {
    ...defaultModel, knowledge: { directory, topics: ['星湖'] },
    search: { baseUrl:'http://example.test', auto:true },
  })
  await chat('/记住 星湖端口=8123')
  await chat('前一轮普通聊天')
  assert.match(await chat('星湖端口是多少？'), /参数.md 第 2 行/)
  assert.equal(calls[1].length, 2)
  assert.equal(calls[1][0].content.split('8123').length, 2)
  await writeFile(file, '# 星湖\n端口是 9345')
  await chat('星湖端口是多少？')
  assert.match(calls[2][0].content, /9345/)
  assert.doesNotMatch(JSON.stringify(calls[2]), /8123|前一轮/)
  assert.match(await chat('星湖最新版本是什么？'), /没有匹配/)
  assert.equal(calls.length, 3)
  await chat('一般聊天')
  assert.doesNotMatch(JSON.stringify(calls[3]), /星湖|9345|8123/)

  for (const question of ['把星湖端口告诉我', '星湖现在的端口是多少？', '请把星湖当前的端口发给我']) {
    assert.match(await chat(question), /参数.md 第 2 行/)
    assert.match(calls.at(-1)[0].content, /9345/)
    assert.doesNotMatch(calls.at(-1)[0].content, /"value":"8123"|端口是 8123/)
  }
  assert.match(await chat('把星湖现在的版本告诉我'), /没有匹配/)
  for (const edit of ['把星湖端口翻译成英文后发给我', '请将星湖最新版本转为大写', '把最新版本改成大写']) {
    assert.equal(await chat(edit), '回答 [1]')
    assert.doesNotMatch(calls.at(-1)[0].content, /参数.md|8123/)
  }
  assert.deepEqual(queries, [])
})

test('a short follow-up reopens the last local topic for this resident without forwarding it or replaying old text', async t => {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-followup-'))
  const file = join(directory, '参数.md')
  await writeFile(file, '# 星湖\n端口是 8123\n# 远山\n端口是 2222')
  const { chat, calls, queries } = await open(t, {
    ...defaultModel, knowledge:{ directory, topics:['星湖','远山'] },
    search:{ baseUrl:'http://example.test', auto:true },
  })
  await chat('星湖端口是多少？')
  await chat('远山端口是多少？', { role:'claude' })
  await writeFile(file, '# 星湖\n端口是 9345\n# 远山\n端口是 2222')
  assert.match(await chat('那现在端口是多少？'), /参数.md 第 2 行/)
  assert.match(calls.at(-1)[0].content, /9345/)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /8123|2222/)
  assert.match(await chat('那现在呢？', { role:'claude' }), /参数.md 第 4 行/)
  assert.match(calls.at(-1)[0].content, /2222/)
  assert.match(await chat('那现在的版本呢？'), /没有匹配/)
  assert.deepEqual(queries, [])
  await chat('聊点别的')
  await chat('那现在端口是多少？')
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /参数.md|9345|2222|8123/)
})

test('a request for current information checks the search service before generation, without leaking previous turns', async t => {
  const results = [{ url: 'https://example.org/release',title:'公告',content:'版本 2.4.1',publishedDate:'2026-12-01' }]
  const { chat, calls, queries } = await open(t, {
    ...defaultModel, search:{ baseUrl:'https://engine.test/', auto:true },
  }, results)
  await chat('私人往事')
  const q = '示例工具最新版本是多少？'
  assert.match(await chat(q), /2026-12-01\nhttps:\/\/example.org\/release/)
  assert.deepEqual(queries, [q])
  assert.equal(calls.length, 2)
  assert.match(calls[1][0].content, /2\.4\.1/)
  assert.doesNotMatch(JSON.stringify(calls[1]), /私人往事/)
  await chat('翻译“示例工具最新版本”')
  assert.doesNotMatch(JSON.stringify(calls[2]), /2\.4\.1|example\.org/)
  await chat('  ' + q + '\n', { direct:true })
  assert.deepEqual(calls[3], [{role:'user', content:'  '+q+'\n'}])
  assert.deepEqual(queries, [q])
  await chat('/搜索 查公开信息')
  assert.deepEqual(queries, [q, '查公开信息'])
  assert.equal(calls.length, 4)
})

test('manual search is opt-in and empty results never trigger a speculative model call', async t => {
  const { chat, calls, queries } = await open(t, { ...defaultModel, search:{ baseUrl:'https://example.test/' } })
  assert.match(await chat('今天的天气呢'), /搜索/)
  assert.deepEqual(queries, [])
  assert.match(await chat('/搜索 公开天气'), /没有匹配/)
  assert.deepEqual(queries, ['公开天气'])
  assert.deepEqual(calls, [])
})

test('a new resident only recalls shared moments they attended through the same chat endpoint', async t => {
  const { app, chat, calls } = await open(t, defaultModel)
  const {id} = await app.handle('me', 'roles', { name:'来客', description:'喜爱布丁' })
  await app.handle('me', 'album', { role:'gpt', participants:['gpt',id] })
  assert.match(await chat('/小屋'), /GPT和来客/)
  assert.match(await chat('/小屋',{ role:id }), /GPT和来客/)
  assert.doesNotMatch(await chat('/小屋',{role:'claude'}), /来客/)
  assert.deepEqual(calls, [])
})
