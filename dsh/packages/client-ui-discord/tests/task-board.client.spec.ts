import { describe, expect, it } from 'vitest'
import { boardGroupOf, boardTasks, cardMembers, elapsed, formatDuration, STATUS_KEY, taskDetail, type T } from '../src/client/task-board.ts'
import type { ChannelRoom, ChannelTask, TaskStatus } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

const t = ((key: keyof typeof zh, values?: Record<string, unknown>) => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))) as unknown as T

function task(id: number, status: TaskStatus, extra: Partial<ChannelTask> = {}): ChannelTask {
  return {
    id, room_id: 1, parent_task: null, title: 'task ' + id, owner: 'o' + id, owner_name: 'owner ' + id,
    created_by: 'ju', created_by_name: '橘', status, next_check_at: null, assign_msg_id: null, result_msg_id: null,
    note: null, created_at: 1000, updated_at: 1000, returned_at: null, ...extra,
  }
}

describe('task board', () => {
  it('freezes the elapsed time of a closed task', () => {
    expect(elapsed(task(1, 'cancelled', { updated_at: 1100 }), 9999)).toBe(100)
  })

  it('groups by what a task needs: stuck, waiting on you, in progress, parked, done', () => {
    const groups = (['failed', 'asked', 'returned', 'declined', 'escalated', 'assigned', 'accepted', 'rework', 'done', 'cancelled', 'superseded'] as const).map(status => boardGroupOf(task(1, status)))
    expect(groups).toEqual(['stuck', 'decide', 'decide', 'decide', 'decide', 'working', 'working', 'working', 'done', 'done', 'done'])
    expect(boardGroupOf(task(1, 'accepted', { paused_at: 5 }))).toBe('parked')
  })

  it('says how far a task is, and why it is stuck or waiting, without repeating itself', () => {
    expect(taskDetail(task(1, 'accepted', { progress: '改手机端', note: '3 分钟前' }))).toBe('改手机端')
    expect(taskDetail(task(1, 'failed', { progress: '改手机端', note: '2 小时无进展' }))).toBe('2 小时无进展 · 改手机端')
    expect(taskDetail(task(1, 'asked', { progress: '等你定：橙还是蓝', note: '橙还是蓝' }))).toBe('等你定：橙还是蓝')
    expect(taskDetail(task(1, 'accepted'))).toBe('')
  })

  it('labels every status', () => {
    for (const key of Object.values(STATUS_KEY)) expect(zh[key]).toBeTruthy()
  })

  it('lists the task owner then each sub-task in dispatch order on the card', () => {
    const tasks = [task(1, 'accepted'), task(4, 'returned', { parent_task: 1 }), task(3, 'assigned', { parent_task: 1 }), task(5, 'assigned', { parent_task: 2 })]
    expect(cardMembers(1, tasks).map(x => x.id)).toEqual([1, 3, 4])
    expect(cardMembers(9, tasks)).toEqual([])
  })

  it('times a task until hand-back, until it closed, or until now', () => {
    expect(elapsed(task(1, 'accepted'), 1090)).toBe(90)
    expect(elapsed(task(1, 'returned', { returned_at: 1600 }), 9999)).toBe(600)
    expect(elapsed(task(1, 'done', { updated_at: 1300 }), 9999)).toBe(300)
    expect(elapsed(task(1, 'assigned'), 500)).toBe(0)
    expect(formatDuration(42, t)).toBe('42 秒')
    expect(formatDuration(600, t)).toBe('10 分钟')
    expect(formatDuration(3600 + 1800, t)).toBe('1 小时 30 分')
  })

  it('a chat channel lists itself and its workspaces, a workspace only itself', () => {
    const rooms: ChannelRoom[] = [
      { id: 1, name: '聊天', kind: 'chat', parent_id: null },
      { id: 1000001, name: '工作区1', kind: 'workspace', parent_id: 1 },
      { id: 1000002, name: '工作区2', kind: 'workspace', parent_id: 9 },
      { id: 9, name: '别的频道', kind: 'chat', parent_id: null },
    ]
    const tasks = [task(1, 'assigned'), task(2, 'accepted', { room_id: 1000001 }), task(3, 'assigned', { room_id: 9 }),
      task(4, 'cancelled', { room_id: 1000002, paused_at: 1050 }), task(5, 'accepted', { room_id: 1000002 })]
    const ids = (chat: number | undefined, room?: number) => boardTasks(tasks, rooms, chat, room).map(x => x.id)
    // A parked task stays on its original chat's board after its workspace is reused.
    expect(ids(1, 1)).toEqual([4, 2, 1])
    expect(ids(1, 1000001)).toEqual([2])
    expect(ids(undefined)).toEqual([])
  })
})
