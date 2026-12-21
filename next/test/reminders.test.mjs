import assert from 'node:assert/strict'
import { lstat, mkdtemp, unlink } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { start } from '../start.mjs'

async function chat(house, text) {
  const response = await fetch(house.url + '/api/chat', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ role: 'gpt', text }),
  })
  assert.equal(response.status, 200)
  return (await response.json()).reply
}
const state = async house => (await fetch(house.url + '/api/state')).json()

async function confirm(house, text) {
  const before = (await state(house)).jobs
  const plan = await chat(house,text)
  assert.deepEqual((await state(house)).jobs,before,text)
  assert.match(plan,/\/确认 [a-f0-9]{8}/)
  return chat(house,plan.match(/\/确认 [a-f0-9]{8}/)[0])
}

test('explicit local reminders use the clock queue, confirm the date and make no model calls', async t => {
  const local = (day, hour, minute, second = 0) => +new Date(2026, 11, day, hour, minute, second)
  const config = { life: false, users: { me: { models: { fixture: {} }, defaultModel: 'fixture' } } }
  let calls = 0
  const house = await start({ port: 0, config, now: () => local(31, 12, 5), generate: () => { calls++; return 'chat' } })
  t.after(() => house.close())
  for (const [message, content, due, display] of [
    ['10分钟后提醒我回电话', '回电话', local(31, 12, 15), '2026年12月31日 12:15'],
    ['提醒我明天上午九点半开例会', '开例会', local(32, 9, 30), '2027年1月1日 09:30'],
    ['今晚 20:30 提醒我发周报', '发周报', local(31, 20, 30), '2026年12月31日 20:30'],
    ['2 小时后提醒我看邮件', '看邮件', local(31, 14, 5), '2026年12月31日 14:05'],
    ['明天下午三点提醒我核对账单', '核对账单', local(32, 15, 0), '2027年1月1日 15:00'],
    ['/提醒 10秒 保存文档', '保存文档', local(31, 12, 5, 10), '2026年12月31日 12:05:10'],
  ]) {
    const reply = await (message.startsWith('/') ? chat : confirm)(house, message)
    const [job] = (await state(house)).jobs
    assert.equal(job?.device, 'clock', message)
    assert.equal(job.input.text, content)
    assert.equal(job.readyAt, due)
    assert.ok(reply.includes(display) && reply.includes(content) && reply.includes(job.id.slice(0, 8)), reply)
  }
  for (const text of ['0分钟后提醒我出发', '-1秒后提醒我起床', '今天上午九点提醒我出发', '明天25:00提醒我开会',
    '提醒我明天上午9:61开会', '提醒我明天上午9:30:60开会', '今晚 20:30 提醒我', '/提醒 0秒 工作']) {
    assert.doesNotMatch(await chat(house, text), /编号|chat/)
  }
  const { jobs } = await state(house)
  assert.equal(jobs.length, 6)
  const phone = jobs.find(j => j.input.text === '回电话')
  const code = phone.id.slice(0, 8)
  const edit = await chat(house, '/改口 ' + code + ' 给客户回电话')
  assert.match(edit, /12:15.*给客户回电话/)
  assert.ok(edit.includes(code))
  await chat(house, '/取消 ' + code)
  assert.equal((await state(house)).jobs.find(j => j.id === phone.id).status, 'cancelled')
  assert.equal(calls, 0)
})

test('short edits reschedule one reminder and a named cancellation never stops another', async t => {
  const house = await start({ port:0, now:()=>100000, config:{ life:false } })
  t.after(()=>house.close())
  await confirm(house, '半小时后提醒我开窗')
  for (const [input,time] of [['改成10秒后提醒我开窗',110000],['改成一分钟后提醒我开窗',160000]]) {
    await confirm(house,input)
    const { jobs } = await state(house)
    assert.equal(jobs.length,1)
    assert.equal(jobs[0].readyAt,time)
    assert.equal(jobs[0].input.text,'开窗')
  }
  await confirm(house,'30秒后提醒我带钥匙')
  assert.match(await chat(house,'改成20秒后提醒我关窗'),/有多项/)
  await chat(house,'取消刚才的带钥匙提醒')
  await chat(house,'取消刚才的买书提醒')
  await chat(house,'取消这个开窗提醒？')
  const { jobs } = await state(house)
  assert.equal(jobs.find(j=>j.input.text==='开窗').status,'queued')
  assert.equal(jobs.find(j=>j.input.text==='带钥匙').status,'cancelled')
})

