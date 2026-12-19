import { test } from 'node:test'
import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import { createNativeQueue } from '../runtime/queue.mjs'
import { createQueue } from '../work/queue.mjs'

const project = 'role-one', agent = 'codex'
const address = { project, agent, platform:'discord', session:'test-room', user:'test-sender' }
const command = (event,text,route={}) => ({ op:'command', ...address, event, text, ...route })
const action = (op,{id, revision},params={}) => ({op,project,id,revision,...params})

test('the native engine claims the acknowledged revision by ID and delivers only the current result', () => {
  using db = new DatabaseSync(':memory:')
  let now = 1
  const call = createNativeQueue(db,() => now++)
  const first = call(command('1','/后台 codex 整理本周账单'))
  assert.equal(first.text,'整理本周账单')
  assert.match(first.reply, /#[a-f0-9]{8}/)
  const second = call(command('2','/后台 无关的任务'))
  assert.equal(call(action('claim',second)).text,second.text)
  const change = command('3','/改口 #' + first.id.slice(0,8) + ' 打车 36\n午饭 24\n材料 80')
  const latest = call(change)
  assert.equal(latest.revision,2)
  assert.equal(latest.id,first.id)
  assert.equal(call(change).run,false)
  assert.equal(call(action('claim',first)).run,false)
  assert.equal(call(action('claim',latest)).text,'打车 36\n午饭 24\n材料 80')
  assert.equal(call(action('claim',latest)).run,false)
  const finish = action('finish',latest,{status:'done',result:'本周 140 元',usage:{input:80,output:12,cached:40}})
  assert.equal(call({...finish,revision:1}).reply,undefined)
  assert.match(call(finish).reply,/140 元/)
  assert.equal(call(finish).reply,undefined)
  assert.equal(call(action('current',latest)).run,true)
  const {rows} = call({op:'list',project})
  assert.equal(rows[0].input,latest.text)
  assert.deepEqual(rows[0].usage,finish.usage)
  assert.equal(rows[0].verdict,undefined)
  assert.ok(!JSON.stringify(rows).includes(address.user))
  const id = '#' + latest.id.slice(0,8)
  assert.match(call(command('4','/结果 '+id)).reply,/140 元/)
  call(command('5','/验收 '+id+' v1 通过 提交了'))
  assert.equal(call({op:'list',project}).rows[0].verdict,undefined)
  call(command('6','/验收 '+id+' v2 退回 缺凭证'))
  assert.equal(call(action('current',latest)).run,false)
  assert.equal(call(action('current',latest,{kind:'revision'})).run,true)
  const next = call(command('7','/改口 '+id+' 补凭证'))
  assert.equal(next.revision,3)
  assert.equal(call(action('current',latest)).run,false)
  assert.equal(createQueue(db).getRevision(project,latest.id,2).verdict.note,'缺凭证')
})

test('nine projects share one queue without retaining ordinary chat, triggers, credentials or shell output', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const privateDetail = 'private detail never stored'
  const groups = [33,4,11,3,3,0,0,0,1]
  const shells = [19,0,5,1,0,0,0,0,1]
  for (const [index,count] of groups.entries()) {
    const project = 'project-' + index
    for (let n=0; n<=count; n++) {
      const kind = n === 0 ? 'chat' : n <= shells[index] ? 'shell' : 'cron'
      const request = {op:'open',project,agent,kind,event:'native-event-' + n,
        user:privateDetail, session:privateDetail,text:privateDetail}
      const run = call(request)
      assert.equal(run.run,true)
      assert.equal(call(request).run,false)
      const status = ['done','failed','cancelled','interrupted'][n % 4]
      assert.equal(call(action('finish',run,{project,status,reason:privateDetail,result:privateDetail})).reply,undefined)
      assert.equal(call(request).run,false)
      assert.equal(call(action('current',run,{project})).run,false)
    }
    const {rows,stats} = call({op:'list',project})
    assert.equal(stats.total,count + 1)
    assert.equal(stats.running,0)
    assert.equal(rows.filter(j=>j.kind === 'shell').length,shells[index])
    assert.ok(rows.every(j=>j.project === project && !j.input && !j.result))
    assert.ok(rows.every(j=>j.kind==='chat' || j.kind==='shell' || j.kind==='cron'))
  }
  const {stats} = call({op:'ping'})
  assert.equal(stats.total,64)
  assert.equal(stats.running,0)
  assert.ok(!JSON.stringify(db.prepare('SELECT * FROM work_jobs').all()).includes(privateDetail))
  assert.equal(call({op:'list'}).ok,false)
})

