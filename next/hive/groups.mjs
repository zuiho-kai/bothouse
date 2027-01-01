import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { project } from './reducer.mjs'
import { assessment } from './workflow.mjs'

const key = value => field(value, '编号', 256)
const content = text => field(text, '内容', 32000)
const optional = text => text == null || text === '' ? '' : content(text)
const conflict = () => { throw new UserError('任务状态已变化，请查看最新版本', 409) }
const forbidden = () => { throw new UserError('不能代替其他成员或群主处理这项操作', 403) }
const reviewConflict = () => { throw new UserError('初稿作者与各位复核者必须是不同成员，请重新分配。', 409) }

function members(ids) {
  if (!Array.isArray(ids)) throw new UserError('请选择群成员')
  const values = [...new Set(ids.map(key))]
  if (values.includes('all') || values.includes('user')) throw new UserError('请使用成员编号')
  return values
}

function member(group, id) {
  if (!group.members.includes(id)) throw new UserError('该成员不在本群中')
  return id
}

function visible(group, viewer) {
  if (viewer === 'user') return group
  if (group.mirror || !group.members.includes(viewer)) forbidden()
  const messages = group.messages.filter(m => !m.private || m.from === viewer || m.to === viewer)
  const tasks = group.tasks.map(task => {
    if (task.assignee === viewer) return task
    const { blocker, decision, ...shared } = task
    return shared
  })
  return { ...group, messages, tasks }
}

// Only a user starts a tree. Each agent can spend at most half the remaining
// allowance on a child. A reply to an ancestor is delivered but never wakes it.
function allowance(group, from, to, parent) {
  if (to === 'all' || to === 'user') return 0
  if (from === 'user') return 8
  if (group.paused || !parent?.wake.includes(from)) return 0
  const byId = new Map(group.messages.map(m => [m.id, m]))
  for (let m = parent; m; m = byId.get(m.replyTo)) {
    if (m.to === to) return 0
    if (m.from === 'user') break
  }
  let remaining = parent.budget
  for (const m of group.messages) {
    if (m.from === from && m.replyTo === parent.id) remaining -= m.budget
  }
  return Math.max(0, Math.floor(remaining / 2))
}

function message(group, data, from) {
  const replyTo = data.replyTo ? key(data.replyTo) : ''
  const parent = replyTo ? visible(group, from).messages.find(m => m.id === replyTo) : null
  if (replyTo && !parent) throw new UserError('找不到引用的消息', 404)
  const recipient = parent?.private && (parent.to === from ? parent.from : parent.to)
  const to = data.to || recipient || 'all'
  if (to !== 'all' && to !== 'user') member(group, to)
  if (recipient && to !== recipient) throw new UserError('单独传话只能在原会话里回复')
  if (data.private && to === 'all') throw new UserError('请指定单独传话的收件人')
  const budget = data.to ? allowance(group, from, to, parent) : 0
  const note = { text: content(data.text), to, private: !!(recipient || data.private), replyTo, budget, wake: budget ? [to] : [] }
  if (data.taskId) {
    if (!group.tasks.some(t => t.id === data.taskId)) throw new UserError('找不到这项任务', 404)
    note.taskId = data.taskId
  }
  return note
}

function taskChange(group, data, from, id) {
  const { op } = data
  const user = from === 'user'
  const taskId = key(data.taskId ?? id)
  const task = group.tasks.find(t => t.id === taskId)
  if (op === 'task') {
    if (!user) forbidden()
    if (task) conflict()
    const title = field(data.title, '任务名称')
    const assignee = data.assignee ? member(group, data.assignee) : ''
    const dependsOn = data.dependsOn ?? []
    if (!Array.isArray(dependsOn) || dependsOn.some(dep => !group.tasks.some(t => t.id === dep)))
      throw new UserError('请选择本群已有的前置任务')
    return { taskId, title, assignee, dependsOn, detail: optional(data.detail), text: '新任务 · ' + title }
  }
  if (!task) throw new UserError('找不到这项任务', 404)
  if (data.revision !== undefined && data.revision !== task.revision) conflict()
  const base = { taskId, revision: task.revision }
  if (op === 'claim') {
    if (group.paused || task.status !== 'open' ||
        task.dependsOn.some(dep => group.tasks.find(t => t.id === dep).status !== 'done')) conflict()
    const assignee = member(group, data.assignee || (user ? task.assignee : from))
    if (!user && from !== assignee) forbidden()
    if (task.assignee && task.assignee !== assignee) conflict()
    return { ...base, assignee, text: assignee + ' 认领了“' + task.title + '”' }
  }
  if (!user && from !== task.assignee) forbidden()
  if (op === 'assign') {
    if (!user && !['open', 'running'].includes(task.status)) forbidden()
    const assignee = member(group, data.assignee)
    return { ...base, assignee, text: '转派给 ' + assignee + ' · ' + task.title }
  }
  if (['edit', 'supplement', 'decide'].includes(op)) {
    if (!user) forbidden()
    if (op === 'decide') {
      if (task.status !== 'waiting') conflict()
      return { ...base, text: content(data.text), to: task.assignee }
    }
    if (op === 'edit') {
      const title = field(data.title ?? task.title, '任务名称')
      const detail = data.detail === undefined ? task.detail : optional(data.detail)
      return { ...base, title, detail, text: '更新要求 · ' + title }
    }
    return { ...base, text: content(data.text) }
  }
  if (group.paused || (task.status !== 'running' && !(op === 'deliver' && task.status === 'done'))) conflict()
  if (op === 'progress') {
    const { progress } = data
    if (!Number.isInteger(progress) || progress < 0 || progress > 100) throw new UserError('进度需为 0 至 100 的整数')
    const detail = optional(data.detail)
    return { ...base, progress, detail, text: task.title + ' · ' + progress + '% ' + detail }
  }
  if (['block', 'deliver', 'fail'].includes(op)) return { ...base, text: content(data.text), to: 'user' }
  throw new UserError('不支持此操作')
}

