import { groupMembers } from './hive/companion.mjs'

const priority = { waiting:0, failed:1, running:2, open:3, unassigned:4, paused:5 }
const labels = { waiting:'待决定', failed:'失败', running:'执行中', open:'待开始', unassigned:'待认领', paused:'已暂停' }
const limit = 6

function short(value, limit) {
  const line = value.replace(/\s+/gu,' ')
  return line.length <= limit ? line : line.slice(0,limit-1).replace(/[\uD800-\uDBFF]$/u,'') + '…'
}

// Report assignments, never the execution attempts, private messages, error
// details or decisions that a full group view can contain.
export function hiveProgress(snapshot) {
  const tasks = []
  for (const group of snapshot.groups) {
    if (group.session || group.mirror) continue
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
