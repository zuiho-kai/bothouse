import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import test from 'node:test'
import { searchWeb } from '../adapters/search.mjs'

async function instance(t, handle) {
  const server = createServer(handle)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => {
    server.close()
    server.closeAllConnections()
  })
  return 'http://127.0.0.1:' + server.address().port
}

test('one JSON query returns at most three distinct hosts and never visits the result pages', async t => {
  const requests = []
  const query = '小屋 + 摄影 & format=html #1'
  const publishedDate = '2026-12-10T15:24:00+08:00'
  const base = await instance(t, (req, res) => {
    requests.push([req.method, req.url, req.headers.authorization, req.headers.cookie])
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ results: [
      null, { url: '/relative', title: 'relative' }, { url: 'file:///local', title: 'file' },
      { url: 'https://user:pass@private.example', title: 'private' },
      { url: 'https://one.example', content: [] },
      { url: 'https://www.one.example/a', title: ' 来源一 ', content: ' 摘要 ', publishedDate },
      { url: 'http://ONE.example:8080/b', title: '同一来源' },
      { url: base + '/article', title: '来源二' },
      { url: 'https://three.example/c', content: '字'.repeat(399) + '🙂尾', publishedDate: 0 },
      { url: 'https://four.example/d', title: '第四条' },
    ] }))
  })
  const results = await searchWeb(base + '/prefix/', query, { history: ['private'] })
  assert.deepEqual(requests, [['GET', '/prefix/search?' + new URLSearchParams({ q: query, format: 'json' }), undefined, undefined]])
  assert.deepEqual(results, [
    { url: 'https://www.one.example/a', title: '来源一', text: '摘要', publishedAt: publishedDate },
    { url: base + '/article', title: '来源二', text: '', publishedAt: null },
    { url: 'https://three.example/c', title: 'three.example', text: '字'.repeat(399), publishedAt: null },
  ])
})

test('a redirect cannot forward the query to another endpoint', async t => {
  const paths = []
  const base = await instance(t, (req, res) => {
    paths.push(req.url)
    if (req.url === '/other') return res.end('{"results":[]}')
    res.writeHead(302, { Location: '/other' }).end()
  })
  await assert.rejects(searchWeb(base, 'example'), { message: '无法连接到搜索服务' })
  assert.deepEqual(paths, ['/search?q=example&format=json'])
})

test('disabled JSON, malformed responses and provider failures give short local errors', async () => {
  const search = fetchImpl => searchWeb('https://search.example', 'private', { fetchImpl })
  assert.deepEqual(await search(() => Response.json({ results: [] })), [])
  await assert.rejects(search(() => new Response('private', { status: 403 })), { message: '搜索服务拒绝请求，请检查是否已启用 JSON 输出' })
  await assert.rejects(search(() => new Response('private', { status: 503 })), { message: '搜索服务暂不可用' })
  await assert.rejects(search(() => new Response('private')), { message: '搜索服务没有返回有效 JSON' })
  await assert.rejects(search(() => Response.json({ results: 'private' })), { message: '搜索结果格式不正确' })
  await assert.rejects(search(url => { throw new Error(url) }), { message: '无法连接到搜索服务' })
})

test('missing configuration, an empty query and a cancelled search make no request', async () => {
  let calls = 0
  const fetchImpl = () => { calls++ }
  for (const base of [undefined, 'file:///x', 'https://user:pass@host', 'https://host/?extra=1']) {
    await assert.rejects(searchWeb(base, 'test', { fetchImpl }), /请配置有效的 SearXNG 服务地址/)
  }
  const base = 'https://search.example'
  await assert.rejects(searchWeb(base, '  ', { fetchImpl }), /请输入搜索词/)
  const signal = AbortSignal.abort(new Error('private'))
  await assert.rejects(searchWeb(base, 'test', { signal, fetchImpl }), { name: 'AbortError', message: '搜索已取消' })
  assert.equal(calls, 0)
})

test('the six-second deadline applies while reading JSON, even with a caller signal', async t => {
  const deadline = new AbortController()
  const timeout = t.mock.method(AbortSignal, 'timeout', () => deadline.signal)
  const base = await instance(t, (_, res) => res.write('{"results":[', () => deadline.abort()))
  await assert.rejects(searchWeb(base, 'test', { signal: new AbortController().signal }),
    { name: 'TimeoutError', message: '搜索超时' })
  assert.equal(timeout.mock.calls[0].arguments[0], 6000)
})

test('caller cancellation interrupts a response without exposing the reason', async t => {
  const controller = new AbortController()
  const base = await instance(t, (_, res) => res.write('{"results":[', () => controller.abort(new Error('private'))))
  await assert.rejects(searchWeb(base, 'test', { signal: controller.signal }), { name: 'AbortError', message: '搜索已取消' })
})
