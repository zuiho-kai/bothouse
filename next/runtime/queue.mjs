import { createHash, randomUUID } from 'node:crypto'
import { UserError } from '../input.mjs'
import { createQueue } from '../work/queue.mjs'
import { receiptPreview, receiptText, reportedUsage } from '../work/receipt.mjs'
import { canEvaluate, statusText } from '../work/service.mjs'
import { createNativeClock } from './clock.mjs'

const titles = new Map([['chat','对话'], ['cron','定时任务'], ['shell','定时命令']])
const followCommands = new Map([
  ['confirm','/确认'], ['discard','/放弃'], ['progress','/进度'], ['result','/结果'],
  ['revise','/改口'], ['cancel','/取消'], ['accept','/验收'], ['reject','/验收']
])
const digest = (...parts) => createHash('sha256').update(JSON.stringify(parts)).digest('hex')
const present = value => typeof value === 'string' && !!value.trim()
const ref = job => '#' + job.id.slice(0,8) + ' v' + job.revision
const ok = {ok:true}
const skipped = {ok:true,run:false}

function requiredText(value, name) {
  if (!present(value)) throw new UserError('请填写'+name+'。')
  return value.trim()
}

function nativePlan({lead,reviewer,criteria,limit,artifact,reference,inputs} = {}) {
  if (!present(lead) || !Number.isSafeInteger(limit) || (reviewer ? limit < 0 || limit % 2 !== 0 : limit !== 1))
    throw new UserError('请核对执行人和派发次数上限。')
  if ((reviewer || artifact) && (!present(artifact) || /[/\\\r\n]/.test(artifact) || ['.','..'].includes(artifact)))
    throw new UserError('请指定要交付的单个文件名。')
  // Native roles are separate sessions. Their CLI names need not be unique.
  const plan = {lead,criteria:requiredText(criteria,'验收标准'),limit,...(artifact && {artifact})}
  if (inputs?.length) plan.inputs = inputs.map(({key,name,sha256})=>({key,name,sha256}))
  return reviewer ? {...plan,reviewer,...(reference && {reference})} : plan
}

function reportedStep({agent,role,elapsedMs,usage,costUsd,checks}) {
  const measured = reportedUsage(usage)
  return {agent,role,elapsedMs,...(measured && {usage:measured}),
    ...(Number.isFinite(costUsd) && costUsd>=0 && {costUsd}),
    ...(Number.isSafeInteger(checks) && checks>=0 && {checks})}
}

function spend(usage) {
  const steps = usage?.steps ?? []
  const costs = steps.filter(s=>s.costUsd!==undefined)
  const total = costs.reduce((sum,s)=>sum+s.costUsd,0)
  const cost = !costs.length ? '未知' : '已报 $'+Number(total.toFixed(8))+(costs.length<steps.length ? '，其余未知' : '')
  const tokens = usage?.input === undefined ? '用量未知' : '输入 '+usage.input+'，输出 '+usage.output+' Token'+
    (usage.cached ? '（输入含缓存读取 '+usage.cached+'）' : '')+
    (steps.some(s=>!s.usage) ? '，部分用量未知' : '')
  return tokens+' · 费用 '+cost
}

function result(job,accounting) {
  const note = job.verdict?.note
  return [ref(job) + ' ' + statusText(job), job.result, job.error, accounting(job), note].filter(Boolean).join('\n')
}

function row({owner:project,id,kind,model:agent,status,revision,createdAt,updatedAt,title,input,result,error,usage,verdict}) {
  return {project,id,kind,agent,status,revision,createdAt,updatedAt,title,usage,verdict,
    ...(error && {reason:error}), ...(kind === 'model' && {input:input.text,result:result ?? ''})}
}