test('channel, user, project and platform all scope each command independently', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const first = call(command('a','/后台 原任务'))
  const ref = '#' + first.id.slice(0,8)
  call(action('claim',first))
  call(action('finish',first,{status:'done',result:'原回执'}))
  for (const route of [{session:'other'}, {project:'other'}, {user:'other'}, {platform:'cloud_web'}]) {
    for (const text of ['/改口 ' + ref + ' 改稿','/进度','/取消 ' + ref,'/验收 ' + ref + ' v1 通过 无误','/结果 ' + ref]) {
      const denied = call(command(text,text,route))
      assert.ok(!denied.run)
      assert.doesNotMatch(denied.reply,/原任务|原回执|已通过/)
    }
    assert.equal(call(command('a','/后台 不同的任务',route)).run,true)
  }
  const {rows} = call({op:'list',project})
  const job = rows.find(j=>j.id===first.id)
  assert.equal(job.result,'原回执')
  assert.equal(job.verdict,undefined)
  assert.equal(job.revision,1)
  assert.equal(call(command('b','/改口 ' + ref + ' 切模型',{agent:'other'})).run,false)
  for (const text of ['/后台','/后台 '+agent,'/改口 '+ref,'/结果 '+ref+' 额外','先别在后台做','“/后台 报销”']) {
    const declined = call(command(text,text))
    assert.equal(declined.ok,true)
    assert.equal(declined.run,false)
  }
  assert.equal(call({op:'ping'}).stats.total,5)
})

test('restart retains commands and decisions, interrupts orphaned work and never replays it', () => {
  using db = new DatabaseSync(':memory:')
  let call = createNativeQueue(db)
  const intake = command('a','/后台 整理菜单')
  const running = call(intake)
  const pending = call(command('b','/后台 另一项'))
  const change = command('c','/改口 #'+running.id+' 整理饮品')
  const updated = call(change)
  call(action('claim',updated))
  assert.equal(call({op:'ping'}).stats.running,1)
  call = createNativeQueue(db)
  assert.equal(call(intake).run,false)
  assert.equal(call(change).run,false)
  assert.equal(call(action('claim',pending)).run,false)
  assert.equal(call(action('finish',updated,{status:'done',result:'过期稿'})).reply,undefined)
  assert.ok(call({op:'list',project}).rows.every(j=>j.status==='interrupted'))
  const reissued = call(command('d','/改口 #'+running.id+' 重新整理饮品'))
  assert.equal(reissued.revision,3)
  call(action('claim',reissued))
  call(action('finish',reissued,{status:'done',result:'茶，咖啡，可乐'}))
  const accept = action('verdict',reissued,{status:'accepted',text:'三个饮品都在'})
  for (const patch of [{revision:1},{project:'other'},{id:running.id.slice(0,8)},{text:' '},{text:'a'.repeat(2001)}]) {
    const declined = call({...accept,...patch})
    assert.equal(declined.ok,false)
    assert.ok(declined.reply)
  }
  assert.equal(call(accept).ok,true)
  call = createNativeQueue(db)
  assert.equal(call({...accept,status:'rejected'}).ok,false)
  assert.match(call(command('e','/结果 #'+running.id)).reply,/已通过[\s\S]+三个饮品都在/u)
})

test('a repeated event cannot turn a premature verdict into acceptance after execution', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const job = call(command('1','/后台 答复'))
  const early = command('2','/验收 #'+job.id+' v1 通过 确认')
  assert.equal(call(early).run,false)
  call(action('claim',job))
  call(action('finish',job,{status:'done',result:'新稿'}))
  assert.equal(call(early).run,false)
  assert.equal(call({op:'list',project}).rows[0].verdict,undefined)
})

test('cancellation and revision suppress stale completions, including an unacknowledged command', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const first = call(command('1','/后台 初稿'))
  call(action('claim',first))
  const next = call(command('2','/改口 #'+first.id+' 新版'))
  assert.equal(call(action('finish',first,{status:'done',result:'过期稿'})).reply,undefined)
  call(action('claim',next))
  const cancel = command('3','/取消 #'+first.id)
  assert.match(call(cancel).reply,/已取消/)
  assert.equal(call(cancel).run,false)
  assert.equal(call(action('finish',next,{status:'done',result:'已撤回'})).reply,undefined)
  const queued = call(command('4','/后台 未确认'))
  call(action('finish',queued,{status:'cancelled'}))
  assert.equal(call(action('claim',queued)).run,false)
  assert.ok(call({op:'list',project}).rows.every(j=>j.status === 'cancelled'))
})

test('a review stays reachable when frequent cron runs fill the recent list', () => {
  using db = new DatabaseSync(':memory:')
  let t = 0
  const call = createNativeQueue(db,()=>++t)
  const task = call(command('a','/后台 看看日程'))
  call(action('claim',task))
  call(action('finish',task,{status:'done',result:'周五见'}))
  for (let i=0; i<55; i++) {
    const run = call({op:'open',kind:'cron',project,agent,event:'tick-'+i})
    call(action('finish',run,{status:'done'}))
  }
  const {rows,stats} = call({op:'list',project,limit:10})
  assert.equal(stats.total,56)
  assert.equal(rows.length,10)
  assert.equal(rows.at(-1).result,'周五见')
  assert.ok(rows.every((job,i)=>!i || rows[i-1].updatedAt > job.updatedAt))
  const reviewed = call(action('verdict',task,{status:'accepted',text:'核对了日历'}))
  assert.equal(reviewed.ok,true)
  const after = call({op:'list',project,limit:10})
  assert.equal(after.rows.length,10)
  assert.equal(after.rows.find(j=>j.id===task.id)?.verdict?.note,'核对了日历')
})

