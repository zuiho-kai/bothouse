import assert from 'node:assert/strict'
import { createCipheriv, createHash, randomBytes } from 'node:crypto'
import { test } from 'node:test'
import { start } from '../start.mjs'

const users = {
  alice: { webToken: 'synthetic-web-alice' },
  bob: { webToken: 'synthetic-web-bob' },
}
const feishu = {
  appId: 'cli_fixture', appSecret: 'synthetic-application', verificationToken: 'synthetic-verification',
  encryptKey: 'synthetic-encryption',
  bindings: {
    ou_alice: { owner: 'alice', role: 'yu' },
    ou_other: { owner: 'alice', role: 'yu' },
    ou_bob: { owner: 'bob', role: 'yu' },
  },
}

function signed(data) {
  const key = feishu.encryptKey
  const iv = randomBytes(16)
  const cipher = createCipheriv('aes-256-cbc', createHash('sha256').update(key).digest(), iv)
  const encrypt = Buffer.concat([iv, cipher.update(JSON.stringify(data)), cipher.final()]).toString('base64')
  const body = JSON.stringify({ encrypt }, null, 2)
  const timestamp = String(Math.floor(Date.now() / 1000)), nonce = randomBytes(6).toString('hex')
  const signature = createHash('sha256').update(timestamp + nonce + key).update(body).digest('hex')
  return { body, headers: {
    'X-Lark-Request-Timestamp': timestamp, 'X-Lark-Request-Nonce': nonce, 'X-Lark-Signature': signature,
  } }
}

async function setup(t, { rejectReceipt = false } = {}) {
  const sent = []
  const house = await start({
    port: 0, config: { users, life: false, im: { feishu } },
    async fetchImpl(url, options) {
      if (url === 'https://accounts.feishu.cn/oauth/v3/token')
        return Response.json({ code: 0, access_token: 'synthetic-access', expires_in: 7200 })
      assert.equal(url, 'https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=open_id')
      const payload = JSON.parse(options.body)
      sent.push({ to: payload.receive_id, text: JSON.parse(payload.content).text })
      if (rejectReceipt && sent.length === 2) return Response.json({ code: 230001, msg: 'synthetic-error' })
      return Response.json({ code: 0, data: { message_id: 'om_' + sent.length } })
    },
  })
  t.after(() => house.close())
  async function post({ body, headers }, status = 200) {
    const response = await fetch(house.url + '/im/feishu', {
      method: 'POST', headers: { 'Content-Type': 'application/json', ...headers }, body,
    })
    const data = await response.json()
    assert.equal(response.status, status, JSON.stringify(data))
    return data
  }
  let eventId = 0
  const event = (id, text, open = 'ou_alice', chat = 'p2p') => signed({
    schema: '2.0',
    header: { event_type: 'im.message.receive_v1', event_id: String(++eventId),
      token: feishu.verificationToken, app_id: feishu.appId },
    event: {
      sender: { sender_type: 'user', sender_id: { open_id: open } },
      message: { chat_type: chat, message_type: 'text', message_id: id, content: JSON.stringify({ text }) },
    },
  })
  async function login(owner) {
    const response = await fetch(house.url + '/api/login', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: users[owner].webToken }),
    })
    assert.equal(response.status, 200)
    const cookie = response.headers.get('set-cookie').split(';')[0]
    return async body => {
      const response = await fetch(house.url + (body ? '/api/chat' : '/api/state'), {
        method: body ? 'POST' : 'GET', headers: { cookie, 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      assert.equal(response.status, 200)
      return response.json()
    }
  }
  return { sent, post, event, alice: await login('alice'), bob: await login('bob') }
}

test('signed Feishu webhook binds one private memory to the same account and resident in the house', async t => {
  const { sent, post, event, alice, bob } = await setup(t)
  const { body } = signed({ type: 'url_verification', token: feishu.verificationToken, challenge: 'test' })
  assert.deepEqual(await post({ body }), { challenge: 'test' })
  const tampered = event('forged', '/盘点')
  await post({ ...tampered, body: tampered.body + ' ' }, 401)
  await post({ body: ' '.repeat(400001) }, 413)
  await post(event('unknown', '/盘点', 'ou_guest'))
  await post(event('group', '/盘点', 'ou_alice', 'group'))
  const send = () => post(event('remember', '以后晚上喝绿茶'))
  assert.deepEqual(await Promise.all([send(), send()]), [{ code: 0 }, { code: 0 }])
  await t.waitFor(() => assert.equal(sent.length, 1), { timeout: 5000 })
  const state = await alice()
  assert.deepEqual(state.messages.map(m => [m.channel, m.from]), [['feishu', 'user'], ['feishu', 'assistant']])
  assert.deepEqual(sent, [{ to: 'ou_alice', text: state.messages[1].text }])
  assert.deepEqual(state.jobs, [])
  assert.deepEqual(state.channels, ['feishu'])
  assert.doesNotMatch(JSON.stringify(state), /synthetic-|ou_alice|chatId/)
  const ask = { source: 'pet', role: 'yu', text: '今晚喝什么？' }
  assert.match((await alice(ask)).reply, /绿茶/)
  assert.doesNotMatch((await alice({ ...ask, role: 'xia' })).reply, /绿茶/)
  assert.doesNotMatch((await bob(ask)).reply, /绿茶/)
})

for (const rejectReceipt of [false, true]) {
  test('one Feishu inventory, immediate reply and original-chat receipt, rejected=' + rejectReceipt, async t => {
    const { sent, post, event, alice, bob } = await setup(t, { rejectReceipt })
    const submit = () => post(event('work', '/盘点', 'ou_other'))
    await Promise.all([submit(), submit()])
    await t.waitFor(async () => {
      assert.equal(sent.length, 2)
      const { messages } = await alice()
      assert.equal(messages.some(m => m.text.includes('私聊投递未确认')), rejectReceipt)
    }, { timeout: 5000 })
    await submit()
    const { jobs, messages } = await alice()
    assert.equal(jobs.length, 1)
    const [job] = jobs
    assert.equal(job.status, 'done')
    assert.equal(job.role, 'yu')
    assert.match(job.result, /茶单\.md/)
    assert.deepEqual(sent.map(m => m.to), ['ou_other', 'ou_other'])
    assert.ok(sent[0].text.includes(job.id.slice(0, 8)))
    assert.ok(sent[1].text.includes(job.result))
    assert.ok(messages.some(m => m.from === 'notice' && m.text.includes(job.result)))
    assert.doesNotMatch(JSON.stringify({ jobs, messages }), /synthetic-|ou_other|chatId/)
    assert.deepEqual((await bob()).messages, [])
  })
}
