/**
 * #125 & #2461: Unified "等你拍板" decision tray above the composer — questions members asked
 * (`asked` tasks), pending permission requests, and friend join requests (`joins`, merged from the
 * former standalone JoinBar per #2458/#2460 subtraction spec) live together in one warm-amber tray.
 */
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ServiceError, type ChannelActions, type ChannelTask, type JoinRequest } from './channel-source.ts'
import type { T } from './task-board.ts'
import css from './ChannelsPage.module.css'

export const UNDO_SECONDS = 5
const FORBIDDEN = 403

/** Questions waiting on the lead/user in these rooms, oldest first so the longest wait is on top. */
export function openQuestions(tasks: readonly ChannelTask[], rooms: ReadonlySet<number>): ChannelTask[] {
  return tasks.filter(task => task.status === 'asked' && task.paused_at == null && rooms.has(task.room_id)).sort((a, b) => a.updated_at - b.updated_at)
}

type Phase = { kind: 'draft' } | { kind: 'pending'; text: string; left: number } | { kind: 'sent'; text: string } | { kind: 'unavailable' }
type Reply = { draft: string; phase: Phase; error?: string; task: ChannelTask }

function AskItem({ reply, t, onDraft, onSend, onUndo, isImeEnter }: {
  reply: Reply
  t: T
  onDraft: (text: string) => void
  onSend: () => void
  onUndo: () => void
  isImeEnter: (event: { nativeEvent: Event }) => boolean
}) {
  const { task, draft, phase, error } = reply
  let tail: ReactNode
  if (phase.kind === 'pending') {
    tail = <span className={css.askDone} role="status">{t('askReplied', { text: phase.text })}
      <button type="button" className={css.linkButton} onClick={onUndo}>{t('askUndo', { n: String(phase.left) })}</button>
    </span>
  } else if (phase.kind === 'sent') {
    tail = <span className={css.askDone} role="status">{t('askReplied', { text: phase.text })}</span>
  } else {
    tail = <form className={css.askForm} onSubmit={(event) => { event.preventDefault(); onSend() }}>
      <input
        className={css.askInput}
        value={draft}
        placeholder={t('askPlaceholder')}
        aria-label={t('askReplyTo', { id: String(task.id) })}
        onChange={(event) => { onDraft(event.target.value) }}
        onKeyDown={(event) => { if (event.key === 'Enter' && !event.shiftKey && !isImeEnter(event)) { event.preventDefault(); onSend() } }}
      />
      <button type="submit" className={css.askSend} title={t('askSend')} aria-label={t('askSend')} disabled={draft.trim() === ''}>
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 19V5m-6 6 6-6 6 6" /></svg>
      </button>
    </form>
  }
  return (
    <div className={css.askItem} data-task-id={task.id}>
      <span className={css.askKind}>{t('askKind')}</span>
      <div className={css.askText}>
        <span className={css.askQuestion}>{task.note?.trim() || t('askNoNote')}</span>
        <small className={css.askFrom}>{t('askFrom', { name: task.owner_name, id: String(task.id), title: task.title })}</small>
      </div>
      {tail}
      {phase.kind === 'unavailable' && <div className={css.askNotice} role="status">{t('askApiPending')}</div>}
      {error !== undefined && <div className="bh-feedback" data-tone="error" role="alert">{error}</div>}
    </div>
  )
}

function inFlight(reply: Reply): boolean {
  return reply.phase.kind === 'pending' || reply.error !== undefined
}

