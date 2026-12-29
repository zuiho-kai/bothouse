import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

const plan = {
  role: 'claude', requestId: 'unique-test-brief', kind: 'group', device: 'pc', text: '核对周末的行程',
  lead: 'editor', members: [{ model: 'a', focus: '规划路线' }, { model: 'b', focus: '核对车次' }],
}
const me = {
  devices: { pc: { models: ['a','b','editor'], token: 'synthetic-device-test-key' } },
  models: { a: {}, b: {} },
}
const device = { owner: 'me', device: 'pc' }
const open = async (db, options = {}) => {
  const app = await compose(db, { users: { me } }, options)
  app.start()
  return app
}

test('revising a member changes only that duty and never adds a competing output format', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await open(db)
  const goal = '周六 19:00 在一楼大厅试映。汇总答一句话。'
  const claim = () => app.accept(device, 'claim', {}).job
  const finish = (job, result) => app.accept(device, 'finish', { ...job, result }).accepted
  try {
    await app.handle('me','jobs',{ ...plan, text:goal, members:[
      { model:'a', focus:'只写时间' }, { model:'b', focus:'只写地点' },
    ] })
    const first = claim(), location = claim()
    assert.ok(first.input.text.endsWith('只写时间'))
    assert.ok(!first.input.text.includes('只写地点'))
    const correction = '/改口 ' + first.id + ' 只写几点，省略星期'
    const { reply } = await app.handle('me','chat',{role:'claude',text:correction})
    assert.match(reply, /第 2 版/)
    assert.equal(finish(first,'周六'), false)
    const revised = claim()
    assert.equal(revised.title,'只写几点，省略星期')
    assert.equal(revised.input.text, first.input.text.replace('只写时间',revised.title))
    assert.ok(revised.input.text.includes(goal))
    finish(revised,'19:00')
    finish(location,'一楼大厅')
    const summary = claim()
    assert.equal(summary.input.text.split(goal).length,2)
    assert.match(summary.input.text, /只写几点，省略星期/)
    assert.doesNotMatch(summary.input.text, /只写时间|用编号标出依据|列出可核验依据/)
    assert.equal(claim(),null)
  } finally { await app.stop() }
})

test('a long summary keeps each full assignment and truncates the answers within the input limit', async () => {
  using db = new DatabaseSync(':memory:')
  const models = ['a','b','editor','d']
  const app = await compose(db, {users:{me:{devices:{pc:{models,token:'synthetic-device-token'}}}}})
  app.start()
  try {
    const members = models.map((model,i) => ({model,focus:'参'.repeat(245)+'只核对第'+i}))
    await app.handle('me','jobs',{...plan,text:'题'.repeat(600),members})
    const claim = () => app.accept(device,'claim',{}).job
    for (const model of models) {
      const part = claim()
      assert.equal(part.model,model)
      app.accept(device,'finish',{...part,result:'起初同意'+'返回'.repeat(3000)+'最终建议取消'+model})
    }
    const text = claim().input.text
    assert.ok(text.length <= 4000)
    for (const { model, focus } of members) {
      assert.ok(text.includes(focus))
      assert.ok(text.includes('最终建议取消'+model))
    }
    assert.equal(text.match(/起初同意/g).length,4)
    assert.equal(text.match(/已截断/g).length,4)
  } finally { await app.stop() }
})

test('a private command can split the same brief across personal devices and return to the first lead', async () => {
  using db = new DatabaseSync(':memory:')
  const me = { devices: {
    desk: { models:['draft'], token:'synthetic-desk-token' },
    lab: { models:['draft'], token:'synthetic-lab-token' },
  }}
  const app = await compose(db, { users:{me} })
  app.start()
  const claim = device => app.accept({ owner:'me', device }, 'claim', {}).job
  const finish = (device, job, result) => app.accept({owner:'me',device},'finish',{ ...job, result })
  try {
    const command = text => app.handle('me', 'chat', { role:'gpt',text })
    assert.match((await command('/协作 desk/draft+lab/draft 做出行计划')).reply, /汇总/)
    const original = claim('desk')
    await app.handle('me','change',{id:original.id, revision:1, op:'revise',
      patch:{text:'给出清晨出发的方案',device:'lab',model:'draft'}})
    const map = claim('desk'), schedule = claim('lab')
    assert.ok(map && schedule)
    assert.equal(map.revision,2)
    assert.match(map.input.text, /清晨出发的方案/)
    assert.equal(claim('lab'), null)
    assert.match(schedule.input.text, /核对/)
    finish('lab',schedule,'晚上有雨')
    assert.equal(claim('desk'), null)
    finish('desk',map,'沿湖骑车')
    const lead = claim('desk')
    assert.match(lead.input.text, /晚上有雨/)
    assert.match(lead.input.text, /沿湖骑车/)
    assert.equal(claim('lab'), null)
    finish('desk',lead,'上午骑车')
    assert.match(app.state('me').messages.at(-1).text,/上午骑车/)
  } finally { await app.stop() }
})

