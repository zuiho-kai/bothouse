/**
 * #2404: friends asking to join through an invite link (dsh/collab/page.html renderJoins, #2186 审稿 7).
 * 同意 / 不同意 POST collab/api/pair/joins/:id; the list itself follows state `joins` and `joins` events,
 * so an answered row leaves when the service says so. Only this machine's page may answer (403 elsewhere).
 */
import { useState } from 'react'
import { ServiceError, type ChannelActions, type JoinRequest } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import css from './panels.module.css'

const FORBIDDEN = 403 // HTTP status pairing.mjs answers a page not on this machine

export function JoinBar({ joins, decideJoin, t }: { joins: readonly JoinRequest[]; decideJoin: NonNullable<ChannelActions['decideJoin']>; t: T }) {
  const [busy, setBusy] = useState<ReadonlySet<string>>(new Set())
  if (joins.length === 0) return null
  const decide = (j: JoinRequest, approve: boolean) => {
    setBusy(s => new Set([...s, j.id]))
    decideJoin(j.id, approve).catch((error: unknown) => {
      setBusy(s => { const n = new Set(s); n.delete(j.id); return n })
      globalThis.alert(error instanceof ServiceError && error.status === FORBIDDEN ? t('joinLocalOnly') : error instanceof Error ? error.message : String(error))
    })
  }
  return (
    <div role="region" aria-label={t('joinYes')}>
      {joins.map(j => (
        <div key={j.id} className={css.joinAsk}>
          <span>{t('joinAsk', { name: j.name })}</span>
          <button type="button" data-primary="true" disabled={busy.has(j.id)} onClick={() => { decide(j, true) }}>{t('joinYes')}</button>
          <button type="button" disabled={busy.has(j.id)} onClick={() => { decide(j, false) }}>{t('joinNo')}</button>
        </div>
      ))}
    </div>
  )
}
