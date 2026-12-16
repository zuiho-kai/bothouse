import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

const users = {
  alice: { webToken: 'synthetic-live-alice' },
  bob: { webToken: 'synthetic-live-bob' },
}

async function setup(t, config = {}) {
  const { url, close } = await start({ port: 0, config })
  t.after(close)

  async function request(path, { body, cookie } = {}) {
    const response = await fetch(url + path, {
      method: body ? 'POST' : 'GET',
      headers: { 'Content-Type': 'application/json', ...(cookie && { cookie }) },
      body: JSON.stringify(body),
    })
    assert.equal(response.status, 200, path)
    return { data: await response.json(), headers: response.headers }
  }

  async function login(user) {
    const { data, headers } = await request('/api/login', { body: { token: users[user].webToken } })
    assert.deepEqual(data, { ok: true })
    return headers.get('set-cookie').split(';')[0]
  }

  return {
    login,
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
  const { publish, read } = await setup(t)
  await publish({ role: 'xia', text: '欢迎入座' })
  assert.equal((await read()).cue.text, '欢迎入座')
  await publish({ clear: true })
  assert.deepEqual(await read(), { cue: null })
})

test('a shared house keeps the default stage empty after a member publishes', async t => {
  const { login, publish, read } = await setup(t, { users })
  await publish({ role: 'xia', text: '窗前看月亮' }, await login('alice'))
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

  await publish({ role: 'xia', text: '第一场' }, alice)
  const first = await read(a)
  assert.equal(first.cue.text, '第一场')
  assert.deepEqual(await read(b), { cue: null })

  await publish({ role: 'yu', text: '第二场' }, bob)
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
