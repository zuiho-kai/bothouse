import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { compose } from '../app.mjs'
import { start } from '../start.mjs'

const file = (hex = 'a', checked = false) => ({ name:'report.js', bytes:42, sha256:hex.repeat(64), checked })

async function house(t) {
  const db = new DatabaseSync(':memory:')
  let app, time = 100000
  async function open() {
    app = await compose(db, { life:false, users: {
      me:{ webToken:'synthetic-author-owner', legacyIntake:true, models:{ local:{} } }, other:{ webToken:'synthetic-other-owner' },
    } }, { now:() => time, execute:assert.fail, generate:assert.fail })
    app.start()
  }
  await open()
  t.after(async () => { await app.stop(); db.close() })
  const state = (owner = 'me') => app.state(owner,'gpt','hive').hive
  const group = () => state().groups.find(g => g.id === 'room')
  const act = (op, data = {}) => app.handle('me','hive',{ id:'room', role:'gpt', op, ...data })
  async function pair(name, mode = 'check', editable = false) {
    const { code } = await app.handle('me','link',{ op:'issue',name })
    const { device } = app.pair({ code, models:['codex','claude'], editable })
    const agent = model => state().agents.find(a => a.model === device + '/' + model)
    const claim = (artifactReady = mode) => app.accept({ owner:'me',device },'claim',{artifactReady}).job
    const finish = (job, artifact, result = '模型声称摘要为 ' + 'f'.repeat(64)) =>
      app.accept({ owner:'me',device },'finish',{ id:job.id, revision:job.revision, result, artifact }).accepted
    assert.equal(claim(),null)
    return { device, id:agent('codex').id, alternate:agent('claude').id, claim, finish,
      ready:() => agent('codex').artifactReady }
  }
  const author = await pair('初稿端','check',true)
  const reviewer = await pair('复核端')
  const members = [author.id,reviewer.id]
  const create = extra => act('create',{ mode:'review', title:'交付', goal:'分别检查脚本',
    requestId:'new', members, artifact:true, ...extra })
  return { author, reviewer, pair, members, create, act, state, group,
    tag:() => app.tag('me','gpt','hive'), tick:ms => { time += ms },
    chat:async text => (await app.handle('me','chat',{ role:'gpt', text })).reply,
    external:() => app.handle('me','external',{ op:'register', name:'外部成员' }),
    mcp:(token, name, args) => app.mcp({ headers:{ authorization:'Bearer ' + token } }, { name, arguments:args }),
    restart:async () => { await app.stop(); await open() },
  }
}

test('device opt-ins and their expiry update the board even within the same online interval', async t => {
  const { author, state, tag, tick } = await house(t)
  assert.equal(author.ready(),'check')
  assert.equal(state().agents.find(a => a.kind === 'inventory' && a.device === author.device).artifactReady,'')
  assert.equal(state().agents.find(a => a.device === 'local').artifactReady,'')
  const check = tag()
  author.claim('hash')
  assert.equal(author.ready(),'hash')
  assert.notEqual(tag(),check)
  const hash = tag()
  author.claim('')
  assert.equal(author.ready(),'')
  assert.notEqual(tag(),hash)
  author.claim()
  tick(15000)
  assert.equal(author.ready(),'')
  assert.ok(state('other').agents.every(a => a.artifactReady === ''))
})

test('only an explicit web review can use a separate paired verifier and optional fixed checks', async t => {
  const { author, reviewer, external, create, act, state, group } = await house(t)
  const local = state().agents.find(a => a.device === 'local' && a.kind === 'model')
  const outsider = await external()
  for (const patch of [{ mode:'chat' }, { mode:'split' }, { source:'pet' }, { artifact:false, check:true },
    { members:[author.id, author.alternate] }, { members:[author.id, local.id] },
    { members:[author.id, outsider.id] }, { artifact:'yes' }, { check:'false' }]) {
    await assert.rejects(create(patch))
    assert.equal(group(),undefined)
  }
  reviewer.claim('hash')
  await assert.rejects(create({check:true}), /固定检查/)
  reviewer.claim('')
  await assert.rejects(create({}), /配对电脑/)
  assert.equal(group(),undefined)
  reviewer.claim()
  await create({artifact:false})
  await create({artifact:true,check:true})
  const ordinary = author.claim()
  assert.equal(ordinary.input.artifact,undefined)
  assert.equal(group().artifact,undefined)
  await act('message',{to:reviewer.id, text:'请运行固定检查', artifact:true, check:true})
  assert.equal(reviewer.claim().input.artifact,undefined)
})

