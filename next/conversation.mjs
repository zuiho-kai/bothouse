import { field, UserError } from './input.mjs'
import { briefReply } from './home.mjs'
import { createDelegation, delegationTools } from './delegation.mjs'
import { compactFactHistory, pendingFacts } from './knowledge/memory.mjs'
import { drinkFor, drinkKey, drinkQuestion, editFromText } from './knowledge/preferences.mjs'
import { progressQuestion, workCommand } from './work/commands.mjs'
import { receiptContext } from './work/receipt-context.mjs'
import { townMemory } from './town-memory.mjs'
import { hiveProgress } from './unified-status.mjs'
import { localFact } from './knowledge/answer.mjs'
import { meetingFollowUp, refersToReply, transforming } from './knowledge/lookup.mjs'

export function createConversation({ home, memory, work, answerLookup, town, hive, generate, now = Date.now }) {
  const localTopics = new Map()
  const delegation = createDelegation({work,hive,now})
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

  async function receive({ owner, role, text: raw, source, id, model, signal, direct, engine, devices, models, legacyIntake }) {
    const trimmed = field(raw, '消息', source.platform === 'telegram' ? 4096 : 4000)
    const text = direct ? raw : trimmed
    const actor = home.role(owner, role)
    const channel = direct ? 'direct' : source.platform
    const message = home.say(owner, role, 'user', text, { ref: id, channel, context: false })
    if (!message) return ''
    const thread = JSON.stringify([owner, role])
    const focus = direct ? undefined : localTopics.has(thread) ? localTopics.get(thread) : home.lastFocus(owner,role,message)
    const priorTown = focus?.kind === 'town' ? focus : undefined
    const priorTopic = priorTown ? undefined : focus
    localTopics.set(thread, undefined)
    let used = [], trace, group, task, nextTopic, usage
    const onUsage = report => { usage = report }
    const answer = (reply, { context = false, sources = [], engine } = {}) => {
      const evidence = used.map(({ key, version }) => ({ key, version }))
      sources.forEach(({ id, line, updatedAt, source }, index) => {
        if (source==='library') evidence.push({ docId:id, line, updatedAt, index })
      })
      if (trace || group || task || engine || usage) evidence.push({trace,group,task,engine:trace ? undefined : engine,usage})
      if (nextTopic) {
        const {signature,result,...focus} = nextTopic
        evidence.push({focus})
      }
      // Check the recent exchange once if a chat turn interrupted a lookup.
      if (priorTopic && !nextTopic) localTopics.delete(thread)
      else localTopics.set(thread, nextTopic)
      home.say(owner, role, 'assistant', reply, { channel, context, evidence, ref: 'reply:' + message })
      return source.chatId && usage && ['proposal','unassigned'].includes(trace?.mode)
        ? reply+'\n前台用量 · 输入 '+usage.input+' · 输出 '+usage.output+' Token' : reply
    }

    try {
      if (direct) return answer(await generate(model, { text, signal },onUsage), { engine })
      const turn = {owner,role,source,engine,models,text}
      function dispatch(result) {
        trace = result.trace
        group = result.group
        task = result.task
        return answer(result.reply)
      }
      const decision = delegation.decide(turn,text)
      if (decision) return dispatch(decision)
      const smart = !text.startsWith('/') && model?.supportsTools===true && ['chat','anthropic'].includes(model.type)
      const rewrite = transforming.test(text)
      const progress = ()=>hiveProgress(hive.snapshot(owner,'hive'))
      const question = progressQuestion(text)
      const assignments = question ? progress() : ''
      const stop = /^(?:先)?别继续了[。！!]?$/u.test(text)
      if (!smart && !rewrite && !text.startsWith('/')) {
        const query = stop ? '暂停' : question==='done' && !assignments ? '有结果了吗？' : text
        const routed = await hive.speak(owner,role,query,source)
        if (routed) {
          group = routed.groupId
          return answer(routed.reply)
        }
      }
      const response = workCommand(work, { owner, role, source, text, assignments, stop, engine, devices, legacyIntake:legacyIntake && !smart,
        propose:!text.startsWith('/') && (!legacyIntake || smart) ? request=>delegation.preview(turn,request) : undefined,
        previous:()=>home.messages(owner,role).filter(m=>m.id<message && m.from!=='notice').slice(-2),
        lastTask:()=>home.messages(owner,role).findLast(m=>m.id<message && m.from==='assistant' && m.channel===channel && m.task)?.task,
        onTask:({id,revision})=>{ task={id,revision} },
        onUnassigned:()=>{ trace={mode:'unassigned', questionId:message, pieces:[]} },
      }, now)
      if (response) return typeof response==='string' ? answer(response) : dispatch(response)

      const persona = '你在小屋里扮演' + actor.name + '。' + actor.description + ' 角色名不代表底层模型。任务进度以执行回执为准，缺乏依据时请明确说明。'
      const receipt = await receiptContext(work, { owner, role, source, text, rewrite,
        previous:()=>home.messages(owner,role).findLast(m=>m.id<message),
        generate:model ? sources=>generate(model,{persona,text,sources,signal},onUsage) : undefined,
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
        const event = townMemory({home,town,owner,role,text,id,now,previous:priorTown})
        if (event) {
          nextTopic = event.focus
          trace = {mode:'town',pieces:[{source:'town',text:event.reply}]}
          return answer(event.reply)
        }
      }

      const followUp = /^(?:(?:就)?(?:按|照)上次说的来|还记得上次的约定吗|上次的约定呢)[？?。！!]?$/.test(text)
      const drink = drinkQuestion(text, now)
      if (!followUp && !drink) {
        const match = await answerLookup({owner,role,text,signal,priorTopic,model,engine,persona,rewrite,onUsage})
        if (match) {
          trace = match.trace
          used = match.used ?? []
          nextTopic = match.nextTopic
          return answer(match.reply, {sources:match.sources})
        }
      }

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
      } else if (!rewrite) {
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
      const standalone = priorTopic && !used.length && briefReply(text) || rewrite && !refersToReply.test(text)
      const previous = standalone ? [] : compactFactHistory(home.history(owner, role))
      const epoch = home.epoch(owner, role)
      const facts = pendingFacts(used,previous)
      const offered = smart && new Map(models)
      const tools = smart ? delegationTools(engine,[...offered.keys()]) : undefined
      const reply = await generate(model, { persona, text, history: previous, facts, signal, ...(smart && {tools}) },onUsage)
      if (home.epoch(owner, role) !== epoch) {
        used = []
        return answer('刚才的约定已经变了，我已丢弃基于旧约定生成的回复。')
      }
      if (smart && typeof reply!=='string') {
        if (reply?.tool==='get_progress') return answer(workCommand(work,{
          owner,role,source,text:'/进度',assignments:progress(),
        },now))
        const unassigned = reason => {
          trace = {mode:'unassigned', questionId:message, pieces:[]}
          return answer('本轮未派工。'+reason+(source.chatId ? ' 可在客户端打开这条对话，使用原话重新安排。' : ''))
        }
        if (reply?.tool!=='propose_work') return unassigned('模型未提供可用的提议。')
        try {
          return dispatch(delegation.suggest({...turn,models:offered},reply.args))
        } catch (error) {
          if (!(error instanceof UserError)) throw error
          return unassigned(error.message)
        }
      }
      if (used.length) trace = {mode:'model',engine,pieces:used.map(f=>({
        source:'fact',fact:f.key,version:f.version,sent:facts.includes(f),reused:!facts.includes(f),
      }))}
      const textReply = answer(reply, { context:true, engine })
      return source.chatId && (smart || !legacyIntake) ? textReply+'\n\n对话回复 · 本轮未派工。' : textReply
    } catch (error) {
      if (signal?.aborted) throw error
      return answer(error instanceof UserError ? error.message : '这次没有拿到回复。' + error.message)
    }
  }
  return { receive, remember, forget, tea }
}