test('a child restart within the same native process retains execution ownership and the pending acknowledgement', () => {
  using db = new DatabaseSync(':memory:')
  let call = createNativeQueue(db)
  const first = call(command('1','/后台 等回执'))
  call(action('claim',first))
  const second = call(command('2','/后台 等接单'))
  call = createNativeQueue(db, Date.now, {recover:false})
  for (const op of ['ping','list']) {
    const {stats} = call({op,project})
    assert.equal(stats.total,2)
    assert.equal(stats.running,1)
    assert.equal(stats.queued,1)
  }
  assert.equal(call(action('claim',first)).run,false)
  assert.match(call(action('finish',first,{status:'done',result:'第一单'})).reply,/第一单/)
  assert.equal(call(action('claim',second)).run,true)
  assert.match(call(action('finish',second,{status:'failed',reason:'执行端没有返回结果'})).reply,/未完成/)
  assert.equal(call({op:'ping'}).stats.queued,0)
  assert.equal(call({op:'ping'}).stats.running,0)
})

test('a delayed query can be rechecked without running a command or remembering another event', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const first = call(command('1','/后台 初稿'))
  const id = '#' + first.id.slice(0,8)
  const read = (text,opts={}) => call(command('4',text,{op:'read', ...opts})).reply
  call(action('claim',first))
  call(action('finish',first,{status:'done',result:'17 张'}))
  const status = call(command('2','/进度')).reply
  const output = call(command('3','/结果 '+id)).reply
  assert.equal(read('/进度'),status)
  assert.equal(read('/结果 '+id),output)
  assert.notEqual(read('/结果 '+id,{user:'someone else'}),output)
  for (const text of ['/后台 误派','/改口 '+id+' 错误','/验收 '+id+' v1 通过 误点','/取消 '+id]) {
    assert.equal(call(command('4',text,{op:'read'})).ok,false)
  }
  assert.equal(read('/结果 '+id),output)
  const change = call(command('4','/改口 '+id+' 改稿'))
  assert.equal(change.revision,2)
  assert.notEqual(read('/结果 '+id),output)
  assert.notEqual(read('/进度'),status)
  assert.equal(call({op:'list',project}).rows.length,1)
})

test('list counts stay project-scoped while a review competes with recent scheduled runs', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const pending = call(command('review','/后台 核对单据'))
  call(action('claim',pending))
  call(action('finish',pending,{status:'done',result:'140 元'}))
  for (const owner of [project,'another']) {
    call(command('new','/后台 等待领取',{project:owner}))
    call({op:'open',project:owner,agent,kind:'chat',event:'in-flight'})
  }
  for (let i=0; i<100; i++) {
    const run = call({op:'open',project,agent,kind:'cron',event:String(i)})
    call(action('finish',run,{status:'done'}))
  }
  const {stats,rows} = call({op:'list',project,limit:4})
  assert.deepEqual({...stats},{total:103,queued:1,running:1})
  assert.deepEqual({...call({op:'ping'}).stats},{total:105,queued:2,running:2})
  assert.equal(rows.length,4)
  assert.ok(rows.some(j=>j.id===pending.id && j.result==='140 元'))
  assert.ok(rows.every(j=>j.project===project))
})

test('native run registration records both transitions once and preserves the exact usage on finish', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const open = {op:'open',project,kind:'chat',agent,event:'one'}
  const run = call(open)
  assert.equal(call(open).run,false)
  const usage = {input:30,output:7,cached:5}
  call(action('finish',run,{status:'done',usage}))
  call(action('finish',run,{status:'failed',usage:{input:7,output:1}}))
  assert.equal(call(open).run,false)
  const queue = createQueue(db)
  assert.deepEqual(queue.events(project).map(j=>j.status),['queued','running','done'])
  const job = queue.get(project,run.id)
  assert.deepEqual(job.usage,usage)
  assert.equal(job.input,null)
  assert.equal(job.source,'')
  assert.equal(job.result,null)
})

test('a completion without an open receipt can close only the corresponding live native event', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const open = {op:'open',project,agent,platform:'chat',kind:'cron',event:'once'}
  const finish = {...open,op:'finish',status:'done',revision:1,usage:{input:7,output:2}}
  call(finish)
  assert.equal(call({op:'ping'}).stats.total,0)
  const run = call(open)
  for (const change of [{event:'other'},{platform:'other'},{project:'other'},{agent:'other'},{kind:'chat'},{revision:2}])
    call({...finish,...change})
  assert.equal(call({op:'ping'}).stats.running,1)
  call(finish)
  call({...finish,status:'cancelled'})
  assert.equal(call(open).run,false)
  const {rows:[row]} = call({op:'list',project})
  assert.equal(row.id,run.id)
  assert.equal(row.status,'done')
  assert.deepEqual(row.usage,finish.usage)
})
