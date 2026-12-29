import { groupTokens, tokens } from './usage.mjs'

const receipt = task => task.results.findLast(r=>r.revision===task.revision && r.from===task.assignee)

export function workflowStatus(group) {
  const { workflow, tasks } = group
  if (workflow.review?.conflict) return '分工冲突'
  if (workflow.verdict) return workflow.verdict.status==='accepted' ? '已通过' : '已退回'
  if (tasks.length && tasks.every(t=>t.status==='done')) return '待验收'
  if (workflow.blocked) return '已达上限'
  if (group.paused) return '已暂停'
  if (tasks.some(t=>t.status==='waiting')) return '待决定'
  if (tasks.some(t=>t.status==='failed')) return '执行失败'
  return tasks.some(t=>t.status==='running') ? '执行中' : '待执行'
}

// Group names, briefs, results, paths and evaluation notes may contain private data.
// Carry only generated references and counters until the user adds a public summary.
function reference(id) {
  const match = id?.match(/^(?:receipt-)?([0-9a-f]{8})-[0-9a-f-]{27}$/i)
  return match ? ' #'+match[1] : ''
}

function handoff(group, includeNotes) {
  const { workflow, tasks } = group
  const notes = []
  // Indent user-supplied text as literal Markdown, even when it contains links.
  if (includeNotes) {
    for (const [label,text] of [['工作目标',group.goal],['验收标准',workflow.criteria],['验收说明',workflow.verdict?.note]])
      if (text) notes.push('## '+label,'',...text.split(/\r\n?|\n/).map(line=>'    '+line),'')
  }
  return [
    '# BotHouse · 阶段简报'+reference(group.id), '',
    '- 当前状态 · '+workflowStatus(group),
    '- 已派发 '+workflow.used+' 次，上限 '+workflow.limit+' 次',
    ...(workflow.usage?.length ? ['- '+groupTokens(workflow)+'（含历次重做，不含前台）'] : []),
    '- 当前版本已收回 '+tasks.filter(t=>t.status==='done').length+' / '+tasks.length+' 项',
    '', '## 验收依据', '',
    ...tasks.map((t,i)=>{
      const result = receipt(t)
      return '- 任务 '+(i+1)+' · v'+t.revision+' · '+(result ? '回执'+reference(result.id) : '尚无回执')
    }),
    '', ...notes, '## 交接说明', '', ...(includeNotes ? [] : ['- 目标与范围', '- 核对方法和结论']), '- 下一步', '',
  ].join('\n')
}

function download(text) {
  const link = document.createElement('a')
  link.download = 'bothouse-handoff.md'
  link.href = URL.createObjectURL(new Blob([text],{type:'text/markdown;charset=utf-8'}))
  link.click()
  setTimeout(()=>URL.revokeObjectURL(link.href),1000)
}

export function reviewPanel(group,{ el, button, member, extend, evaluate, openTask }) {
  const { workflow:w, tasks } = group
  const panel = el('div','g-detail g-workflow')
  const controls = el('div','g-buttons',
    el('strong','',workflowStatus(group)),
    el('span','g-usage','已派发 '+w.used+' / '+w.limit+' 次'))
  if (!group.mirror && w.limit<1000)
    controls.append(button('提高上限',extend,'g-quiet'))
  panel.append(controls)
  if (!group.mirror && w.used) {
    const cost = el('details','g-tokens',el('summary','',groupTokens(w)))
    cost.append(el('small','','仅统计本群历次后台派发，含重做。前台用量见原对话。实际扣费请核对服务商账单。'))
    for (const row of w.usage ?? []) {
      const version = row.revision ? 'v'+row.revision : '群消息'
      cost.append(el('div','',member(row.agent)+' · '+version,el('small','',tokens(row))))
    }
    panel.append(cost)
  }
  if (w.lead==='user') panel.append(el('small','','由你核对各份结果，未派发模型汇总。'))
  if (w.blocked) panel.append(el('div','g-alert',w.limit<1000 ?
    '已到执行上限，新的派工已停止。请核对回执，再决定是否提高上限。' :
    '已到本群的最高执行次数，不能继续派工。'))
  panel.append(el('div','g-receipt',
    el('h3','','工作目标'),el('p','',group.goal),
    el('h3','','验收标准'),el('p','',w.criteria)))
  const receipts = el('div','g-evidence',el('h3','','本轮证据'))
  if (!group.artifact) receipts.append(el('small','','本群仅收取成员回执，没有独立核验文件或测试结果。'))
  for (const task of tasks) {
    const result = receipt(task)
    const source = result ? '回执'+reference(result.id) : '尚无回执'
    const proof = el('div','g-proof',
      el('strong','',task.title),
      el('small','',[member(task.assignee), 'v'+task.revision, source].join(' · ')),
      el('p','g-policy',task.detail),
      el('p','',result?.text || task.error || task.blocker || ''))
    if (!group.mirror && w.verdict?.status==='rejected')
      proof.append(button('打开任务',()=>openTask(task),'g-quiet'))
    receipts.append(proof)
  }
  panel.append(receipts)
  if (w.review?.conflict) {
    panel.append(el('div','g-alert','初稿作者与各位复核者必须是不同成员。请打开重复分配的任务，转派后重新验收。'))
  } else if (w.verdict) {
    panel.append(el('div','g-receipt',el('h3','','验收说明'),el('p','',w.verdict.note)))
    if (w.verdict.status==='rejected' && !group.mirror)
      panel.append(el('small','','退回后不会自动重跑。要重新执行，请打开对应任务，补充或修改要求。'))
  } else if (!group.mirror && tasks.length && tasks.every(t=>t.status==='done')) {
    const note = el('textarea')
    note.rows = 3
    note.maxLength = 2000
    note.required = true
    note.placeholder = '记录核对结果，或说明退回原因。'
    const decide = status => {
      if (note.reportValidity()) evaluate(status,note.value.trim())
    }
    const actions = el('div','g-buttons',
      button('退回',()=>decide('rejected'),'g-quiet'),
      button('验收通过',()=>decide('accepted'),'g-primary'))
    panel.append(el('div','g-form',el('label','','验收说明',note),
      el('small','','请对照标准检查实际产物。点击退回只会记录原因。'),actions))
  } else if (!group.mirror) panel.append(el('small','','收齐每项任务当前版本的回执后，才能记录验收结论。'))

  const include = el('input')
  include.type = 'checkbox'
  const options = el('div','g-export',el('label','',include,'简报包含目标、标准和人工结论'))
  const preview = button('预览阶段简报',()=>{
    const draft = el('textarea')
    draft.rows = 10
    draft.value = handoff(group,include.checked)
    const editor = el('div','g-form',el('label','','简报内容',draft),
      el('small','','请补写交接说明并检查隐私。仅下载到本机，不会自动上传。'),
      el('div','g-buttons',button('下载简报',()=>download(draft.value),'g-quiet','download')))
    options.replaceWith(editor)
    draft.focus()
  },'g-quiet','download')
  options.append(el('small','','默认只带状态、次数和回执编号。勾选后请核对原文，删除私密内容。'),preview)
  panel.append(options)
  return panel
}
