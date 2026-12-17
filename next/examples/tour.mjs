// The launcher supplies a fresh in-memory house, with its own two CPU models.
// Only example inputs are seeded. All answers, receipts and harvests come from
// the same operations as an ordinary conversation.
export async function openTour(url) {
  const state = await (await fetch(url + '/api/state?view=desk')).json()
  if (!state.tour || !state.localAI || state.messages.length || state.forum.length)
    throw new Error('体验入口只适用于新开的本机示例空间。')
  const send = async (action, body) => {
    const res = await fetch(url + '/api/' + action, {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({ role:'claude', ...body }),
    })
    const result = await res.json()
    if (!res.ok) throw new Error(result.error)
    return result
  }
  const topic = '海风影展'
  await send('save-document', { name:'海风影展初稿.md', topic,
    text:'# 海风影展 · 最初通知\n集合地点是东门售票处。\n放映时间是周六 19:00。' })
  const { id } = await send('forum', { op:'post', title:'海风影展在哪里集合？', topic,
    text:'最初的邀请写着东门售票处。场馆调整了入口，志愿者需要一条统一的消息。',
    source:'示例 · 海风影展初稿.md' })
  await send('forum',{ op:'confirm', id, text:'海风影展的集合地点是东门售票处。', source:'示例 · 首版通知' })
  await send('forum',{ op:'counterexample', id, text:'东门临时维护。场馆今天的新通告写的是北门大厅。',
    source:'示例 · 场馆更正通知' })
  await send('forum',{ op:'correct', id, revision:1, text:'海风影展的集合地点是北门大厅。', source:'示例 · 场馆更正通知' })
  await send('chat',{role:'deepseek',text:'去钓鱼'})
  await send('chat',{role:'gpt',text:'去旅行'})
  // Two independent assignments. Keep each small model's brief short.
  const members = state.hive.agents.filter(m=>m.kind==='model').map(m=>m.id)
  const group = await send('hive',{op:'create', mode:'chat', members, title:'海风影展 · 核对入场通知',
    goal:'观众须知：本周六 19:00 放映。集合地点：北门大厅。'})
  for (const [i, title] of ['提取放映时间','提取集合地点'].entries()) {
    await send('hive',{op:'task', id:group.id, assignee:members[i],title,
      detail:i===0?'只写出放映时间，格式为星期和时分。':'只写出集合地点，不要解释。'})
  }
  await send('chat',{ text:'海风影展的集合地点是什么？请用一句话回答。' })
}
