/**
 * Team mode B (#139) board model, free of React so it is testable without a DOM:
 * status labels, board grouping and order, task-card member rows, elapsed time.
 */
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { ChannelRoom, ChannelTask, TaskStatus } from './channel-source.ts'
import type { NS, zh } from './locales.ts'

export type T = TranslateNS<typeof NS>

/** Locale key of each status label (dsh/collab/tasks.mjs STATUS). */
export const STATUS_KEY = {
  assigned: 'taskAssigned', accepted: 'taskAccepted', asked: 'taskAsked', declined: 'taskDeclined',
  escalated: 'taskEscalated', returned: 'taskReturned', done: 'taskDone', rework: 'taskRework',
  cancelled: 'taskCancelled', superseded: 'taskSuperseded', failed: 'taskFailed',
} as const satisfies Record<TaskStatus, string>

/**
 * Board groups, top to bottom. The words are the bridge board's own (team_task_board.go teamTaskBoardNames).
 * - stuck: no progress for long, or the turn failed.
 * - decide: waits on the lead/user — a question (asked), a hand-back to accept (returned), a 退/升 stance.
 * - working: the owner's turn and live.
 * - parked: paused, waiting for a release or on hold (paused_at set).
 * - done: finished today; folded.
 */
export type BoardGroup = 'stuck' | 'decide' | 'working' | 'parked' | 'done'
export const BOARD_GROUPS: readonly { readonly id: BoardGroup; readonly label: keyof typeof zh }[] = [
  { id: 'stuck', label: 'taskGroupStuck' },
  { id: 'decide', label: 'taskGroupDecide' },
  { id: 'working', label: 'taskGroupWorking' },
  { id: 'parked', label: 'taskGroupParked' },
  { id: 'done', label: 'taskGroupDone' },
]
const DECIDE: readonly TaskStatus[] = ['asked', 'returned', 'declined', 'escalated']
export const isTerminalTask = (task: ChannelTask): boolean => ['done', 'cancelled', 'superseded'].includes(task.status)
export function boardGroupOf(task: ChannelTask): BoardGroup {
  if (task.status === 'failed') return 'stuck'
  if (DECIDE.includes(task.status)) return 'decide'
  if (isTerminalTask(task)) return 'done'
  return task.paused_at != null ? 'parked' : 'working'
}
/** Counted on the 任务 button: stuck, waiting on you, or in progress. */
export const isActiveTask = (task: ChannelTask): boolean => ['stuck', 'decide', 'working'].includes(boardGroupOf(task))

/** Live work on the owner's side, for Activity and the busy marks: open and not parked
 * (paused_at), the same rule the board uses to move a task out of 在做. */
const LIVE: readonly TaskStatus[] = ['assigned', 'accepted', 'asked', 'rework']
export const isLiveTask = (task: ChannelTask): boolean => task.paused_at == null && LIVE.includes(task.status)

/** Seconds a task has taken: until hand-back, until it closed, or until now. */
export function elapsed(task: ChannelTask, now: number): number {
  const end = task.returned_at ?? (isTerminalTask(task) ? task.updated_at : now)
  return Math.max(0, end - task.created_at)
}

/** Elapsed time as words (unit conversions only). */
export function formatDuration(seconds: number, t: T): string {
  const s = Math.round(seconds)
  if (s < 60) return t('durSeconds', { n: String(s) })
  if (s < 3600) return t('durMinutes', { n: String(Math.round(s / 60)) })
  return t('durHours', { h: String(Math.floor(s / 3600)), m: String(Math.round((s % 3600) / 60)) })
}

/** Task-card rows: the task's owner first, then each sub-task in dispatch order. */
export function cardMembers(taskId: number, tasks: readonly ChannelTask[]): ChannelTask[] {
  const task = tasks.find(x => x.id === taskId)
  if (task === undefined) return []
  return [task, ...tasks.filter(x => x.parent_task === task.id).sort((a, b) => a.id - b.id)]
}

/** What a row says under its title: why it is stuck or what it waits for, and the last reported step. */
export function taskDetail(task: ChannelTask): string {
  const progress = task.progress ?? ''
  // A running task's note is only how long ago it last moved; the row shows that beside the owner.
  const note = boardGroupOf(task) === 'working' ? '' : task.note ?? ''
  if (progress === '' || note.includes(progress)) return note
  return note === '' || progress.includes(note) ? progress : `${note} · ${progress}`
}

/**
 * The tasks of one room's board, newest first: a workspace shows its own, a chat channel its own and its
 * workspaces' (parked tasks stay on their original chat's board after the workspace is reused).
 */
export function boardTasks(tasks: readonly ChannelTask[], rooms: readonly ChannelRoom[], chatId: number | undefined, roomId?: number): ChannelTask[] {
  if (chatId === undefined) return []
  const workspace = rooms.find(r => r.id === roomId)?.kind === 'workspace'
  const shown = (task: ChannelTask): boolean => {
    if (workspace) return task.room_id === roomId
    const room = rooms.find(r => r.id === task.room_id)
    return task.room_id === chatId || (room?.kind === 'workspace' && (room.parent_id === chatId || task.paused_at != null))
  }
  return tasks.filter(shown).sort((a, b) => b.id - a.id)
}
