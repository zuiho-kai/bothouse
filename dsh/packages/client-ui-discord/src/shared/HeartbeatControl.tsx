/**
 * A member's heartbeat (#2800): one row, the interval, or off. The member card, the add-member
 * dialog and the panel's role page (bridge/web ProjectDetail) use this one.
 */
import { useEffect, useState } from 'react'
import type { ChannelsKey } from '../client/locales.ts'
import css from './HeartbeatControl.module.css'

type Translate = (key: ChannelsKey, values?: Record<string, unknown>) => string

export interface Heartbeat {
  readonly enabled: boolean
  readonly interval_mins: number
  /** Why it does not run though it is on (or cannot be read). */
  readonly problem?: string
}

const CHOICES = [30, 60, 240]
const PROBLEMS: Record<string, ChannelsKey> = { starting: 'heartbeatStarting', member_paused: 'heartbeatPaused', channel_gone: 'heartbeatGone', unreachable: 'heartbeatUnreachable' }

function every(mins: number, t: Translate): string {
  if (mins === 0) return t('heartbeatOff')
  return mins % 60 === 0 ? t('heartbeatHours', { h: mins / 60 }) : t('heartbeatMinutes', { m: mins })
}

/** The row itself; mins 0 = off. */
export function HeartbeatRow({ id, label, mins, onChange, disabled, problem, pending, t }: {
  id: string
  label?: string
  mins: number
  onChange: (mins: number) => void
  disabled?: boolean
  problem?: string
  /** The problem clears by itself (not worded as an error). */
  pending?: boolean
  t: Translate
}) {
  const choices = [0, ...CHOICES]
  if (!choices.includes(mins)) choices.push(mins)
  return (
    <div>
      <div className={css.heartbeatRow}>
        <label htmlFor={id}>{label ?? t('heartbeatLabel')}</label>
        <select id={id} value={mins} disabled={disabled} onChange={(event) => { onChange(Number(event.target.value)) }}>
          {choices.sort((a, b) => a - b).map(m => <option key={m} value={m}>{every(m, t)}</option>)}
        </select>
      </div>
      {problem !== undefined && pending !== true ? <p className={css.heartbeatNote} data-problem="" role="alert">{problem}</p> : <p className={css.heartbeatNote}>{problem ?? t('heartbeatHint')}</p>}
    </div>
  )
}

/** The row of an existing member: reads its heartbeat and saves a pick at once. Nothing for a member that has none. */
export function HeartbeatControl({ id, load, save, t }: {
  id: string
  load: (id: string) => Promise<Heartbeat | null>
  save: (id: string, mins: number) => Promise<Heartbeat | null>
  t: Translate
}) {
  const [state, setState] = useState<Heartbeat | null>()
  const [picked, setPicked] = useState<number>()
  const [error, setError] = useState<string>()
  useEffect(() => {
    let live = true
    load(id).then((h) => { if (live) setState(h) }).catch(() => { if (live) setState({ enabled: false, interval_mins: 0, problem: 'unreachable' }) })
    return () => { live = false }
  }, [id, load])
  if (state == null) return null
  const pick = (mins: number): void => {
    setPicked(mins)
    setError(undefined)
    save(id, mins).then(setState).catch((reason: unknown) => {
      const message = reason instanceof Error ? reason.message : String(reason)
      setError(/no channel/.test(message) ? t('heartbeatNoChannel') : t('heartbeatFailed', { message }))
    }).finally(() => { setPicked(undefined) })
  }
  const mins = picked ?? (state.enabled ? state.interval_mins : 0)
  const key = PROBLEMS[state.problem ?? '']
  return (
    <HeartbeatRow
      id={`heartbeat-${id}`}
      mins={mins}
      onChange={pick}
      disabled={picked !== undefined || state.problem === 'unreachable'}
      problem={error ?? (key === undefined ? undefined : t(key))}
      pending={error === undefined && state.problem === 'starting'}
      t={t}
    />
  )
}
