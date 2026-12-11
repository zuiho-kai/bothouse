/**
 * The task board at the top of the right column (who, on what, how far, stuck or not) and the task card shown
 * for task records in the message stream. Data comes from the snapshot's `tasks` (the bridge's team board).
 */
import { useState } from 'react'
import type { ChannelMember, ChannelRoom, ChannelTask, TaskStatus } from './channel-source.ts'
import { BOARD_GROUPS, boardGroupOf, cardMembers, elapsed, formatDuration, STATUS_KEY, taskDetail, type T } from './task-board.ts'
import { Avatar, memberLook } from './Avatar.tsx'
import css from './ChannelsPage.module.css'

function Status({ status, t }: { status: TaskStatus; t: T }) {
  return <span className={css.taskStatus} data-status={status}>{t(STATUS_KEY[status])}</span>
}

/** One board row: the owner's face, the task, and how far it is. A click opens the whole text. */
function BoardRow({ task, owner, roomName, t, onOpenRoom }: {
  task: ChannelTask
  owner: ChannelMember | undefined
  /** The workspace the task runs in, when that is not the room being viewed. */
  roomName: string | undefined
  t: T
  onOpenRoom: (roomId: number) => void
}) {
  const [open, setOpen] = useState(false)
  const group = boardGroupOf(task)
  const name = owner?.name ?? task.owner_name
  const detail = taskDetail(task)
  return (
    <li className={css.boardRow} data-task-id={task.id} data-group={group}>
      <button type="button" className={css.boardRowMain} aria-expanded={open} onClick={() => { setOpen(!open) }}>
        <Avatar id={owner?.id ?? task.owner} name={name} avatar={owner?.avatar} avatarVersion={owner?.avatarVersion} {...memberLook(owner)} small />
        <span className={css.boardRowText}>
          <span className={css.boardRowTitle}>{task.title}</span>
          {detail !== '' && <span className={css.boardRowDetail}>{detail}</span>}
          <span className={css.boardRowMeta}>{[name, roomName, group === 'working' ? task.note : undefined].filter(Boolean).join(' · ')}</span>
        </span>
      </button>
      {open && (
        <div className={css.boardRowMore}>
          <span>#{task.id} · {t('taskElapsed', { d: formatDuration(elapsed(task, Date.now() / 1000), t) })}</span>
          {roomName !== undefined && <button type="button" className={css.linkButton} onClick={() => { onOpenRoom(task.room_id) }}>{t('taskOpenRoom', { room: roomName })}</button>}
        </div>
      )}
    </li>
  )
}

/** The board: tasks under what they need (stuck, waiting on you, in progress, parked), finished ones folded. */
export function TaskBoard({ tasks, rooms, members, roomId, t, onOpenRoom, onClose }: {
  /** The tasks of the room being viewed (task-board.ts boardTasks). */
  tasks: readonly ChannelTask[]
  rooms: readonly ChannelRoom[]
  members: readonly ChannelMember[]
  roomId: number | undefined
  t: T
  onOpenRoom: (roomId: number) => void
  onClose: () => void
}) {
  const [doneOpen, setDoneOpen] = useState(false)
  return (
    <section className={css.board} role="region" aria-label={t('taskBoard')}>
      <div className={css.boardHead}>
        <h2>{t('taskBoard')}</h2>
        <button type="button" className={css.sidePanelClose} aria-label={t('taskBoardClose')} title={t('taskBoardClose')} onClick={onClose}>×</button>
      </div>
      <div className={css.boardBody}>
        {tasks.length === 0 && <div className={css.boardEmpty}>{t('taskBoardEmpty')}</div>}
        {BOARD_GROUPS.map(({ id, label }) => {
          const rows = tasks.filter(task => boardGroupOf(task) === id)
          if (rows.length === 0) return null
          const folded = id === 'done' && !doneOpen
          const title = <>{t(label)}<span className={css.boardCount}>{rows.length}</span></>
          return (
            <section key={id} className={css.boardGroup} data-group={id}>
              {id === 'done'
                ? <button type="button" className={css.boardGroupTitle} aria-expanded={doneOpen} onClick={() => { setDoneOpen(!doneOpen) }}>{title}<span className={css.membersChevron} aria-hidden="true">{doneOpen ? '▾' : '▸'}</span></button>
                : <h3 className={css.boardGroupTitle}>{title}</h3>}
              {!folded && (
                <ul className={css.boardList}>
                  {rows.map(task => <BoardRow key={task.id} task={task} owner={members.find(m => m.id === task.owner)} roomName={task.room_id === roomId ? undefined : rooms.find(r => r.id === task.room_id)?.name} t={t} onOpenRoom={onOpenRoom} />)}
                </ul>
              )}
            </section>
          )
        })}
      </div>
    </section>
  )
}

/**
 * Card for a task record in the message stream: the task and one row per
 * member (owner of the task and of each sub-task) with status and elapsed time.
 * Renders nothing when the task is not on the loaded board.
 */
export function TaskCard({ taskId, tasks, t }: { taskId: number; tasks: readonly ChannelTask[]; t: T }) {
  const members = cardMembers(taskId, tasks)
  const task = members[0]
  if (task === undefined) return null
  const now = Date.now() / 1000
  return (
    <div className={css.taskCard} data-status={task.status}>
      <div className={css.taskLine}>
        <span className={css.cardTitle}>#{task.id} {task.title}</span>
        <Status status={task.status} t={t} />
      </div>
      <ul className={css.taskMembers}>
        {members.map(m => (
          <li key={m.id} className={css.taskMember}>
            <span className={css.taskMemberName}>{m.owner_name}</span>
            {m.id !== task.id && <span className={css.taskSub}>{m.title}</span>}
            {/* 体检 #8: the task's own status is on the title line; its row only repeats a sub-task's. */}
            {m.id !== task.id && <Status status={m.status} t={t} />}
            <span className={css.taskMeta}>{formatDuration(elapsed(m, now), t)}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}
