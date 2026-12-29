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
  const accept = action('verdict',reissued,{status:'accepted',text:'三个饮品都在'.repeat(401)})
  for (const patch of [{revision:1},{project:'other'},{id:running.id.slice(0,8)},{text:' '},{text:null}]) {
    const declined = call({...accept,...patch})
    assert.equal(declined.ok,false)
    assert.ok(declined.reply)
  }
  assert.equal(call(accept).ok,true)
  call = createNativeQueue(db)
  assert.equal(call({...accept,status:'rejected'}).ok,false)
  assert.equal(call({op:'revisions',project,id:reissued.id}).rows[0].verdict.note,accept.text)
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
  assert.deepEqual({...stats},{total:103,queued:1,running:1,pending:1})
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

test('a reservation only starts once, in its project, and redelivery cannot bypass the wait', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const privateDetail = 'sensitive-chat-content'
  const request = {...address,op:'enqueue',kind:'chat',event:'chat:original',text:privateDetail}
  const first = call(request)
  assert.deepEqual(first,{ok:true,id:first.id,revision:1,run:true})
  assert.deepEqual(call(request),{...first,run:false})
  const open = {...request,op:'open'}
  assert.deepEqual(call([open,open]),[{...first,run:false},{...first,run:false}])
  assert.deepEqual({...call({op:'list',project}).stats},{total:1,queued:1,running:0,pending:0})
  assert.equal(call(action('start',first,{project:'other'})).run,false)
  assert.equal(call(action('start',first,{revision:2})).run,false)
  assert.equal(call(action('claim',first)).run,false)
  assert.equal(call(action('start',first)).run,true)
  assert.equal(call(action('start',first)).run,false)
  call({...request,op:'finish',revision:1,status:'cancelled'})
  assert.equal(call({op:'ping'}).stats.running,1)
  call(action('finish',first,{status:'done',result:privateDetail}))
  assert.equal(call(request).run,false)
  assert.equal(call(open).run,false)
  assert.equal(call(action('start',first)).run,false)
  assert.deepEqual(createQueue(db).events(project).map(e=>e.status),['queued','running','done'])
  const persisted = JSON.stringify(db.prepare('SELECT * FROM work_jobs').all())
  for (const value of [privateDetail,address.session,address.user,request.event]) assert.ok(!persisted.includes(value))
  assert.equal(call(action('start',call(command('explicit','/后台 另一项')))).run,false)
})

test('cancellation and bridge recovery close reservations without replaying them', () => {
  using db = new DatabaseSync(':memory:')
  let call = createNativeQueue(db)
  const request = {...address,op:'enqueue',kind:'cron',event:'cron:tick'}
  const cancelled = call(request)
  call(action('finish',cancelled,{status:'cancelled'}))
  assert.equal(call(action('start',cancelled)).run,false)
  assert.equal(call({...request,op:'open'}).run,false)
  const waiting = call({...request,event:'cron:waiting'})
  const running = call({...request,event:'cron:running'})
  call = createNativeQueue(db, Date.now, {recover:false})
  assert.equal(call(action('start',running)).run,true)
  call = createNativeQueue(db)
  for (const input of [waiting,running]) assert.equal(call(action('start',input)).run,false)
  assert.equal(call({...request,event:'cron:waiting'}).run,false)
  assert.equal(call({...request,op:'open',event:'cron:running'}).run,false)
  const queue = createQueue(db)
  assert.equal(queue.get(project,cancelled.id).status,'cancelled')
  assert.equal(queue.get(project,waiting.id).status,'interrupted')
  assert.equal(queue.get(project,running.id).status,'interrupted')
})

test('only a duplicate of the same successfully completed occurrence reports completion', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const request = {...address,op:'open',kind:'shell',event:'shell:deadline'}
  const run = call(request)
  assert.equal(call(request).completed,undefined)
  call(action('finish',run,{status:'done'}))
  const restart = createNativeQueue(db)
  assert.deepEqual(restart(request),{...run,run:false,completed:true})
  assert.equal(restart({...request,kind:'cron'}).completed,undefined)
  assert.equal(restart({...request,project:'other'}).completed,undefined)
  const failed = {...request,event:'shell:next'}
  restart(action('finish',restart(failed),{status:'failed'}))
  assert.equal(restart(failed).completed,undefined)
})

