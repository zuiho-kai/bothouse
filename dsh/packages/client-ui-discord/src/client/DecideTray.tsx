/**
 * #125 & #2461: Unified "等你拍板" decision tray above the composer — questions members asked
 * (`asked` tasks), pending permission requests, and friend join requests (`joins`, merged from the
 * former standalone JoinBar per #2458/#2460 subtraction spec) live together in one warm-amber tray.
 */
import { useState, type ReactNode } from 'react'
import { ServiceError, type ChannelActions, type ChannelTask, type JoinRequest } from './channel-source.ts'
import type { T } from './task-board.ts'
import css from './ChannelsPage.module.css'

const FORBIDDEN = 403

/** Questions waiting on the lead/user in these rooms, oldest first so the longest wait is on top. */
export function openQuestions(tasks: readonly ChannelTask[], rooms: ReadonlySet<number>): ChannelTask[] {
  return tasks.filter(task => task.status === 'asked' && task.paused_at == null && rooms.has(task.room_id)).sort((a, b) => a.updated_at - b.updated_at)
}

function AskItem({ task, t }: { task: ChannelTask; t: T }) {
  return (
    <div className={css.askItem} data-task-id={task.id}>
      <span className={css.askKind}>{t('askKind')}</span>
      <div className={css.askText}>
        <span className={css.askQuestion}>{task.note?.trim() || t('askNoNote')}</span>
        <small className={css.askFrom}>{t('askFrom', { name: task.owner_name, id: String(task.id), title: task.title })}</small>
      </div>
    </div>
  )
}

export function DecideTray({ questions, permissionCount, permissions, joins = [], decideJoin, t }: {
  questions: readonly ChannelTask[]
  permissionCount: number
  permissions: ReactNode
  joins?: readonly JoinRequest[]
  decideJoin?: ChannelActions['decideJoin']
  t: T
}) {
  const [open, setOpen] = useState(true)
  const [busyJoins, setBusyJoins] = useState<ReadonlySet<string>>(new Set())
  const [joinErrors, setJoinErrors] = useState<Readonly<Record<string, string | undefined>>>({})
  const handleJoin = (j: JoinRequest, approve: boolean): void => {
    if (decideJoin === undefined) return
    setBusyJoins(s => new Set([...s, j.id]))
    setJoinErrors(previous => ({ ...previous, [j.id]: undefined }))
    decideJoin(j.id, approve).catch((error: unknown) => {
      setBusyJoins(s => { const n = new Set(s); n.delete(j.id); return n })
      setJoinErrors(previous => ({ ...previous, [j.id]: error instanceof ServiceError && error.status === FORBIDDEN ? t('joinLocalOnly') : error instanceof Error ? error.message : String(error) }))
    })
  }

  const visibleJoins = decideJoin !== undefined ? joins : []
  const totalCount = questions.length + permissionCount + visibleJoins.length
  if (totalCount === 0) return null
  const head = t('trayAsks', { count: String(totalCount) })
  return (
    <section className={css.decideTray} role="region" aria-label={t('decideTray')} data-open={open}>
      <button type="button" className={css.decideTrayHead} aria-expanded={open} onClick={() => { setOpen(!open) }}>
        <strong className={css.decideTrayPill}>{head}</strong>
        <span className={css.decideTrayToggle}>{t(open ? 'trayCollapse' : 'trayExpand')}</span>
      </button>
      <div className="bh-motion-collapse" data-state={open ? 'open' : 'closed'}>
        <div className="bh-motion-collapse-inner">
          {questions.length > 0 && <div className={css.askList}>
            {questions.map(task => <AskItem key={task.id} task={task} t={t} />)}
          </div>}
          {permissions}
          {visibleJoins.length > 0 && (
            <div className={css.trayJoins} role="region" aria-label={t('joinYes')}>
              {visibleJoins.map(j => (
                <div key={j.id} className={css.trayJoinRow}>
                  <span className={css.trayJoinText}>{t('joinAsk', { name: j.name })}</span>
                  <div className={css.trayJoinBtns}>
                    <button type="button" className={css.primaryButton} disabled={busyJoins.has(j.id)} aria-busy={busyJoins.has(j.id) || undefined} onClick={() => { handleJoin(j, true) }}>
                      {busyJoins.has(j.id) && <span className="bh-spinner" aria-hidden="true" />}
                      {t('joinYes')}
                    </button>
                    <button type="button" className={css.secondaryButton} disabled={busyJoins.has(j.id)} aria-busy={busyJoins.has(j.id) || undefined} onClick={() => { handleJoin(j, false) }}>
                      {busyJoins.has(j.id) && <span className="bh-spinner" aria-hidden="true" />}
                      {t('joinNo')}
                    </button>
                  </div>
                  {joinErrors[j.id] !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{joinErrors[j.id]}</div>}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </section>
  )
}
