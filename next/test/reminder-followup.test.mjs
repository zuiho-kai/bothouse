import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

const now = +new Date(2026, 11, 18, 12)
async function house(t) {
  const db = new DatabaseSync(':memory:')
  const app = await compose(db,{life:false,users:{me:{}}},{now:()=>now,execute:assert.fail,generate:assert.fail})
  t.after(async()=>{ await app.stop(); db.close() })
  const chat = async text => (await app.handle('me','chat',{role:'claude',source:'pet',text})).reply
  const jobs = () => app.state('me','claude').jobs
  async function confirm(text) {
    const before = jobs()
    const plan = await chat(text)
    assert.deepEqual(jobs(),before)
    return chat(plan.match(/\/确认 [a-f0-9]{8}/)[0])
  }
  await confirm('十分钟后提醒我关火')
  const [original] = jobs()
  const edit = '/改口 ' + original.id.slice(0,8) + ' '
  return {chat,confirm,jobs,original,edit,revise: text => app.handle('me','change',{
    id:original.id,revision:original.revision,op:'revise',patch:{text},
  })}
}

test('a change of topic breaks the link between a bare time correction and the only pending reminder', async t => {
  const {chat,jobs,original,edit} = await house(t)
  await chat('下午三点开项目会')
  const reply = await chat('改成20分钟后')
  assert.deepEqual(jobs(),[original])
  assert.match(reply,/\/改口/)
  assert.match(await chat(edit+'20分钟后'),/第 2 版.*12:20.*「关火」/)
})

test('an uncertain time must never become the replacement text of a reminder', async t => {
  const {chat,jobs,original,edit} = await house(t)
  for (const text of ['把刚才的提醒改成明天上午十点可以吧', edit+'明早九点左右', '刚才的提醒改为明天上午']) {
    const reply = await chat(text)
    assert.deepEqual(jobs(),[original],text)
    assert.match(reply,/时间.*原提醒未修改/)
  }
})

test('successive edits distinguish a new time, a new subject and an explicit change to both', async t => {
  const {confirm,jobs,original} = await house(t)
  assert.match(await confirm('改成20分钟后'),/第 2 版.*12:20.*「关火」/)
  assert.match(await confirm('改成明早九点吧。'),/第 3 版.*09:00.*「关火」/)
  assert.match(await confirm('把刚才的提醒改为关窗'),/第 4 版.*09:00.*「关窗」/)
  assert.match(await confirm('改成一分钟后提醒我开窗'),/第 5 版.*12:01.*「开窗」/)
  assert.deepEqual(jobs().map(j=>[j.id,j.readyAt,j.input.text]),[[original.id,now+60000,'开窗']])
})

test('a superseded reminder confirmation cannot change a newly edited subject', async t => {
  const {chat,jobs,revise} = await house(t)
  await revise('去取快递')
  const current = jobs()
  assert.match(await chat('改成20分钟后'),/\/改口/)
  assert.deepEqual(jobs(),current)
})

test('multiple reminders still require a number or an explicit subject', async t => {
  const {chat,jobs,original,edit} = await house(t)
  await chat('/提醒 2分钟 拿钥匙')
  const current = jobs()
  assert.match(await chat('改成半小时后'),/有多项提醒/)
  assert.deepEqual(jobs(),current)
  assert.match(await chat(edit+'关掉燃气'),/12:10.*「关掉燃气」/)
  assert.match(await chat('取消刚才的拿钥匙提醒'),/已取消/)
  assert.equal(jobs().find(j=>j.id===original.id).status,'queued')
  assert.equal(jobs().find(j=>j.id!==original.id).status,'cancelled')
})