test('only an unstarted persistent timer can be reserved again after handover or a crash', () => {
  using db = new DatabaseSync(':memory:')
  const reason = 'persistent_timer'
  const timer = {...address,op:'enqueue',kind:'cron',reason,event:'cron:timer'}
  let call = createNativeQueue(db)
  const first = call(timer)
  const release = action('release',first,{reason})
  call({...release,project:'other'})
  call({...release,revision:2})
  assert.equal(call(timer).run,false)
  call(release)
  assert.equal(call(action('start',first)).run,false)
  assert.equal(call({...timer,reason:''}).run,false)
  const second = call(timer)
  assert.deepEqual(second,{...first,revision:2})
  call(release)
  call(action('finish',first,{status:'cancelled'}))
  assert.equal(call(action('start',first)).run,false)
  assert.deepEqual(call(timer),{...second,run:false})
  call = createNativeQueue(db, Date.now, {recover:false})
  assert.equal(call(timer).run,false)
  call = createNativeQueue(db)
  const active = call({...timer,op:'open'})
  assert.deepEqual(active,{...first,revision:3})
  assert.equal(call(action('start',second)).run,false)
  call(action('release',active,{reason}))
  call = createNativeQueue(db)
  assert.deepEqual(call(timer),{...active,run:false})
  assert.deepEqual(createQueue(db).events(project).map(e=>e.status),
    ['queued','interrupted','queued','interrupted','queued','running','interrupted'])
})

test('a refused timer injection can wait on a new ticket and survive handover without replaying the old one', () => {
  using db = new DatabaseSync(':memory:')
  const reason = 'persistent_timer'
  const timer = {...address,op:'open',kind:'cron',reason,event:'cron:refused'}
  let call = createNativeQueue(db)
  const first = call(timer)
  const refused = action('defer',first,{reason})
  for (const patch of [{reason:''},{project:'other'},{revision:2}]) assert.equal(call({...refused,...patch}).run,false)
  const pending = call(refused)
  assert.deepEqual(pending,{...first,revision:2})
  assert.equal(call(refused).run,false)
  assert.equal(call(action('defer',pending,{reason})).run,false)
  assert.equal(call(action('start',first)).run,false)
  call(action('finish',first,{status:'cancelled'}))
  assert.equal(call({op:'ping'}).stats.queued,1)
  call(action('release',pending,{reason}))
  call = createNativeQueue(db)
  const active = call(timer)
  assert.deepEqual(active,{...first,revision:3})
  assert.equal(call(refused).run,false)
  assert.equal(call(timer).run,false)
  call(action('finish',active,{status:'done'}))
  assert.equal(call(action('defer',active,{reason})).run,false)
  assert.equal(call(timer).completed,true)
})

test('a cancellation, a completed run or a regular cron cannot be replayed as a returned timer', () => {
  using db = new DatabaseSync(':memory:')
  let call = createNativeQueue(db)
  const timer = {...address,op:'enqueue',kind:'cron',reason:'persistent_timer'}
  for (const mode of ['cancelled','released-then-cancelled','done','failed','cron']) {
    const request = {...timer,event:'cron:'+mode}
    const ticket = call(mode === 'cron' ? {...request,reason:''} : request)
    if (mode === 'done' || mode === 'failed') call(action('start',ticket))
    if (mode === 'released-then-cancelled') call(action('release',ticket,{reason:timer.reason}))
    if (mode !== 'cron') call(action('finish',ticket,{status:mode.endsWith('cancelled') ? 'cancelled' : mode}))
    assert.equal(call(action('defer',ticket,{reason:timer.reason})).run,false)
    call(action('release',ticket,{reason:timer.reason}))
    call = createNativeQueue(db)
    const duplicate = call({...request,op:'open'})
    assert.equal(duplicate.run,false)
    assert.equal(duplicate.completed,mode === 'done' ? true : undefined)
  }
})

