/**
 * #2404: a member's quota, moved from the old page's profile card (dsh/collab/page.html quotaSection,
 * #2279). It reads GET collab/api/members/:id/quota (the bridge's cached snapshot, no provider call)
 * once when shown. A CLI the bridge cannot read quota for, with nothing to show, takes no room.
 */
import { useEffect, useState } from 'react'
import type { ChannelActions, ChannelMember, QuotaWindow } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import shared from '../ChannelsPage.module.css'
import css from './panels.module.css'

/** CLIs the bridge reads quota for (Claude subscription / Codex 5-hour and weekly), as page.html QUOTA_CLIS. */
export const QUOTA_CLIS: ReadonlySet<string> = new Set(['claude', 'codex'])

const MINUTE = 60 // seconds
const HOUR = 3600 // seconds
const DAY = 86400 // seconds
export const LOW = 20 // percent left; page.html quotaSection's red bar
export const MID = 50 // percent left; page.html quotaSection's amber bar

/** page.html fmtLeft: minutes under an hour, hours (and minutes) under a day, else days (and hours). */
export function fmtLeft(sec: number, t: T): string {
  if (sec < HOUR) return t('quotaMinutes', { m: Math.max(1, Math.ceil(sec / MINUTE)) })
  if (sec < DAY) {
    const h = Math.floor(sec / HOUR)
    const m = Math.round((sec % HOUR) / MINUTE)
    return m ? t('quotaHoursMinutes', { h, m }) : t('quotaHours', { h })
  }
  const d = Math.floor(sec / DAY)
  const h = Math.round((sec % DAY) / HOUR)
  return h ? t('quotaDaysHours', { d, h }) : t('quotaDays', { d })
}

/** Percent left of one window, 0–100 (remaining_percent, else 100 − used_percent). */
export function quotaLeft(w: QuotaWindow): number {
  return Math.max(0, Math.min(100, Number(w.remaining_percent ?? 100 - (w.used_percent ?? 0))))
}

/** Whether the profile shows a quota part for this member at all: not people, not on a friend's page. */
export function showsQuota(member: ChannelMember, guest: boolean | undefined): boolean {
  return guest !== true && member.kind !== 'human'
}

/** The 额度 part: undefined = still reading, null / no windows = nothing yet. */
export function QuotaSection({ cli, quota, always = false, t }: {
  cli: string | undefined
  quota: { readonly windows?: readonly QuotaWindow[] } | null | undefined
  /** The quota dialog shows the part for any member (it was opened for it); the member dialog only for QUOTA_CLIS or windows. */
  always?: boolean
  t: T
}) {
  const windows = quota?.windows ?? []
  if (windows.length === 0 && !always && !QUOTA_CLIS.has(cli ?? '')) return null
  return (
    <section className={css.quota} aria-label={t('quotaTitle')}>
      <h4 className={css.quotaTitle}>{t('quotaTitle')}</h4>
      {quota === undefined ? <div className={css.quotaHint}>{t('quotaLoading')}</div>
        : windows.length === 0 ? <div className={css.quotaHint}>{t('quotaNone')}</div>
        : <div className={css.quotaGrid}>
            {windows.map((w, i) => {
              const left = quotaLeft(w)
              const name = w.name || w.label || t('quotaTitle')
              const reset = (w.reset_after_seconds ?? 0) > 0 ? t('quotaReset', { when: fmtLeft(w.reset_after_seconds as number, t) }) : ''
              return [
                <span key={`l${i}`} className={css.quotaLabel}>{name}</span>,
                <div key={`b${i}`} className={css.quotaBar} data-level={left < LOW ? 'low' : left < MID ? 'mid' : 'ok'} role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={left} aria-label={t('quotaMeter', { name })}>
                  <span style={{ width: `${left}%` }} />
                </div>,
                <span key={`n${i}`} className={css.quotaNote}>{t('quotaLeft', { left }) + reset}</span>,
              ]
            })}
          </div>}
    </section>
  )
}

/** Reads one member's quota and draws it; used in the member dialog and the quota dialog. */
export function MemberQuota({ member, memberQuota, always, t }: { member: ChannelMember; memberQuota: NonNullable<ChannelActions['memberQuota']>; always?: boolean; t: T }) {
  const [quota, setQuota] = useState<{ readonly windows?: readonly QuotaWindow[] } | null | undefined>(undefined)
  useEffect(() => {
    let live = true
    setQuota(undefined)
    memberQuota(member.id).then(q => { if (live) setQuota(q) }, () => { if (live) setQuota(null) })
    return () => { live = false }
  }, [member.id, memberQuota])
  return <QuotaSection cli={member.cli} quota={quota} always={always} t={t} />
}

/** The member list's 额度 button opens this: the member's name and quota. */
export function QuotaDialog({ member, memberQuota, onClose, t }: { member: ChannelMember; memberQuota: NonNullable<ChannelActions['memberQuota']>; onClose: () => void; t: T }) {
  useEffect(() => {
    const key = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('keydown', key) }
  }, [onClose])
  return (
    <div className={shared.dialogBackdrop} onClick={onClose}>
      <section className={shared.dialog} role="dialog" aria-modal="true" aria-label={t('quotaOf', { name: member.name })} onClick={e => { e.stopPropagation() }}>
        <h3>{t('quotaOf', { name: member.name })}</h3>
        <MemberQuota member={member} memberQuota={memberQuota} always t={t} />
        <div className={shared.dialogActions}><button type="button" className={shared.secondaryButton} onClick={onClose}>{t('close')}</button></div>
      </section>
    </div>
  )
}
