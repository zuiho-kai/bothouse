import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { receiptText, reportedUsage } from './receipt.mjs'
import { assignments, combine, memberBrief } from './collaboration.mjs'
import { createActivity } from './activity.mjs'
import { artifactOutcome } from './artifact.mjs'

// The account is selected by the queue. Within it, an IM receipt belongs
// to the role and peer that sent the brief, even across bot changes.
export function sameConversation(job, role, source) {
  if (role && job.role !== role) return false
  if (!source?.chatId) return true
  return ['platform','chatId','channelId','appId','botId'].every(key => job.source[key] === source[key])
}

// The device registry is supplied by the operator. Client messages name a device,
// never a command line, filesystem path, token, or another person's account.
export function capabilities(profile) {
  const devices = [{ id: 'local', name: '这台电脑', models: Object.keys(profile.models || {}), actions: Object.keys(profile.actions || {}) }]
  for (const [id, device] of Object.entries(profile.devices || {})) {
    devices.push({ id, name: device.name || id, models: device.models || [], actions: device.actions || [] })
  }
  return devices
}

function authorize(profile, { device, kind, text, action, model = '', readyAt }, maxLength = 4000) {
  if (!device && kind === 'model') {
    const remote = profile.chatModels.get(model)
    if (remote?.type === 'device') ({ device, model } = remote)
  }
  device ??= 'local'
  const target = capabilities(profile).find(d => d.id === device)
  if (!target) throw new UserError('这台设备未绑定到你的账号', 403)
  if (kind === 'inventory') return { kind, device, input: {}, title: target.name + ' · 盘点工作目录' }
  if (kind === 'action' && target.actions.includes(action))
    return { kind, device, input: { action }, title: target.name + ' · ' + action }
  if (kind === 'reminder' && Number.isSafeInteger(readyAt) && readyAt > 0) {
    return { kind, device: 'clock', readyAt, input: { text: field(text, '提醒内容', 400) }, title: '提醒 · ' + text.trim().slice(0, 42) }
  }
  if (kind === 'model' && target.models.includes(model))
    return { kind, device, model, binding:device==='local' ? profile.models[model].binding : undefined,
      input: { text: field(text, '任务', maxLength) }, title: text.trim().slice(0, 80) }
  throw new UserError('请选择设备已开放的动作或模型，并检查提醒时间')
}

export function canEvaluate({kind,status,source,verdict}) {
  return kind==='model' && status==='done' && !verdict &&
    !source.group && !source.references && !source.round && !source.hive
}

