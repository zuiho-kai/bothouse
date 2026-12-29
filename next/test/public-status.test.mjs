import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createSources } from '../knowledge/sources.mjs'

const questions = ['银鹭湾渡轮今天停航了吗？', '今天从银鹭湾发船吗？']
const configured = { baseUrl: 'https://search.invalid', auto: true }

async function house(t, search) {
  const db = new DatabaseSync(':memory:')
  const requests = [], calls = [], results = []
  const app = await compose(db, { life:false, users:{ me:{ search, models:{ stub:{} }, defaultModel:'stub' } } }, {
    fetchImpl(url) {
      requests.push(new URL(url))
      return Response.json({ results })
    },
    generate(_, input) {
      calls.push(input)
      return input.sources?.[0]?.text ?? '普通回答'
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  return { requests, calls, results, app, ask:async text => (await app.handle('me', 'chat', { role:'gpt', text })).reply }
}

test('same-day operations questions need dated evidence for that service before generation', async t => {
  t.mock.timers.enable({ apis:['Date'], now:new Date(2026, 2, 2, 15).getTime() })
  const { requests, calls, results, ask } = await house(t, configured)
  const record = { title:'银鹭湾渡轮', content:'今日停航。', publishedDate:'2026-03-02', url:'https://service.invalid/news' }
  for (const text of questions) {
    for (const patch of [null, { publishedDate:null }, { publishedDate:'2026-03-01' },
      { title:'青山港渡轮' }, { content:'沿岸景色介绍。' }]) {
      results.length = 0
      if (patch) results.push({ ...record, ...patch })
      assert.match(await ask(text), /无法核实/, text)
      assert.equal(requests.at(-1)?.searchParams.get('q'),text)
    }
  }
  assert.equal(calls.length,0)
  results[0] = record
  for (const text of questions) assert.match(await ask(text), /今日停航.*\n[\s\S]*service\.invalid/, text)
  assert.equal(calls.length,2)
  assert.equal(requests.length,12)
  assert.ok(requests.every(url => url.origin === configured.baseUrl))
})

test('unknown status stays off the network without an enabled capable provider', async t => {
  for (const search of [{}, { ...configured, auto:false }, { publicAuto:true }]) {
    const { ask, requests, calls } = await house(t, search)
    for (const text of questions) assert.match(await ask(text), /最新来源|无法核实/, text)
    assert.deepEqual(requests,[])
    assert.deepEqual(calls,[])
  }
})

test('private references, offline instructions, narrative and writing requests stay local', async t => {
  const { app, requests, calls, ask } = await house(t, configured)
  for (const text of ['不要联网，银鹭湾渡轮今天停航了吗？', '今天从银鹭湾发船吗？只查本地'])
    assert.match(await ask(text), /最新来源|无法核实/)
  assert.deepEqual(calls,[])
  for (const text of ['我今天从银鹭湾发船吗？', '你今天从银鹭湾发船吗？', '小王今天开车吗？',
    '银鹭湾渡轮今天停航了。', '老王今天去银鹭湾发船吗？', '小王今天从银鹭湾发船吗？',
    '把“今天从银鹭湾发船吗？”翻译成英文', '写一句关于银鹭湾渡轮今天停航的通知。']) await ask(text)
  await app.handle('me','save-document',{ name:'约定.md', text:'明早在银鹭湾见面。' })
  for (const text of questions) await ask(text)
  assert.deepEqual(requests,[])
})

test('clock lookups without a document title keep greetings and the current time in ordinary chat', async t => {
  const { app, requests, calls, ask } = await house(t, configured)
  await app.handle('me','save-document',{ name:'行程.md', text:'末班船在东门。\n末班船改到18:50。' })
  for (const text of ['你好', '现在几点？', '请问现在几点钟？', '几点了？']) assert.equal(await ask(text), '普通回答', text)
  assert.ok(calls.every(input => !input.sources))
  assert.match(await ask('末班船几点？'), /末班船改到18:50。[\s\S]*行程\.md 第 2 行/)
  assert.deepEqual(requests,[])
})

test('a trailing clock question keeps the event and selects its time rather than its location', async () => {
  const documents = [{ file:'行程.md', text:'末班船在东门。\n末班船改到18:50。\n讲座改到14:30。', updatedAt:1 }]
  const search = createSources()
  for (const [query,line] of [['末班船几点？',2], ['行程的末班船是几点？',2], ['讲座几点钟？',3]]) {
    assert.deepEqual((await search(query,documents)).map(hit => hit.line), [line], query)
  }
  assert.deepEqual(await search('末班船今天几点？',documents),[])
})
