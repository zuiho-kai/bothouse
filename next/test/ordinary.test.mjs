import assert from 'node:assert/strict'
import { test } from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { compose } from '../app.mjs'
import { buildMessages } from '../adapters/models.mjs'
import { createQueue } from '../work/queue.mjs'
import { start } from '../start.mjs'

async function turn(extra) {
  using db = new DatabaseSync(':memory:')
  const requests = []
  const config = { users: { me: { defaultModel: 'fixture', models: { fixture: {} } } }, life: extra }
  if (extra) config.users.me.devices = { desk: { token: 'synthetic-worker-for-regression' } }
  const app = await compose(db, config, {
    generate(_, input) { requests.push(buildMessages(input)); return '给我看看。' },
  })
  app.start()
  try {
    if (extra) {
      for (let i = 0; i < 97; i++) await app.handle('me', 'roles', { name: '室友' + i, description: '独立角色' })
      await app.handle('me', 'remember', { role: 'gpt', key: '历史项目', value: '无关背景' })
      await app.handle('me', 'jobs', { role: 'gpt', device: 'desk', kind: 'inventory' })
      assert.equal(app.state('me').roles.length, 100)
    }
    const before = app.state('me').jobs.length
    await app.handle('me', 'chat', { role: 'claude', text: '看看这句话' })
    assert.equal(app.state('me').jobs.length, before)
    assert.equal(requests.length, 1)
    return requests[0]
  } finally { await app.stop() }
}

test('100 residents and work on a second device add no tools, workers or context to the same simple turn', async () => {
  assert.deepEqual(await turn(true), await turn(false))
})

test('two blocked executors leave foreground chat and direct execution available', async t => {
  const allBusy = Promise.withResolvers(), release = Promise.withResolvers(), started = [], requests = []
  const { url, close } = await start({ port: 0,
    config: { users: { me: { models: { first: {}, second: {} } } } },
    generate(_, input) { requests.push(buildMessages(input)); return '完成' },
    async execute(job) {
      started.push(job.model)
      if (started.length === 2) allBusy.resolve()
      await release.promise
      return job.model + ' 的结果'
    },
  })
  t.after(async () => { release.resolve(); await close() })
  async function post(op, body) {
    const res = await fetch(url + '/api/' + op, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'claude', ...body }),
    })
    assert.equal(res.status, 200)
    return res.json()
  }
  for (const model of ['first','second']) await post('jobs', { model, kind: 'model', text: '独立给出一份结果' })
  await allBusy.promise
  await post('chat', { text: '/记住 检查=这条不应出现在直达模式' })
  await post('chat', { model: 'first', text: '晚上好' })
  const direct = await post('chat', { direct: true, model: 'first', text: '检查这行代码' })
  assert.equal(direct.reply, '完成')
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[1], [{ role: 'user', content: '检查这行代码' }])
  const state = () => fetch(url + '/api/state').then(r => r.json())
  assert.deepEqual((await state()).jobs.map(j => j.status), ['running','running'])
  release.resolve()
  await t.waitFor(async () => assert.ok((await state()).jobs.every(j => j.status === 'done')))
  const after = await state()
  assert.equal(after.messages.filter(m => m.from === 'notice').length, 2)
  assert.equal(after.facts.claude.length, 1, 'results do not silently become long-term facts')
  const j = after.jobs[0]
  await post('save-result', { id: j.id, revision:j.revision, key: '实验结论', value:j.result })
  const saved = (await state()).facts.claude.find(f => f.key === '实验结论')
  assert.equal(saved.source.jobId, j.id)
  assert.equal(saved.source.revision, 1)
  assert.equal(requests.length, 2)
})

test('scheduled reminders stay quiet until due and a revised time replaces the earlier wakeup', async () => {
  using db = new DatabaseSync(':memory:')
  let now = 1000
  const app = await compose(db, {}, { now: () => now })
  app.start()
  try {
    const job = await app.handle('me', 'jobs', { role: 'gpt', kind: 'reminder', text: '待办', readyAt: 3000 })
    await app.handle('me', 'change', { id:job.id, revision:job.revision, op:'revise', patch:{ readyAt:5000, text:'新约定' } })
    const q = createQueue(db, () => now)
    now = 3001
    assert.equal(q.claim('me', 'clock'), null)
    now = 5000
    const due = q.claim('me','clock')
    assert.equal(due.input.text, '新约定')
    assert.equal(due.revision, 2)
    assert.equal(q.claim('me','clock'), null)
  } finally { await app.stop() }
})

test('a future tea uses the corrected preference, once per period, even after reopening', async () => {
  using db = new DatabaseSync(':memory:')
  let now = new Date(2026,10,10,9,0).getTime()
  async function open() {
    const app = await compose(db, {}, { now: () => now })
    app.start()
    return app
  }
  let app = await open()
  await app.handle('me','chat',{ role:'gpt',text:'以后晚上喝咖啡' })
  await app.handle('me','chat',{ role:'gpt',text:'以后晚上改喝绿茶' })
  await app.stop()
  now += 10 * 3600000
  for (let n = 0; n < 2; n++) {
    app = await open()
    try {
      const records = app.state('me').events.filter(e => e.kind === 'routine')
      assert.equal(records.length,1)
      assert.match(records[0].text,/GPT.*绿茶/)
    } finally { await app.stop() }
  }
})

test('an unclaimed device job prompts once, survives restart and still delivers its final receipt', async () => {
  using db = new DatabaseSync(':memory:')
  let now = 1000
  const config = { users: { me: { devices: { desk: { token:'synthetic-offline-worker' } } } } }
  const boot = async () => {
    const app = await compose(db, config, { now: () => now, generate: assert.fail })
    app.start()
    return app
  }
  let app = await boot()
  try {
    await app.handle('me', 'jobs', { role:'gpt', device:'desk', kind:'inventory' })
    assert.deepEqual(app.state('me').messages, [])
    for (let attempt = 0; attempt < 2; attempt++) {
      await app.stop()
      now += 70000
      app = await boot()
      const { messages, jobs } = app.state('me')
      assert.equal(messages.length, 1)
      assert.match(messages[0].text, /还没接单/)
      assert.equal(jobs[0].status, 'queued')
    }
    const client = { owner:'me', device:'desk' }
    const { job } = app.accept(client,'claim',{})
    assert.ok(app.accept(client,'finish',{ ...job,result:'已恢复' }).accepted)
    assert.equal(app.state('me').messages.length, 2)
    assert.match(app.state('me').messages.at(-1).text, /已恢复/)
  } finally { await app.stop() }
})
