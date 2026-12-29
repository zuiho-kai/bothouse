import { createHome } from './home.mjs'
import { createMemory } from './knowledge/memory.mjs'
import { createKnowledge } from './knowledge/hub.mjs'
import { createTown } from './town.mjs'
import { createLinks } from './hive/links.mjs'
import { createHive } from './hive/coordinator.mjs'
import { createConversation } from './conversation.mjs'
import { createQueue } from './work/queue.mjs'
import { createWork, canEvaluate, capabilities, report } from './work/service.mjs'
import { receiptPreview } from './work/receipt.mjs'
import { access } from './access.mjs'
import { field, UserError } from './input.mjs'
import { startLife } from './life.mjs'
import { createStage } from './stage.mjs'
import { deviceTurns } from './work/turns.mjs'
import { parseReminder } from './work/reminders.mjs'

// Composition root. Adapters get the one operation they need, never the database.
export async function compose(db, config = {}, {
  generate, execute, fetchImpl, now = Date.now, localAI = false, tour = false, demoChatUrl, createEngines, data,
} = {}) {
  const auth = access(config)
  const { profiles } = auth
  const home = createHome(db, now)
  const memory = createMemory(db, now)
  const town = createTown(db, now)
  const links = createLinks(db,{auth,now})
  const engines = createEngines?.(db,{profiles,data,publicOrigin:config.publicOrigin,localAI})
  const queue = createQueue(db, now)
  const stage = createStage(db, profiles.keys(), now, home.role)
  // Bindings are static until restart. Keep chat IDs and credentials in the adapters.
  const routes = new Map()
  for (const owner of profiles.keys()) {
    const channels = [], channelBindings = []
    for (const [platform, gateway] of Object.entries(config.im ?? {})) {
      if (!['onebot','telegram','discord','feishu'].includes(platform)) continue
      const roles = new Set()
      for (const binding of Object.values(gateway.bindings ?? {}))
        if (binding.owner === owner) roles.add(binding.role)
      if (roles.size) channels.push(platform)
      for (const role of roles) channelBindings.push({ platform, role })
    }
    routes.set(owner, { channels, channelBindings })
    const legacy = channelBindings.some(b => ['xia','yu'].includes(b.role))
    home.init(owner,{legacy})
  }
  let im, stopLife
  const deliveries = new Set()

  function notify({owner, role, text, ref, source, group, delivered, id, revision, notice}) {
    const channel = group ? 'hive' : 'job'
    const first = home.say(owner, role, 'notice', text, {channel,ref,evidence:group?[{group,delivered}]:[]})
    if (first && source.chatId && im) {
      // A correction or a claim can arrive before a queued notice gets its turn.
      const isCurrent = source.platform === 'discord' && notice && id ? () => {
        const job = queue.get(owner, id)
        if (!job || job.revision !== revision) return false
        if (notice === 'waiting') return job.status === 'queued'
        if (notice === 'progress') return (source.group?.ids ?? [id]).some(part =>
          queue.get(owner, part)?.status === 'running')
        return true
      } : undefined
      const delivery = im.send(source, text, role, isCurrent)
        .catch(() => {
          const label = group ? '协作通知' : notice === 'receipt' ? '任务回执' : '进度通知'
          const link = group ? {group} : {task:{id,revision}}
          home.say(owner, role, 'notice', '私聊投递未确认。请在小屋查看这条' + label + '。', {channel,evidence:[link]})
        })
        .finally(() => deliveries.delete(delivery))
      deliveries.add(delivery)
    }
  }

  function deliver(job, text = report(job), kind = 'receipt') {
    if (job.source.round) return
    if (job.source.hive) return hive.finish(job,kind)
    notify({...job,text,notice:kind,ref:kind + ':' + job.id + ':' + job.revision})
  }

  const work = createWork({
    profiles, queue, deliver, now, started:job=>hive.started(job), checkHive:()=>hive.checkProgress(),
    run: execute ?? (async (...args) => (await import('./work/worker.mjs')).execute(...args)),
  })
  const turns = deviceTurns()
  const runModel = generate ?? (async (...args) => (await import('./adapters/models.mjs')).generate(...args))
  const generateReply = (model,input,onUsage) => model.type==='device' ? turns.generate(model,input,onUsage) : runModel(model,input,undefined,onUsage)
  const hive = createHive(db,{profiles,home,work,queue,links,notify,now})
  const knowledge = createKnowledge(db,{profiles,home,work,town,memory,generate:generateReply,fetchImpl,now})
  const {library,forum,answerLookup} = knowledge
  const conversation = createConversation({home,memory,work,now,answerLookup,town,hive,generate:generateReply})
  function chat(owner, body, source, id, signal) {
    const profile = profiles.get(owner)
    const name = body.model ?? profile.defaultModel
    if (name && !profile.chatModels.has(name)) throw new UserError('模型不属于当前账号')
    if (body.direct && !name) throw new UserError('请先选择模型')
    return conversation.receive({
      owner, role:body.role, text:body.text, source, id, signal, direct:body.direct,
      engine:name, model:name ? profile.chatModels.get(name) : null, models:profile.chatModels,
      legacyIntake:profile.legacyIntake===true, devices:()=>capabilities(profile),
    })
  }

  if (config.im) {
    const { channels } = await import('./adapters/channels.mjs')
    for (const gateway of Object.values(config.im)) {
      for (const {owner,role} of Object.values(gateway.bindings ?? {})) home.role(owner, role)
    }
    im = channels(config.im, {
      fetchImpl,
      receive: ({ owner, role, text, source, id, signal }) => chat(owner, { role, text }, source, id, signal),
    })
  }

  function state(owner, role, view) {
    const profile = profiles.get(owner)
    const roles = home.roles(owner, role != null)
    const base = { owner, alerts:home.alerts(owner), defaultModel:profile.defaultModel || '' }
    const portraits = () => roles.map(({id,name,avatar})=>({id,name,avatar}))
    if (view==='pet') return { ...base, messages:home.messages(owner,role), roles:portraits() }
    const { channels, channelBindings } = routes.get(owner)
    const shell = {
      ...base, devices:capabilities(profile), hive:hive.snapshot(owner,view),
      chatModels:[...profile.chatModels.keys()], localAI, tour,
      demoChatUrl:owner==='me' && !auth.requiresLogin ? demoChatUrl : undefined,
      channels, channelBindings:view ? channelBindings : undefined,
      requiresLogin:auth.requiresLogin, stageId:stage.id(owner),
    }
    const recent = work.list(owner, 80)
    if (view==='progress') return {
      ...shell, roles:portraits(), alerts:base.alerts.map(({id,role,from})=>({id,role,from})),
      jobs:recent.map(({id,role,title,device,kind,model,revision,status,updatedAt,readyAt,source,result,verdict})=>({
        id,role,title,device,kind,model,revision,status,updatedAt,readyAt,round:source.round,
        verdict:verdict && {status:verdict.status},
        preview:status==='done' && !source.round && kind==='model' ? receiptPreview(result) : undefined,
      })),
      knowledge:{search:knowledge.settings(owner).search},
      engines:localAI && engines ? {models:engines.list(owner).models.filter(m=>m.local).map(({name})=>({name,local:true}))} : undefined,
    }
    const jobs = recent.map(({ source, owner, ...j }) => ({
      ...j, group: source.group?.summaryId, references: source.references, round: source.round, topic: source.topic,
      textOnly:source.textOnly,
      canEvaluate:canEvaluate({...j,source}),
    }))
    return {
      ...shell, messages:home.messages(owner,role), roles, jobs, events:home.events(owner),
      links:links.list(owner), publicOrigin:config.publicOrigin,
      engines:engines?.list(owner),
      town:town.snapshot(owner,home.residents(owner)),
      forum:!view || view==='forum' ? forum.list(owner) : forum.briefs(owner),
      documents: library.list(owner),
      knowledge:knowledge.settings(owner),
      facts: role == null ? Object.fromEntries(roles.map(r => [r.id, memory.list(owner, r.id)]))
        : { [role]: memory.list(owner, role) },
    }
  }

  async function handle(owner, action, body, signal) {
    if (action==='presets') return home.addPresets(owner)
    if (action==='town') {
      const result = town.act(owner,home.residents(owner),body)
      home.changed(owner)
      return result
    }
    if (action==='sync') return hive.sync(owner, body)
    if (action==='forum') return knowledge.discuss(owner,body,signal)
    if (action==='search-auto') return knowledge.setAuto(owner,body.enabled)
    if (action==='link' || action==='external' || action==='engine') {
      const service = {link:links,external:hive.registry,engine:engines}[action]
      if (!service) throw new UserError('当前服务未启用引擎管理')
      const result = await service.change(owner,body)
      if (['unlink','revoke','disconnect'].includes(body.op)) hive.reconcile(owner)
      home.changed(owner)
      return result
    }
    if (action === 'gather') {
      const { gather } = await import('./gather.mjs')
      return gather(owner,body,home,work)
    }
    if (action === 'reminder-preview') return parseReminder(field(body.text, '提醒'), now) ?? {}
    if (action === 'revisions') return work.listRevisions(owner, field(body.id, '任务编号', 100))
    if (action === 'revision') return work.getRevision(owner, field(body.id, '任务编号', 100), body.revision)
    if (action === 'stage') return stage.publish(owner, body)
    if (action === 'roles') return home.moveIn(owner, body)
    if (action === 'document') return library.get(owner, body.id)
    if (action === 'find') return library.search(owner, field(body.query, '搜索', 256))
    if (action === 'save-document' || action === 'remove-document') {
      const result = action === 'save-document' ? library.put(owner, body) : { removed: library.remove(owner, body.id) }
      home.changed(owner)
      return result
    }
    if (action === 'change') {
      const job = work.get(owner, field(body.id, '编号', 100))
      if (job.revision !== body.revision) throw new UserError('委托已更新，请按最新要求操作', 409)
      const result = work.change(owner, job.id, body.op, body.patch)
      if (body.op==='evaluate') home.changed(owner)
      return result
    }
    const role = field(body.role, '角色', 64)
    home.role(owner, role)
    const source = { platform: body.source === 'pet' ? 'pet' : 'web' }
    switch (action) {
      case 'hive':
        return hive.change(owner,body,'user',role,source)
      case 'explore':
        return knowledge.explore(owner,body,signal)
      case 'edit-role':
        return home.edit(owner, role, body)
      case 'chat':
        return { reply: await chat(owner, body, source, undefined, signal) }
      case 'jobs':
        return work.submit(owner, role, body, source,
          body.requestId === undefined ? undefined : field(body.requestId, '请求编号', 100))
      case 'remember':
        return conversation.remember(owner, role, { key: body.key, value: body.value }, { channel: 'web' })
      case 'save-result': {
        const job = work.get(owner, field(body.id, '编号', 100))
        if (job.status !== 'done' || job.revision !== body.revision || job.role !== role)
          throw new UserError('任务版本已变化，请重新查看结果', 409)
        return conversation.remember(owner, role, { key: body.key, value: body.value },
          { channel: 'job', jobId: job.id, revision: job.revision, title: job.title })
      }
      case 'forget':
        return { removed: conversation.forget(owner, role, body.key) }
      case 'tea':
        return conversation.tea(owner, role)
      case 'album':
        return home.album(owner, body.participants, body.note)
      default:
        throw new UserError('未找到操作', 404)
    }
  }
  return {
    auth, state, handle, readStage:stage.read, avatar:home.avatar, defaultRole:home.defaultRole,
    pair:links.pair, mcp:hive.mcp,
    accept(binding,op,body) {
      links.seen(binding,body)
      return body.foreground ? turns.accept(binding,op,body) : work.accept(binding,op,body)
    },
    tag(owner, role, view) {
      if (role != null) home.role(owner, role)
      if (view==='pet') return '"pet-' + home.version(owner) + '-' + role + '"'
      const devices = links.list(owner)
      const online = devices.map(d=>Number(d.online)).join('')
      const seen = view==='hive' || view==='links'
        ? devices.map(d=>Math.floor(d.lastSeen/5000)).join('.') : ''
      const townVersion = view==='progress' ? '' : town.snapshot(owner,home.residents(owner)).version
      return '"' + [home.version(owner),queue.cursor(owner),role,view,online,seen,townVersion,
        knowledge.cursor(owner),hive.cursor(owner)].join('-') + '"'
    },
    onebot: im?.onebot, feishu: im?.feishu,
    start() {
      if (config.life !== false) stopLife = startLife({ owners: [...profiles.keys()], home, memory, now })
      work.start()
      hive.start()
      im?.start()
    },
    async stop() {
      turns.stop()
      hive.stop()
      work.stop()
      stopLife?.()
      await im?.stop()
      await Promise.allSettled(deliveries)
    },
  }
}
