import { excerpt } from './collaboration.mjs'
import { sameConversation, statusText } from './service.mjs'

// A receipt is a one-turn source. Neither the notice itself nor the
// generated explanation belongs in subsequent ordinary chat history.
export async function receiptContext(work, { owner, role, source, text, rewrite, previous, generate }) {
  if (text.startsWith('/') || /[“「"：:\n]/.test(text)) return
  const quote = /^(?:刚才的?)?(?:协作)?(?:终稿|汇总)(?:呢|是什么|出来了吗)[？?。]?$/u.test(text)
  const refers = text.match(/(?:刚才|上(?:一)?[个条份]|这[个条份])的?(?:协作)?(方案|结果|回执|汇总|终稿)/u)?.[1]
  if (!quote && !(refers && (rewrite || /解释|为什么/.test(text))) && !/^你们?为什么推荐这/u.test(text)) return

  const prior = previous()
  const final = quote || refers==='终稿' || refers==='汇总'
  const changed = { reply:'这项任务已改版，请先查看最新回执。' }
  let job = prior?.task && work.get(owner,prior.task.id)
  if (job && !sameConversation(job,role,source)) job = undefined
  if (job && job.revision !== prior.task.revision) return changed
  if (final && !job?.source.group && !job?.source.references) {
    const [match,other] = work.resultTargets(owner,role,source,{finalOnly:true})
    if (!match) return { reply:'这段对话里没有可引用的终稿。' }
    if (other) return { reply:'有多轮分工，请用 /结果 指定汇总编号。' }
    job = work.get(owner,match.id)
  }
  if (!job || job.kind !== 'model' || job.source.round) return
  // A group's progress notice may refer to an already finished first part.
  // A numbered /结果 answer, in contrast, identifies the requested part.
  if (job.source.group && (prior?.channel==='job' || final)) {
    const summary = work.summary(owner,job.source.group)
    if (summary.reply) return summary
    job = summary.job
  }
  if (job.status !== 'done') return { reply:statusText(job) }
  const ref = { id:job.id,revision:job.revision }
  if (quote || !generate) return { reply:work.receipt(job), task:ref }
  const reply = await generate([{ title:'任务回执（待核实）', revision:job.revision, text:excerpt(job.result,2400) }])
  if (work.get(owner,job.id).revision !== job.revision) return changed
  return { reply:reply + '\n\n[1] 第 ' + job.revision + ' 版任务回执，内容待核实。', task:ref, generated:true }
}
