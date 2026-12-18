// Rebuild from the store's causal order. Only edit-like operations advance the
// brief version. Progress and concurrent answers belong to the same version.
function reopen(task) {
  task.revision++
  task.status = 'open'
  task.progress = 0
  task.blocker = task.error = task.update = ''
}

function applyTask(group, tasks, event) {
  const { type, id, taskId, at, from, text, revision } = event
  if (type === 'task') {
    if (tasks.has(taskId)) return
    const { title, detail, assignee, dependsOn } = event
    const task = {
      id: taskId, title, detail, assignee, dependsOn, revision: 1, status: 'open', progress: 0,
      results: [], decision: '', blocker: '', error: '', update: '', updatedAt: at,
    }
    tasks.set(taskId, task)
    group.tasks.push(task)
    return
  }

  const task = tasks.get(taskId)
  // A delayed replica may contribute an older answer after a reassignment.
  // It stays in the record but cannot close the new assignment.
  if (type === 'deliver') task.results.push({ id, from, text, revision, at })
  if (revision !== task.revision) return
  task.updatedAt = at
  switch (type) {
    case 'claim':
      if (task.status === 'open') {
        task.status = 'running'
        task.assignee = event.assignee
      }
      break
    case 'progress':
      if (task.status !== 'running') break
      task.progress = event.progress
      if (event.detail) task.update = event.detail
      break
    case 'deliver':
      task.status = 'done'
      task.progress = 100
      task.error = task.blocker = ''
      break
    case 'fail':
    case 'block':
      if (task.status === 'done') break
      task.status = type === 'fail' ? 'failed' : 'waiting'
      if (type === 'fail') task.error = text
      else task.blocker = text
      break
    case 'edit':
    case 'assign':
    case 'supplement':
    case 'decide': {
      if (type === 'edit') {
        task.title = event.title
        task.detail = event.detail
      }
      if (type === 'assign' && task.assignee !== event.assignee) {
        task.assignee = event.assignee
        task.decision = ''
      }
      if (type === 'supplement') task.detail = [task.detail, text].filter(Boolean).join('\n')
      if (type === 'decide') task.decision = text
      // A dependency must already exist at creation, so one forward pass is
      // enough even when a final review depends on several changed branches.
      const affected = new Set([taskId])
      for (const t of group.tasks) {
        if (t === task || t.dependsOn.some(dep => affected.has(dep))) {
          affected.add(t.id)
          reopen(t)
          t.updatedAt = at
        }
      }
    }
  }
}

export function project(id, events) {
  const tasks = new Map()
  const group = { id, paused: false, tasks: [], messages: [], updatedAt: 0 }
  for (const e of events) {
    let to = e.to ?? 'all'
    group.updatedAt = Math.max(group.updatedAt, e.at)
    if (e.type === 'create') {
      const { title, members, workspace, mode, goal } = e
      Object.assign(group, { title, members, workspace, mode, goal })
      if (e.workflow) group.workflow = { ...e.workflow }
    } else if (e.type === 'join') group.members = [...new Set([...group.members, ...e.members])]
    else if (e.type === 'workspace') group.workspace = e.workspace
    else if (e.type === 'pause' || e.type === 'resume') {
      group.paused = e.type === 'pause'
      if (group.paused) for (const task of group.tasks) {
        if (task.status === 'running') {
          reopen(task)
          task.updatedAt = e.at
        }
      }
    } else if (e.type === 'message') {
      // Only an explicit user address issues a new wake. Old paused messages
      // have no wake, so replaying an existing log cannot restart a group.
      if (e.from === 'user' && e.wake?.includes(e.to)) group.paused = false
    } else if (e.type === 'evaluate') {
      group.workflow.verdict = { status:e.status, note:e.note, at:e.at }
    } else if (e.type === 'extend') {
      group.workflow.limit = e.limit
    } else {
      // Older decision events omitted the recipient. Resolve it before the
      // version changes, never against a later assignee.
      if (e.type === 'decide' && !e.to) {
        const task = tasks.get(e.taskId)
        to = task.revision === e.revision ? task.assignee : 'user'
      }
      applyTask(group, tasks, e)
      if (group.workflow) delete group.workflow.verdict
    }
    if (group.workflow) group.workflow.revision = e.id
    if (!e.text) continue
    const { type, from, text, at, replyTo = '', wake = [], budget = 0 } = e
    const privateMessage = !!e.private || type === 'block' || type === 'decide'
    const message = { id: e.id, type, from, to, text, at, replyTo, private: privateMessage, wake, budget }
    if (e.taskId) message.taskId = e.taskId
    if (e.revision) message.revision = e.revision
    group.messages.push(message)
  }
  if (group.workflow) {
    const lead = tasks.get(group.mode === 'review' ? 'draft' : 'summary')
    if (lead) group.workflow.lead = lead.assignee
    if (group.mode === 'review') {
      // The initial plan has one role per member. Extra tasks are not review roles.
      const roles = group.members.map((_, i) => i ? 'review-' + (i - 1) : 'draft')
      const assigned = roles.map(id => tasks.get(id)?.assignee).filter(Boolean)
      const occupied = new Set(assigned)
      const conflict = occupied.size !== assigned.length
      group.workflow.review = { roles, available: group.members.filter(id => !occupied.has(id)), conflict }
      if (conflict) delete group.workflow.verdict
    }
  }
  return group
}
