import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import test from 'node:test'
import { start } from '../start.mjs'

const token = name => 'synthetic-job-flow-' + name
const user = name => ({
  webToken: token(name),
  devices: {
    pc: { token: token(name + '-pc'), models: ['draft'], actions: ['check'] },
    laptop: { token: token(name + '-laptop'), models: ['draft'] },
  },
})

async function house(t) {
  let time = 100_000
  const config = { users: { a: user('a'), b: user('b') } }
  const server = await start({ port: 0, config, now: () => time })
  t.after(() => server.close())
  async function request(key, path, body, expected = 200) {
    const response = await fetch(server.url + path, {
      method: body ? 'POST' : 'GET',
      headers: { Authorization: 'Bearer ' + token(key), 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    const data = await response.json()
    assert.equal(response.status, expected, path + ' ' + JSON.stringify(data))
    return data
  }
  return {
    request,
    advance(ms) { time += ms },
    state: (owner = 'a') => request(owner, '/api/state'),
    claim: async (key = 'a-pc') => (await request(key, '/worker/claim', {})).job,
    finish: (job, key = 'a-pc') => request(key, '/worker/finish', { id: job.id, revision: job.revision, result: 'report' }),
  }
}

test('repeated submissions dispatch one action per owner, even if the response was lost', async t => {
  const { request, claim, finish } = await house(t)
  const body = { role: 'gpt', requestId: randomUUID(), kind: 'action', device: 'pc', action: 'check' }
  const first = await request('a', '/api/jobs', body)
  const retry = await request('a', '/api/jobs', body)
  assert.equal(retry.id, first.id)
  const job = await claim()
  assert.equal(job.id, first.id)
  assert.equal(await claim(), null)
  assert.deepEqual(await finish(job), { accepted: true })
  assert.equal((await request('a', '/api/jobs', body)).status, 'done')
  assert.equal(await claim(), null)

  const other = await request('b', '/api/jobs', body)
  assert.equal(other.status, 'queued')
  assert.equal((await claim('b-pc')).id, other.id)
})

test('an older tab cannot cancel or replace a newer instruction', async t => {
  const { request, claim, finish } = await house(t)
  const task = await request('a', '/api/jobs', {
    role: 'gpt', requestId: randomUUID(), kind: 'model', device: 'pc', model: 'draft', text: 'first',
  })
  const old = await claim()
  const before = { id: task.id, revision: task.revision }
  const revise = { ...before, op: 'revise', patch: { text: 'second' } }
  await request('a', '/api/change', revise)
  const next = await claim()
  assert.equal(next.input.text, 'second')
  assert.deepEqual(await finish(old), { accepted: false })
  await request('a', '/api/change', { ...before, op: 'cancel' }, 409)
  await request('a', '/api/change', revise, 409)
  await request('a', '/api/change', { id: task.id, op: 'cancel' }, 409)
  assert.deepEqual(await finish(next), { accepted: true })
})

test('disconnect notifies the owner once and only an explicit revision restarts work', async t => {
  const { request, claim, finish, advance, state } = await house(t)
  const task = await request('a', '/api/jobs', {
    role: 'gpt', requestId: randomUUID(), kind: 'model', device: 'pc', model: 'draft', text: 'first',
  })
  const receipt = { id: task.id, revision: task.revision }
  assert.equal(await claim('b-pc'), null)
  await request('b', '/api/change', { ...receipt, op: 'cancel' }, 404)
  const active = await claim()
  assert.deepEqual(await finish(active, 'b-pc'), { accepted: false })
  assert.deepEqual(await finish(active, 'a-laptop'), { accepted: false })
  advance(15_000)
  assert.deepEqual(await request('a-pc', '/worker/heartbeat', receipt), { accepted: true })
  advance(31_000)
  await t.waitFor(async () => assert.equal((await state()).jobs[0].status, 'interrupted'), { timeout: 4000 })
  assert.equal(await claim(), null)
  assert.deepEqual(await request('a-pc', '/worker/heartbeat', receipt), { accepted: false })
  assert.deepEqual(await finish(active), { accepted: false })

  await request('a', '/api/change', { ...receipt, op: 'revise', patch: { device: 'laptop', text: 'again' } })
  assert.equal(await claim(), null)
  const next = await claim('a-laptop')
  assert.equal(next.revision, 2)
  assert.deepEqual(await finish(next, 'a-laptop'), { accepted: true })
  assert.deepEqual(await finish(next, 'a-laptop'), { accepted: false })
  const notices = (await state()).messages.filter(m => m.from === 'notice')
  assert.equal(notices.length, 2)
  assert.match(notices[0].text, /失联/)
  assert.match(notices[1].text, /report/)
  const other = await state('b')
  assert.deepEqual(other.jobs, [])
  assert.deepEqual(other.messages, [])
})
