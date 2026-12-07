/**
 * #2461: Persistent bottom quota micro-bar — State A ONLY per user decision ("状态a就行"):
 * - Always expanded on a single 28px line (no collapse button / no micro-capsule mode).
 * - Strict "three exclusions": NO connection dot/label, NO working/idle/offline words, NO lead model suffix.
 * - Sorted ascending by tightest remaining quota percentage: <20% roles automatically surface left
 *   with warm-amber highlight and reset countdown; >5 roles group excess healthy roles into "+N 充足".
 * - Hovering (or focusing/clicking) a role pill opens the dual-window detail popover right above it.
 */
import { useEffect, useState } from 'react'
import type { ChannelActions, ChannelMember, ChannelSnapshot, QuotaWindow } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import { Avatar, memberLook } from '../Avatar.tsx'
import { LOW, MID, fmtLeft, quotaLeft } from './MemberQuota.tsx'
import css from './panels.module.css'

type Quota = { readonly windows?: readonly QuotaWindow[] } | null | undefined

const MAX_INLINE_ROLES = 5

/** The window with the least left: what runs out first. */
function tightest(q: Quota): QuotaWindow | undefined {
  const ws = q?.windows ?? []
  return ws.length === 0 ? undefined : ws.reduce((a, b) => (quotaLeft(b) < quotaLeft(a) ? b : a))
}

function level(left: number): 'low' | 'mid' | 'ok' {
  return left < LOW ? 'low' : left < MID ? 'mid' : 'ok'
}

function fmtShortReset(sec: number, t: T): string {
  if (sec < 3600) return t('quotaMinutesShort', { m: Math.max(1, Math.ceil(sec / 60)) })
  if (sec < 86400) return t('quotaHoursShort', { h: Math.max(1, Math.round(sec / 3600)) })
  return t('quotaDaysShort', { d: Math.max(1, Math.round(sec / 86400)) })
}

function modelName(m: ChannelMember | undefined): string | undefined {
  const raw = m?.model
  if (typeof raw === 'string') return raw
  if (raw != null && typeof raw === 'object') {
    const o = raw as { model?: unknown; name?: unknown }
    if (typeof o.model === 'string') return o.model
    if (typeof o.name === 'string') return o.name
  }
  return m?.cli
}

