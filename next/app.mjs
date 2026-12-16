import { createHome } from './home.mjs'
import { createMemory } from './knowledge/memory.mjs'
import { createLookup } from './knowledge/lookup.mjs'
import { createLibrary } from './knowledge/library.mjs'
import { createConversation } from './conversation.mjs'
import { createQueue } from './work/queue.mjs'
import { createWork, capabilities, report } from './work/service.mjs'
import { access } from './access.mjs'
import { field, UserError } from './input.mjs'
import { startLife } from './life.mjs'
import { createStage } from './stage.mjs'
import { deviceTurns } from './work/turns.mjs'
import { parseReminder } from './work/reminders.mjs'

// Composition root. Adapters get the one operation they need, never the database.
export async function compose(db, config = {}, { generate, execute, fetchImpl, now = Date.now, localAI = false } = {}) {
  const auth = access(config)
  const { profiles } = auth
  const home = createHome(db, now)
  const memory = createMemory(db, now)
  const library = createLibrary(db, now)
  const queue = createQueue(db, now)
  const stage = createStage(db, profiles.keys(), now, home.role)
  const lookups = new Map()
  for (const [owner, profile] of profiles) {
    home.init(owner)
    lookups.set(owner, createLookup(profile, async (base, query, signal) => {
      const { searchWeb } = await import('./adapters/search.mjs')
      return searchWeb(base, query, { fetchImpl, signal })
    }, { library, owner }))
  }
  let im, stopLife
  const deliveries = new Set()

  function deliver(job, text = report(job), kind = 'receipt') {
    // Replies already live in the room. Do not copy them into each private chat.
    if (job.source.round) return
    const first = home.say(job.owner, job.role, 'notice', text, {
      channel: 'job', ref: kind + ':' + job.id + ':' + job.revision,
    })
    if (first && job.source.chatId && im) {
      const delivery = im.send(job.source, text)
        .catch(() => home.say(job.owner, job.role, 'notice', '私聊投递未确认，结果已保存在小屋。', { channel: 'job' }))
        .finally(() => deliveries.delete(delivery))
      deliveries.add(delivery)
    }
  }

  const work = createWork({
    profiles, queue, deliver, now,
    run: execute ?? (async (...args) => (await import('./work/worker.mjs')).execute(...args)),
  })
  const turns = deviceTurns()
  const runModel = generate ?? (async (...args) => (await import('./adapters/models.mjs')).generate(...args))
  const conversation = createConversation({
    home, memory, work, now, library, lookup: (owner, text, signal, focus) => lookups.get(owner)(text, signal, focus),
    generate: (model, input) => model.type === 'device' ? turns.generate(model, input) : runModel(model, input),
  })
  function chat(owner, body, source, id, signal) {
    const profile = profiles.get(owner)
    const name = body.model ?? profile.defaultModel
    if (name && !profile.chatModels.has(name)) throw new UserError('模型不属于当前账号')
    if (body.direct && !name) throw new UserError('请先选择模型')
    return conversation.receive({ owner, role: body.role, text: body.text, source, id, signal, direct: body.direct, model: name ? profile.chatModels.get(name) : null })
  }

  if (config.im) {
    const { createIM } = await import('./adapters/im.mjs')
    im = createIM(config.im, {
      fetchImpl,
      receive: ({ owner, role, text, source, id }) => chat(owner, { role, text }, source, id),
    })
  }

  function state(owner, role, view) {
    const profile = profiles.get(owner)
    const roles = home.roles(owner, role != null)
    const chat = { owner, messages:home.messages(owner,role), alerts:home.alerts(owner), defaultModel:profile.defaultModel || '' }
    if (view==='pet') return { ...chat, roles:roles.map(({id,name,avatar})=>({id,name,avatar})) }
    const jobs = work.list(owner, 80).map(({ source, owner, ...j }) => ({
      ...j, group: source.group?.summaryId, references: source.references, round: source.round, topic: source.topic,
    }))
    return {
      ...chat, roles, jobs, events: home.events(owner), devices: capabilities(profile),
      chatModels: [...profile.chatModels.keys()], localAI,
      documents: library.list(owner),
      channels: Object.entries(config.im ?? {}).filter(([, im]) =>
        Object.values(im.bindings ?? {}).some(binding => binding.owner === owner)).map(([name]) => name),
      knowledge: { local: !!profile.knowledge?.directory, topics: profile.knowledge?.topics || [],
        search: profile.search?.baseUrl ? (profile.search.auto ? 'auto' : 'manual') : 'off' },
      facts: role == null ? Object.fromEntries(roles.map(r => [r.id, memory.list(owner, r.id)]))
        : { [role]: memory.list(owner, role) },
      requiresLogin: auth.requiresLogin, stageId: stage.id(owner),
    }
  }

  async function handle(owner, action, body, signal) {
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
      return work.change(owner, job.id, body.op, body.patch)
    }
    const role = field(body.role, '角色', 64)
    home.role(owner, role)
    const source = { platform: body.source === 'pet' ? 'pet' : 'web' }
    switch (action) {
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
        return home.album(owner, body.participants ?? ['xia','yu'], body.note)
      default:
        throw new UserError('未找到操作', 404)
    }
  }
  return {
    auth, state, handle, readStage: stage.read, avatar: home.avatar,
    accept: (binding, op, body) => body.foreground ? turns.accept(binding, op, body) : work.accept(binding, op, body),
    tag(owner, role, view) {
      if (role != null) home.role(owner, role)
      if (view==='pet') return '"pet-' + home.version(owner) + '-' + role + '"'
      return '"' + home.version(owner) + '-' + queue.cursor(owner) + '-' + (role ?? '') + '"'
    },
    onebot: event => im.onebot(event),
    start() {
      if (config.life !== false) stopLife = startLife({ owners: [...profiles.keys()], home, memory, now })
      work.start()
      im?.start()
    },
    async stop() {
      turns.stop()
      work.stop()
      stopLife?.()
      await im?.stop()
      await Promise.allSettled(deliveries)
    },
  }
}
