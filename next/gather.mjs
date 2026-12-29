import { createHash } from 'node:crypto'
import { field, UserError } from './input.mjs'

// A shared question uses only the public-to-this-room text and each speaker's
// own description. No private transcript, facts or autonomous reply loop.
export function gather(owner, { requestId, text, speakers, previous }, home, work) {
  const round = field(requestId, '本次讨论编号', 64)
  const prompt = field(text, '话题', 1200)
  if (!Array.isArray(speakers) || speakers.length < 2 || speakers.length > 4)
    throw new UserError('请选择 2 到 4 位角色')
  const participants = speakers.map(s => field(s?.role, '角色', 64))
  if (new Set(participants).size !== participants.length) throw new UserError('请勿重复邀请同一位角色')
  const context = previous ? field(previous, '上一轮节选', 1200) : ''
  const source = { platform:'web', round, topic:context ? prompt : undefined }
  const input = context ? '上一轮讨论：\n' + context + '\n\n这一轮的问题：\n' + prompt : prompt
  const prompts = speakers.map((item,i) => {
    const actor = home.role(owner, participants[i])
    return {
      id: createHash('sha256').update(round+':'+i).digest('hex').slice(0,32),
      role: actor.id, model: field(item.model, '模型', 80),
      source, title: actor.name + ' · ' + prompt.split('\n')[0].slice(0,48), text: input,
      persona: '你在小屋里扮演' + actor.name + '。' + actor.description + ' 在客厅一起聊天。角色名与引擎无关。只说自己的看法，简短回答，不替其他人发言。',
    }
  })
  return work.submitPrompts(owner,prompts).map(j=>j.id)
}
