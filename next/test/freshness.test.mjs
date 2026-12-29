import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createLookup } from '../knowledge/lookup.mjs'
import { createPublicSearch } from '../knowledge/public.mjs'

const release = 'vLLM 发版了没？'
const yesterday = '昨天发布的 Agent V 论文叫什么？'
const recent = '请查一下最近的 Agent V 论文'
const fixture = { tag_name: 'v1.2.3', published_at: '2026-03-01T04:30:00Z' }

async function house(t, search = {}, provider = assert.fail) {
  const db = new DatabaseSync(':memory:')
  const calls = [], requests = []
  const app = await compose(db, { life:false, users:{ me:{
    models:{ stub:{} }, defaultModel:'stub', search, knowledge:{ topics:['星湖'] },
  } } }, {
    fetchImpl(url) {
      requests.push(new URL(url))
      return Response.json(provider(requests.at(-1)))
    },
    generate(_, input) {
      calls.push(input)
      return input.sources ? input.sources[0].title + ' [1]' : '普通对话'
    },
  })
  t.after(async () => { await app.stop(); db.close() })
  const ask = async (text, direct = false) => (await app.handle('me','chat',{ role:'gpt', text, direct })).reply
  const auto = enabled => app.handle('me','search-auto',{ enabled })
  return { app, ask, auto, calls, requests }
}

test('colloquial release and paper questions require fresh evidence even with automatic search disabled', async t => {
  const { ask, calls, requests } = await house(t)
  for (const q of [release, 'vLLM 发版了吗', 'Node.js 有新版本吗？', yesterday, recent, '最新的 Agent V 论文叫什么？'])
    assert.match(await ask(q), /最新来源.*\/搜索/, q)
  assert.deepEqual(requests, [])
  assert.deepEqual(calls, [])
})

test('opted-in project release checks use the upstream GitHub record and leave chat history out', async t => {
  t.mock.timers.enable({ apis:['Date'], now:new Date(2026, 2, 2, 15).getTime() })
  const { ask, auto, calls, requests } = await house(t, {}, () => fixture)
  await auto(true)
  await ask('之前的私人消息')
  for (const q of [release, 'vLLM 最近发版了吗？', 'vllm-project/vllm 发布新版本了没？', 'vLLM 有新版本吗？']) {
    const reply = await ask(q)
    assert.match(reply, /github\.com\/vllm-project\/vllm\/releases\/tag\/v1\.2\.3/, q)
    assert.equal(requests.at(-1).href, 'https://api.github.com/repos/vllm-project/vllm/releases/latest')
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /之前的私人消息/)
  }
  assert.equal(requests.length, 4)
  await auto(false)
  assert.match(await ask(release), /最新来源/)
  assert.equal(requests.length, 4)
})

test('a configured service cannot substitute an unrelated, undated or stale summary for a release check', async t => {
  t.mock.timers.enable({ apis:['Date'], now:new Date(2026, 2, 2, 15).getTime() })
  const record = { title:'vLLM release 1.2.3', content:'Release notes', url:'https://github.com/vllm-project/vllm/releases/tag/v1.2.3',
    publishedDate:'2026-03-01' }
  let results = [record]
  const { ask, calls, requests } = await house(t, {baseUrl:'https://search.invalid', auto:true}, () => ({results}))
  assert.match(await ask(release), /vLLM release 1.2.3/)
  for (const patch of [{ publishedDate:null }, { publishedDate:'2020-06-08' }, { title:'Node.js release 2.0' },
    { title:'vLLM 安装指南', content:'一般说明' }]) {
    results = [{...record, ...patch}]
    assert.match(await ask(release), /无法核实/)
  }
  assert.equal(calls.length, 1)
  assert.equal(requests.length, 5)
  assert.ok(requests.every(url => url.origin === 'https://search.invalid'))
})

test('calendar-qualified version questions accept only releases of that project on the requested date', async t => {
  t.mock.timers.enable({ apis:['Date'], now:new Date(2026, 2, 2, 15).getTime() })
  const record = { title:'BotKit 2.0', content:'Release notes', url:'https://example.test/release', publishedDate:'2026-03-01' }
  let results = [record]
  const { ask, calls, requests } = await house(t, {baseUrl:'https://search.invalid', auto:true}, () => ({results}))
  const questions = ['昨天 BotKit 发了什么版本？', 'BotKit 昨天发了什么版本？', '昨天 BotKit 发布了哪个版本？',
    'What version did BotKit release yesterday?']
  for (const text of questions) assert.match(await ask(text), /BotKit 2\.0/, text)
  assert.deepEqual(requests.map(url => url.searchParams.get('q')), questions)
  for (const patch of [{ publishedDate:'2020-03-04' }, { publishedDate:'2026-03-02' }, { publishedDate:null },
    { title:'Another project 2.0' }]) {
    results = [{ ...record, ...patch }]
    assert.match(await ask(questions[0]), /无法核实/)
  }
  assert.equal(calls.length, questions.length)
})

