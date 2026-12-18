import { field, UserError } from './input.mjs'
import { compactFactHistory, pendingFacts, mentionsKey, mentionsValue } from './knowledge/memory.mjs'
import { drinkFor, drinkKey, drinkQuestion, editFromText } from './knowledge/preferences.mjs'
import { progressQuestion, workCommand } from './work/commands.mjs'
import { receiptContext } from './work/receipt-context.mjs'
import { hiveProgress } from './unified-status.mjs'
import { citations, meetingFollowUp, quoteConclusion, refersToReply, transforming } from './knowledge/lookup.mjs'

function localFact(fact) {
  return { source:'fact', fact:fact.key, version:fact.version, sent:false, reused:false }
}

export function createConversation({ home, memory, work, lookup, library, forum, town, hive, generate, now = Date.now }) {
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

  async function receive({ owner, role, text: raw, source, id, model, signal, direct, engine, devices }) {
    const trimmed = field(raw, '消息', source.platform === 'telegram' ? 4096 : 4000)
    const text = direct ? raw : trimmed
    const actor = home.role(owner, role)
    const channel = direct ? 'direct' : source.platform
    const message = home.say(owner, role, 'user', text, { ref: id, channel, context: false })
    if (!message) return ''
    const thread = JSON.stringify([owner, role])
    const priorTopic = direct || localTopics.has(thread) ? localTopics.get(thread) : home.lastFocus(owner,role,message)
    localTopics.set(thread, undefined)
    let used = [], trace, group, task, nextTopic
    const answer = (reply, { context = false, sources = [], engine } = {}) => {
      const evidence = used.map(({ key, version }) => ({ key, version }))
      sources.forEach(({ id, line, updatedAt, source }, index) => {
        if (source==='library') evidence.push({ docId:id, line, updatedAt, index })
      })
      if (trace || group || task || engine) evidence.push({trace,group,task,engine})
      if (nextTopic) {
        const {topic,query,acknowledged} = nextTopic
        evidence.push({focus:{topic,query,acknowledged}})
      }
      localTopics.set(thread, nextTopic)
      home.say(owner, role, 'assistant', reply, { channel, context, evidence, ref: 'reply:' + message })
      return reply
    }

    try {
      if (direct) return answer(await generate(model, { text, signal }), { engine })
      const rewrite = transforming.test(text)
      const question = progressQuestion(text)
      const assignments = question ? hiveProgress(hive.snapshot(owner,'hive')) : ''
      const stop = /^(?:先)?别继续了[。！!]?$/u.test(text)
      if (!rewrite && !text.startsWith('/')) {
        const query = stop ? '暂停' : question==='done' && !assignments ? '有结果了吗？' : text
        const routed = await hive.speak(owner,role,query,source)
        if (routed) {
          group = routed.groupId
          return answer(routed.reply)
        }
      }
      const response = workCommand(work, { owner, role, source, text, assignments, stop, engine, devices,
        previous:()=>home.messages(owner,role).filter(m=>m.id<message && m.from!=='notice').slice(-2),
        onTask:({id,revision})=>{ task={id,revision} },
        onUnassigned:()=>{ trace={mode:'unassigned', questionId:message, pieces:[]} },
      }, now)
      if (response) return answer(response)

      const persona = '你在小屋里扮演' + actor.name + '。' + actor.description + ' 角色名不代表底层模型。任务进度以执行回执为准，缺乏依据时请明确说明。'
      const receipt = await receiptContext(work, { owner, role, source, text, rewrite,
        previous:()=>home.messages(owner,role).findLast(m=>m.id<message),
        generate:model ? sources=>generate(model,{persona,text,sources,signal}) : undefined,
      })
      if (receipt) {
        task = receipt.task
        return answer(receipt.reply, {engine:receipt.generated ? engine : undefined})
      }
      const intent = editFromText(text, () => home.lastKeys(owner, role, { immediate: true, ref: id }), key=>memory.get(owner,role,key))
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
      if (!rewrite && !meetingFollowUp(text, priorTopic)) {
        const event = town.speak(owner, home.residents(owner),role,text,id)
        if (event) {
          trace = {mode:'town',pieces:[{source:'town',text:event}]}
          return answer(event)
        }
      }
      const activity = /^最近(?:我们|你们?)?(?:俩)?(?:一起)?(?:[做干]了什么|有(?:哪些|什么)共同记录)[？?]?$/.test(text) || text === '/小屋'
      if (activity || /^(?:昨天|昨晚)你们?(?:俩)?(?:后来)?(?:一起)?(?:[做干]了什么|干嘛了|在干嘛)[？?]?$/.test(text)) {
        const day = new Date(now())
        const before = day.setHours(0,0,0,0)
        day.setDate(day.getDate()-1)
        const since = day.setHours(text.startsWith('昨晚') ? 17 : 0)
        const range = activity ? {} : { since, before }
        const events = home.eventsFor(owner, role, range)
          .concat(town.eventsFor(owner,home.residents(owner),role,range)).sort((a,b)=>b.at-a.at).slice(0,3)
        return answer(events.map(e => new Date(e.at).toLocaleString('zh-CN') + '　' + e.text).join('\n') || '还没有我的活动记录。')
      }

      const followUp = /^(?:(?:就)?(?:按|照)上次说的来|还记得上次的约定吗|上次的约定呢)[？?。！!]?$/.test(text)
      const drink = drinkQuestion(text, now)
      const snapshot = home.version(owner)
      const search = !followUp && !drink && await lookup(owner, text, signal, priorTopic, role)
      if (search) {
        const { items, raw, label, focus } = search
        // Each current-state answer uses one fresh snapshot. Never replay a stale
        // snippet through conversation history or promote it to a lasting fact.
        // A short confirmed fact is already an answer. Rewording it can turn a
        // correction into a bare citation or an invented date. Keep generation
        // for requests that actually need writing, interpretation or formatting.
        const quote = !raw && !rewrite && quoteConclusion(text, items)
        const sent = items.length > 0 && !raw && !quote && !!model
        const signature = focus && sent && JSON.stringify([engine, persona, text, items])
        const reuse = signature && priorTopic?.signature===signature
        let result
        if (!items.length) result = search.expired ? '这条论坛结论已过期，请重新核实。'
          : label + '中没有匹配内容，我暂时无法核实。'
        else if (quote) result = items[0].text + ' [1]'
        else if (!sent) result = items.map((item, i) => '[' + (i+1) + '] ' + (item.text || item.title)).join('\n')
        else result = reuse ? priorTopic.result : await generate(model, { text, persona, sources: items, signal })
        // A confirmation can supersede an in-flight answer without changing the source file.
        if (focus && sent && items[0].source !== 'forum' && home.version(owner) !== snapshot &&
            (await forum.evidence(owner, focus.query)).length)
          return answer('论坛刚确认了新的结论。我已丢弃旧回答，请重新查询。')
        if (items.some(item=>item.source==='library' && !library.isCurrent(owner,item)))
          return answer('刚才查到的资料已更新或移除。我已丢弃旧回答，请重新查询。')
        if (items.some(item=>item.source==='forum' && !forum.isCurrent(owner,item)))
          return answer('刚才引用的论坛结论已更新或过期。我已丢弃旧回答，请重新查询。')
        nextTopic = signature ? {...focus,signature,result} : focus
        trace = {label,mode:!items.length?'miss':reuse?'reuse':sent?'model':'local',engine:sent && !reuse?engine:undefined,
          pieces:items.map((item,i)=>({...item,index:i,sent:!!(sent && !reuse),
            cited:!!(sent && result.includes('['+(i+1)+']'))}))}
        // A generic fact such as “集合地点” does not belong to every event.
        // Show only agreements about this topic, and only on the client.
        if (focus && !raw && !rewrite) {
          used = memory.recall(owner,role,focus.query)
            .filter(f=>mentionsKey(f.key,focus.topic) && mentionsKey(focus.query,f.key) &&
              (!items.length || !items.every(item=>mentionsValue(item.text,f.value))))
          trace.pieces.push(...used.map(localFact))
        }
        const extra = used.length ? '\n\n另有个人约定，请对照核实。\n' +
          used.map(f=>f.key + ' · ' + f.value + '（v' + f.version + '）').join('\n') : ''
        const references = items.length ? '\n\n' + label + '\n' + citations(items) : ''
        return answer(result + extra + references, { sources: items })
      }

      // One short acknowledgement may separate a question and its follow-up.
      // Carry only the lookup, never the answer, and keep earlier facts out
      // of the acknowledgement itself.
      const acknowledgement = priorTopic && /^(?:谢谢你?|多谢|好的?|收到|明白了|知道了|嗯嗯?)[啦了呀啊。!！]*$/.test(text)
      if (acknowledgement && !priorTopic.acknowledged)
        nextTopic = { topic: priorTopic.topic, query: priorTopic.query, acknowledged: true }
      const explicit = text.startsWith('/查 ')
      const query = explicit ? text.slice(3).trim() : text
      if (followUp) {
        used = memory.recall(owner, role, '', { keys: home.lastKeys(owner, role) })
      } else if (explicit) {
        const fact = memory.get(owner, role, query)
        used = fact ? [fact] : []
      } else if (drink) {
        const pref = drinkFor(memory, owner, role, drink)
        used = pref ? [pref] : []
      } else if (!rewrite && !acknowledgement) {
        // Older drink records used this broad alias. Only a complete preference
        // question above should match it, never a general request for advice.
        used = memory.recall(owner, role, query, { ignoreAlias: '喝什么' })
      }
      const factText = () => used.map(f => f.key + ' · ' + f.value).join('\n')
      if (used.length && (explicit || drink || followUp || !model))
        trace = {mode:'local',label:'个人约定',pieces:used.map(localFact)}
      if (explicit || drink || followUp) return answer(factText() || '我没有找到相关约定。你可以告诉我“/记住 主题=内容”。')
      if (!model) {
        if (used.length) return answer('我记得我们有这个约定。\n' + factText())
        if (/^(你好|嗨|晚上好|早上好|在吗)[呀啊嘛吗！!？?。]*$/u.test(text))
          return answer('你好，我是' + actor.name + '。本地工具可以查资料、设提醒和跟进任务。选好模型就能自由聊天。')
        trace = {mode:'no-model',questionId:message,pieces:[]}
        return answer('当前只使用本地工具。可以说“半小时后提醒我回电话”，或输入 /帮助 查看指令。自由聊天请先选择模型。')
      }

      // Only evidence still visible inside the bounded history counts as delivered.
      const previous = acknowledgement || rewrite && !refersToReply.test(text) ? [] : compactFactHistory(home.history(owner, role))
      const epoch = home.epoch(owner, role)
      const facts = pendingFacts(used,previous)
      const reply = await generate(model, { persona, text, history: previous, facts, signal })
      if (home.epoch(owner, role) !== epoch) {
        used = []
        return answer('刚才的约定已经变了，我已丢弃基于旧约定生成的回复。')
      }
      if (used.length) trace = {mode:'model',engine,pieces:used.map(f=>({
        source:'fact',fact:f.key,version:f.version,sent:facts.includes(f),reused:!facts.includes(f),
      }))}
      return answer(reply, { context: true, engine })
    } catch (error) {
      if (signal?.aborted) throw error
      return answer(error instanceof UserError ? error.message : '这次没有拿到回复。' + error.message)
    }
  }
  return { receive, remember, forget, tea }
}
