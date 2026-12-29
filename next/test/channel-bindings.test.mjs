import assert from 'node:assert/strict'
import { once } from 'node:events'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { createHttp } from '../http.mjs'

const alice = { owner: 'alice', role: 'claude' }
const bob = { owner: 'bob', role: 'gpt' }
const users = {
  alice: { webToken: 'synthetic-personal-alice' },
  bob: { webToken: 'synthetic-personal-bob' },
}
const onebot = {
  url: 'http://127.0.0.1:3000', inboundToken: 'synthetic-local-inbound',
  bindings: { 867254302: alice, 867254303: alice, 867254304: bob },
}

// Run the real HTTP handler without starting any background network clients.
async function open(db, im) {
  const sent = []
  const app = await compose(db, { users, im }, {
    async fetchImpl(url, options) {
      assert.equal(url, onebot.url + '/send_private_msg')
      sent.push(JSON.parse(options.body))
      return Response.json({ status: 'ok', retcode: 0 })
    },
  })
  const server = createHttp(app)
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const base = 'http://127.0.0.1:' + server.address().port
  return {
    sent,
    async [Symbol.asyncDispose]() {
      await server[Symbol.asyncDispose]()
      await app.stop()
    },
    get(owner, { view = 'desk', etag, role = 'claude' } = {}) {
      const headers = { Authorization: 'Bearer ' + users[owner].webToken }
      if (etag) headers['If-None-Match'] = etag
      return fetch(base + '/api/state?role=' + role + '&view=' + view, { headers })
    },
    async incoming(message_id, message) {
      const response = await fetch(base + '/im/onebot', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + onebot.inboundToken },
        body: JSON.stringify({
          post_type: 'message', message_type: 'private', user_id: 867254302, message_id, message,
        }),
      })
      assert.deepEqual(await response.json(), { accepted: true })
    },
  }
}

test('web snapshots show only supported bindings for this owner, once per platform and role', async () => {
  using db = new DatabaseSync(':memory:')
  await using api = await open(db, {
    onebot,
    discord: { token: 'synthetic-discord', bindings: { '1234567890123456789': alice } },
    telegram: {
      token: 'synthetic-telegram',
      bindings: { 977724921: alice, 977724922: { owner: 'alice', role: 'deepseek' } },
    },
    feishu: {
      appId: 'cli_fixture', appSecret: 'synthetic-app-secret', verificationToken: 'synthetic-verify',
      bindings: { ou_synthetic: bob },
    },
    unknown: { bindings: { 867254302: alice } },
  })
  const result = await api.get('alice')
  const tag = result.headers.get('etag')
  const state = await result.json()
  assert.deepEqual(state.channelBindings, [
    { platform: 'onebot', role: 'claude' },
    { platform: 'discord', role: 'claude' },
    { platform: 'telegram', role: 'claude' },
    { platform: 'telegram', role: 'deepseek' },
  ])
  assert.deepEqual(state.channels, ['onebot', 'discord', 'telegram'])
  assert.doesNotMatch(JSON.stringify(state), /86725430|1234567890123456789|97772492|synthetic-|ou_synthetic|cli_fixture/)
  assert.equal((await api.get('alice', { etag: tag })).status, 304)
  const other = await (await api.get('bob', { etag: tag })).json()
  assert.deepEqual(other.channelBindings, [
    { platform: 'onebot', role: 'gpt' },
    { platform: 'feishu', role: 'gpt' },
  ])
  assert.deepEqual(other.channels, ['onebot', 'feishu'])
  assert.doesNotMatch(JSON.stringify(other), /86725430|synthetic-|ou_synthetic|cli_fixture/)
  const pet = await (await api.get('bob', { view: 'pet' })).json()
  assert.ok(!('channels' in pet) && !('channelBindings' in pet))
  const legacy = await (await api.get('bob', { view: '' })).json()
  assert.deepEqual(legacy.channels, other.channels)
  assert.ok(!('channelBindings' in legacy))
})

test('after rebinding the same QQ sender a stale validator cannot hide the change or move chat history', async () => {
  using db = new DatabaseSync(':memory:')
  let tag
  {
    await using api = await open(db, { onebot })
    await api.incoming(1, '以后晚上喝绿茶')
    const first = await api.get('alice')
    tag = first.headers.get('etag')
    const { messages } = await first.json()
    assert.deepEqual(messages.map(m => m.channel), ['onebot', 'onebot'])
    assert.equal(api.sent.length, 1)
    assert.match(api.sent[0].message, /绿茶/)
  }
  await using api = await open(db, { onebot: { ...onebot, bindings: { 867254302: bob } } })
  const result = await api.get('alice', { etag: tag })
  assert.equal(result.status, 200)
  const state = await result.json()
  assert.deepEqual(state.channelBindings, [])
  assert.deepEqual(state.channels, [])
  assert.equal(state.messages[0].text, '以后晚上喝绿茶')
  await api.incoming(2, '今晚喝什么？')
  assert.equal(api.sent.length, 1)
  assert.doesNotMatch(api.sent[0].message, /绿茶/)
  const other = await (await api.get('bob', { view: 'hive', role: 'gpt' })).json()
  assert.deepEqual(other.channelBindings, [{ platform: 'onebot', role: 'gpt' }])
  assert.equal(other.messages[0].role, 'gpt')
  assert.equal(other.messages[0].text, '今晚喝什么？')
  assert.doesNotMatch(JSON.stringify(other), /绿茶/)
})
