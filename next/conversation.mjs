import { field, UserError } from './input.mjs'
import { pendingFacts, mentionsKey, mentionsValue } from './knowledge/memory.mjs'
import { drinkFor, drinkKey, drinkQuestion, editFromText } from './knowledge/preferences.mjs'
import { workCommand } from './work/commands.mjs'
import { citations, transforming } from './knowledge/lookup.mjs'

export function createConversation({ home, memory, work, lookup, library, generate, now = Date.now }) {
  const localTopics = new Map()
  function remember(owner, role, input, source) {
    home.role(owner, role)
    const saved = memory.put(owner, role, {
      key: field(input.key, '主题', 64), value: field(input.value, '约定', 2000),
      terms: input.terms ?? [], source,
    })
    home.clearContext(owner, role)
    return saved
  }

  function forget(owner, role, key) {
    const removed = memory.forget(owner, role, field(key, '主题', 64))
    if (removed) home.clearContext(owner, role)
    return removed
  }

  function tea(owner, role, key = drinkKey(now())) {
    const actor = home.role(owner, role)
    const fact = drinkFor(memory, owner, role, key)
    const text = actor.name + ' 在窗边给你留了一杯' + (fact?.value || '温水') + '。'
    return home.record(owner, role, 'tea', text)
  }

  async function receive({ owner, role, text: raw, source, id, model, signal, direct }) {
    const trimmed = field(raw, '消息', source.platform === 'telegram' ? 4096 : 4000)
    const text = direct ? raw : trimmed
    const actor = home.role(owner, role)
    const channel = direct ? 'direct' : source.platform
    const message = home.say(owner, role, 'user', text, { ref: id, channel, context: false })
    if (!message) return ''
    const thread = JSON.stringify([owner, role])
    const priorTopic = localTopics.get(thread)
    localTopics.delete(thread)
    let used = []
    const answer = (reply, context = false, sources = []) => {
      const evidence = used.map(({ key, version }) => ({ key, version }))
      sources.forEach(({ id, line, updatedAt, source }, index) => {
        if (source==='library') evidence.push({ docId:id, line, updatedAt, index })
      })
      home.say(owner, role, 'assistant', reply, { channel, context, evidence, ref: 'reply:' + message })
      return reply
    }

    try {
      if (direct) return answer(await generate(model, { text, signal }))
      const task = workCommand(work, { owner, role, source, text }, now)
      if (task) return answer(task)

      const intent = editFromText(text, () => home.lastKeys(owner, role, { immediate: true }), key=>memory.get(owner,role,key))
      if (intent?.forget) return answer(forget(owner, role, intent.forget) ? '已经移除这条约定。' : '没找到这条约定。')
      if (intent?.edits) {
        used = intent.edits.map(edit => {
          const prior = edit.prior ?? memory.get(owner, role, edit.key)
          if (edit.existing && !prior) throw new UserError('没找到这条约定。')
          if (prior?.value === edit.value) return prior
          return remember(owner, role, { ...edit, terms: edit.terms ?? prior?.terms }, { channel, message })
        })
        return answer('记住了。' + used.map(f => f.key + (f.key.endsWith('饮品') ? '选' : '是') + f.value).join('，') + '。')
      }
      if (text === '泡一杯' || text === '/泡茶') return answer(tea(owner, role).text)
      const activity = /^最近(?:我们|你们?)?(?:一起)?(?:做了什么|有(?:哪些|什么)共同记录)[？?]?$/.test(text) || text === '/小屋'
      if (activity || /^(?:昨天|昨晚)你们?(?:俩)?(?:后来)?(?:做了什么|干嘛了|在干嘛)[？?]?$/.test(text)) {
        const day = new Date(now())
        const before = day.setHours(0,0,0,0)
        day.setDate(day.getDate()-1)
        const since = day.setHours(text.startsWith('昨晚') ? 17 : 0)
        const events = home.eventsFor(owner, role, activity ? {} : { since, before })
        return answer(events.map(e => new Date(e.at).toLocaleString('zh-CN') + '　' + e.text).join('\n') || '还没有我的活动记录。')
      }

      const persona = '你是' + actor.name + '。' + actor.description + ' 现实任务进度以执行回执为准，缺乏依据时请明确说明。'
      const rewrite = transforming.test(text)
      const search = !rewrite && lookup(owner, text, signal, priorTopic)
      if (search) {
        const { items, raw, label, focus } = await search
        if (focus) localTopics.set(thread, focus)
        if (!items.length) return answer(label + '中没有匹配内容，我暂时无法核实。')
        // Each current-state answer uses one fresh snapshot. Never replay a stale
        // snippet through conversation history or promote it to a lasting fact.
        const result = raw || !model ? items.map((item, i) => '[' + (i+1) + '] ' + (item.text || item.title)).join('\n')
          : await generate(model, { text, persona, sources: items, signal })
        if (items.some(item=>item.source==='library' && !library.isCurrent(owner,item)))
          return answer('刚才查到的资料已更新或移除。我已丢弃旧回答，请重新查询。')
        // A private agreement is a distinct source. Never re-inject an old value
        // into the source-only model call or quietly overwrite the agreement.
        const notes = focus && !raw ? memory.recall(owner,role,focus.query)
          .filter(f=>mentionsKey(focus.query,f.key) && !items.every(item=>mentionsValue(item.text,f.value))) : []
        const extra = notes.length ? '\n\n另有个人约定，请对照核实。\n' +
          notes.map(f=>f.key + ' · ' + f.value + '（v' + f.version + '）').join('\n') : ''
        return answer(result + extra + '\n\n' + label + '\n' + citations(items), false, items)
      }

      const explicit = text.startsWith('/查 ')
      const query = explicit ? text.slice(3).trim() : text
      const followUp = /^(?:(?:就)?(?:按|照)上次说的来|还记得上次的约定吗|上次的约定呢)[？?。！!]?$/.test(text)
      const drink = drinkQuestion(text, now)
      if (followUp) {
        used = memory.recall(owner, role, '', { keys: home.lastKeys(owner, role) })
      } else if (explicit) {
        const fact = memory.get(owner, role, query)
        used = fact ? [fact] : []
      } else if (drink) {
        const pref = drinkFor(memory, owner, role, drink)
        used = pref ? [pref] : []
      } else if (!rewrite) {
        // Older drink records used this broad alias. Only a complete preference
        // question above should match it, never a general request for advice.
        used = memory.recall(owner, role, query, { ignoreAlias: '喝什么' })
      }
      const factText = () => used.map(f => f.key + ' · ' + f.value).join('\n')
      if (explicit || drink || followUp) return answer(factText() || '我没有找到相关约定。你可以告诉我“/记住 主题=内容”。')
      if (!model) {
        if (used.length) return answer('我记得我们有这个约定。\n' + factText())
        if (/^(你好|嗨|晚上好|早上好|在吗)[呀啊嘛吗！!？?。]*$/u.test(text))
          return answer('你好，我是' + actor.name + '。本地工具可以查资料、设提醒和跟进任务。选好模型就能自由聊天。')
        return answer('当前只使用本地工具。可以说“半小时后提醒我回电话”，或输入 /帮助 查看指令。自由聊天请先选择模型。')
      }

      // Only evidence still visible inside the bounded history counts as delivered.
      const previous = home.history(owner, role)
      const epoch = home.epoch(owner, role)
      const reply = await generate(model, { persona, text, history: previous, facts: pendingFacts(used, previous), signal })
      if (home.epoch(owner, role) !== epoch) {
        used = []
        return answer('刚才的约定已经变了，我已丢弃基于旧约定生成的回复。')
      }
      return answer(reply, true)
    } catch (error) {
      if (signal?.aborted) throw error
      return answer(error instanceof UserError ? error.message : '这次没有拿到回复。' + error.message)
    }
  }
  return { receive, remember, forget, tea }
}
