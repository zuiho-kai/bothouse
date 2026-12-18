import assert from 'node:assert/strict'
import { lstat, mkdtemp, unlink } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { start } from '../start.mjs'
import { workCommand } from '../work/commands.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork, report } from '../work/service.mjs'

const task = {
  id: 'dispatch-001', role: 'gpt', title: '核对展览时间', device: 'pc', kind: 'model',
  input: { text: '核对展览时间' }, model: 'editor', source: { chatId: 'private-chat' },
}

test('a restriction, quote, negated test or secondary branch is never rewritten as a test target', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const profile = { devices: { pc: { models: ['editor'] } } }
  const work = createWork({ queue, profiles: new Map([['me',profile]]) })
  const command = text => workCommand(work,{owner:'me',role:'gpt',text},Date.now)
  const samples = ['在 feature/login 上运行测试，禁止修改 main 分支。', '禁止测试 main 分支。',
    '请解释“测试 main 分支”的含义。', '测试 feature/x 分支，禁止改动 main 分支。', '测试 main 分支和 release 模块']
  for (const [i,brief] of samples.entries()) {
    const id = 'test-case-' + i
    queue.create('me',{ ...task,id,input:{text:brief} })
    assert.match(command('测试换成 develop'), /原任务未修改/)
    assert.equal(work.get('me',id).revision,1)
    assert.equal(work.get('me',id).input.text,brief)
    queue.cancel('me',id)
  }
})

test('a branch correction from the desktop assistant changes the pending model brief, not the device or the rest of the request', async t => {
  const me = { devices:{ desk:{ models:['reader'],token:'fixture-branch-remote-device' } } }
  const house = await start({ port:0,config:{life:false,users:{me}} })
  t.after(()=>house.close())
  async function post(path, body) {
    const headers = {'Content-Type':'application/json'}
    if (path.startsWith('/worker')) headers.Authorization = 'Bearer ' + me.devices.desk.token
    const res = await fetch(house.url+path, {method:'POST',headers,body:JSON.stringify(body)})
    assert.equal(res.status,200)
    return res.json()
  }
  const chat = async (text,role='gpt') => (await post('/api/chat',{text,role,source:'pet'})).reply
  const brief = '在家中电脑上测试 main 分支，只回复结果，保留 main 的记录'
  await post('/api/chat',{role:'gpt',text:'/后台 desk/reader '+brief})
  const original = (await post('/worker/claim',{})).job
  await chat('测试换成 develop','claude')
  await chat('测试换成 develop 吗？')
  await chat('测试换成 develop，等我确认')
  const plan = await chat('测试换成 develop')
  assert.match(plan,/改为 · 在家中电脑上测试 develop 分支/)
  assert.equal((await post('/worker/claim',{})).job,null)
  assert.match(await chat(plan.match(/\/确认 [a-f0-9]{8}/)[0]),/第 2 版.*测试 develop 分支/)
  assert.match(await chat('测试换成 develop'),/未重复安排/)
  const next = (await post('/worker/claim',{})).job
  assert.equal(next.id,original.id)
  assert.equal(next.revision,2)
  assert.equal(next.model,'reader')
  assert.equal(next.input.text,brief.replace('main','develop'))
  const { accepted } = await post('/worker/finish',{id:original.id,revision:1,result:'旧回复'})
  assert.equal(accepted,false)
  await chat('/后台 desk/reader 测试 release 分支')
  assert.match(await chat('测试换成 prod'), /有多项/)
  const snapshot = await (await fetch(house.url+'/api/state')).json()
  assert.deepEqual(snapshot.jobs.map(j=>j.revision).sort(),[1,2])
  assert.equal(snapshot.messages.some(m=>m.text.includes('旧回复')),false)
})

