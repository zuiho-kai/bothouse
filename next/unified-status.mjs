const priority = { waiting:0, failed:1, running:2, open:3, unassigned:4, paused:5 }
const labels = { waiting:'待决定', failed:'失败', running:'执行中', open:'待开始', unassigned:'待认领', paused:'已暂停' }
const limit = 6

function short(value, limit) {
  const line = value.replace(/\s+/gu,' ')
  return line.length <= limit ? line : line.slice(0,limit-1).replace(/[\uD800-\uDBFF]$/u,'') + '…'
}

// Report assignments, never the execution attempts, private messages, error
// details or decisions that a full group view can contain.
export function hiveProgress({groups,agents}) {
  const tasks = []
  for (const group of groups) {
    if (group.session || group.mirror) continue
    for (const task of group.tasks) {
      if (task.status==='done') continue
      let status = task.status
      if (status==='open' && group.paused) status = 'paused'
      else if (status==='open' && !task.assignee) status = 'unassigned'
      tasks.push({group:group.title,task,status})
    }
  }
  if (!tasks.length) return ''
  tasks.sort((a,b)=>priority[a.status]-priority[b.status] || b.task.updatedAt-a.task.updatedAt)
  const names = new Map(agents.map(a=>[a.id,a.name]))
  const lines = ['蜂巢']
  for (const {group,task,status} of tasks.slice(0,limit)) {
    const percent = status==='running' && task.progress ? ' '+task.progress+'%' : ''
    const name = names.get(task.assignee)
    const title = short(task.title,36)
    const member = name && !title.endsWith(' · '+name) ? ' · '+short(name,16) : ''
    lines.push(labels[status]+percent+' · 「'+short(group,18)+'」'+title+member)
  }
  if (tasks.length>limit) {
    const rest = Map.groupBy(tasks.slice(limit),entry=>entry.status)
    const counts = [...rest].map(([status,items])=>labels[status]+' '+items.length)
    lines.push('还有 '+(tasks.length-limit)+' 项（'+counts.join('、')+'），可在蜂巢查看。')
  }
  return lines.join('\n')
}
