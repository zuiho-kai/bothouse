import { taskLabel } from './companion.mjs'
import { receiptText } from '../work/receipt.mjs'

const minute = 60_000

// Claims in the group log survive a restart. A progress update changes
// updatedAt, so it cannot serve as the beginning of an execution.
function pickup(group, task) {
  return group.messages.findLast(m=>m.type==='claim' && m.taskId===task.id && m.revision===task.revision)
}

export function handoff(group, planned, latest, team) {
  const first = planned.filter(t=>!t.dependsOn.length)
  if (!first.some(t=>t.id===latest.taskId) || !first.every(t=>t.status==='done')) return
  if (!first.some(t=>t.updatedAt - pickup(group,t).at >= minute)) return
  const next = planned.filter(t=>t.dependsOn.length)
  if (!next.every(t=>t.status==='open')) return
  const members = next.map(t=>team.get(t.assignee)?.label ?? t.assignee).join('、')
  const from = group.mode==='review' ? '初稿' : ' ' + first.length + ' 项分工'
  return '已收到' + from + '回复。下一步由 ' + members + ' ' +
    (group.mode==='review' ? '独立复核' : '汇总') + '。'
}

export function createMilestones({ now, target, report, members }) {
  const pending = new Map()

  function watch(owner,group,route) {
    const key = JSON.stringify([owner,group.id])
    const running = group.tasks.filter(t=>t.status==='running')
    if (!running.length || group.paused) return pending.delete(key)
    const due = Math.min(...running.map(t=>pickup(group,t).at)) + minute
    pending.set(key,{owner,group,route,due})
  }

  function check() {
    const at = now()
    for (const [key,entry] of pending) {
      if (entry.due>at) continue
      pending.delete(key)
      const {owner,group,route} = entry
      const team = members(owner,group)
      const tasks = new Map(group.tasks.map(t=>[t.id,t]))
      const batches = new Map()
      const start = group.messages.find(m=>m.type==='claim').at
      const window = time=>Math.floor((time-start)/minute)
      const earliest = window(entry.due-minute)
      // Keep the first claim as the durable reference even when a sibling
      // finishes before a restart. Never combine two private destinations.
      for (const m of group.messages) {
        if (m.type!=='claim' || window(m.at)<earliest) continue
        const via = target(owner,group,route,{task:m.taskId})
        const bucket = JSON.stringify([via.role,via.source,window(m.at)])
        if (!batches.has(bucket)) batches.set(bucket,{via,ref:m.id,lines:[],due:Infinity})
        const task = tasks.get(m.taskId)
        if (task.status!=='running' || task.revision!==m.revision || !team.has(task.assignee)) continue
        const batch = batches.get(bucket)
        batch.due = Math.min(batch.due,m.at+minute)
        const progress = task.progress ? ' · 上报进度 ' + task.progress + '%' : ''
        const update = task.update ? ' · ' + receiptText(task.update,160) : ''
        batch.lines.push(taskLabel(task) + ' · ' + team.get(task.assignee).label + progress + ' · 等待回复' + update)
      }
      let next = Infinity
      for (const {via,ref,lines,due} of batches.values()) {
        if (!lines.length) continue
        if (due>at) next = Math.min(next,due)
        else report(owner,group,via,'progress:'+ref,'有任务接单已满 1 分钟。\n' + receiptText(lines.join('\n'),3000))
      }
      if (next < Infinity) pending.set(key,{owner,group,route,due:next})
    }
  }

  return {watch,check}
}
