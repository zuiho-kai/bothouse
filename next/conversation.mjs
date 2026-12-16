import { field, UserError } from './input.mjs'
import { pendingFacts } from './knowledge/memory.mjs'
import { drinkFor, drinkKey, editFromText } from './knowledge/preferences.mjs'
import { workCommand } from './work/commands.mjs'
import { citations, transforming } from './knowledge/lookup.mjs'

export function createConversation({ home, memory, work, lookup, generate, now = Date.now }) {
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
    const answer = (reply, context = false) => {
      const evidence = used.map(({ key, version }) => ({ key, version }))
      home.say(owner, role, 'assistant', reply, { channel, context, evidence, ref: 'reply:' + message })
      return reply
    }

    try {
      if (direct) return answer(await generate(model, { text, signal }))
      const task = workCommand(work, { owner, role, source, text }, now)
      if (task) return answer(task)

      const edits = editFromText(text, () => home.lastKeys(owner, role, { immediate: true }))
      if (edits.length) {
        used = edits.map(edit => remember(owner, role, edit, { channel, message }))
        return answer('记住了。' + used.map(f => f.key + '选' + f.value).join('，') + '。')
      }
      if (text.startsWith('/忘记 ')) return answer(forget(owner, role, text.slice(4)) ? '已经移除这条约定。' : '没找到这条约定。')
      if (text === '泡一杯' || text === '/泡茶') return answer(tea(owner, role).text)
      if (/^(?:昨天|昨晚)你们?(?:俩)?(?:后来)?(?:做了什么|干嘛了|在干嘛)[？?]?$/.test(text) || text === '/小屋') {
        const day = new Date(now())
        const before = day.setHours(0,0,0,0)
        day.setDate(day.getDate()-1)
        const since = day.setHours(text.startsWith('昨晚') ? 17 : 0)
        const events = home.eventsFor(owner, role, text === '/小屋' ? {} : { since, before })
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
        return answer(result + '\n\n' + label + '\n' + citations(items))
      }

      const explicit = text.startsWith('/查 ')
      const query = explicit ? text.slice(3).trim() : text
      const followUp = /^(?:(?:就)?(?:按|照)上次说的来|还记得上次的约定吗|上次的约定呢)[？?。！!]?$/.test(text)
      const drink = !rewrite && /喝什么|喝点什么|喝啥|喝哪种/.test(query)
      if (followUp) {
        used = memory.recall(owner, role, '', { keys: home.lastKeys(owner, role) })
      } else if (explicit) {
        used = memory.recall(owner, role, '', { keys: [query], limit: 1 })
      } else if (drink) {
        const key = /早上|早晨|明早/.test(query) ? '早上饮品' : /晚上|今晚/.test(query) ? '晚上饮品' : /下午/.test(query) ? '下午饮品' : drinkKey(now())
        const pref = drinkFor(memory, owner, role, key)
        used = pref ? [pref] : []
      } else if (!rewrite) {
        used = memory.recall(owner, role, query)
      }
      const factText = () => used.map(f => f.key + ' · ' + f.value).join('\n')
      if (explicit || drink || followUp) return answer(factText() || '我没有找到相关约定。你可以告诉我“/记住 主题=内容”。')
      if (!model) {
        if (used.length) return answer('我记得我们有这个约定。\n' + factText())
        if (/^(你好|嗨|晚上好|早上好|在吗)[呀啊嘛吗！!？?。]*$/u.test(text))
          return answer(actor.name + ' 在呢，刚才在' + actor.hobby + '。想一起看看相册，还是要我帮你记件事？')
        if (/相册|窗边|在做什么/.test(text)) return answer('我在' + actor.hobby + '。' + (['xia','yu'].includes(role) ? '我和' + (role === 'yu' ? '小夏' : '小雨') + '一起翻过第一本相册。' : ''))
        return answer('现在是本地体验模式。我可以记住约定、设提醒、盘点目录。输入 /帮助 查看用法，接入模型后就能自由聊天。')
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