export function createGroups(streams, { now = Date.now } = {}) {
  function read(owner, id) {
    const events = streams.read(owner, 'group', id)
    if (!events.length) return null
    const group = project(id, events)
    if (streams.isMirror(owner, id)) group.mirror = true
    return group
  }
  function get(owner, id, viewer = 'user') {
    const group = read(owner, key(id))
    if (!group) throw new UserError('找不到这个群', 404)
    return visible(group, viewer)
  }
  function change(owner, data, from = 'user') {
    const type = field(data?.op, '操作', 32)
    const requestId = key(data.requestId ?? randomUUID())
    const id = key(data.id ?? (type === 'create' ? requestId : undefined))
    if (streams.isMirror(owner, id)) throw new UserError('同步镜像仅供回看，请在原节点操作。', 409)
    const events = streams.read(owner, 'group', id)
    const group = events.length ? project(id, events) : null
    if (from !== 'user' && !group?.members.includes(from)) forbidden()
    // A retry may arrive after the original command has changed the revision.
    const previous = events.find(e => e.id === requestId)
    if (previous) {
      if (previous.type !== type || previous.from !== from) throw new UserError('请求编号已经使用', 409)
      return visible(group, from)
    }
    const event = { id: requestId, type, from, at: now() }
    if (type === 'create') {
      if (group) throw new UserError('群编号已存在', 409)
      const { mode = 'chat' } = data
      if (!['chat', 'review', 'proposals', 'split'].includes(mode)) throw new UserError('请选择协作方式')
      const goal = optional(data.goal)
      const title = field(data.title || goal.slice(0, 48) || '新群聊', '群名', 200)
      Object.assign(event, { title, mode, goal, members: members(data.members ?? []), workspace: optional(data.workspace) })
      if (data.workflow) Object.assign(event,{workflow:data.workflow,private:true})
    } else {
      if (!group) throw new UserError('找不到这个群', 404)
      const review = group.workflow?.review
      if (type === 'evaluate' || type === 'extend') {
        if (from!=='user') forbidden()
        if (type === 'evaluate' && review?.conflict) reviewConflict()
        Object.assign(event, assessment(group,data), {private:true})
      } else if (type === 'message') Object.assign(event, message(group, data, from))
      else if (['join', 'workspace', 'pause', 'resume'].includes(type)) {
        if (from !== 'user') forbidden()
        if (type === 'join') event.members = members(data.members)
        if (type === 'workspace') {
          event.workspace = optional(data.workspace)
          if (group.tasks.length && event.workspace !== group.workspace)
            throw new UserError('群里已有任务，不能更改工作目录。请新建群并重新确认目录和写入授权。', 409)
        }
      } else {
        Object.assign(event, taskChange(group, data, from, requestId))
        if (event.assignee && review?.roles.includes(event.taskId) &&
            group.tasks.some(t => t.id !== event.taskId && review.roles.includes(t.id) && t.assignee === event.assignee))
          reviewConflict()
      }
    }
    streams.append(owner, 'group', id, event)
    return get(owner, id, from)
  }
  function list(owner, viewer = 'user') {
    return streams.list(owner, 'group').map(id => read(owner, id))
      .filter(group => group && (viewer === 'user' || (!group.mirror && group.members.includes(viewer))))
      .map(group => visible(group, viewer)).sort((a, b) => b.updatedAt - a.updatedAt)
  }
  return { list, get, change }
}
