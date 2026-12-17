import test from 'node:test'
import assert from 'node:assert/strict'
import { start } from '../start.mjs'
import { openTour } from '../examples/tour.mjs'
import { launchLocalAI } from '../local-ai.mjs'

test('the tour does not touch a regular account, an existing database or a second visit', async t => {
  await assert.rejects(launchLocalAI(['--tour','--duo','--data','house']),/临时数据/)
  const personal = await start({port:0,config:{life:false}})
  t.after(()=>personal.close())
  await assert.rejects(openTour(personal.url),/新开的本机示例/)
  const before = await (await fetch(personal.url+'/api/state')).json()
  assert.deepEqual([before.messages,before.forum,before.hive.groups],[[],[],[]])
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
    assert.deepEqual(group.tasks.map(t=>t.results[0]?.text),['执行结果 first','执行结果 second'])
    assert.equal(group.messages.filter(m=>m.type==='deliver').length,2)
  })
})
