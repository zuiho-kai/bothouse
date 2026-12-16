import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

test('polls revalidate only the current owner and react to work and memory without chat traffic', async t => {
  const a = 'synthetic-key-for-alice', b = 'synthetic-key-for-bob', pc = 'synthetic-key-for-worker'
  const house = await start({ port: 0, config: {
    users: { alice: { webToken: a, devices: { pc: { token: pc } } }, bob: { webToken: b } },
  } })
  t.after(() => house.close())
  async function poll(key, tag, expected) {
    const headers = { Authorization: 'Bearer ' + key }
    if (tag) headers['If-None-Match'] = tag
    const res = await fetch(house.url + '/api/state', { headers })
    assert.equal(res.status, expected)
    if (expected === 401) return
    assert.ok(res.headers.get('etag'))
    if (expected === 304) {
      assert.equal(await res.text(), '')
      assert.equal(res.headers.get('etag'), tag)
    } else {
      assert.equal((await res.json()).owner, key === a ? 'alice' : 'bob')
      assert.notEqual(res.headers.get('etag'), tag)
    }
    return res.headers.get('etag')
  }
  async function post(key, route, body) {
    const res = await fetch(house.url + route, { method: 'POST',
      headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'yu', ...body }),
    })
    assert.ok(res.ok)
    return res.json()
  }
  let tag = await poll(a, null, 200)
  await poll(a, tag, 304)
  await poll('absent', tag, 401)
  const other = await poll(b, tag, 200)
  for (const [op, args] of [
    ['roles', { name: '来客', description: '喜欢花' }],
    ['remember', { key: '颜色', value: '蓝' }],
    ['forget', { key: '颜色' }],
    ['tea', {}],
    ['chat', { text: '早上好' }],
    ['jobs', { device: 'pc', kind: 'inventory' }],
  ]) {
    await post(a, '/api/' + op, args)
    tag = await poll(a, tag, 200)
  }
  const { job } = await post(pc, '/worker/claim', {})
  tag = await poll(a, tag, 200)
  await post(pc, '/worker/heartbeat', { id: job.id, revision: 1 })
  await poll(a, tag, 304)
  await post(pc, '/worker/finish', { id: job.id, revision: 1, result: '文件清单' })
  await poll(a, tag, 200)
  await poll(b, other, 304)
})
