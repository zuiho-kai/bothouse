import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'

const binding = { owner:'me', device:'pc' }
const hive = { agent:'member', group:'team', task:'task' }
function setup(t, run) {
  const db = new DatabaseSync(':memory:')
  let time = 1000
  const now = () => time
  const queue = createQueue(db, now)
  const profiles = new Map([['me', {
    devices:{ pc:{models:['claude','codex'],editable:true}, other:{models:['claude']} },
    models:{ custom:{type:'chat'} },
    chatModels:new Map([['pc/claude',{ type:'device',device:'pc',model:'claude' }]]),
  }]])
  const work = createWork({ profiles, queue, run, now, deliver:()=>{}, started:()=>{} })
  t.after(() => { work.stop(); db.close() })
  return {
    work, queue, advance:ms => { time += ms },
    list:() => work.activity('me'), cursor:() => work.activityCursor('me'),
  }
}

test('activity follows actual starts, trusted scope and serving clock, never raw arguments', t => {
  const { work, queue, list, cursor, advance } = setup(t)
  const spec = { id:'job', model:'pc/claude', text:'private prompt', workspace:'private path',
    source:{ hive, token:'private source' }, edit:true }
  work.schedule('me','role',spec)
  assert.deepEqual(list(),[])
  const { job, reportActivity } = work.accept(binding,'claim',{})
  assert.equal(reportActivity,true)
  assert.equal(list()[0].mode,'claimed')
  assert.deepEqual(work.activity('other'),[])
  assert.equal(work.activityCursor('other'),0)
  const beat = (activity, target=binding) => work.accept(target,'heartbeat',{
    id:job.id,revision:job.revision,activity,startedAt:-1,agent:'spoof',
  }).accepted
  const initial = cursor()
  assert.equal(beat('claude',{ ...binding,device:'other' }),false)
  assert.equal(beat('claude',{ ...binding,owner:'other' }),false)
  for (const code of [undefined,'private tool','__proto__','constructor',['read'],'git','inventory','patch','codex'])
    assert.equal(beat(code),true)
  assert.equal(cursor(),initial)
  advance(150)
  assert.equal(beat('claude'),true)
  assert.ok(cursor()>initial)
  const cli = cursor()
  advance(250)
  beat('claude')
  assert.equal(cursor(),cli)
  beat('read')
  assert.ok(cursor()>cli)
  advance(500)
  beat('edit')
  assert.deepEqual(list(),[{
    id:'job',revision:1,device:'pc',model:'claude',kind:'model',...hive,
    tool:'Edit',mode:'edit',startedAt:1150,elapsedMs:750,
  }])
  list()[0].tool='spoof'
  assert.equal(list()[0].tool,'Edit')
  assert.equal(work.accept(binding,'finish',{ ...job,result:'ok' }).accepted,true)
  assert.equal(beat('write'),false)
  assert.deepEqual(list(),[])
  assert.equal(queue.get('me','job').status,'done')
})

test('activity drops on revision, cancellation, stale, failure and stop, including late reports', t => {
  const { work,list,advance } = setup(t)
  const claim = id => {
    work.submit('me','role',{device:'pc',kind:'model',model:'claude',text:'test'}, {}, id)
    return work.accept(binding,'claim',{}).job
  }
  const beat = (job,activity) => work.accept(binding,'heartbeat',{...job,activity}).accepted
  const first = claim('cancel')
  beat(first,'claude')
  beat(first,'edit')
  assert.equal(list()[0].mode,'cli')
  work.change('me',first.id,'revise',{text:'updated'})
  assert.deepEqual(list(),[])
  const second = work.accept(binding,'claim',{}).job
  assert.equal(second.revision,2)
  assert.equal(beat(first,'read'),false)
  assert.equal(list()[0].mode,'claimed')
  work.change('me',first.id,'cancel')
  assert.equal(beat(second,'read'),false)
  assert.deepEqual(list(),[])
  const stale = claim('stale')
  advance(30_001)
  work.tick()
  assert.deepEqual(list(),[])
  assert.equal(beat(stale,'read'),false)
  const failed = claim('failed')
  work.accept(binding,'finish',{ ...failed,error:'failed' })
  assert.deepEqual(list(),[])
  claim('stop')
  work.stop()
  assert.deepEqual(list(),[])
})

test('only a live revision can restore a remote activity after a hub restart', t => {
  const { work,list,cursor } = setup(t)
  work.start()
  work.submit('me','role',{device:'pc',kind:'model',model:'codex',text:'test'}, {}, 'restart')
  const { job } = work.accept(binding,'claim',{})
  const beat = () => work.accept(binding,'heartbeat',{...job,activity:'codex'}).accepted
  assert.equal(beat(),true)
  work.stop()
  assert.deepEqual(list(),[])
  work.start()
  assert.equal(beat(),true)
  assert.equal(list()[0].tool,'Codex')
  const seen = cursor()
  assert.equal(beat(),true)
  assert.equal(cursor(),seen)
  work.change('me',job.id,'cancel')
  assert.equal(beat(),false)
  assert.deepEqual(list(),[])
})

test('local runs supply live callbacks, ignore superseded callbacks and clear completed activity', async t => {
  const calls = []
  const { work,list } = setup(t,(job,config,signal,report) => {
    const { promise,resolve } = Promise.withResolvers()
    calls.push({ signal,report,resolve })
    return promise
  })
  work.submit('me','role',{ kind:'model',model:'custom',text:'hi' }, {}, 'local-job')
  work.start()
  const [old] = calls
  old.report('chat')
  assert.equal(list()[0].tool,'Chat Completions')
  work.change('me','local-job','revise',{text:'later'})
  assert.equal(old.signal.aborted,true)
  old.report('anthropic')
  old.resolve('old')
  await setImmediate()
  assert.equal(list()[0].mode,'claimed')
  calls[1].report('chat')
  assert.equal(list()[0].mode,'api')
  calls[1].resolve('done')
  await setImmediate()
  assert.equal(work.get('me','local-job').result,'done')
  assert.deepEqual(list(),[])
})