test('revision history is project-scoped, contains only explicit jobs and preserves versioned receipts', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const first = call(command('a','/后台 第一版'))
  call(action('claim',first))
  call(action('finish',first,{status:'done',result:'第一稿',usage:{input:7,output:2}}))
  call(action('verdict',first,{status:'rejected',text:'补日期'}))
  const previous = call({op:'list',project}).rows[0]
  const latest = call(command('b','/改口 #'+first.id+' 第二版'))
  const current = call({op:'list',project}).rows[0]
  const query = {op:'revisions',project,id:latest.id}
  assert.deepEqual(call(query),{ok:true,rows:[current,previous]})
  const ordinary = call({...address,op:'open',kind:'chat',event:'chat:1'})
  for (const patch of [{id:ordinary.id},{id:first.id.slice(0,8)},{project:'other'},{id:'missing'}])
    assert.deepEqual(call({...query,...patch}),{ok:true,rows:[]})
})

test('active and pending pages keep their own ordering, counts and project boundaries', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db,()=>1)
  const active = [], pending = []
  for (let n=0;n<45;n++) {
    const task = call(command('task-'+n,'/后台 核对单据'))
    call(action('claim',task))
    call(action('finish',task,{status:'done',result:'回执'}))
    pending.unshift(task.id)
    const job = call({...address,op:n%2 ? 'open':'enqueue',kind:'shell',event:'shell:'+n})
    active.unshift(job.id)
  }
  call(action('verdict',{id:pending.pop(),revision:1},{status:'accepted',text:'完成'}))
  const other = call(command('other','/后台 跨项目',{project:'other'}))
  call(action('claim',other,{project:'other'}))
  call(action('finish',other,{project:'other',status:'done',result:'仅其他项目可见'}))
  call({...address,op:'enqueue',kind:'chat',event:'chat:other',project:'other'})
  for (const [kind,ids] of [['active',active],['pending',pending]]) {
    const query = {op:'list',project,kind}
    const {rows,stats} = call(query)
    assert.deepEqual({...stats},{total:90,running:22,queued:23,pending:44})
    assert.equal(rows.length,40)
    assert.deepEqual([...rows,...call({...query,offset:40}).rows].map(r=>r.id),ids)
    assert.equal(call({...query,offset:ids.length}).rows.length,0)
  }
})

test('clock requests use their own namespace without a project or a job record', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db,()=>10)
  const clock = action => call({op:'clock',text:JSON.stringify({name:'one',...action})})
  assert.equal(clock({action:'set',key:'one',at:10}).ok,true)
  assert.deepEqual(clock({action:'tick'}).rows.due,['one'])
  assert.deepEqual(clock({action:'tick'}).rows.due,[])
  assert.equal(call({op:'ping'}).stats.total,0)
})

test('one busy chat turn admits new messages in order and remembers every source after restart', () => {
  using db = new DatabaseSync(':memory:')
  let call = createNativeQueue(db)
  const chat = {...address,kind:'chat'}
  const direct = (event,route={}) => call({...chat,op:'open',event,...route})
  const enqueue = (...events) => call({...chat,op:'enqueue',events})
  const first = direct('chat:a')
  const group = enqueue('chat:b','chat:b','chat:c','chat:a')
  assert.equal(group.run,true)
  assert.deepEqual(group.events,['chat:b','chat:c'])
  assert.equal(direct('chat:c').run,false)
  assert.equal(call(action('start',group)).run,true)
  for (const ticket of [first,group]) call(action('finish',ticket,{status:'done'}))
  assert.equal(call({op:'list',project}).stats.total,2)
  call = createNativeQueue(db)
  for (const event of group.events) {
    const replay = direct(event)
    assert.equal(replay.run,false)
    assert.equal(replay.id,group.id)
    assert.equal(replay.completed,true)
  }
  assert.equal(enqueue('chat:c','chat:b').run,false)
  assert.deepEqual(enqueue('chat:c','chat:d','chat:b').events,['chat:d'])
  assert.equal(direct('chat:c',{platform:'another'}).run,true)
  assert.equal(direct('chat:c',{project:'another'}).run,true)
})

