import { mentionsKey, mentionsValue } from './memory.mjs'
import { citations, quoteConclusion } from './lookup.mjs'

export function localFact(fact) {
  return { source:'fact', fact:fact.key, version:fact.version, sent:false, reused:false }
}

// Keep retrieval, evidence validation and the decision to generate in one place.
export function createAnswer({lookups,forum,library,memory,version,generate}) {
  return async function answerLookup({owner,role,text,signal,priorTopic,model,engine,persona,rewrite,onUsage}) {
    const snapshot = version(owner)
    const search = await lookups.get(owner)(text,signal,priorTopic,role)
    if (!search) return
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
    else result = reuse ? priorTopic.result : await generate(model, { text, persona, sources: items, signal },onUsage)
    // A confirmation can supersede an in-flight answer without changing the source file.
    if (focus && sent && items[0].source !== 'forum' && version(owner) !== snapshot &&
        (await forum.evidence(owner, focus.query)).length)
      return {reply:'论坛刚确认了新的结论。我已丢弃旧回答，请重新查询。'}
    if (items.some(item=>item.source==='library' && !library.isCurrent(owner,item)))
      return {reply:'刚才查到的资料已更新或移除。我已丢弃旧回答，请重新查询。'}
    if (items.some(item=>item.source==='forum' && !forum.isCurrent(owner,item)))
      return {reply:'刚才引用的论坛结论已更新或过期。我已丢弃旧回答，请重新查询。'}
    const nextTopic = signature ? {...focus,signature,result} : focus
    const trace = {label,mode:!items.length?'miss':reuse?'reuse':sent?'model':'local',engine:sent && !reuse?engine:undefined,
      pieces:items.map((item,i)=>({...item,index:i,sent:!!(sent && !reuse),
        cited:!!(sent && result.includes('['+(i+1)+']'))}))}
    // A generic fact such as “集合地点” does not belong to every event.
    // Show only agreements about this topic, and only on the client.
    let used = []
    if (focus && !raw && !rewrite) {
      used = memory.recall(owner,role,focus.query)
        .filter(f=>mentionsKey(f.key,focus.topic) && mentionsKey(focus.query,f.key) &&
          (!items.length || !items.every(item=>mentionsValue(item.text,f.value))))
      trace.pieces.push(...used.map(localFact))
    }
    const extra = used.length ? '\n\n另有个人约定，请对照核实。\n' +
      used.map(f=>f.key + ' · ' + f.value + '（v' + f.version + '）').join('\n') : ''
    const references = items.length ? '\n\n' + label + '\n' + citations(items) : ''
    return {reply:result + extra + references, sources:items, trace, used, nextTopic}
  }
}
