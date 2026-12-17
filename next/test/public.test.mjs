import assert from 'node:assert/strict'
import test from 'node:test'
import { createLookup } from '../knowledge/lookup.mjs'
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
  assert.doesNotMatch(item.text, /稳定版/)
  assert.match((await search('vLLM 最新版本是多少？'))[0].title, /vllm-project\/vllm/)
  assert.match((await search('Tool 最新发布'))[0].title, /sample\/tool/)
  await assert.rejects(search('Latest version of Example'), /同名公开仓库/)
  assert.deepEqual(requests.map(r => r.url.pathname), [
    '/repos/nodejs/node/releases/latest', '/repos/vllm-project/vllm/releases/latest',
    '/search/repositories', '/repos/sample/tool/releases/latest', '/search/repositories',
  ])
  assert.equal(requests[2].url.searchParams.get('q'), 'Tool in:name')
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