test('a failed batch admission leaves all its messages available for retry', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const batch = {...address,op:'enqueue',kind:'chat',events:['chat:a','chat:b']}
  db.exec(`CREATE TEMP TRIGGER fail_alias BEFORE INSERT ON native_chat_aliases BEGIN
    SELECT RAISE(ABORT,'alias write failed');
  END`)
  assert.throws(() => call(batch),/alias write failed/)
  assert.equal(call({op:'list',project}).stats.total,0)
  db.exec('DROP TRIGGER fail_alias')
  assert.deepEqual(call(batch).events,batch.events)
})

const reviewPlan = {lead:'claude',reviewer:'codex',artifact:'export.py',criteria:'CSV，保留中文',limit:2}
const proposal = (event, plan=reviewPlan) => command(event,'先做日程导出，再独立检查。',{op:'propose',plan})
const confirm = offer => '/确认 #'+offer.id
const context = {op:'context',...address}
function presentOffer(call,req) {
  const offer=call(req)
  if (offer.id) call({...context,op:'presented',id:offer.id})
  return offer
}
const follow = (event,action,{id,revision}={},text=action) =>
  command(event,text,{op:'follow',action,id,revision,canDevelop:true})

test('native requests keep the agreed review policy and the full conversation across revisions', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  for (const limit of [0,6]) {
    const criteria = '核对原始文件。'.repeat(350)
    const text = '请保留全部列。'.repeat(520)
    const offer = presentOffer(call,{...proposal('offer'+limit,{...reviewPlan,limit,criteria}),text})
    assert.doesNotMatch(offer.reply,/派发|验收|核对原始文件/)
    const first = call(follow('yes'+limit,'confirm',{id:offer.id,revision:0}))
    const change = '再按时间排序。'.repeat(90)
    const second = call(follow('change'+limit,'revise',first,change))
    assert.equal(second.plan.limit,limit)
    assert.ok(second.plan.criteria.startsWith(criteria) && second.plan.criteria.endsWith(change))
    assert.ok(second.text.startsWith(text) && second.text.endsWith(change))
    const third = call(follow('again'+limit,'revise',second,'再加一个合计。'))
    const claimed = call(action('claim',third))
    assert.equal(claimed.plan.criteria,third.plan.criteria)
    assert.ok(claimed.plan.criteria.includes(change) && claimed.plan.criteria.endsWith('再加一个合计。'))
    assert.equal(claimed.text,text,'worker received the same changes twice')
    assert.equal(createQueue(db).get(project,third.id).input.text,third.text)
    const replacement = '只保留日期。'.repeat(800)
    const reset = call(command('reset'+limit,'/改口 #'+third.id+' '+replacement,{canDevelop:true}))
    assert.equal(call(action('claim',reset)).text,replacement)
  }
})

test('proposals are private, temporary and consumed only by the original sender in the same conversation', () => {
  using db = new DatabaseSync(':memory:')
  let now = 0
  const call = createNativeQueue(db,()=>now)
  const offer = call(proposal('1'))
  assert.deepEqual(call(context).targets,[])
  assert.equal(call(command('unseen',confirm(offer))).run,false)
  call({...context,op:'presented',id:offer.id})
  assert.equal(offer.ok,true)
  assert.equal(offer.run,false)
  assert.doesNotMatch(offer.reply,/提议 #|claude|codex|CSV|派发|模型请求/)
  assert.doesNotMatch(offer.reply,/\/(确认|放弃)/)
  const yes = confirm(offer)
  const [target] = call(context).targets
  assert.deepEqual(target,{id:yes.slice(-8),revision:0,status:'proposed',title:proposal('1').text})
  for (const route of [{user:'other'},{session:'other'},{platform:'other'},{project:'other'},{agent:'other'}])
    assert.equal(call(command('wrong'+JSON.stringify(route),yes,route)).run,false)
  assert.equal(call(command('read',yes,{op:'read'})).ok,false)
  assert.equal(call({op:'ping'}).stats.total,0)
  const newer = confirm(presentOffer(call,proposal('2')))
  assert.equal(call(context).targets.length,2)
  assert.equal(call(command('drop first',yes.replace('确认','放弃'))).run,false)
  assert.equal(call(command('superseded',yes)).run,false)
  assert.equal(call(command('decline',newer.replace('确认','放弃'))).run,false)
  assert.equal(call(command('too late',newer)).run,false)
  const expiring = confirm(presentOffer(call,proposal('3')))
  const pendingTarget = call(context).targets[0]
  now = 600000
  assert.deepEqual(call(context).targets,[pendingTarget])
  assert.equal(call(follow('late','confirm',pendingTarget)).run,true)
  assert.equal(call(command('expired',expiring)).run,false)
  const pending = confirm(presentOffer(call,proposal('4')))
  assert.equal(createNativeQueue(db)(command('restart',pending)).run,false)
  assert.equal(call({op:'ping'}).stats.total,1)
})

test('native author and reviewer can use separate sessions of one CLI', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const plan = {...reviewPlan,lead:'codex'}
  const offer = presentOffer(call,proposal('offer',plan))
  assert.doesNotMatch(offer.reply,/codex/)
  const task = call(follow('yes','confirm',call(context).targets[0]))
  assert.deepEqual(task.plan,plan)
})