test('changing just the time keeps the subject, original identity and a single delivery', async t => {
  let now = +new Date(2026, 11, 16, 18)
  const house = await start({ port:0, now:()=>now, config:{ life:false } })
  t.after(()=>house.close())
  await confirm(house,'2分钟后提醒我开窗')
  const [first] = (await state(house)).jobs
  assert.match(await confirm(house,'改成一分钟后'),/第 2 版.*18:01.*「开窗」/)
  assert.match(await confirm(house,'把刚才的提醒改成明早九点吧。'),/第 3 版.*09:00.*「开窗」/)
  assert.match(await chat(house,'/改口 ' + first.id.slice(0,8) + ' 一分钟后'),/第 4 版.*18:01.*「开窗」/)
  await chat(house,'改成半小时后吗？')
  await confirm(house,'30秒后提醒我拿快递')
  assert.match(await chat(house,'改成半小时后'),/有多项提醒/)
  const jobs = (await state(house)).jobs
  assert.equal(jobs.length,2)
  assert.equal(jobs.find(j=>j.id===first.id).readyAt,now+60_000)
  now += 120_000
  await t.waitFor(async () => assert.equal((await state(house)).jobs.filter(j=>j.status==='done').length,2), { timeout:4000 })
  const inbox = (await state(house)).messages.filter(m=>m.from==='notice')
  assert.equal(inbox.filter(m=>m.text.includes('开窗')).length,1)
})

test('quotes, questions, negations and requests for a plan cannot enqueue work', async t => {
  const house = await start({ port: 0, config: { life: false } })
  t.after(() => house.close())
  for (const text of [
    '“10分钟后提醒我回电话”', '> 10分钟后提醒我回电话', '翻译这句话：提醒我明天上午九点半开会',
    '可以10分钟后提醒我回电话吗？', '10分钟后提醒我回电话可以吗', '提醒我明天上午九点半开会？',
    '不要提醒我明天上午九点半开会', '10分钟后不要提醒我回电话', '10分钟后提醒我回电话，先别做',
    '先给方案，10分钟后提醒我回电话', '提醒我明天上午九点开会，先给我一个方案',
    '提醒我明天九点半开会的英文怎么说', '10分钟后提醒我回电话是不是太晚了',
    '10分钟后提醒我看邮件，等我确认', '10分钟后提醒我回电话，先不执行',
    '15分钟后提醒我关窗，这只是个例子，先聊聊措辞。', '提醒我15分钟后关窗，这句话翻成法语。',
    '15分钟后提醒我关窗。把这行字抄一遍', '15分钟后提醒我关窗; translate this',
    '明天上午九点给我发邮件', '10分钟后帮我安排两个人汇总',
  ]) {
    await chat(house, text)
    assert.deepEqual((await state(house)).jobs, [], text)
  }
})

test('a persisted reminder fires once on the timer after restart, never before its deadline', async t => {
  const data = await mkdtemp(join(tmpdir(), 'bothouse-reminder-'))
  let now = +new Date(2026, 11, 16, 23, 58)
  const open = () => start({ data, port: 0, config: { life: false }, now: () => now })
  let house = await open()
  t.after(async () => {
    await house.close()
    const file = join(data, 'house.sqlite')
    assert.ok((await lstat(file)).isFile())
    t.diagnostic('Removing temporary reminder database ' + file)
    await unlink(file)
  })
  const reply = await confirm(house, '2分钟后提醒我核对合同')
  assert.match(reply, /2026年12月17日 00:00/)
  await house.close()
  now += 119999
  house = await open()
  assert.equal((await state(house)).jobs[0].status, 'queued')
  now++
  await t.waitFor(async () => assert.equal((await state(house)).jobs[0].status, 'done'), { timeout: 4000 })
  await house.close()
  house = await open()
  const notices = (await state(house)).messages.filter(m => m.from === 'notice')
  assert.deepEqual(notices.map(m => m.text), ['到时间了，核对合同'])
})
