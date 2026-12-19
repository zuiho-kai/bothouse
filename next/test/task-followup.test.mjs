import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'

const review = '开个出行群，让 Codex 完成初稿，再让 Claude Code 独立复核'
const brief = '测试 main 分支，只读，保留 main 的执行记录'
const start = '/后台 desk/codex ' + brief

async function house(t) {
  const db = new DatabaseSync(':memory:')
  const devices = {desk:{token:randomUUID(),models:['codex']},office:{token:randomUUID(),models:['claude']}}
  const me = {legacyIntake:true,models:{Chat:{}},defaultModel:'Chat',devices}
  const generated = []
  const app = await compose(db,{life:false,users:{me}},{execute:assert.fail,generate(_,input){
    generated.push(input.text)
    return '普通回复'
  }})
  app.start()
  t.after(async()=>{ await app.stop(); db.close() })
  const chat = async (text,options) => (await app.handle('me','chat',{role:'claude',source:'pet',text,...options})).reply
  const state = () => app.state('me','claude')
  const claim = (device='desk') => app.accept({owner:'me',device},'claim',{}).job
  const finish = (job,result,device='desk') => app.accept({owner:'me',device},'finish',{...job,result}).accepted
  const revise = (job,text) => app.handle('me','change',{id:job.id,revision:job.revision,op:'revise',patch:{text}})
  return {chat,state,claim,finish,generated,revise}
}

for (const edit of ['换成 develop','刚才的任务改为 develop']) {
  test(edit + ' keeps the original constraints and stopping the new revision rejects both late replies', async t => {
    const {chat,state,claim,finish,generated} = await house(t)
    await chat(start)
    const first = claim()
    assert.match(await chat(edit),/第 2 版.*测试 develop 分支/)
    const next = claim()
    assert.equal(next.id,first.id)
    assert.equal(next.input.text,brief.replace('main','develop'))
    assert.equal(next.model,'codex')
    assert.equal(finish(first,'过时的 main 结果'),false)
    assert.match(await chat('别继续了'),/已取消/)
    assert.equal(state().jobs[0].status,'cancelled')
    assert.equal(finish(next,'过时的 develop 结果'),false)
    assert.deepEqual(generated,[])
  })
}

test('a short stop cancels a confirmed individual assignment but never a newer revision from another surface', async t => {
  const {chat,state,claim,finish,generated,revise} = await house(t)
  await chat(start)
  const first = claim()
  assert.match(await chat('别继续了'),/已取消/)
  assert.equal(finish(first,'迟到的结果'),false)
  await chat(start)
  const old = claim()
  await revise(old,'测试 release 分支')
  assert.match(await chat('别继续了'),/未改动.*\/取消/)
  assert.equal(state().jobs.find(j=>j.id===old.id).revision,2)
  assert.equal(claim().input.text,'测试 release 分支')
  assert.deepEqual(generated,[])
})

test('a short stop after a split request cannot select one part, even if its sibling has returned', async t => {
  const {chat,claim,finish,generated} = await house(t)
  await chat('/协作 desk/codex+office/claude 核对车次')
  assert.ok(finish(claim(),'九点出发'))
  assert.match(await chat('别继续了'),/未改动.*\/取消/)
  assert.ok(claim('office'))
  assert.deepEqual(generated,[])
})

test('a short stop only pauses the group in this conversation and invalidates the running attempt', async t => {
  const {chat,state,claim,finish,generated} = await house(t)
  await chat(review)
  const draft = claim()
  assert.match(await chat('别继续了。'),/出行.*已暂停/)
  assert.equal(state().hive.groups[0].paused,true)
  assert.equal(finish(draft,'迟到的初稿'),false)
  assert.equal(claim('office'),null)
  assert.deepEqual(generated,[])
})

test('short changes do not cross roles, interrupt ordinary conversation, or choose between pending tasks', async t => {
  const {chat,state,claim} = await house(t)
  await chat(start)
  claim()
  assert.equal(await chat('别继续了',{role:'gpt'}),'普通回复')
  assert.equal(await chat('写个故事'),'普通回复')
  assert.equal(await chat('换成 develop'),'普通回复')
  assert.equal(await chat('别继续了'),'普通回复')
  assert.equal(await chat('别继续了',{direct:true}),'普通回复')
  await chat('/后台 desk/codex 测试 release 分支')
  assert.match(await chat('别继续了'),/\/取消/)
  assert.deepEqual(state().jobs.map(j=>[j.status,j.revision]).sort(),[['queued',1],['running',1]])
})

test('natural progress and timing questions use the same live assignments as /进度 and the latest final receipt', async t => {
  const {chat,claim,finish,generated} = await house(t)
  await chat(review)
  const draft = claim()
  const status = await chat('/进度')
  assert.match(status,/执行中.*出行.*Codex\n待开始.*出行.*Claude Code/u)
  for (const text of ['任务做完了吗？','任务进度','现在做到哪了？']) assert.equal(await chat(text),status)
  const eta = await chat('什么时候能好？')
  assert.ok(eta.includes(status))
  assert.match(eta,/无法预计|无法估计|没有可靠的预计/)
  assert.ok(finish(draft,'初稿已交'))
  assert.ok(finish(claim('office'),'地点仍待确认','office'))
  assert.match(await chat('任务做完了吗？'),/已收到 2\/2 项回复.*待你核对.*地点仍待确认/s)
  assert.deepEqual(generated,[])
})

test('ordinary timing questions without work and direct messages stay in chat', async t => {
  const {chat} = await house(t)
  for (const text of ['现在做到哪了？','什么时候能好？']) assert.equal(await chat(text),'普通回复')
  await chat(review)
  assert.equal(await chat('感冒什么时候能好？'),'普通回复')
  assert.equal(await chat('任务做完了吗？',{direct:true}),'普通回复')
})