export function createWork({ profiles, queue, run, deliver, started, checkHive, now = Date.now }) {
  const active = new Map()
  const activity = createActivity(now)
  const approvals = new WeakMap()
  function artifactReady(owner,device,check=false) {
    const target = profiles.get(owner)?.devices?.[device]
    const capability = approvals.get(target)
    return !!capability && now()-capability.at < 15_000 && (!check || capability.check)
  }
  let timer
  let nextCheck = 0

  // The same model can be available locally and on several of this user's computers.
  function modelLabel({owner,device,model,id,source}, numbered = false) {
    if (!model || source?.hive || source?.round) return ''
    const profile = profiles?.get(owner)
    if (!profile) return ''
    const devices = capabilities(profile)
    // IM receipts arrive away from the task card, including on failure.
    const shared = devices.some(d=>d.id!==device && d.models.includes(model))
    if (!shared && !source?.chatId) return ''
    const name = devices.find(d=>d.id===device)?.name || device
    return model + (shared || device!=='local' ? '（' + name + '）' : '') + (numbered ? ' #' + id.slice(0,8) : '')
  }

  const receipt = job => report(job, modelLabel(job,true))

  function notify(job) {
    if (job.source?.group && job.status === 'done') {
      const summary = combine(job, id => get(job.owner, id))
      if (summary && !queue.get(job.owner, summary.id)) {
        const { owner, role } = job
        try {
          const request = authorize(profiles.get(owner), summary)
          if (request.binding!==job.source.group.leadBinding) throw new UserError('原汇总连接已更换')
          const { id, title, source } = summary
          const task = queue.create(owner, { ...request, role, id, title, source })
          const lead = modelLabel(task) || task.model
          deliver(task, '已收到 ' + source.references.length + ' 份回复，待核实。汇总已排队，等待 ' +
            lead + ' 接单。编号 ' + task.id.slice(0,8) + '。各项原始结果可在委托中查看。', 'handoff')
          if (request.device === 'local') setImmediate(() => pump(owner))
        } catch (error) {
          if (!(error instanceof UserError)) throw error
          deliver(job, '各项回复已返回，待核实。原汇总模型不再可用，请查看各项结果。')
        }
      }
    } else deliver(job, receipt(job))
    // The local inbox is durable now. External delivery is tracked separately.
    queue.markDelivered(job)
  }

  function finish(owner, job, outcome) {
    const saved = queue.finish(owner, job.id, job.revision, outcome)
    if (saved) {
      activity.end(saved)
      notify(saved)
    }
    return saved
  }

  async function execute(job, controller) {
    let outcome
    try {
      const profile = profiles.get(job.owner)
      const config = { workspace: profile.workspace }
      if (job.kind === 'model') {
        const model = profile.models[job.model]
        if (!model || job.source.binding!==model.binding)
          throw new UserError('原模型连接已断开或更换。本次未发送，请重新选择模型并提交。')
        config.models = { [job.model]: model }
      }
      if (job.kind === 'action') config.actions = { [job.input.action]: profile.actions[job.input.action] }
      const result = await run(taskForDevice(job), config, controller.signal, code => activity.report(job, code),
        usage => { if (usage) queue.recordUsage(job,usage) })
      outcome = { result: receiptText(result, 32000) }
    } catch (error) {
      outcome = { error: receiptText(error.message || '执行中断', 4000) }
    }
    active.delete(job)
    if (!controller.signal.aborted) finish(job.owner, job, outcome)
    pump(job.owner)
  }

  function pump(owner) {
    if (!timer) return
    let n = [...active.keys()].filter(j => j.owner === owner).length
    while (n < (profiles.get(owner).parallel || 3)) {
      const job = queue.claim(owner, 'local')
      if (!job) break
      activity.claim(job)
      if (job.source.hive) started(job)
      const controller = new AbortController()
      active.set(job, controller)
      n++
      void execute(job, controller)
    }
  }

  // Timed work has its own queue. A long model call cannot delay a reminder.
  function tick() {
    for (const owner of queue.dueOwners()) {
      if (!profiles.has(owner)) continue
      let reminder
      while ((reminder = queue.claim(owner, 'clock'))) finish(owner, reminder, { result: reminder.input.text })
    }
    for (const job of active.keys()) queue.heartbeat(job.owner, job.id, job.revision)
    for (const job of queue.stale(30_000)) {
      activity.end(job)
      notify(job)
    }
    // An expired worker must get an interruption receipt, never a progress update.
    checkHive?.()
    for (const {owner,id,tool,mode} of activity.longRunning()) {
      const job = queue.get(owner,id)
      if (job.source.group) {
        const {ids,goal} = job.source.group
        const parts = ids.map(id=>get(owner,id))
        const names = parts.filter(p=>p.status==='running').map(p=>modelLabel(p,true) || p.model)
        // The first part is the original submission, even after one worker returns.
        deliver(parts[0],'“' + receiptText(goal,80) + '” · 分工接单已满 1 分钟。' +
          names.join('、') + ' · 等待回复。','progress')
        continue
      }
      const executor = modelLabel(job,true) || job.model || job.device
      const detail = mode==='claimed' ? '' : ' · 最近活动 ' + tool
      deliver(job,'“' + job.title + '” · ' + executor + ' 接单已满 1 分钟，仍在等待回复。' + detail,'progress')
    }
    if (now() >= nextCheck) {
      nextCheck = now() + 30_000
      for (const job of queue.unclaimed(60_000)) {
        if (!profiles.has(job.owner)) continue
        const executor = modelLabel(job,true) || job.device
        deliver(job, executor + ' 还没接单。“' + job.title + '”仍在排队，接到结果后我会告诉你。', 'waiting')
      }
    }
  }

  function personal(job) {
    if (!job || job.source.hive) throw new UserError('找不到这项任务', 404)
    return job
  }

  const get = (owner, id) => personal(queue.get(owner, id))

  function change(owner, id, op, patch = {}, internal = false) {
    const job = internal ? queue.get(owner, id) : get(owner, id)
    if (op==='evaluate') {
      if (!canEvaluate(job)) throw new UserError('只能核对尚未验收的个人模型回执。请查看最新版本。',409)
      if (!['accepted','rejected'].includes(patch?.status)) throw new UserError('请选择通过或退回。')
      return queue.evaluate(owner,id,job.revision,patch.status,field(patch.note,'验收说明',2000))
    }
    let next
    if (op === 'cancel') next = queue.cancel(owner, id)
    else if (op === 'revise') {
      if (job.source.round) throw new UserError('请在共居空间另开话题，原讨论会保留。', 409)
      if (job.source.group && queue.get(owner, job.source.group.summaryId))
        throw new UserError('这轮分工已经进入汇总，请另开一轮委托', 409)
      if (job.source.references && Object.keys(patch).length)
        throw new UserError('汇总保留原始分工和依据，请另开一轮委托', 409)
      const group = job.source.group
      const brief = group && memberBrief(group.goal, patch.text ?? job.title)
      const request = authorize(profiles.get(owner), {
        ...job.input, model: job.model, device: job.device === 'clock' ? 'local' : job.device,
        readyAt: job.readyAt, ...(brief ?? patch), kind: job.kind,
      })
      if (brief) request.title = brief.title
      if (job.source.binding!==request.binding)
        throw new UserError('原模型连接已更换，请重新选择模型并提交。',409)
      if (job.source.references) request.title = job.title
      next = queue.revise(owner, id, request)
    }
    if (!next) throw new UserError('任务状态已变化，请查看最新结果', 409)
    activity.end(job)
    for (const [running, ctrl] of active) {
      if (running.id === id && running.owner === owner) ctrl.abort()
    }
    // As for a new order, queue the acknowledgement before a fast local result.
    if (op === 'revise' && next.device === 'local') setImmediate(() => pump(owner))
    return next
  }

  function accept({ owner, device }, op, body) {
    if (op === 'claim') {
      // Only a paired device can advertise local opt-in. Removing a pairing
      // drops its capability, even if another device later uses its name.
      const target = profiles.get(owner)?.devices?.[device]
      if (target && !target.token) {
        if (['hash','check'].includes(body?.artifactReady))
          approvals.set(target,{at:now(),check:body.artifactReady==='check'})
        else approvals.delete(target)
      }
      const job = queue.claim(owner, device)
      if (!job) return { job: null }
      activity.claim(job)
      if (job.source.hive) started(job)
      if (job.input?.artifact && !artifactReady(owner,device,job.input.artifact.check)) {
        finish(owner,job,{error:'产物核对失败。执行端未启用所需的本机检查，请核对配置并重新连接。'})
        return { job:null }
      }
      return { job: taskForDevice(job), reportActivity: true, reportUsage: job.kind==='model' }
    }
    const { id, revision } = body
    const current = queue.get(owner, field(id, '任务编号', 100))
    if (!current || current.device !== device || current.revision !== revision) return { accepted: false }
    if (op === 'heartbeat') {
      const accepted = !!queue.heartbeat(owner, id, revision)
      if (accepted) {
        // A paired worker can outlive a hub restart. An accepted heartbeat
        // proves the queue still owns this exact running revision.
        if (timer) activity.claim(current,queue.claimedAt)
        if (body.activity) activity.report(current, body.activity)
      }
      return { accepted }
    }
    if (op !== 'finish') throw new UserError('未知操作', 404)
    let outcome = body.error ? { error: field(body.error, '错误信息') } : { result: field(body.result, '结果', 32000) }
    if (current.input?.artifact && !outcome.error)
      outcome = artifactOutcome(current.input.artifact,{ ...outcome,artifact:body.artifact })
    if (current.kind==='model') outcome.usage=reportedUsage(body.usage)
    return { accepted: !!finish(owner, current, outcome) }
  }

  function enqueueBatch(owner, items) {
    const jobs = queue.createBatch(owner, items)
    if (jobs.some(j => j.device === 'local')) setImmediate(() => pump(owner))
    return jobs
  }

  return {
    activity: activity.list, activityCursor: activity.cursor,
    artifact:queue.artifact, artifactReady,
    change, get, accept, tick, modelLabel, receipt, list: queue.personalList, findByPrefix: queue.findByPrefix,
    activeTargets: queue.activeTargets,
    resultTargets(owner,role,source,{subject,finalOnly}={}) {
      return queue.resultTargets(owner,role)
        .filter(job=>sameConversation(job,role,source) && (!subject || job.title.includes(subject)) &&
          (!finalOnly || job.source.group || job.source.references))
        .take(6).toArray()
    },
    summary(owner,group) {
      const job = queue.get(owner,group.summaryId)
      if (job) return { job }
      const parts = group.ids.map(id=>get(owner,id))
      const stopped = parts.filter(part=>['failed','cancelled','interrupted'].includes(part.status))
      if (stopped.length) {
        const reasons = stopped.map(part=>(modelLabel(part,true) || part.model) + ' 的分工' + statusText(part) +
          (part.error ? '。' + receiptText(part.error,160) : ''))
        return { reply:'这轮分工无法汇总。' + reasons.join('\n') }
      }
      if (parts.every(part=>part.status==='done'))
        return { reply:'各项回复已返回，但没有汇总任务。请在 /进度 查看分项。' }
      return { reply:'这轮分工尚未汇总。输入 /进度 可查看各项状态。' }
    },
    // Group routing supplies a deterministic execution ID and bounded worker scope.
    // The regular /jobs endpoint cannot set either the scope or a write grant.
    schedule(owner, role, { id, source, model, text, workspace, edit, device, artifact }) {
      const spec = model ? { kind:'model', model, text } : { kind:'inventory', device }
      const request = authorize(profiles.get(owner), spec, 32000)
      if (workspace) request.input.workspace = workspace
      if (edit) request.input.edit = true
      if (artifact) {
        const target = profiles.get(owner).devices?.[request.device]
        const draft = source.hive.task === 'draft'
        if (!model || !target || target.token || artifact.role !== (draft ? 'draft' : 'review') ||
            !draft && (edit || !/^review-\d+$/.test(source.hive.task) || !artifact.expected))
          throw new UserError('请为初稿和复核分别选择已配对的电脑并核对初稿回执。')
        request.input.artifact = {role:artifact.role,check:artifact.check === true}
        if (!draft) {
          const {bytes,sha256} = artifact.expected
          request.input.artifact.expected = {bytes,sha256}
        }
      }
      const job = queue.create(owner, { ...request, role, id, source })
      if (request.device === 'local') setImmediate(() => pump(owner))
      return job
    },
    cancelGroupJob: (owner, id) => change(owner, id, 'cancel', {}, true),
    getRevision(owner, id, revision) {
      get(owner, id)
      const job = queue.getRevision(owner, id, revision)
      if (!job) throw new UserError('找不到这版任务', 404)
      return job
    },
    listRevisions(owner, id) {
      get(owner, id)
      return queue.listRevisions(owner, id)
    },
    start() {
      timer = setInterval(tick, 1000)
      for (const owner of profiles.keys()) {
        let pending
        while ((pending = queue.nextReceipt(owner))) notify(pending)
        pump(owner)
      }
      tick()
    },
    stop() {
      clearInterval(timer)
      timer = null
      activity.clear()
      for (const controller of active.values()) controller.abort()
    },
    // Authorize every participant before creating any work. No automatic lead or follow-up.
    submitPrompts(owner, items) {
      const requests = items.map(({id,role,model,text,persona,source,title}) => {
        const request = authorize(profiles.get(owner), { kind:'model', model, text })
        return { ...request, id, role, title, source, input: { ...request.input, persona } }
      })
      return enqueueBatch(owner, requests)
    },
    submit(owner, role, body, source, id = randomUUID()) {
      if (body.kind === 'group') {
        const existing = queue.get(owner, id)
        if (existing) return personal(existing)
        const parts = assignments(body, id, source, request => authorize(profiles.get(owner), request))
        return enqueueBatch(owner, parts.map(part => ({ ...part, role })))[0]
      }
      const request = authorize(profiles.get(owner), body)
      if (request.kind==='model' && request.device==='local' &&
          ['chat','anthropic'].includes(profiles.get(owner).models[request.model].type))
        source = {...source,textOnly:true}
      const job = personal(queue.create(owner, { ...request, id, role, source }))
      if (request.device === 'local') setImmediate(() => pump(owner))
      return job
    },
  }
}

