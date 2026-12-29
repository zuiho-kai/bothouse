import test from 'node:test'
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { start } from '../start.mjs'
import { startDualEntry } from '../examples/dual-entry.mjs'
import { localWorkspace } from '../adapters/workspace.mjs'
import { openTour } from '../examples/tour.mjs'
import { launchLocalAI } from '../local-ai.mjs'

test('the tour does not touch a regular account, an existing database or a second visit', async t => {
  await assert.rejects(launchLocalAI(['--tour','--duo','--data','house']),/临时数据/)
  const personal = await start({port:0,config:{life:false}})
  t.after(()=>personal.close())
  await assert.rejects(openTour(personal.url),/新开的本机示例/)
  const before = await (await fetch(personal.url+'/api/state')).json()
  assert.deepEqual([before.messages,before.forum,before.hive.groups],[[],[],[]])
  assert.deepEqual(before.channels, [])
})

test('one temporary tour shares its two models, web account and original QQ return route', async t => {
  const calls = [], receipts = []
  await using models = createServer(async (req, res) => {
    let text = ''
    for await (const chunk of req.setEncoding('utf8')) text += chunk
    const { model } = JSON.parse(text)
    calls.push(model)
    res.end(JSON.stringify({ choices: [{ message: { content: '来自 ' + model } }] }))
  }).listen(0, '127.0.0.1')
  await once(models, 'listening')
  const config = model => ({ type:'chat', model, baseUrl:'http://127.0.0.1:' + models.address().port + '/v1' })
  const me = { ...localWorkspace(), defaultModel:'first', models:{ first:config('first'), second:config('second') } }
  const room = await startDualEntry({ users:{me}, tour:true, deliver:reply=>receipts.push(reply.message) })
  try {
    await openTour(room.url)
    const page = await (await fetch(room.demoUrl)).text()
    assert.ok(page.includes(room.url + '/#chat/claude'))
    const state = async () => (await fetch(room.url + '/api/state?role=claude&view=desk')).json()
    const initial = await state()
    assert.deepEqual(initial.channelBindings, [{platform:'onebot',role:'claude'}])
    assert.equal(initial.forum[0].revision, 2)
    assert.deepEqual(receipts, [])
    await room.send('请写一句问候')
    assert.deepEqual(receipts, ['来自 first\n\n对话回复 · 本轮未派工。'])
    assert.ok((await state()).messages.some(m => m.channel==='onebot' && m.text==='来自 first'))
    await room.send('/盘点')
    await t.waitFor(() => assert.match(receipts[2] ?? '', /Start-Tour\.cmd/))
    const done = await state()
    assert.ok(done.jobs.some(job => job.result?.includes('Start-Tour.cmd')))
    assert.deepEqual(new Set(calls), new Set(['first', 'second']))
  } finally {
    await room.close()
  }
  await assert.rejects(fetch(room.url))
  await assert.rejects(fetch(room.demoUrl))
})

test('a CPU tour has two actual assignments and a corrected source, only the relevant page gets the full thread', async t => {
  const calls = []
  const house = await start({port:0, config:{life:false,users:{me:{
    defaultModel:'first',models:{first:{},second:{}},
  }}}, localAI:true,tour:true,
  generate(model,input) {
    calls.push(input)
    return input.sources[0].text+' [1]'
  },
  execute(job) {return '执行结果 '+job.model},
  })
  t.after(()=>house.close())
  const read = async view => (await (await fetch(house.url+'/api/state?view='+view)).json())
  await openTour(house.url)
  await assert.rejects(openTour(house.url), /新开的本机示例/)
  const desk = await read('desk')
  const [{id}] = desk.hive.groups
  assert.ok(id)
  assert.equal(desk.hive.groups[0].messages,undefined)
  assert.equal(desk.forum[0].replies,undefined)
  assert.equal(desk.forum[0].replyCount,1)
  assert.equal(desk.forum[0].revision,2)
  assert.equal((await read('forum')).forum[0].history.length,2)
  assert.equal(calls.length,1)
  assert.equal(calls[0].sources[0].revision,2)
  assert.doesNotMatch(JSON.stringify(calls[0]),/东门/)
  assert.match(calls[0].sources[0].text,/北门/)
  assert.equal(desk.town.residents.filter(r=>r.activity).length,2)
  await t.waitFor(async () => {
    const group = (await read('group/'+id)).hive.groups[0]
    assert.equal(group.tasks.length,2)
    assert.equal(group.workflow.used,2)
    assert.equal(group.workflow.limit,2)
    assert.equal(group.workflow.lead,'user')
    assert.equal(group.workflow.verdict,undefined)
    assert.deepEqual(group.tasks.map(t=>t.results[0]?.text),['执行结果 first','执行结果 second'])
    assert.equal(group.messages.filter(m=>m.type==='deliver').length,2)
  })
})
