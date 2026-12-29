import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createNativeClock } from '../runtime/clock.mjs'

function sample() {
  let now = 0
  const clock = createNativeClock(() => now)
  return {
    at(value) { now = value },
    call(action,fields={},name='shared') {
      const result = clock({op:'clock',text:JSON.stringify({name,action,...fields})})
      assert.equal(result.ok,true)
      return result.rows
    }
  }
}

test('one deadline across scheduled, one-shot and heartbeat calls; overdue keys are taken once', () => {
  const {call,at} = sample()
  assert.equal(call('set',{key:'cron',at:10}).wake,10)
  assert.equal(call('set',{key:'timer',at:8}).wake,8)
  assert.equal(call('set',{key:'heartbeat',at:10}).wake,8)
  assert.deepEqual(call('tick'),{due:[],wake:8})
  at(10)
  assert.deepEqual(call('tick'),{due:['timer','cron','heartbeat']})
  assert.deepEqual(call('tick'),{due:[]})
  at(1)
  assert.deepEqual(call('tick'),{due:[]})
})

test('replacement, cancellation and close affect only their own registrations', () => {
  const {call,at} = sample()
  call('set',{key:'cron',at:5})
  call('set',{key:'cron',at:9},'another')
  call('set',{key:'once',at:6})
  assert.equal(call('set',{key:'cron',at:10}).wake,6)
  assert.equal(call('next',{key:'cron'}).at,10)
  at(5)
  assert.deepEqual(call('tick'),{due:[],wake:6})
  assert.deepEqual(call('remove',{key:'once'}),{removed:true,wake:10})
  assert.equal(call('remove',{key:'once'}).removed,false)
  call('close')
  at(10)
  assert.deepEqual(call('tick'),{due:[]})
  assert.deepEqual(call('tick',{},'another'),{due:['cron']})
})

test('the first call after an ambiguous failure restores only unclaimed deadlines', () => {
  const {call,at} = sample()
  call('set',{key:'dropped',at:8})
  call('set',{key:'remaining',at:10})
  at(12)
  assert.deepEqual(call('tick',{restore:{remaining:10,future:20}}),{due:['remaining'],wake:20})
  assert.deepEqual(call('tick'),{due:[],wake:20})
})
