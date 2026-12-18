import { excerpt } from './collaboration.mjs'
import { sameConversation, statusText } from './service.mjs'

// A receipt is a one-turn source. Neither the notice itself nor the
// generated explanation belongs in subsequent ordinary chat history.
export async function receiptContext(work, { owner, role, source, text, rewrite, previous, generate }) {
  if (text.startsWith('/') || /[“「"：:\n]/.test(text)) return
  const refers = /(?:刚才|上(?:一)?[个条份]|这[个条份])的?(?:协作)?(?:方案|结果|回执|汇总)/u.test(text)
  if (!(refers && (rewrite || /解释|为什么/.test(text))) && !/^你们?为什么推荐这/u.test(text)) return

  const prior = previous()
  const ref = prior?.task
  if (!ref) return
  const job = work.get(owner,ref.id)
  if (job.kind !== 'model' || job.source.round || !sameConversation(job,role,source)) return
  // A group's progress notice may refer to an already finished first part.
  // A numbered /结果 answer, in contrast, identifies the requested part.
  if (job.source.group && prior.channel==='job') return { reply:'这轮分工尚未汇总。输入 /进度 可查看各项状态。' }
  const changed = { reply:'这项任务已改版，请先查看最新回执。' }
  if (job.revision !== ref.revision) return changed
  if (job.status !== 'done') return { reply:statusText(job) }
  if (!generate) return { reply:work.receipt(job), task:ref }
  const reply = await generate([{ title:'任务回执（待核实）', revision:job.revision, text:excerpt(job.result,2400) }])
  if (work.get(owner,job.id).revision !== job.revision) return changed
  return { reply:reply + '\n\n[1] 第 ' + job.revision + ' 版任务回执，内容待核实。', task:ref, generated:true }
}