export function DecideTray({ questions, permissionCount, permissions, joins = [], decideJoin, t, onAnswer, isImeEnter }: {
  questions: readonly ChannelTask[]
  permissionCount: number
  permissions: ReactNode
  joins?: readonly JoinRequest[]
  decideJoin?: ChannelActions['decideJoin']
  t: T
  onAnswer?: (taskId: number, text: string) => Promise<void>
  isImeEnter: (event: { nativeEvent: Event }) => boolean
}) {
  const [open, setOpen] = useState(true)
  const [replies, setReplies] = useState<ReadonlyMap<number, Reply>>(new Map())
  const [busyJoins, setBusyJoins] = useState<ReadonlySet<string>>(new Set())
  const [joinErrors, setJoinErrors] = useState<Readonly<Record<string, string | undefined>>>({})
  const timers = useRef(new Map<number, ReturnType<typeof setInterval>>())
  const answerRef = useRef(onAnswer)
  answerRef.current = onAnswer
  useEffect(() => () => { for (const id of timers.current.values()) clearInterval(id) }, [])

  const asked = new Map(questions.map(task => [task.id, task]))
  const askedKey = questions.map(task => task.id).join(',')
  useEffect(() => {
    setReplies(prev => {
      const stale = [...prev.values()].filter(r => !asked.has(r.task.id) && !inFlight(r))
      if (stale.length === 0) return prev
      const next = new Map(prev)
      for (const r of stale) next.delete(r.task.id)
      return next
    })
  }, [askedKey])
  const patch = (taskId: number, change: (reply: Reply) => Reply | undefined): void => {
    setReplies(prev => {
      const known = prev.get(taskId)
      const task = asked.get(taskId) ?? known?.task
      if (task === undefined) return prev
      const next = new Map(prev)
      const changed = change(known ?? { draft: '', phase: { kind: 'draft' }, task })
      if (changed === undefined) next.delete(taskId)
      else next.set(taskId, changed)
      return next
    })
  }
  const stop = (taskId: number): void => {
    clearInterval(timers.current.get(taskId))
    timers.current.delete(taskId)
  }
  const deliver = (taskId: number, text: string): void => {
    stop(taskId)
    patch(taskId, r => ({ ...r, phase: { kind: 'sent', text } }))
    answerRef.current?.(taskId, text).catch((e: unknown) => {
      patch(taskId, r => ({ ...r, phase: { kind: 'draft' }, draft: text, error: e instanceof Error ? e.message : String(e) }))
    })
  }
  const send = (taskId: number): void => {
    const reply = replies.get(taskId)
    const text = (reply?.draft ?? '').trim()
    if (text === '' || reply?.phase.kind === 'pending') return
    if (onAnswer === undefined) { patch(taskId, r => ({ ...r, error: undefined, phase: { kind: 'unavailable' } })); return }
    patch(taskId, r => ({ ...r, draft: '', error: undefined, phase: { kind: 'pending', text, left: UNDO_SECONDS } }))
    let left = UNDO_SECONDS
    stop(taskId)
    timers.current.set(taskId, setInterval(() => {
      left -= 1
      if (left <= 0) deliver(taskId, text)
      else patch(taskId, r => ({ ...r, phase: { kind: 'pending', text, left } }))
    }, 1000))
  }
  const undo = (taskId: number): void => {
    stop(taskId)
    patch(taskId, r => r.phase.kind === 'pending' ? { ...r, draft: r.phase.text, phase: { kind: 'draft' } } : r)
  }
  const draftOf = (taskId: number, text: string): void => {
    patch(taskId, r => ({ ...r, draft: text, phase: r.phase.kind === 'unavailable' ? { kind: 'draft' } : r.phase }))
  }

  const handleJoin = (j: JoinRequest, approve: boolean): void => {
    if (decideJoin === undefined) return
    setBusyJoins(s => new Set([...s, j.id]))
    setJoinErrors(previous => ({ ...previous, [j.id]: undefined }))
    decideJoin(j.id, approve).catch((error: unknown) => {
      setBusyJoins(s => { const n = new Set(s); n.delete(j.id); return n })
      setJoinErrors(previous => ({ ...previous, [j.id]: error instanceof ServiceError && error.status === FORBIDDEN ? t('joinLocalOnly') : error instanceof Error ? error.message : String(error) }))
    })
  }

  const rows: Reply[] = questions.map(task => {
    const known = replies.get(task.id)
    return known === undefined ? { draft: '', phase: { kind: 'draft' }, task } : { ...known, task }
  })
  for (const reply of replies.values()) {
    if (!asked.has(reply.task.id) && inFlight(reply)) rows.push(reply)
  }
  const visibleJoins = decideJoin !== undefined ? joins : []
  const totalCount = rows.length + permissionCount + visibleJoins.length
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
          {rows.length > 0 && <div className={css.askList}>
            {rows.map(reply => <AskItem key={reply.task.id} reply={reply} t={t}
              onDraft={(text) => { draftOf(reply.task.id, text) }}
              onSend={() => { send(reply.task.id) }}
              onUndo={() => { undo(reply.task.id) }}
              isImeEnter={isImeEnter} />)}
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