test('review requires a file, acceptance criteria and a bounded number of attempts', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  for (const change of [{artifact:''},{artifact:'../other'},{criteria:' '},{limit:3},{limit:1}])
    assert.equal(call(proposal(JSON.stringify(change),{...reviewPlan,...change})).ok,false)
  const plan = {lead:'codex',criteria:'原样列出两项',limit:1}
  const yes = confirm(presentOffer(call,proposal('solo',plan)))
  const first = call(command('go',yes))
  assert.deepEqual(first.plan,plan)
  assert.equal(call(command('go',yes)).run,false)
  assert.equal(call(command('again',yes)).run,false)
  assert.equal(call({op:'ping'}).stats.total,1)
  assert.deepEqual(call(action('claim',first)).plan,plan)
  const finished = call(action('finish',first,{status:'done',result:'两项'}))
  assert.equal(finished.reply,'两项')
})

test('a revised native brief keeps the roles and file, reports one current result and archives late usage separately', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const intake = {agent:'codex',role:'intake',elapsedMs:500,usage:{input:12,output:5},costUsd:0.02}
  const offer = proposal('1')
  offer.metrics = {elapsedMs:500,steps:[intake]}
  const first = call(command('2',confirm(presentOffer(call,offer))))
  assert.equal(first.text,offer.text)
  assert.deepEqual(first.plan,{...reviewPlan,intake})
  assert.deepEqual(call(action('claim',first)).plan,first.plan)
  const ref = '#'+first.id.slice(0,8)
  assert.match(call(command('revoked','/改口 '+ref+' 另做')).reply,/无开发权限/)
  const revised = call(command('3','/改口 '+ref+' 改为 JSON Lines',{canDevelop:true}))
  assert.equal(revised.id,first.id)
  assert.equal(revised.revision,2)
  assert.deepEqual(revised.plan,{...reviewPlan,criteria:'改为 JSON Lines'})
  assert.deepEqual(call(action('claim',revised)).plan,revised.plan)
  const old = action('finish',first,{status:'done',result:'过期稿',usage:intake.usage,metrics:offer.metrics})
  assert.equal(call(old).reply,undefined)
  assert.equal(call(old).reply,undefined)
  const usage = {input:110,output:8,cached:80,written:4,reasoning:3}
  const steps = [{agent:'claude',role:'author',elapsedMs:700,usage,costUsd:0.01},
    {agent:'codex',role:'reviewer',elapsedMs:500,checks:3}]
  const finish = action('finish',revised,{status:'done',result:'新版',usage,metrics:{steps,elapsedMs:1300}})
  const receipt = call(finish)
  assert.equal(call(finish).reply,undefined)
  assert.equal(receipt.reply,'新版')
  assert.equal(call(command('lost','/结果 '+ref,{op:'read',kind:'delivery'})).reply,receipt.reply)
  const detail = call(command('4','/结果 '+ref)).reply
  assert.match(detail,/v1 · 输入 12，输出 5 Token.*0\.02.*500 ms\nv2 · 输入 110，输出 8 Token.*1300 ms/)
  assert.match(detail,/全单.*输入 122，输出 13 Token.*缓存读取 80.*部分用量未知.*0\.03.*其余未知.*接单后总耗时/)
  for (const text of [detail,call(command('5','/进度')).reply]) {
    for (const fragment of ['110','8','1300','0.01','未知']) assert.ok(text.includes(fragment),text)
    assert.doesNotMatch(text,/过期稿|CSV/)
  }
  const {rows} = call({op:'revisions',project,id:first.id})
  assert.deepEqual(rows[0].usage,{...usage,...finish.metrics})
  assert.deepEqual(rows[1].usage,{...intake.usage,...offer.metrics})
  assert.equal(rows[1].result,'')
  assert.match(call(command('6','/验收 '+ref+' v2 通过 复核通过')).reply,/已通过/)
})