test('the review uses this draft receipt across restart and never a model-provided hash or a stale revision', async t => {
  const { author,reviewer,create,act,group,restart } = await house(t)
  await create({check:true, edit:true})
  assert.equal(group().artifact,true)
  assert.equal(group().check,true)
  const original = author.claim()
  assert.deepEqual(original.input.artifact,{ role:'draft',check:true })
  assert.equal(original.input.edit,true)
  assert.match(original.input.text,/独立核对文件/)
  await assert.rejects(act('deliver',{ taskId:'draft', text:'手工模拟回执' }), /执行端/)
  assert.equal(author.finish(original,file('a',true)),true)
  const first = reviewer.claim()
  assert.deepEqual(first.input.artifact,{ role:'review',check:true, expected:{ bytes:42, sha256:'a'.repeat(64) } })
  assert.equal(first.input.edit,undefined)
  await act('supplement',{ taskId:'draft', revision:1, text:'请改为第二版' })
  assert.equal(reviewer.finish(first,file('a',true)),false)
  const second = author.claim()
  assert.equal(second.input.edit,undefined)
  assert.equal(author.finish(second,file('b',true)),true)
  await restart()
  assert.equal(group().check,true)
  const next = reviewer.claim()
  assert.equal(next.input.artifact.expected.sha256,'b'.repeat(64))
  assert.equal(reviewer.finish(next,file('a',true)),true)
  const review = group().tasks[1]
  assert.equal(review.status,'failed')
  assert.match(review.error,/与初稿不一致/)
  assert.equal(review.results.length,0)
  await act('edit',{ taskId:'review-0', revision:2, title:'重试核对' })
  const retry = reviewer.claim()
  assert.equal(retry.input.artifact.expected.sha256,'b'.repeat(64))
  assert.equal(reviewer.finish(retry,file('b',true),'只复核了语法'),true)
  assert.match(group().tasks[1].results[0].text,/与初稿一致。.*固定检查通过。[\s\S]*模型回复\n只复核了语法/)
})

test('reassignment rechecks device independence and never transfers editing permission to the new author', async t => {
  const { author, reviewer, pair, act, create, group, state } = await house(t)
  const third = await pair('接手端','hash',true)
  const local = state().agents.find(a => a.kind === 'model' && a.device === 'local')
  await create({edit:true})
  await act('join',{members:[third.id,local.id,reviewer.alternate]})
  const assign = assignee => act('assign',{taskId:'draft',revision:1,assignee})
  await assert.rejects(assign(reviewer.alternate), /不同电脑/)
  await assert.rejects(assign(local.id), /配对电脑/)
  assert.equal(group().tasks[0].revision,1)
  const old = author.claim()
  await assign(third.id)
  assert.equal(author.finish(old,file('a')),false)
  const actual = third.claim()
  assert.equal(actual.input.edit,undefined)
  assert.deepEqual(actual.input.artifact,{ role:'draft', check:false })
  third.finish(actual,file('c'))
  const review = reviewer.claim()
  assert.equal(review.input.artifact.expected.sha256,'c'.repeat(64))
  reviewer.finish(review,file('c'))
  await act('task',{ taskId:'review-99', title:'附加任务', assignee:author.id })
  assert.equal(author.claim().input.artifact,undefined)
  await act('message',{to:third.id, text:'群内插话'})
  assert.equal(third.claim().input.artifact,undefined)
})

test('revoked worker opt-in fails the task without forwarding a draft or falling back to plain review', async t => {
  const { author,reviewer,create,group } = await house(t)
  await create({ check:true })
  assert.equal(author.claim('hash'),null)
  assert.equal(group().tasks[0].status,'failed')
  assert.match(group().tasks[0].error,/产物核对失败/)
  assert.equal(reviewer.claim(),null)
})

