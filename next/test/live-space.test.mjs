import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

const users = {
  alice: { webToken: 'synthetic-live-alice' },
  bob: { webToken: 'synthetic-live-bob' },
}

async function setup(t, config = {}, now) {
  const { url, close } = await start({ port: 0, config, now })
  t.after(close)

  async function request(path, { body, cookie } = {}, status = 200) {
    const response = await fetch(url + path, {
      method: body ? 'POST' : 'GET',
      headers: { 'Content-Type': 'application/json', ...(cookie && { cookie }) },
      body: JSON.stringify(body),
    })
    assert.equal(response.status, status, path)
    return { data: await response.json(), headers: response.headers }
  }

  async function login(user) {
    const { data, headers } = await request('/api/login', { body: { token: users[user].webToken } })
    assert.deepEqual(data, { ok: true })
    return headers.get('set-cookie').split(';')[0]
  }

  return {
    login, request,
    async stageId(cookie) {
      const { data } = await request('/api/state', { cookie })
      return data.stageId
    },
    async publish(body, cookie) {
      const { data } = await request('/api/stage', { body, cookie })
      assert.deepEqual(data, { ok: true })
    },
    async read(id) {
      const path = id === undefined ? '/stage' : '/stage?' + new URLSearchParams({ stage: id })
      return (await request(path)).data
    },
  }
}

test('the personal house still publishes and withdraws on /stage', async t => {
  const { publish, read } = await setup(t, {}, () => 1000)
  for (const role of ['claude', 'gpt', 'deepseek']) {
    await publish({ role, text: '欢迎入座', name: '自定义' })
    const { cue } = await read()
    assert.deepEqual(cue, { id: cue.id, role, text: '欢迎入座', expiresAt: 21000 })
  }
  await publish({ clear: true })
  assert.deepEqual(await read(), { cue: null })
})

test('only the presenter can publish a private resident and only the name appears with its public line', async t => {
  let now = 1000
  const { request, login, stageId, publish, read } = await setup(t, { users, life: false }, () => now)
  const alice = await login('alice')
  const bob = await login('bob')
  const a = await stageId(alice)
  const b = await stageId(bob)
  const { data: actor } = await request('/api/roles', { cookie: alice, body: {
    name: '林音', description: '私人设定', hobby: '私人爱好', avatar: 'data:image/png;base64,QUJD',
  } })
  const body = { role: actor.id, text: '本周发布会现在开始。', name: '忽略客户端名字' }
  await publish(body, alice)
  const { cue } = await read(a)
  assert.deepEqual(cue, { id: cue.id, role: 'custom', name: '林音', text: body.text, expiresAt: 21000 })
  assert.notEqual(cue.id, actor.id)
  await request('/api/stage', { cookie: bob, body }, 404)
  assert.deepEqual(await read(b), { cue: null })
  assert.deepEqual(await read(a), { cue })
  now = cue.expiresAt
  assert.deepEqual(await read(a), { cue: null })
})

test('a shared house keeps the default stage empty after a member publishes', async t => {
  const { login, publish, read } = await setup(t, { users })
  await publish({ role: 'claude', text: '窗前看月亮' }, await login('alice'))
  assert.deepEqual(await read(), { cue: null })
})

test('two signed-in presenters publish and withdraw independently for anonymous viewers', async t => {
  const { login, stageId, publish, read } = await setup(t, { users })
  const alice = await login('alice')
  const bob = await login('bob')
  const a = await stageId(alice)
  const b = await stageId(bob)
  assert.ok(a && b && a !== b, 'each presenter needs a distinct public stage ID')
  assert.equal(await stageId(await login('alice')), a)

  await publish({ role: 'claude', text: '第一场' }, alice)
  const first = await read(a)
  assert.equal(first.cue.text, '第一场')
  assert.deepEqual(await read(b), { cue: null })

  await publish({ role: 'gpt', text: '第二场' }, bob)
  const second = await read(b)
  assert.equal(second.cue.text, '第二场')
  assert.deepEqual(await read(a), first)
  assert.deepEqual(await read(), { cue: null })
  assert.deepEqual(await read('unknown-stage'), { cue: null })

  await publish({ clear: true }, alice)
  assert.deepEqual(await read(a), { cue: null })
  assert.deepEqual(await read(b), second)
  await publish({ clear: true }, bob)
  assert.deepEqual(await read(b), { cue: null })
})
