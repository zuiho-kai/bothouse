import { groupMembers } from './hive/companion.mjs'

const priority = { waiting:0, failed:1, pending:1, rejected:1, blocked:1, running:2, open:3, unassigned:4, paused:5, accepted:6 }
const labels = { waiting:'待决定', failed:'失败', running:'执行中', open:'待开始', unassigned:'待认领', paused:'已暂停',
  pending:'待验收', rejected:'已退回', blocked:'已达上限', accepted:'已通过' }
const limit = 6

function short(value, limit) {
  const line = value.replace(/\s+/gu,' ')
  return line.length <= limit ? line : line.slice(0,limit-1).replace(/[\uD800-\uDBFF]$/u,'') + '…'
}

// A workflow has one decision and one dispatch limit, shared by all its tasks.
export function workflowProgress({id,title,goal,tasks,paused,workflow,updatedAt}) {
  const {used,limit,blocked,verdict} = workflow
  let status = workflow.status ?? verdict?.status
  if (!status) {
    if (tasks.length && tasks.every(t=>t.status==='done')) status = 'pending'
    else if (blocked) status = 'blocked'
    else if (paused) status = 'paused'
    else status = ['waiting','failed','running'].find(s=>tasks.some(t=>t.status===s)) ?? 'open'
  }
  // A default group title is the first 48 characters of the private goal.
  if (title===goal?.slice(0,48).trim()) title = '目标验收 #' + id.slice(0,8)
  return { id,title,updatedAt,workflow:{status,used,limit,blocked} }
}

// Report assignments, never the execution attempts, private messages, error
// details or decisions that a full group view can contain.
export function hiveProgress(snapshot) {
  const tasks = []
  for (const group of snapshot.groups) {
    if (group.session || group.mirror) continue
    if (group.workflow) {
      const task = workflowProgress(group)
      tasks.push({group,task,status:task.workflow.status})
      continue
    }
    for (const task of group.tasks) {
      if (task.status==='done') continue
      let status = task.status
      if (status==='open' && group.paused) status = 'paused'
      else if (status==='open' && !task.assignee) status = 'unassigned'
      tasks.push({group,task,status})
    }
  }
  if (!tasks.length) return ''
  tasks.sort((a,b)=>priority[a.status]-priority[b.status] || b.task.updatedAt-a.task.updatedAt)
  const teams = new Map()
  const lines = ['蜂巢']
  for (const {group,task,status} of tasks.slice(0,limit)) {
    if (task.workflow) {
      const {used,limit} = task.workflow
      lines.push(labels[status]+' · 「'+short(task.title,18)+'」已派发 '+used+' / '+limit+' 次')
      const {usage} = group.workflow
      if (usage?.length) {
        const total = usage.reduce((sum,row)=>sum+row.input+row.output,0)
        lines.push('后台已报 '+usage.length+' 次 · '+total+' Token'+(used>usage.length?' · 另有 '+(used-usage.length)+' 次用量未知':''))
      }
      continue
    }
    const percent = status==='running' && task.progress ? ' '+task.progress+'%' : ''
    if (!teams.has(group)) teams.set(group,groupMembers(group,snapshot))
    const member = teams.get(group).get(task.assignee)
    let title = short(task.title,36)
    if (member && member.label!==member.name) {
      // The generated split title already ends in the unqualified member name.
      const suffix = ' · '+member.name
      const brief = task.title.endsWith(suffix) ? task.title.slice(0,-suffix.length) : task.title
      // Share the original 36+16 character budget. Truncated devices can
      // have identical prefixes, so keep the task number beside them.
      const label = member.label.length<=24 ? short(member.label,24)
        : short(member.name,8)+'（'+short(member.label.slice(member.name.length+1,-1),14)+'） #'+short(task.id,9)
      title = short(brief,Math.min(36,52-label.length))+' · '+label
    } else if (member && !title.endsWith(' · '+member.name)) title += ' · '+short(member.name,16)
    lines.push(labels[status]+percent+' · 「'+short(group.title,18)+'」'+title)
  }
  if (tasks.length>limit) {
    const rest = Map.groupBy(tasks.slice(limit),entry=>entry.status)
    const counts = [...rest].map(([status,items])=>labels[status]+' '+items.length)
    lines.push('还有 '+(tasks.length-limit)+' 项（'+counts.join('、')+'），可在蜂巢查看。')
  }
  return lines.join('\n')
}