test('a split brief hands off only the latest results to one lead, including across restarts', async t => {
  const db = new DatabaseSync(':memory:')
  let app = await open(db)
  t.after(async () => { await app.stop(); db.close() })
  const send = (op, body) => app.handle('me', op, body)
  const claim = () => app.accept(device, 'claim', {}).job
  const finish = (job, result) => app.accept(device, 'finish', { ...job, result }).accepted
  await send('remember', { role:'claude',key:'私人偏好',value:'不能带到后台' })
  await send('jobs', plan)
  await send('jobs', plan)
  const first = claim(), old = claim()
  assert.equal(claim(), null)
  assert.match(first.input.text, /规划路线/)
  assert.doesNotMatch(first.input.text, /车次|私人偏好/)
  assert.match(old.input.text, /核对车次/)
  assert.doesNotMatch(old.input.text, /规划路线/)
  await send('change', { id: old.id, revision: 1, op: 'revise', patch: { text: '核对末班车' } })
  assert.equal(finish(old, '作废车次'), false)
  assert.ok(finish(first, '先到湖边'))
  assert.equal(app.state('me').messages.length, 0, 'raw drafts are only in jobs')
  await app.stop()
  app = await open(db)
  const revised = claim()
  assert.equal(revised.revision, 2)
  assert.ok(finish(revised, '21 点末班车'))
  assert.equal(finish(revised, '重复回执'), false)
  await app.stop()
  app = await open(db)
  const summary = claim()
  assert.equal(summary.model, 'editor')
  assert.match(summary.input.text, /先到湖边/)
  assert.match(summary.input.text, /21 点末班车/)
  assert.doesNotMatch(summary.input.text, /作废车次|私人偏好|重复回执/)
  assert.equal(claim(), null)
  await assert.rejects(send('change', { id: first.id, revision: 1, op:'revise', patch: { text:'重新规划' } }), /汇总/)
  assert.ok(finish(summary, '20 点前回到车站'))
  await send('jobs', plan)
  assert.equal(claim(), null)
  const state = app.state('me')
  assert.equal(state.jobs.length, 3)
  assert.deepEqual(state.jobs.find(j => j.id === summary.id).references.map(r => r.revision), [1, 2])
  assert.equal(state.facts.claude.length, 1)
  assert.equal(state.messages.length, 2)
  assert.match(state.messages[0].text, /汇总/)
  assert.match(state.messages[1].text, /20 点前/)
})

test('no partial dispatch for an unavailable member and no synthesis after failure or cancellation', async () => {
  using db = new DatabaseSync(':memory:')
  const app = await open(db)
  const launch = body => app.handle('me', 'jobs', body)
  try {
    await assert.rejects(launch({ ...plan, members: [plan.members[0], { model: 'unavailable', focus:'核对' }] }))
    await assert.rejects(launch({ ...plan, lead: 'absent' }))
    assert.equal(app.state('me').jobs.length, 0)
    for (const op of ['failure','cancel']) {
      await launch({ ...plan, requestId:'request-id-' + op })
      const claim = () => app.accept(device, 'claim', {}).job
      const one = claim(), two = claim()
      if (op === 'failure') app.accept(device, 'finish', { ...one, error: '无法查证' })
      else await app.handle('me', 'change', { id:one.id, revision:1, op:'cancel' })
      app.accept(device, 'finish', { ...two, result: '仅一份' })
      assert.equal(claim(), null)
    }
    assert.equal(app.state('me').jobs.length, 4)
    assert.equal(app.state('me').messages.length, 1)
  } finally { await app.stop() }
})

test('an explicit collaboration uses exactly two independent calls and one bounded summary', async t => {
  using db = new DatabaseSync(':memory:')
  const inputs = []
  const app = await open(db, { async execute(job) {
    inputs.push(job.input.text)
    return job.input.text.includes('请汇总下面') ? '汇总结果' : '简报'.repeat(4000)
  } })
  try {
    const chat = text => app.handle('me','chat',{ role:'gpt',text })
    assert.match((await chat('/协作 a+b 花园维护')).reply, /汇总/)
    await t.waitFor(() => assert.ok(app.state('me').messages.some(m => m.text.includes('汇总结果'))))
    assert.equal(inputs.length, 3)
    assert.ok(inputs[2].length < 4000)
    assert.match(inputs[2], /已截断/)
    assert.equal(app.state('me').facts.gpt.length, 0)
  } finally { await app.stop() }
})