function taskForDevice({ id, revision, kind, input, model, title }) {
  return { id, revision, kind, input, model, title }
}

const states = { queued: '等待中', running: '正在执行', cancelled: '已取消', interrupted: '设备失联', done: '已完成', failed: '未完成' }

export function statusText(job) {
  if (job.verdict) return job.verdict.status==='accepted' ? '已通过' : '已退回'
  return job.kind === 'model' && job.status === 'done' ? '已返回，待核实' : states[job.status]
}

export function report(job, label = '') {
  const prefix = label ? label + ' · ' : ''
  if (job.status === 'interrupted') return prefix + '“' + job.title + '”的设备失联了。我没收到结果，请核对后决定是否重试。'
  if (job.status === 'failed') return prefix + job.title + ' 未完成。' + job.error
  if (job.kind === 'reminder') return '到时间了，' + job.result
  if (job.source?.round) return '在共居空间回复了你。\n' + job.result
  const model = label || job.model
  if (job.source?.references) return model + ' 汇总了 ' + job.source.references.length + ' 份结果，内容待核实。\n' + job.result
  const evidence = job.source?.textOnly ? '。仅收到模型文本，未核验文件或测试结果。' : ''
  return (model ? model + ' · ' : '') + job.title + ' ' + statusText(job) + evidence + '\n' + job.result
}