test('follow-ups use only this participant’s current target, original words and confirmed permissions', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const old = call(command('0','/后台 旧任务'))
  const plan = {...reviewPlan,reference:'/project/queue.mjs'}
  const text = '按 /project/queue.mjs 的表结构导出回执。'
  presentOffer(call,{...proposal('1',plan),text})
  const [target,previous] = call(context).targets
  assert.equal(previous.id,old.id)
  for (const route of [{user:'other'},{session:'other'},{platform:'other'},{project:'other'},{agent:'other'}]) {
    assert.deepEqual(call({...context,...route}).targets,[])
    assert.equal(call({...follow('denied','confirm',target),...route}).run,false)
    assert.doesNotMatch(call({...follow('peek','progress'),...route}).reply,/旧任务/)
  }
  assert.equal(call({...follow('revoked','confirm',target),canDevelop:false}).run,false)
  const metrics = {steps:[{role:'follow',agent,elapsedMs:100,costUsd:0.01}]}
  const yes = {...follow('2','confirm',target,'按这个来'),metrics}
  const first = call(yes)
  assert.equal(first.text,text)
  assert.deepEqual(first.plan.followup,metrics.steps[0])
  assert.equal(call(yes).run,false)
  assert.equal(call(action('claim',first)).run,true)
  const change = {...follow('3','revise',first,'改为 JSON Lines'),metrics}
  assert.equal(call({...change,op:'read'}).ok,false)
  assert.equal(call({...change,event:'short',id:first.id.slice(0,8)}).run,false)
  const revised = call(change)
  assert.equal(revised.revision,2)
  assert.ok(revised.text.startsWith(text))
  assert.ok(revised.text.endsWith(change.text))
  assert.match(revised.plan.criteria,/CSV，保留中文.*JSON Lines/s)
  assert.deepEqual(revised.plan,{...plan,criteria:revised.plan.criteria,followup:metrics.steps[0]})
  assert.equal(call(follow('4','cancel',first)).id,undefined)
  assert.equal(call(action('claim',revised)).run,true)
  call(action('finish',revised,{status:'done',result:'仅本人可见'}))
  assert.ok(!JSON.stringify(call(context)).includes('仅本人可见'))
  call(action('received',revised,{kind:'query'}))
  assert.equal(call(follow('unseen','accept',revised)).id,undefined)
  call(action('received',revised))
  const query = follow('5','result',revised)
  assert.match(call(query).reply,/仅本人可见/)
  assert.match(call({...query,op:'read'}).reply,/仅本人可见/)
  assert.equal(call(follow('6','accept',first)).id,undefined)
  const reject = {...follow('7','reject',revised,'不通过，漏了一列'),canDevelop:false}
  assert.match(call(reject).reply,/已退回/)
  assert.equal(call(context).targets[0].status,'rejected')
  assert.equal(call({op:'revisions',project,id:revised.id}).rows[0].verdict.note,reject.text)
})