test('a saved fact still resolves to its exact receipt after the task is revised and reopened', async t => {
  const data = await mkdtemp(join(tmpdir(), 'bothouse-revisions-'))
  const file = join(data, 'house.sqlite')
  const token = 'synthetic-history-device'
  const me = { devices: { pc: { models: ['editor'], token } } }
  const house = await start({ port: 0, data, config: { life: false, users: { me } } })
  t.after(async () => {
    assert.ok((await lstat(file)).isFile())
    t.diagnostic('Removing temporary revision database ' + file)
    await unlink(file)
  })
  const send = async (path, body) => {
    const headers = { 'Content-Type': 'application/json' }
    if (path.startsWith('/worker/')) headers.Authorization = 'Bearer ' + token
    const response = await fetch(house.url + path, body && {
      method: 'POST', headers, body: JSON.stringify({ role: 'gpt', ...body }),
    })
    const value = await response.json()
    assert.equal(response.status, 200, value.error)
    return value
  }
  const chat = async text => (await send('/api/chat', { text })).reply
  const result = '展览下午五点闭馆，最后入场时间为四点半。'
  let source
  try {
    await send('/api/jobs', { kind: 'model', model: 'editor', device: 'pc', text: task.title })
    const { id, revision } = (await send('/worker/claim', {})).job
    await send('/worker/finish', { id, revision, result })
    assert.match(await chat('/进度'), /已返回，待核实/)
    assert.match(await chat('/结果 ' + id.slice(0, 8)), /已返回，待核实/)
    await send('/api/save-result', { id, revision, key: '闭馆', value: '下午五点' })
    await send('/api/change', { id, revision, op: 'revise', patch: { text: '核对展览地点' } })
    const { facts, jobs } = await send('/api/state')
    assert.equal(jobs.length, 1)
    assert.equal(jobs[0].revision, 2)
    assert.equal(jobs[0].result, null)
    source = facts.gpt[0].source
    assert.match(await chat('取消刚才的任务'), /未改动.*\/取消/)
    assert.match(await chat('/取消 ' + id.slice(0,8)), /已取消/)
    await chat('/提醒 5分钟 喝水')
    const plan = await chat('把刚才的提醒改成10分钟后提醒我回电话')
    assert.match(await chat(plan.match(/\/确认 [a-f0-9]{8}/)[0]), /第 2 版.*「回电话」/)
  } finally { await house.close() }
  using db = new DatabaseSync(file)
  const work = createWork({ queue: createQueue(db) })
  const original = work.getRevision('me', source.jobId, source.revision)
  assert.equal(original.title, task.title)
  assert.equal(original.result, result)
  assert.equal(original.status, 'done')
  assert.equal(work.get('me', source.jobId).input.text, '核对展览地点')
})

test('revision reads isolate owners and omit delivery details for both current and archived versions', () => {
  using db = new DatabaseSync(':memory:')
  let now = 10
  const queue = createQueue(db, () => now)
  const work = createWork({ queue })
  const { id } = task
  for (const owner of ['me', 'other']) {
    queue.create(owner, task)
    queue.claim(owner, 'pc')
    const done = queue.finish(owner, id, 1, { result: { author: owner } })
    queue.markDelivered(done)
    queue.revise(owner, id, { title: '改查地点', input: { text: '改查地点' }, device: 'desk', model: 'review' })
  }
  now = 20
  queue.claim('me', 'desk')
  queue.finish('me', id, 2, { error: '设备异常' })
  now = 30
  queue.revise('me', id)
  const versions = work.listRevisions('me', id)
  assert.deepEqual(versions.map(v => [v.revision, v.status, v.updatedAt]), [
    [3, 'queued', 30], [2, 'failed', 20], [1, 'done', 10],
  ])
  assert.equal(versions[0].error, null)
  assert.equal(versions[1].error, '设备异常')
  assert.equal(versions[1].model, 'review')
  assert.equal(versions[1].device, 'desk')
  assert.deepEqual(versions[2], {
    id, role: 'gpt', title: task.title, device: 'pc', kind: 'model', model: 'editor', input: task.input,
    revision: 1, status: 'done', result: { author: 'me' }, error: null, readyAt: 0, createdAt: 10, updatedAt: 10,
  })
  for (const v of versions) {
    assert.deepEqual(work.getRevision('me', id, v.revision), v)
    assert.ok(!('owner' in v || 'source' in v || 'delivered' in v))
  }
  assert.equal(work.getRevision('other', id, 1).result.author, 'other')
  assert.throws(() => work.getRevision('other', id, 3), { status: 404 })
  assert.throws(() => work.getRevision('unknown', id, 1), { status: 404 })
  assert.throws(() => work.listRevisions('unknown', id), { status: 404 })
})

test('a failed archive leaves the receipt and the event cursor intact', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  queue.create('me', task)
  queue.claim('me', 'pc')
  const original = queue.finish('me', task.id, 1, { result: '下午五点' })
  const cursor = queue.cursor('me')
  db.exec("CREATE TRIGGER reject_archive BEFORE INSERT ON work_revisions BEGIN SELECT RAISE(ABORT, 'archive failed'); END")
  assert.throws(() => queue.revise('me', task.id), /archive failed/)
  assert.deepEqual(queue.get('me', task.id), original)
  assert.equal(queue.cursor('me'), cursor)
})