test('the built-in public provider cannot verify new papers and never substitutes an encyclopedia entry', async t => {
  const { ask, auto, calls, requests } = await house(t)
  await auto(true)
  for (const q of [yesterday, recent, '/搜索 最新 Agent V 论文', 'What is the latest Agent V paper?'])
    assert.match(await ask(q), /论文.*无法核实|无法核实.*论文/, q)
  assert.deepEqual(requests, [])
  assert.deepEqual(calls, [])
  const search = createPublicSearch({ fetchImpl:assert.fail })
  await assert.rejects(search('public', recent), /论文/)
})

test('configured search supplies only recent matching paper evidence, with the original query and no history', async t => {
  const today = new Date(2026, 2, 2, 15)
  t.mock.timers.enable({ apis:['Date'], now:today.getTime() })
  const paper = { title:'Agent-V: learning to verify', content:'Research abstract', url:'https://arxiv.org/abs/2603.00123',
    publishedDate:'2026-03-01' }
  let results = [
    { ...paper, url:'https://example.test/a', publishedDate:'2026-02-20' },
    { ...paper, url:'https://example.test/b', title:'Agent Voice', publishedDate:'2026-03-01' },
    paper,
  ]
  const { ask, requests, calls } = await house(t, {baseUrl:'https://search.invalid', auto:true}, () => ({results}))
  await ask('上一次聊天')
  assert.match(await ask(yesterday), /Agent-V: learning to verify.*\n[\s\S]*2026-03-01/)
  assert.equal(requests.length, 1)
  assert.equal(requests[0].searchParams.get('q'), yesterday)
  assert.deepEqual(calls.at(-1).sources.map(row=>row.url), [paper.url])
  assert.doesNotMatch(JSON.stringify(calls.at(-1)), /上一次聊天/)
  results = [paper]
  assert.match(await ask(recent), /Agent-V: learning to verify/)
  assert.equal(requests[1].searchParams.get('q'), recent)
  const prior = calls.length
  for (const publishedDate of [null, '2021-06-08', '2026-03-03', 'unavailable']) {
    results = [{ ...paper, publishedDate }]
    assert.match(await ask(recent), /无法核实/)
  }
  results = [{ ...paper, publishedDate:'2026-03-02' }]
  assert.match(await ask(yesterday), /无法核实/)
  assert.match(await ask('昨天发布的强化学习论文叫什么？'), /无法核实/)
  results = [paper]
  assert.match(await ask('昨天发布的强化学习论文叫什么？'), /无法核实/)
  results = [{...paper, url:'https://example.test/gossip', title:'Agent V 上线', content:'产品体验'}]
  assert.match(await ask(yesterday), /无法核实/)
  assert.equal(calls.length, prior)
  assert.ok(requests.every(url => url.origin === 'https://search.invalid'))
})

test('calendar periods use local days and keep the last month distinct from the current one', async t => {
  t.mock.timers.enable({ apis:['Date'], now:new Date(2026, 2, 2, 15).getTime() })
  const results = ['2026-03-02','2026-03-01','2026-02-28'].map((publishedDate,i) => ({
    title:'强化学习论文', content:'论文摘要', url:'https://paper' + i + '.test/paper', publishedDate,
  }))
  const { ask, calls } = await house(t, {baseUrl:'https://search.invalid', auto:true}, () => ({results}))
  for (const [period, indexes] of [['昨天',[1]],['前天',[2]],['本周',[0]],['上周',[1,2]],['本月',[0,1]],['上月',[2]]]) {
    await ask(period + '发布的强化学习论文有哪些？')
    assert.deepEqual(calls.at(-1)?.sources?.map(s => s.publishedAt), indexes.map(i => results[i].publishedDate), period)
  }
})

test('private projects and requests to stay offline cannot cross the new automatic routes', async t => {
  const { app, ask, calls, requests } = await house(t, {baseUrl:'https://search.invalid', auto:true})
  await app.handle('me','remember',{role:'gpt',key:'青鹭计划',value:'内部日程'})
  await app.handle('me','remember',{role:'gpt',key:'白鹭版本',value:'草案'})
  await app.handle('me','remember',{role:'gpt',key:'展会论文',value:'备忘'})
  for (const text of ['星湖发版了没？', '昨天发布的星湖论文叫什么？', '内部工具发版了没？',
    '不要联网查 vLLM 发版了没？', '只在本地查昨天的 Agent V 论文', '青鹭计划发版了没？',
    '请查一下最近的青鹭计划论文', '我司项目发版了吗？', '白鹭发版了没？', '展会昨天的论文叫什么？']) {
    await ask(text)
    assert.equal(requests.length, 0, text)
    assert.equal(calls.length, 0, text)
  }
  for (const text of ['帮我翻译“vLLM 发版了没？”', '请把昨天发布的 Agent V 论文标题翻译成英文',
    '写一篇关于最新 Agent V 论文的报道', '昨天我发表了论文。', '版本控制是什么？']) {
    assert.equal(await ask(text), '普通对话', text)
  }
  await ask(release, true)
  assert.deepEqual(requests, [])
  assert.equal(calls.length, 6)
  const lookup = createLookup({ search:{ publicAuto:true } }, assert.fail, { publicSearch:assert.fail })
  const previous = {topic:'星湖',query:'星湖版本'}
  assert.deepEqual((await lookup('那发版了没？',undefined,previous)).items, [])
})