test('only a new channel attachment proposal carries public delivery across revisions', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  for (const channelFile of [false,true]) {
    const offer = presentOffer(call,proposal('ask'+channelFile,{...reviewPlan,channelFile}))
    assert.match(offer.reply,channelFile ? /export\.py.*本频道.*频道成员/ : /开始吗/)
    const first = call(follow('start'+channelFile,'confirm',{id:offer.id,revision:0}))
    assert.equal(first.plan.channelFile,channelFile || undefined)
    const update = call(follow('change'+channelFile,'revise',first,'换成逐行输出'))
    assert.equal(update.plan.channelFile,first.plan.channelFile)
  }
})

test('older orders remain addressable and a focused progress query does not dump unrelated work', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const first = call(command('first','/后台 original'))
  for (let n=0;n<11;n++) call(command('other'+n,'/后台 unrelated'))
  assert.ok(call(context).targets.some(t=>t.id===first.id))
  const {reply,id,revision}=call({...follow('query','progress',first),canDevelop:false})
  assert.equal(id,first.id)
  assert.equal(revision,first.revision)
  assert.equal(call(follow('all','progress')).id,undefined)
  assert.match(reply,/original/)
  assert.doesNotMatch(reply,/unrelated/)
})

test('only confirmed input references follow a revision and remain out of public results', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const input = {key:'private-key',name:'sample.json',sha256:'private-digest'}
  const offer = presentOffer(call,proposal('input',{...reviewPlan,inputs:[{...input,data:'private-contents'}]}))
  assert.doesNotMatch(offer.reply,/sample\.json/)
  assert.doesNotMatch(offer.reply,/private-/)
  const [target] = call(context).targets
  assert.equal(call({...follow('other','confirm',target),user:'other'}).run,false)
  const first = call(follow('same','confirm',target))
  assert.deepEqual(call(action('claim',first)).plan.inputs,[input])
  const latest = call({...follow('new','revise',first,'按日期排序'),plan:{inputs:[]}})
  assert.deepEqual(call(action('claim',latest)).plan.inputs,[input])
  assert.doesNotMatch(JSON.stringify(call({op:'list',project})),/sample\.json|private-/)
})

test('direct work enters the queue once, never as an outstanding proposal', () => {
  using db = new DatabaseSync(':memory:')
  const call = createNativeQueue(db)
  const req = {...proposal('direct'),op:'start_work',canDevelop:true}
  assert.equal(call({...req,event:'public',plan:{...reviewPlan,channelFile:true}}).run,false)
  assert.equal(call({...req,event:'revoked',canDevelop:false}).run,false)
  const task = call(req)
  assert.equal(task.run,true)
  assert.doesNotMatch(task.reply,/#|提议|确认|验收|派发/)
  assert.equal(call(req).run,false)
  assert.deepEqual(call(context).targets.map(t=>t.status),['queued'])
  assert.deepEqual(call(action('claim',task)).plan,reviewPlan)
  const failed = call(action('finish',task,{status:'failed',reason:'找不到指定的表。'}))
  assert.equal(failed.reply,'未完成。找不到指定的表。')
  assert.match(call(follow('read','result',task)).reply,/找不到指定的表.*用量未知/s)
})

test('execution excludes pre-queue intake and confirmation on old and new receipts', () => {
  using db = new DatabaseSync(':memory:')
  let now = 100
  const call = createNativeQueue(db,()=>now)
  const task = call({...proposal('direct'),op:'start_work',canDevelop:true})
  call(action('claim',task))
  now += 271000
  // Replay an inclusive elapsed time with synthetic per-step timings.
  const metrics = {elapsedMs:351000,steps:[
    {role:'intake',elapsedMs:61000},{role:'followup',elapsedMs:20000},{role:'author',elapsedMs:270000}
  ]}
  const usage = {input:1500000,output:8000,cached:1200000}
  call(action('finish',task,{status:'done',result:'完成',metrics,usage}))
  for (const query of ['progress','result']) {
    const {reply} = call(follow(query,query,task))
    assert.match(reply,/输入 1500000，输出 8000 Token.*缓存读取 1200000.*费用 未知/)
    assert.match(reply,/后台执行 270000 ms.*前台处理 81000 ms.*接单后总耗时 271000 ms/)
  }
  assert.deepEqual(call({op:'revisions',project,id:task.id}).rows[0].usage,{...usage,...metrics})
})