export function StatusBar({ state, members, memberQuota, onLowQuotaChange, t }: {
  state: ChannelSnapshot
  members: readonly ChannelMember[]
  memberQuota: ChannelActions['memberQuota']
  onLowQuotaChange?: (lowIds: ReadonlySet<string>) => void
  t: T
}) {
  const agents = members.filter(m => m.kind !== 'human')
  const ids = agents.map(m => m.id).join('\n')
  const busy = new Set(Object.values(state.thinking).flat())
  const busyKey = [...busy].sort().join('\n')
  const [quotas, setQuotas] = useState<Readonly<Record<string, Quota>>>({})
  const [activeId, setActiveId] = useState<string | undefined>(undefined)
  const [overflowOpen, setOverflowOpen] = useState(false)

  useEffect(() => {
    if (memberQuota === undefined || state.guest) return
    let live = true
    for (const id of ids.split('\n').filter(Boolean)) {
      memberQuota(id).then(
        q => { if (live) setQuotas(prev => ({ ...prev, [id]: q })) },
        () => { if (live) setQuotas(prev => ({ ...prev, [id]: null })) },
      )
    }
    return () => { live = false }
  }, [ids, busyKey, memberQuota, state.guest])

  useEffect(() => {
    if (onLowQuotaChange === undefined) return
    const low = new Set<string>()
    for (const m of agents) {
      const w = tightest(quotas[m.id])
      if (w !== undefined && quotaLeft(w) < LOW) low.add(m.id)
    }
    onLowQuotaChange(low)
  }, [quotas, ids, onLowQuotaChange])

  useEffect(() => {
    if (activeId === undefined && !overflowOpen) return
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setActiveId(undefined)
        setOverflowOpen(false)
      }
    }
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('keydown', key) }
  }, [activeId, overflowOpen])

  if (state.guest || agents.length === 0) return null

  const entries = agents.map(member => {
    const q = quotas[member.id]
    const w = tightest(q)
    const left = w === undefined ? undefined : quotaLeft(w)
    return { member, quota: q, tightest: w, left }
  }).sort((a, b) => {
    const la = a.left ?? 101
    const lb = b.left ?? 101
    return la - lb
  })

  const shouldGroup = entries.length > MAX_INLINE_ROLES
  const inlineEntries = shouldGroup ? entries.slice(0, 4) : entries
  const overflowEntries = shouldGroup ? entries.slice(4) : []
  const activeEntry = entries.find(e => e.member.id === activeId)

  return (
    <footer
      className={css.statusBar}
      aria-label={t('quotaTitle')}
      onMouseLeave={() => { setActiveId(undefined); setOverflowOpen(false) }}
    >
      <div className={css.qsLeft}>
        <span className={css.qsLabel}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="4" /><line x1="7" y1="12" x2="14" y2="12" /></svg>
          {t('quotaTitle')}
        </span>
        {inlineEntries.map(({ member: m, tightest: w, left }) => {
          const lv = left === undefined ? 'ok' : level(left)
          const resetShort = left !== undefined && left < LOW && (w?.reset_after_seconds ?? 0) > 0
            ? t('quotaResetShort', { when: fmtShortReset(w!.reset_after_seconds as number, t) })
            : ''
          return (
            <button
              key={m.id}
              type="button"
              className={`${css.qChip} ${lv === 'low' ? css.qChipLow : lv === 'mid' ? css.qChipMid : ''}`}
              data-level={lv}
              data-open={activeId === m.id || undefined}
              aria-label={t('quotaOf', { name: m.name })}
              onMouseEnter={() => { setOverflowOpen(false); setActiveId(m.id) }}
              onFocus={() => { setOverflowOpen(false); setActiveId(m.id) }}
              onClick={() => { setActiveId(activeId === m.id ? undefined : m.id) }}
            >
              <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small />
              <span className={css.qName}>{m.name}</span>
              {left !== undefined && (
                <span className={css.qBar} data-level={lv}>
                  <i style={{ width: `${left}%` }} />
                </span>
              )}
              <span className={css.qPct} data-level={lv}>
                {left !== undefined ? `${left}%` : t('quotaSufficient')}
              </span>
              {resetShort !== '' && <span className={css.qReset}>{resetShort}</span>}
            </button>
          )
        })}
        {overflowEntries.length > 0 && (
          <button
            type="button"
            className={css.qOverflowPill}
            onMouseEnter={() => { setActiveId(undefined); setOverflowOpen(true) }}
            onClick={() => { setOverflowOpen(!overflowOpen) }}
          >
            <span>{t('quotaMoreSufficient', { count: overflowEntries.length })}</span>
          </button>
        )}
      </div>

      <div className={css.qsRight}>
        <span className={css.qsHint}>{t('quotaHoverHint')}</span>
      </div>

      {activeEntry !== undefined && (
        <section
          className={css.quotaHoverPop}
          role="dialog"
          aria-label={t('quotaOf', { name: activeEntry.member.name })}
        >
          <div className={css.qPopHead}>
            <span className={css.qPopMember}>
              <Avatar
                id={activeEntry.member.id}
                name={activeEntry.member.name}
                avatar={activeEntry.member.avatar}
                avatarVersion={activeEntry.member.avatarVersion}
                {...memberLook(activeEntry.member)}
                small
              />
              <b>{activeEntry.member.name}</b>
            </span>
            {modelName(activeEntry.member) !== undefined && (
              <span className={css.qPopModel}>{modelName(activeEntry.member)}</span>
            )}
          </div>
          {(activeEntry.quota?.windows?.length ?? 0) === 0 ? (
            <div className={css.qPopEmpty}>{t('quotaNone')}</div>
          ) : (
            <div className={css.qPopWindows}>
              {activeEntry.quota!.windows!.map((w, idx) => {
                const left = quotaLeft(w)
                const lv = level(left)
                const reset = (w.reset_after_seconds ?? 0) > 0
                  ? t('quotaReset', { when: fmtLeft(w.reset_after_seconds as number, t) })
                  : ''
                return (
                  <div key={idx} className={css.qPopWinRow}>
                    <div className={css.qPopWinTop}>
                      <span className={css.qPopWinName}>{w.name || w.label || t('quotaTitle')}</span>
                      <b className={css.qPopWinPct} data-level={lv}>{t('quotaLeft', { left })}{reset}</b>
                    </div>
                    <div className={css.qPopTrack} data-level={lv}>
                      <span style={{ width: `${left}%` }} />
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </section>
      )}

      {overflowOpen && overflowEntries.length > 0 && (
        <section className={css.quotaHoverPop} role="dialog" aria-label={t('quotaTitle')}>
          <div className={css.qPopWindows}>
            {overflowEntries.map(({ member: m, left }) => (
              <div key={m.id} className={css.qPopWinTop}>
                <span className={css.qPopMember}>
                  <Avatar id={m.id} name={m.name} avatar={m.avatar} avatarVersion={m.avatarVersion} {...memberLook(m)} small />
                  <span>{m.name}</span>
                </span>
                <b className={css.qPopWinPct}>{left !== undefined ? `${left}%` : t('quotaSufficient')}</b>
              </div>
            ))}
          </div>
        </section>
      )}
    </footer>
  )
}