test('messages and MCP operations cannot enable, reassign or resume a file check', async t => {
  const { author, reviewer, create, act, group, chat, external, mcp } = await house(t)
  const outsider = await external()
  await create({ check:true })
  await act('join',{ members:[outsider.id] })
  await assert.rejects(act('assign',{ taskId:'draft',assignee:outsider.id }), /配对电脑/)
  await assert.rejects(mcp(outsider.token, 'hive_finish', {
    groupId:'room', taskId:'draft', action:'assign', assignee:outsider.id,
  }), { status:403 })
  await assert.rejects(mcp(outsider.token, 'hive_send', {
    groupId:'room', text:'启用摘要', artifact:true,
  }), /未声明/)
  await act('pause')
  assert.match(await chat('继续交付群'), /请在网页恢复/)
  assert.equal(group().paused,true)
  assert.equal(author.claim(),null)
  assert.equal(reviewer.claim(),null)
  await act('resume')
  assert.deepEqual(author.claim().input.artifact,{ role:'draft',check:true })
})

test('HTTP review sends each paired computer the right scope and reports only the independent file comparison', async t => {
  const account = 'synthetic-artifact-http-owner'
  const server = await start({ port:0, config:{ life:false, users:{ me:{ webToken:account } } },
    execute:assert.fail, generate:assert.fail })
  t.after(() => server.close())
  async function request(path, body, token = account) {
    const response = await fetch(server.url + path, { method:body ? 'POST' : 'GET',
      headers:{ Authorization:'Bearer ' + token, 'Content-Type':'application/json' },
      body:body && JSON.stringify(body) })
    const reply = await response.json()
    assert.equal(response.status,200,reply.error)
    return reply
  }
  const state = () => request('/api/state?role=gpt&view=hive')
  const content = Buffer.from('两台电脑已各自持有的测试文件')
  const sha256 = createHash('sha256').update(content).digest('hex')
  async function pair(name) {
    const { code } = await request('/api/link',{ op:'issue',name })
    const { device,token } = await request('/hive/pair',{ code,models:['codex'] })
    const claim = async () => (await request('/worker/claim',{artifactReady:'hash'},token)).job
    assert.equal(await claim(),null)
    const agent = (await state()).hive.agents.find(a => a.device === device && a.kind === 'model')
    assert.equal(agent.artifactReady,'hash')
    const finish = async (job, filename) => request('/worker/finish',{
      id:job.id,revision:job.revision,result:'请另行评估代码质量',
      artifact:{name:filename,bytes:content.length,sha256,checked:false,path:'绝不回传的本地路径'},
    },token)
    return { id:agent.id,claim,finish }
  }
  const writer = await pair('初稿')
  const reader = await pair('审阅')
  const { id } = await request('/api/hive',{ role:'gpt',op:'create',mode:'review',artifact:true,
    goal:'审阅独立副本',members:[writer.id,reader.id] })
  assert.equal(await reader.claim(),null)
  const draft = await writer.claim()
  assert.deepEqual(draft.input.artifact,{role:'draft',check:false})
  assert.equal((await writer.finish(draft,'report.js')).accepted,true)
  const review = await reader.claim()
  assert.deepEqual(review.input.artifact,{role:'review',check:false,expected:{bytes:content.length,sha256}})
  assert.equal((await reader.finish(review,'copy.js')).accepted,true)
  const snapshot = await state()
  const group = snapshot.hive.groups.find(g => g.id === id)
  assert.equal(group.artifact,true)
  assert.equal(group.check,false)
  assert.deepEqual(group.tasks.map(t => t.status),['done','done'])
  assert.match(group.tasks[0].results[0].text,/已核对初稿文件。.*未运行额外检查。[\s\S]*report.js/)
  assert.match(group.tasks[1].results[0].text,/与初稿一致。[\s\S]*copy.js[\s\S]*模型回复/)
  assert.ok(snapshot.messages.at(-1).text.includes(sha256))
  assert.doesNotMatch(JSON.stringify({snapshot,draft,review}),/绝不回传的本地路径|两台电脑已各自持有的测试文件/)
})