test('model replies need verification regardless of their wording, including in progress and result commands', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const work = createWork({ queue })
  const command = text => workCommand(work, { owner: 'me', text })
  queue.create('me', task)
  for (const [index, result] of ['我无法执行本地验证。', '展览下午五点闭馆。'].entries()) {
    if (index) queue.revise('me', task.id)
    const { id, revision } = queue.claim('me', 'pc')
    const job = queue.finish('me', id, revision, { result })
    assert.equal(job.status, 'done')
    assert.match(report(job), /已返回，待核实/)
    assert.equal(command('/结果 dispatch'), report(job))
    assert.ok(report(job).endsWith(result))
    assert.match(command('/进度'), /已返回，待核实/)
    assert.match(command('任务做完了吗？'), /已返回，待核实/)
    assert.match(report({ ...job, source: { references: [{}, {}] } }), /汇总了 2 份结果.*待核实/)
    assert.match(report({ ...job, kind: 'action', model: '' }), /已完成/)
  }
})

test('a reminder edit reschedules the same job, preserves plain text edits and fires only at the new deadline', () => {
  using db = new DatabaseSync(':memory:')
  let at = +new Date(2026, 11, 16, 10)
  const now = () => at
  const receipts = []
  const work = createWork({
    queue: createQueue(db, now), profiles: new Map([['me', {}]]), now, deliver: job => receipts.push(job.result),
  })
  const command = text => workCommand(work, { owner: 'me', role: 'gpt', text }, now)
  command('5分钟后提醒我喝水')
  const [original] = work.list('me')
  const edit = '/改口 ' + original.id.slice(0, 8) + ' '
  assert.match(command(edit + '10分钟后提醒我回电话'), /第 2 版.*10:10.*「回电话」/)
  assert.match(command(edit + '给客户回电话'), /第 3 版.*10:10.*「给客户回电话」/)
  assert.throws(() => command(edit + '0分钟后提醒我出发'), /时间无效/)
  assert.throws(() => command('把刚才的提醒改成稍后提醒我出发'), /原提醒未修改/)
  assert.match(command('把刚才的提醒改成15分钟后提醒我看邮件'), /第 4 版.*10:15.*「看邮件」/)
  assert.equal(work.list('me').length, 1)
  assert.deepEqual(work.listRevisions('me', original.id).map(j => [j.readyAt - at, j.input.text]), [
    [900000, '看邮件'], [600000, '给客户回电话'], [600000, '回电话'], [300000, '喝水'],
  ])
  at += 600000
  work.tick()
  assert.deepEqual(receipts, [])
  at += 300000
  work.tick()
  work.tick()
  assert.deepEqual(receipts, ['看邮件'])
})

test('a direct correction or cancellation requires a single active target for this owner and role', () => {
  using db = new DatabaseSync(':memory:')
  const queue = createQueue(db)
  const profile = { devices: { pc: { models: ['editor'] } } }
  const work = createWork({ queue, profiles: new Map([['me', profile]]) })
  const command = text => workCommand(work, { owner: 'me', role: 'gpt', text }, Date.now)
  queue.create('other', task)
  queue.create('me', { ...task, role: 'claude', id: 'separate', device: 'desk' })
  assert.match(command('取消刚才的任务'), /\/进度/)
  queue.create('me', task)
  queue.create('me', { ...task, id: 'second-job' })
  const choices = command('刚才的任务改为核对门票价格')
  assert.ok(choices.includes('dispatch') && choices.includes('second-j'))
  assert.doesNotMatch(choices, /separate/)
  assert.match(command('取消刚才的任务'), /\/取消/)
  assert.equal(work.get('me', task.id).revision, 1)
  assert.equal(work.get('me', 'second-job').status, 'queued')
  queue.cancel('me', 'second-job')
  assert.equal(queue.claim('me', 'pc').id, task.id)
  for (const text of ['“取消刚才的任务”', '先不要取消刚才的任务', '取消刚才的任务？', '刚才的任务改为查票价好吗？',
    '刚才的任务改为查票价，先别做', '把刚才的任务改成查票价，等我确认', '刚才的任务改为查票价吗',
    '刚才的任务改为查票价，但不要执行', '刚才的任务改为查票价的英文怎么说']) {
    assert.equal(command(text), undefined, text)
  }
  assert.equal(work.get('me', task.id).revision, 1)
  assert.match(command('刚才的任务改为核对门票价格'), /第 2 版.*核对门票价格/)
  assert.equal(work.get('me', task.id).input.text, '核对门票价格')
  assert.equal(queue.finish('me', task.id, 1, { result: '旧版迟到的结果' }), null)
  assert.equal(work.getRevision('me', task.id, 1).result, null)
  assert.match(command('取消刚才的任务'), /已取消/)
  assert.equal(work.get('me', task.id).status, 'cancelled')
  assert.equal(work.get('me', 'separate').status, 'queued')
  assert.equal(work.get('other', task.id).status, 'queued')
})