// One private database per bridge. Only explicit jobs have a brief or a receipt.
// The native engine owns each execution and every platform connection.
export function createNativeQueue(db, now = Date.now, {recover=true} = {}) {
  const queue = createQueue(db, now)
  const clock = createNativeClock(now)
  const proposals = new Map()
  const received = db.prepare('SELECT delivered FROM work_jobs WHERE owner=? AND id=?')
  db.exec(`
    CREATE TABLE IF NOT EXISTS native_commands (event TEXT PRIMARY KEY) WITHOUT ROWID;
    CREATE TABLE IF NOT EXISTS native_chat_aliases (event TEXT PRIMARY KEY, job TEXT NOT NULL) WITHOUT ROWID;
    CREATE INDEX IF NOT EXISTS native_model ON work_jobs(owner,role,updatedAt) WHERE kind='model';
  `)
  // Only a new bridge loses the delivery context. A replacement child within
  // the same bridge still receives acknowledgements and results from its parent.
  // Only an unclaimed persistent timer can be returned to its scheduler.
  // Mark it in the same write as interruption, never infer eligibility from
  // 'interrupted' alone: an earlier attempt may already have run.
  const interrupted = `UPDATE work_jobs SET status='interrupted',updatedAt=?,
    source=CASE WHEN status='queued' AND kind='cron' AND source='"persistent_timer"'
      THEN '"released_timer"' ELSE source END`
  if (recover) db.prepare(`${interrupted}
    WHERE device='native' AND status IN ('running','queued')`).run(now())
  const release = db.prepare(`${interrupted}
    WHERE owner=? AND id=? AND revision=? AND device='native' AND kind='cron'
      AND status='queued' AND source='"persistent_timer"'`)
  // Only the bridge can attest that injection was refused before execution.
  // Retire that ticket so a late start or finish cannot affect the new one.
  const deferTimer = db.prepare(`UPDATE work_jobs SET status='queued',revision=revision+1,updatedAt=?
    WHERE owner=? AND id=? AND revision=? AND device='native' AND kind='cron'
      AND status='running' AND source='"persistent_timer"' RETURNING revision`)
  const released = `WHERE owner=? AND id=? AND device='native' AND kind='cron'
    AND status='interrupted' AND source='"released_timer"'`
  const reserveAgain = db.prepare(`UPDATE work_jobs SET status='queued',revision=revision+1,
    updatedAt=?,model=?,source='"persistent_timer"' ${released} RETURNING revision`)
  const cancelReleased = db.prepare(`UPDATE work_jobs SET status='cancelled',updatedAt=? ${released} AND revision=?`)
  const runState = db.prepare('SELECT device,kind,revision,status FROM work_jobs WHERE owner=? AND id=?')
  const chatAlias = db.prepare('SELECT job FROM native_chat_aliases WHERE event=?')
  const linkChat = db.prepare('INSERT INTO native_chat_aliases VALUES (?,?)')
  const remember = db.prepare('INSERT OR IGNORE INTO native_commands VALUES (?)')
  const totals = db.prepare(`SELECT (SELECT count(*) FROM work_jobs) total,
    (SELECT count(*) FROM work_jobs WHERE status='queued') queued,
    (SELECT count(*) FROM work_jobs WHERE status='running') running`)
  // Most rows are finished chats and scheduled runs. Restrict each scan to
  // its partial index; SQLite otherwise revisits every job in the project.
  const pending = `FROM work_jobs j INDEXED BY native_model
    LEFT JOIN work_verdicts v USING(owner,id,revision)
    WHERE j.owner=$project AND j.kind='model' AND j.status='done' AND v.verdict IS NULL`
  const counts = db.prepare(`SELECT (SELECT count(*) FROM work_jobs WHERE owner=$project) total,
    (SELECT count(*) FROM work_jobs WHERE owner=$project AND status='queued') queued,
    (SELECT count(*) FROM work_jobs INDEXED BY work_running WHERE owner=$project AND status='running') running,
    (SELECT count(*) ${pending}) pending`)
  const pendingPage = db.prepare(`SELECT j.id ${pending}
    ORDER BY j.updatedAt DESC,j.rowid DESC LIMIT $limit OFFSET $offset`)
  const activePage = db.prepare(`SELECT id FROM (
    SELECT id,updatedAt,rowid AS seq FROM work_jobs INDEXED BY work_claim WHERE owner=$project AND status='queued'
    UNION ALL
    SELECT id,updatedAt,rowid AS seq FROM work_jobs INDEXED BY work_running WHERE owner=$project AND status='running'
  ) ORDER BY updatedAt DESC,seq DESC LIMIT $limit OFFSET $offset`)
  // Only titles and state go to the intake model. Keep results, verdict
  // notes and complete briefs out of the conversation's target list.
  const progress = db.prepare(`SELECT j.id,j.revision,j.title,
      coalesce(json_extract(v.verdict,'$.status'),j.status) AS status
    FROM work_jobs j LEFT JOIN work_verdicts v USING(owner,id,revision)
    WHERE j.owner=$project AND j.role=$role AND j.kind='model' AND j.device='native'
      AND ($agent='' OR j.model=$agent)
    ORDER BY j.updatedAt DESC,j.rowid DESC`)
  // Frequent scheduled runs must not displace pending reviews or the
  // decisions the reviewer just submitted. Keep the overall list bounded.
  const recent = db.prepare(`
    WITH priority AS MATERIALIZED (
      SELECT j.id,j.updatedAt,j.rowid AS seq FROM work_jobs j INDEXED BY native_model
      LEFT JOIN work_verdicts v USING(owner,id,revision)
      WHERE j.owner=$project AND j.kind='model' AND j.status IN ('queued','running','done')
        AND (v.verdict IS NULL OR v.rowid IN (
          SELECT rowid FROM work_verdicts WHERE owner=$project ORDER BY rowid DESC LIMIT 5
        ))
      ORDER BY v.verdict IS NULL DESC,v.rowid DESC,j.updatedAt DESC,j.rowid DESC LIMIT $limit
    ), latest AS (
      SELECT id,updatedAt,rowid AS seq FROM work_jobs WHERE owner=$project
      ORDER BY updatedAt DESC,rowid DESC LIMIT $limit
    )
    SELECT id FROM (
      SELECT * FROM priority
      UNION ALL SELECT * FROM latest WHERE id NOT IN (SELECT id FROM priority)
      LIMIT $limit
    ) ORDER BY updatedAt DESC,seq DESC`)

  // Sum only reported tokens and costs. Attempts overlap on a revision,
  // so measure wall time once, from admission until the current finish.
  const priorUsage = db.prepare('SELECT revision,usage FROM work_usage WHERE owner=? AND id=? AND revision<? ORDER BY revision')
  function accounting({owner,id,input,usage,status,revision,createdAt,updatedAt}) {
    if (!input.plan || status==='queued' || status==='running') return
    const detail = (v,u) => {
      // The bridge records foreground turns plus develop() in elapsedMs.
      // Split at read time so existing receipts keep their original ledger.
      const front = (u?.steps ?? []).filter(s=>s.role==='intake' || s.role==='followup')
        .reduce((ms,s)=>ms+s.elapsedMs,0)
      const work = u?.elapsedMs-front
      return 'v'+v+' · '+spend(u)+' · 后台执行 '+(work>=0 ? work+' ms' : '未知')+
        (front>0 ? ' · 前台处理 '+front+' ms' : '')
    }
    const wall = '接单后总耗时 '+(updatedAt-createdAt)+' ms'
    if (revision===1) return detail(revision,usage)+' · '+wall
    const history = new Map(priorUsage.all(owner,id,revision).map(r=>[r.revision,JSON.parse(r.usage)]))
    const prior = Array.from({length:revision-1},(_,i)=>history.get(i+1))
    const steps = [...prior,usage].flatMap(u=>u?.steps?.length ? u.steps : [{}])
    const known = steps.filter(s=>s.usage)
    const total = {steps}
    if (known.length) {
      total.input = known.reduce((n,s)=>n+s.usage.input,0)
      total.cached = known.reduce((n,s)=>n+(s.usage.cached ?? 0),0)
      total.output = known.reduce((n,s)=>n+s.usage.output,0)
    }
    return [...prior,usage].map((u,i)=>detail(i+1,u)).join('\n')+
      '\n全单（含接单） · '+spend(total)+' · '+wall
  }

  // Discord binds replies to the receipt in metadata. Leave the ledger
  // available to explicit queries, including after a lost completion reply.
  function delivery(job) {
    if (!job.input.plan) return result(job,accounting)
    return job.error ? '未完成。'+job.error : job.result
  }

  function evaluate(job,revision,status,note) {
    if (!job || job.revision !== revision || !canEvaluate(job))
      throw new UserError('只能验收当前版本且尚未核对的回执。')
    if (!['accepted','rejected'].includes(status)) throw new UserError('请选择通过或退回。')
    queue.evaluate(job.owner,job.id,revision,status,requiredText(note,'验收说明'))
    return {ok:true,id:job.id,revision,reply:ref(job) + (status === 'accepted' ? ' 已通过。' : ' 已退回，未重新派工。')}
  }

  function order({project,agent,op,metrics},role,body,job,plan) {
    // A slash command replaces the brief. A conversational change is a
    // delta in the sender's words. It cannot replace the confirmed plan.
    const delta = job && op==='follow' ? '\n\n本人变更（冲突处以本次要求为准）\n'+body : ''
    const text = requiredText(delta ? job.input.text+delta : body,'任务')
    if (job?.input.plan) {
      const {intake,followup,...prior} = job.input.plan
      if (prior.reference && !text.includes(prior.reference))
        throw new UserError('完整新要求须保留确认过的参考路径。换参考源请重新提议。')
      plan = {...prior,criteria:delta ? prior.criteria+delta : text}
    }
    if (plan && op==='follow' && metrics?.steps?.[0])
      plan = {...plan,followup:reportedStep(metrics.steps[0])}
    const title = receiptPreview(delta ? body+' · '+job.title : text)
    const request = {input:{text,...(plan && {plan})},title}
    // Keep the full history in both fields for receipts. Track where the
    // identical changes begin without parsing words supplied by the sender.
    if (plan && delta) request.input.originalLength = job.input.originalLength ?? job.input.text.length
    const task = job ? queue.revise(project,job.id,request) : queue.create(project,{
      ...request,id:randomUUID().replaceAll('-',''),role,model:agent,device:'native',kind:'model',source:{}
    })
    const reply = op==='command' ? ref(task)+' 已排队。' :
      job ? '好，我按新要求继续。' : '收到，做好后我会在这里回复。'
    return {ok:true,run:true,id:task.id,revision:task.revision,...task.input,reply}
  }

  function command(request) {
    const {op,project,platform,session,user,event,agent,text,plan,metrics,canDevelop,action,id,revision=0} = request
    if (![platform,session,user,agent].every(present)) throw new UserError('无法核对这条委托的来源。')
    const role = digest(project,platform,session,user)
    if (op === 'presented') {
      const item = proposals.get(id)
      if (item?.role===role && item.agent===agent) item.presented=true
      return ok
    }
    if (op === 'context') {
      const targets = progress.all({project,role,agent}).map(({title,...row})=>({...row,title:receiptPreview(title)}))
      for (const item of proposals.values()) if (item.role===role && item.presented && item.agent===agent)
        targets.unshift({id:item.code,revision:0,status:'proposed',title:receiptPreview(item.text)})
      return {ok:true,targets}
    }
    if (![event,text].every(present)) throw new UserError('无法核对这条委托的来源。')
    const input = text.trim()
    if (op !== 'read' && !remember.run(digest(role,event)).changes) return skipped
    if (op === 'propose' || op === 'start_work') {
      const original = requiredText(text,'原要求')
      const proposal = nativePlan(plan)
      if (platform==='discord' && proposal.artifact && plan.channelFile===true) proposal.channelFile=true
      if (metrics?.steps?.[0]) proposal.intake = reportedStep(metrics.steps[0])
      if (op === 'start_work') {
        if (!canDevelop || proposal.channelFile) throw new UserError('无法直接开始这项任务。')
        return order(request,role,original,null,proposal)
      }
      let code
      do { code = randomUUID().slice(0,8) } while (proposals.has(code))
      proposals.set(code,{role,agent,code,plan:proposal,text:original})
      const question = proposal.channelFile
        ? '可以把 '+proposal.artifact+' 发到本频道吗？频道成员都能看到附件。'
        : '按这个方案开始吗？'
      return {...skipped,id:code,reply:question}
    }
    // An outgoing query can be delayed by another reply. Re-read only that
    // person's view, without recording or performing a second command.
    const natural = op==='follow' || (op==='read' && action!==undefined)
    const [cmd,arg,body=''] = natural ? [followCommands.get(action),id] :
      input.match(/^(\S+)(?:\s+(\S+))?(?:\s+(.+))?$/su).slice(1)
    if (op==='read' && cmd!=='/进度' && cmd!=='/结果') return {ok:false}
    if (natural && (action==='confirm' || action==='revise') && canDevelop!==true) throw new UserError('当前无开发权限，原任务未变。')
    if (cmd==='/进度' && (natural || !arg)) {
      const rows = progress.all({project,role,agent:natural ? agent : ''}).filter(row=>!natural || !id || row.id===id)
      const target = natural && id && rows[0]
      const lines = rows.map(({id}) => {
        const job = queue.get(project,id)
        return [ref(job) + ' ' + statusText(job) + ' · ' + job.title,accounting(job)].filter(Boolean).join('\n')
      })
      return {ok:true,...(target && {id:target.id,revision:target.revision}),reply:lines.join('\n') || '这里还没有你的委托。'}
    }
    if (cmd === '/确认' || cmd === '/放弃') {
      const item = proposals.get(arg?.replace(/^#/,''))
      if (!item?.presented || item.role!==role || (natural && revision!==0) || body || item.agent!==agent)
        throw new UserError('未找到当前对话中的这份待确认提议，请核对分工。')
      proposals.delete(item.code)
      if (cmd === '/放弃') return {...skipped,reply:'已放弃提议，未派工。'}
      return order(request,role,item.text,null,item.plan)
    }
    if (cmd === '/后台') return order(request,role,arg === agent ? body : input.slice(cmd.length))
    const number = natural ? arg : arg?.replace(/^#/,'')
    const job = natural ? present(number) && queue.get(project,number) :
      number?.length >= 8 && queue.findByPrefix(project,number)
    if (!job || job.role !== role || job.kind !== 'model' || job.device !== 'native' ||
        (natural && (job.model !== agent || job.revision !== revision)))
      throw new UserError(natural ? '任务不明确或版本已变化，请核对当前进度。' : '请从当前对话的 /进度 复制任务编号。')
    if (cmd === '/结果' && !body) return {ok:true,id:job.id,revision:job.revision,
      reply:request.kind==='delivery' ? delivery(job) : result(job,accounting)}
    if (cmd === '/改口') {
      if (job.input.plan && !canDevelop) throw new UserError('当前无开发权限，原任务未变。')
      if (job.model !== agent) throw new UserError('执行者已更换，请重新提交委托。')
      return order(request,role,natural ? input : body,job)
    }
    if (cmd === '/取消' && !body) {
      if (!queue.cancel(project,job.id)) throw new UserError('该版本已经结束。')
      return {ok:true,id:job.id,revision:job.revision,reply:ref(job) + ' 已取消。'}
    }
    if (cmd === '/验收') {
      if (natural && received.get(project,id)?.delivered!==revision)
        throw new UserError('尚未确认这版已送达，请先查看结果。')
      if (natural) return evaluate(job,revision,action==='accept' ? 'accepted' : 'rejected',input)
      const match = body.match(/^v([1-9]\d*)\s+(通过|退回)\s+(.+)$/su)
      if (!match) throw new UserError('请用 /验收 #编号 v版本 通过或退回 说明。')
      return evaluate(job,Number(match[1]),match[2] === '通过' ? 'accepted' : 'rejected',match[3])
    }
    throw new UserError('请检查命令格式。')
  }

  function dispatch(request) {
    const {op,project,id,revision,kind,agent,event,events,platform,status,reason,usage} = request
    if (op === 'ping') return {ok:true,stats:totals.get()}
    if (op === 'clock') return clock(request)
    if (!present(project)) return {ok:false}
    if (op === 'revisions') {
      if (!present(id)) return {ok:false}
      const versions = queue.listRevisions(project,id)
      return {ok:true,rows:versions.filter(j=>j.device === 'native' && j.kind === 'model')
        .map(j=>row({...j,owner:project}))}
    }
    if (op === 'list') {
      const limit = Number.isSafeInteger(request.limit) && request.limit > 0 ? Math.min(request.limit,80) : 40
      const offset = Number.isSafeInteger(request.offset) && request.offset > 0 ? request.offset : 0
      const page = kind === 'pending' ? pendingPage : kind === 'active' ? activePage : null
      const ids = page ? page.all({project,limit,offset}) : recent.all({project,limit})
      return {ok:true,stats:counts.get({project}),rows:ids.map(j=>row(queue.get(project,j.id)))}
    }
    if (events !== undefined) {
      if (op !== 'enqueue' || kind !== 'chat' || !present(agent) ||
          !Array.isArray(events) || !events.length || !events.every(present)) return {ok:false}
      // One model turn can answer several messages. Keep its first fresh ID
      // as the job key and bind the rest to that same receipt atomically.
      const fresh = new Map()
      for (const source of new Set(events)) {
        const key = digest(project,platform,source).slice(0,32)
        if (!runState.get(project,key) && !chatAlias.get(key)) fresh.set(key,source)
      }
      if (!fresh.size) return skipped
      const [key,...aliases] = fresh.keys()
      if (!queue.enqueueNative(project,key,kind,titles.get(kind),agent)) return skipped
      for (const alias of aliases) linkChat.run(alias,key)
      return {ok:true,id:key,revision:1,run:true,events:[...fresh.values()]}
    }
    if (op === 'open' || op === 'enqueue' || (op === 'finish' && id === undefined && revision === 1)) {
      if (!titles.has(kind) || ![agent,event].every(present)) return {ok:false}
      const source = digest(project,platform,event).slice(0,32)
      const key = kind === 'chat' && op !== 'finish' ? chatAlias.get(source)?.job ?? source : source
      if (op === 'finish') {
        // Only old one-shot registrations could finish without a receipt.
        // A redelivery of a stable event must not close its original run.
        if (/^(chat|cron|shell):/.test(event)) return skipped
        const existing = queue.get(project,key)
        if (existing?.device !== 'native' || existing.kind !== kind || existing.model !== agent ||
            existing.status !== 'running') return skipped
        return dispatch({...request,id:key})
      }
      // An open racing a reservation must not take it out of the waiting line.
      const timer = kind === 'cron' && reason === 'persistent_timer' && event.startsWith('cron:')
      const added = queue.enqueueNative(project,key,kind,titles.get(kind),agent,timer ? reason : '')
      const next = added ? 1 : timer && reserveAgain.get(now(),agent,project,key)?.revision
      if (next) return {ok:true,id:key,revision:next,run:op === 'enqueue' || queue.claimVersion(project,key,next)}
      const reply = {ok:true,id:key,revision:1,run:false}
      const prior = runState.get(project,key)
      if (prior?.device === 'native' && prior.kind === kind) {
        // A timer may have completed before the bridge persisted its own delivery marker.
        reply.revision = prior.revision
        if (prior.status === 'done') reply.completed = true
      }
      return reply
    }
    if (op === 'propose' || op === 'context' || op === 'presented') return command(request)
    if (op === 'command' || op === 'start_work' || op === 'follow' || op === 'read') {
      // Remember a rejected command too. A redelivered early verdict must not
      // accept a result that only became available after the original request.
      try { return command(request) }
      catch (error) {
        if (!(error instanceof UserError)) throw error
        return {...skipped,reply:error.message}
      }
    }
    if (!present(id) || !Number.isSafeInteger(revision)) return {ok:false}
    if (op === 'defer') {
      const next = reason === 'persistent_timer' && deferTimer.get(now(),project,id,revision)
      return next ? {ok:true,id,revision:next.revision,run:true} : skipped
    }
    if (op === 'release') return reason === 'persistent_timer' && release.run(now(),project,id,revision).changes
      ? ok : skipped
    const job = op === 'finish' || op === 'start' ? runState.get(project,id) : queue.get(project,id)
    if (op === 'verdict') return evaluate(job,revision,status,request.text)
    if (!job) return skipped
    let measured = reportedUsage(usage)
    if (op === 'finish' && !['done','failed','cancelled','interrupted'].includes(status)) return {ok:false}
    if (op === 'finish' && job.kind === 'model' && request.metrics) {
      const {elapsedMs,steps} = request.metrics
      const record = queue.getRevision(project,id,revision)
      if (record?.input.plan) {
        measured = {...measured,elapsedMs,steps:steps?.map(reportedStep)}
        // Superseded work can still incur costs. Never publish the old draft or
        // change its status when accounting for that attempt.
        if (revision<job.revision && record.status==='running' && !record.usage)
          queue.recordUsage({owner:project,id,revision},measured)
      }
    }
    if (job.revision !== revision) return skipped
    if (op === 'start') return job.device === 'native' && titles.has(job.kind) && queue.claimVersion(project,id,revision)
      ? {ok:true,id,revision,run:true} : skipped
    const explicit = job.kind === 'model'
    if (op === 'received' && explicit && job.status==='done') {
      // A text-only query cannot prove that a file reached Discord.
      if (kind==='query' && job.input.plan?.artifact) return skipped
      queue.markDelivered({owner:project,id,revision})
      return ok
    }
    if (op === 'claim') {
      if (!explicit || !queue.claimVersion(project,id,revision)) return skipped
      // The worker gets the original request and all changes once, in the
      // acceptance criteria. Older records have no offset and pass through.
      const {originalLength,text,plan} = job.input
      return {ok:true,run:true,text:text.slice(0,originalLength),...(plan && {plan})}
    }
    if (op === 'current') return {ok:true,run:explicit &&
      (kind === 'revision' || (!job.verdict && ['done','failed'].includes(job.status)))}
    if (op !== 'finish') return {ok:false}
    if (status === 'cancelled' && job.status === 'queued') {
      queue.cancel(project,id)
      return ok
    }
    if (status === 'cancelled' && job.status === 'interrupted')
      return cancelReleased.run(now(),project,id,revision).changes ? ok : skipped
    if (job.status !== 'running') return skipped
    const answer = explicit && status === 'done'
    if (answer && !present(request.result)) throw new UserError('缺少执行回执。')
    const problem = explicit && present(reason) ? receiptText(reason,4000) :
      present(reason) && /^[a-z_]{1,40}$/.test(reason) ? reason : '执行失败'
    const saved = queue.finish(project,id,revision,{
      stopped:status, usage:measured,
      result:answer ? receiptText(request.result,32000) : null,
      error:status === 'failed' ? problem : null,
    })
    return explicit && saved && ['done','failed'].includes(status) ? {ok:true,reply:delivery(saved)} : ok
  }

  return request => {
    // A command and its deduplication key must commit together, even on a revision.
    const batch = Array.isArray(request)
    if (batch && !request.every(item => item?.op === 'open')) return []
    const atomic = batch || request?.op === 'command' || request?.op === 'start_work' || request?.op === 'follow' || request?.op === 'open' ||
      (request?.op === 'enqueue' && request.events !== undefined)
    if (atomic) db.exec('BEGIN IMMEDIATE')
    try {
      const response = batch ? request.map(dispatch) : dispatch(request)
      if (atomic) db.exec('COMMIT')
      return response
    } catch (error) {
      if (atomic) db.exec('ROLLBACK')
      if (!(error instanceof UserError)) throw error
      return {ok:false,reply:error.message}
    }
  }
}
