import { UserError, field } from '../input.mjs'

// A member's place in the invitation is not a job description. Older explicit
// form submissions can still use their first selection as the default lead.
export function assignment(input, agents) {
  const { mode, members, workflow } = input
  if (new Set(members).size !== members.length) throw new UserError('请为每个成员安排一份职责，不要重复邀请。')
  if (workflow !== undefined && (!workflow || Array.isArray(workflow) || typeof workflow!=='object'))
    throw new UserError('请填写负责人、验收标准和次数上限。')
  const { lead = workflow ? undefined : members[0], duties } = workflow ?? input
  const manual = workflow && lead==='user' && (mode==='split' || mode==='proposals')
  if (!manual && !members.includes(lead)) throw new UserError('请选择本群成员作为负责人。')
  const spec = { lead }
  if ((mode==='split' && (duties!==undefined || workflow)) || (mode==='proposals' && duties!==undefined)) {
    if (!duties || Array.isArray(duties) || typeof duties !== 'object' ||
        Object.keys(duties).some(id=>!members.includes(id)) ||
        members.some(id=>id!==lead && !Object.hasOwn(duties,id)) || Object.keys(duties).length < 2)
      throw new UserError('分工至少需要两份具体职责。只有汇总者可不承担分项。')
    spec.duties = Object.fromEntries(Object.entries(duties).map(([id,text])=>[id,field(text,'分工',1000)]))
  }
  if (!workflow) return { ...input, ...spec }
  if (mode === 'chat' || members.some(id=>agents.get(id).kind!=='model'))
    throw new UserError('按目标验收只支持模型成员的分工、独立方案或审阅。')
  const contributors = spec.duties ? Object.keys(spec.duties).length : members.length
  const count = mode==='review' || manual ? members.length : contributors + 1
  const limit = executionLimit(workflow.limit,count)
  return { ...input, duties:undefined, ...spec, workflow:{ ...spec, criteria:field(workflow.criteria,'验收标准',2000), limit } }
}

function executionLimit(value,min) {
  if (!Number.isInteger(value) || value < min || value > 1000)
    throw new UserError('执行次数上限应在 ' + min + ' 到 1000 之间。')
  return value
}

export function assessment(group, input) {
  const current = group.workflow
  if (!current || input.revision !== current.revision)
    throw new UserError('方案或回执已经变化，请查看最新版本。',409)
  if (input.op === 'extend') return { limit:executionLimit(input.limit,current.limit+1) }
  if (current.verdict || !group.tasks.length || !group.tasks.every(t=>t.status==='done' &&
      t.results.some(r=>r.revision===t.revision && r.from===t.assignee)))
    throw new UserError('当前版本尚未收齐成员回执或已有验收结论。',409)
  if (!['accepted','rejected'].includes(input.status)) throw new UserError('请选择通过或退回。')
  return { status:input.status, note:field(input.note,'验收依据',2000) }
}
