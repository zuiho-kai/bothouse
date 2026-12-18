import assert from 'node:assert/strict'
import test from 'node:test'
import { citations, createLookup } from '../knowledge/lookup.mjs'
import { createPublicSearch, publicSearchInfo } from '../knowledge/public.mjs'

function mock(...responses) {
  const requests = []
  const search = createPublicSearch({ fetchImpl: async (address, options) => {
    requests.push({ url: new URL(address), options })
    const data = responses.shift()
    return data instanceof Response ? data : Response.json(data)
  } })
  return { requests, search: (query, signal) => search('public', query, signal) }
}

test('manual public lookup only sends the requested terms to the appropriate encyclopedia', async () => {
  const pages = [
    { title: '第二条', index: 2, extract: '另一条' },
    { title: '光合作用', index: 1, extract: ' 植物转化光能。 ' },
  ]
  const { requests, search } = mock({ query: { pages } }, { batchcomplete: true })
  const lookup = createLookup({ search: { baseUrl: 'public' } }, (_, ...args) => search(...args))
  assert.equal(lookup('我的日记'), undefined)
  assert.equal(requests.length, 0)
  const { items, raw } = await lookup('/搜索 什么是光合作用？', undefined, { topic: '家庭预算', query: '私人对话' })
  assert.ok(raw)
  assert.deepEqual(items[0], {
    title: '光合作用 · 维基百科', url: 'https://zh.wikipedia.org/wiki/' + encodeURIComponent('光合作用'),
    text: '植物转化光能。', publishedAt: null,
  })
  assert.deepEqual(await search('What is photosynthesis?'), [])
  assert.deepEqual(requests.map(({ url }) => [url.origin, url.searchParams.get('gsrsearch')]), [
    ['https://zh.wikipedia.org', '光合作用'], ['https://en.wikipedia.org', 'photosynthesis'],
  ])
  for (const { options } of requests) {
    assert.equal(options.method, 'GET')
    assert.equal(options.credentials, 'omit')
    assert.equal(options.redirect, 'error')
    assert.equal(options.body, undefined)
    assert.deepEqual(Object.keys(options.headers).sort(), ['Accept', 'User-Agent'])
  }
  assert.deepEqual(publicSearchInfo.sources, ['维基百科', 'GitHub Releases', 'Open-Meteo'])
})

test('GitHub uses the named repository or an exact project name, never the first partial match', async () => {
  const release = { tag_name: 'v3.1-alpha', published_at: '2026-12-01T00:00:00Z', html_url: 'https://ignored.invalid/' }
  const { requests, search } = mock(release, release, { items: [
    { name: 'tool-example', full_name: 'other/tool-example' },
    { name: 'tool', full_name: 'sample/tool' },
  ] }, release, { items: [] })
  const [item] = await search('nodejs/node latest release')
  assert.equal(item.url, 'https://github.com/nodejs/node/releases/tag/v3.1-alpha')
  assert.equal(item.publishedAt, release.published_at)
  assert.match(item.text, /nodejs\/node.*v3.1-alpha/)
  assert.match(item.text, /预发布.*不能作为稳定版推荐/)
  assert.match((await search('vLLM 最新版本是多少？'))[0].title, /vllm-project\/vllm/)
  assert.match((await search('Tool 最新发布'))[0].title, /sample\/tool/)
  await assert.rejects(search('Latest version of Example'), /同名公开仓库/)
  assert.deepEqual(requests.map(r => r.url.pathname), [
    '/repos/nodejs/node/releases/latest', '/repos/vllm-project/vllm/releases/latest',
    '/search/repositories', '/repos/sample/tool/releases/latest', '/search/repositories',
  ])
  assert.equal(requests[2].url.searchParams.get('q'), 'Tool in:name')
})

test('a Node.js alpha marked Latest stays a cited prerelease in everyday and manual lookups', async () => {
  const release = { tag_name: 'v27.0.0-alpha.0.4.0', published_at: '2026-12-01T04:30:00Z', prerelease: false }
  const questions = ['Node.js 有新版本吗？', '请问 Node.js 最新版本是多少？', '/搜索 nodejs/node 最新版本']
  const { requests, search } = mock(...questions.map(() => release))
  const lookup = createLookup({ search: { publicAuto: true } }, undefined, { publicSearch: (_, ...args) => search(...args) })
  for (const question of questions) {
    const { items } = await lookup(question)
    assert.equal(items.length, 1)
    assert.equal(items[0].publishedAt, release.published_at)
    assert.equal(items[0].url, 'https://github.com/nodejs/node/releases/tag/' + release.tag_name)
    assert.match(citations(items), /nodejs\/node · GitHub Releases.*预发布/)
    assert.match(items[0].text, /预发布.*不能作为稳定版推荐.*无法确认.*LTS/)
    assert.deepEqual(items[0].text.match(/v\d+\.\d+\.\d+[\w.-]*/g), [release.tag_name])
  }
  assert.deepEqual(requests.map(r => r.url.pathname), questions.map(() => '/repos/nodejs/node/releases/latest'))
})

