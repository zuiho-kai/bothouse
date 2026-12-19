import assert from 'node:assert/strict'
import test from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { createGroups } from '../hive/groups.mjs'
import { createStreams } from '../hive/stream.mjs'

function room(t, mode='review', gated=true) {
  const db = new DatabaseSync(':memory:')
  t.after(()=>db.close())
  const streams = createStreams(db)
  const groups = createGroups(streams)
  const act = (op, data={}, actor) => groups.change('me',{op,id:'room',...data},actor)
  const get = () => groups.get('me','room')
  act('create',{mode,members:['a','b','c'],workflow:gated ? {criteria:'逐页核实',limit:9,lead:'a'} : undefined})
  if (mode==='review') {
    act('task',{taskId:'draft',title:'原稿',assignee:'a'})
    for (const [i,assignee] of ['b','c'].entries())
      act('task',{taskId:'review-'+i,title:'校对',assignee,dependsOn:['draft']})
  }
  return {act,get,streams}
}

test('a review role cannot take over another role through a user or member transfer',t=>{
  const {act,get} = room(t)
  const before = get()
  for (const [taskId,assignee,actor] of [['draft','b'],['review-0','a'],['review-1','b'],['draft','c','a']])
    assert.throws(()=>act('assign',{taskId,assignee},actor),{status:409})
  assert.deepEqual(get(),before)
  act('task',{taskId:'extra',title:'额外要求',assignee:'b'})
  assert.equal(act('assign',{taskId:'extra',assignee:'a'}).tasks.at(-1).assignee,'a')
  const ordinary = room(t,'review',false)
  assert.equal(ordinary.act('assign',{taskId:'draft',assignee:'b'}).tasks[0].assignee,'b')
})

test('stored self-review cannot be accepted and can be repaired by transferring to the free member',t=>{
  const {act,get,streams} = room(t)
  // Replay events written before self-review was disallowed.
  const append = event => streams.append('me','group','room',{id:crypto.randomUUID(),at:1,from:'user',...event})
  append({type:'assign',taskId:'draft',revision:1,assignee:'b'})
  for (const task of get().tasks)
    append({type:'deliver',taskId:task.id,revision:task.revision,from:task.assignee,text:'已核对'})
  const evaluate = () => act('evaluate',{revision:get().workflow.revision,status:'accepted',note:'逐页核实无误'})
  assert.throws(evaluate,{status:409})
  assert.equal(get().workflow.lead,'b')
  append({type:'evaluate',status:'accepted',note:'旧版误通过'})
  assert.equal(get().workflow.review.conflict,true)
  assert.equal(get().workflow.verdict,undefined)
  const fixed = act('assign',{taskId:'review-0',assignee:'a'})
  assert.equal(fixed.workflow.review.conflict,false)
  assert.equal(fixed.tasks[1].status,'open')
  act('claim',{taskId:'review-0'},'a')
  act('deliver',{taskId:'review-0',text:'已重新核实'},'a')
  assert.equal(evaluate().workflow.verdict.status,'accepted')
})

test('the workflow lead follows a reassigned summary without changing contributor roles',t=>{
  const { act } = room(t,'proposals')
  act('task',{taskId:'summary',title:'汇总交付',assignee:'a'})
  assert.equal(act('assign',{taskId:'summary',assignee:'c'}).workflow.lead,'c')
})