test('release markers and the GitHub flag warn without reclassifying ordinary tags as LTS', async () => {
  const published_at = '2026-12-01T04:30:00Z'
  for (const tag_name of ['v3.1-beta2', 'v3.1-RC.1', 'v3.1rc2', 'v3.1-pre', 'v3.1-preview.2', 'v3.1-nightly']) {
    const [item] = await mock({ tag_name, published_at }).search('sample/tool')
    assert.match(item.text, /预发布.*不能作为稳定版推荐/, tag_name)
    assert.ok(item.text.includes(tag_name))
  }
  const [flagged] = await mock({ tag_name: 'candidate/3.1', published_at, prerelease: true }).search('sample/tool')
  assert.equal(flagged.url, 'https://github.com/sample/tool/releases/tag/candidate%2F3.1')
  assert.match(flagged.text, /预发布.*不能作为稳定版推荐/)
  for (const tag_name of ['v3.1.0', 'v3.1.0+build.rc1', 'v3.1.0-precision']) {
    const [item] = await mock({ tag_name, published_at, prerelease: false }).search('sample/tool')
    assert.equal(item.title, 'sample/tool · GitHub Releases')
    assert.equal(item.text, 'sample/tool 在 GitHub 上标记的最新发布为 ' + tag_name + '，发布于 ' + published_at + '。')
  }
})

test('missing or unpublished release evidence never produces a guessed version', async () => {
  const record = { tag_name: 'v3.1.0', published_at: '2026-12-01T04:30:00Z' }
  for (const patch of [{ tag_name: ' ' }, { published_at: null }, { published_at: 1 }, { draft: true }]) {
    const { requests, search } = mock({ ...record, ...patch })
    await assert.rejects(search('Node.js 最新版本是多少？'), /GitHub 返回的数据不完整.*无法核实/)
    assert.equal(requests.length, 1)
  }
})

test('city weather includes provider times, coordinates and units, and preserves zero values', async () => {
  const geo = { results: [{ name: '北京', country: '中国', latitude: 39.9, longitude: 116.4 }] }
  const forecast = {
    timezone: 'Asia/Shanghai', current: { temperature_2m: 0, time: '2026-12-17T08:30' },
    daily: { time: ['2026-12-17', '2026-12-18'], temperature_2m_min: [-1, -3],
      temperature_2m_max: [2, 3], precipitation_probability_max: [0, null] },
  }
  const { requests, search } = mock(geo, forecast, { generationtime_ms: 1 })
  const [item] = await search('北京明天天气怎么样？')
  assert.match(item.text, /Asia\/Shanghai.*2026-12-17T08:30.*0°C/)
  assert.match(item.text, /2026-12-17 -1 至 2°C，最高降水概率 0%/)
  assert.match(item.text, /2026-12-18 -3 至 3°C$/)
  assert.equal(item.url, requests[1].url.href)
  assert.equal(requests[0].url.searchParams.get('name'), '北京')
  assert.equal(requests[1].url.searchParams.get('latitude'), '39.9')
  assert.equal(requests[1].url.searchParams.get('longitude'), '116.4')
  assert.equal(requests[0].options.signal, requests[1].options.signal)
  assert.deepEqual(await search('What is the weather in New York today?'), [])
  assert.equal(requests[2].url.searchParams.get('name'), 'New York')
})

test('private-looking input, an unspecified city and cancellation do not reach any provider', async () => {
  const { requests, search } = mock()
  for (const term of [' ', 'a'.repeat(257), 'example@example.invalid', 'C:\\notes', '/home/private',
    'http://example.invalid', '127.0.0.1', 'user\nprivate', '手机号', 'token=example', '明天天气', '最新新闻']) {
    await assert.rejects(search(term))
  }
  await assert.rejects(search('bees', AbortSignal.abort(new Error('private'))), { name: 'AbortError', message: '搜索已取消' })
  assert.deepEqual(requests, [])
})

test('provider failures stay local, never include response bodies or try another source', async t => {
  const { requests, search } = mock(new Response('private', { status: 404 }), new Response('private', { status: 403 }), new Response('private', { status: 429 }),
    new Response('private text'), { query: { pages: 'invalid' } }, { results: [{ name: 'London' }] })
  await assert.rejects(search('team/project'), /没有找到该公开仓库/)
  await assert.rejects(search('team/project'), /GitHub 限制了匿名查询/)
  await assert.rejects(search('rainbow'), { message: '维基百科 查询失败（HTTP 429），请稍后再试。' })
  await assert.rejects(search('rainbow'), /维基百科 返回的数据不完整/)
  await assert.rejects(search('rainbow'), /维基百科 返回的数据不完整/)
  await assert.rejects(search('London weather'), /Open-Meteo 返回的数据不完整/)
  assert.equal(requests.length, 6)
  const deadline = new AbortController()
  t.mock.method(AbortSignal, 'timeout', () => deadline.signal)
  const web = createPublicSearch({ fetchImpl: async () => {
    deadline.abort()
    throw new Error('private error')
  } })
  await assert.rejects(web('public', 'stars'), { name: 'TimeoutError', message: '搜索超时' })
})
