import { useEffect, useState, type ReactNode } from 'react'
import { LOW, MID, fmtLeft, quotaLeft, measuredWindows, balanceText, type Quota, type QuotaWindow, type QuotaTranslate } from './quota.ts'
import css from './QuotaBar.module.css'

export interface QuotaEntry {
  id: string
  name: string
  model?: string
  avatar: ReactNode
  quota?: Quota | null
  tightest?: QuotaWindow
  left?: number
  /** The member's CLI is not logged in, so no quota can show until sign-in completes. */
  needsLogin?: boolean
  /** True when usage reached or exceeded the 80% warning threshold. */
  quotaWarning?: boolean
  warningBadgeText?: string
  warningDetailText?: string
  /** CLI login command shown with a one-click copy action when login expired. */
  loginCommand?: string
  copyLoginLabel?: string
  copiedLoginLabel?: string
}

// 来源：沿用两端底部栏最多展示五位成员，超过时保留四位并展开其余成员。
const MAX_INLINE_ROLES = 5
function level(left: number): 'low' | 'mid' | 'ok' {
  return left <= LOW ? 'low' : left < MID ? 'mid' : 'ok'
}
function fmtShortReset(sec: number, t: QuotaTranslate): string {
  if (sec < 3600) return t('quotaMinutesShort', { m: Math.max(1, Math.ceil(sec / 60)) })
  if (sec < 86400) return t('quotaHoursShort', { h: Math.max(1, Math.round(sec / 3600)) })
  return t('quotaDaysShort', { d: Math.max(1, Math.round(sec / 86400)) })
}

export function QuotaBar({ entries, t, testId }: { entries: readonly QuotaEntry[]; t: QuotaTranslate; testId?: string }) {
  const [hoverId, setHoverId] = useState<string | undefined>()
  const [pinnedId, setPinnedId] = useState<string | undefined>()
  const [overflowOpen, setOverflowOpen] = useState(false)
  const [copiedId, setCopiedId] = useState<string | undefined>()
  const activeId = pinnedId ?? hoverId
  useEffect(() => {
    if (!copiedId) return
    const timer = window.setTimeout(() => setCopiedId(undefined), 2000)
    return () => { window.clearTimeout(timer) }
  }, [copiedId])
  useEffect(() => {
    if (activeId === undefined && !overflowOpen) return
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setHoverId(undefined)
        setPinnedId(undefined)
        setOverflowOpen(false)
      }
    }
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('keydown', key) }
  }, [activeId, overflowOpen])

  const copyCommand = async (entryId: string, cmd: string) => {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(cmd)
      } else {
        const ta = document.createElement('textarea')
        ta.value = cmd
        ta.style.position = 'fixed'
        ta.style.opacity = '0'
        document.body.appendChild(ta)
        ta.select()
        document.execCommand('copy')
        ta.remove()
      }
      setCopiedId(entryId)
    } catch {
      setCopiedId(entryId)
    }
  }

  if (entries.length === 0) return null

  const sorted = [...entries].sort((a, b) => (a.left ?? 101) - (b.left ?? 101))
  const shouldGroup = sorted.length > MAX_INLINE_ROLES
  const inlineEntries = shouldGroup ? sorted.slice(0, 4) : sorted
  const overflowEntries = shouldGroup ? sorted.slice(4) : []
  const activeEntry = entries.find(e => e.id === activeId)

  return (
    <footer
      className={css.statusBar}
      data-testid={testId}
      aria-label={t('quotaTitle')}
      onMouseLeave={() => { setHoverId(undefined); setOverflowOpen(false) }}
    >
      <div className={css.qsLeft}>
        <span className={css.qsLabel}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="4" /><line x1="7" y1="12" x2="14" y2="12" /></svg>
          {t('quotaTitle')}
        </span>
        {inlineEntries.map(({ tightest: w, left, ...m }) => {
          const lv = left === undefined ? 'unknown' : level(left)
          const warn80 = Boolean(m.quotaWarning || (left !== undefined && left <= LOW))
          const resetShort = left !== undefined && (w?.reset_after_seconds ?? 0) > 0
            ? t('quotaResetShort', { when: fmtShortReset(w!.reset_after_seconds as number, t) })
            : ''
          return (
            <button
              key={m.id}
              data-testid={testId ? 'desktop-quota-chip-' + m.id : undefined}
              type="button"
              className={`${css.qChip} ${lv === 'low' || warn80 ? css.qChipLow : lv === 'mid' ? css.qChipMid : ''} ${m.needsLogin ? css.qChipLogin : ''}`}
              data-level={warn80 && lv === 'unknown' ? 'low' : lv}
              data-quota-warning={warn80 || undefined}
              data-needs-login={m.needsLogin || undefined}
              data-open={activeId === m.id || undefined}
              aria-label={t('quotaOf', { name: m.name })}
              onMouseEnter={() => { setOverflowOpen(false); setHoverId(m.id) }}
              onFocus={() => { setOverflowOpen(false); setHoverId(m.id) }}
              onClick={() => {
                setOverflowOpen(false)
                if (pinnedId === m.id) {
                  setPinnedId(undefined)
                  setHoverId(undefined)
                } else {
                  setPinnedId(m.id)
                  setHoverId(m.id)
                }
              }}
            >
              {m.avatar}
              <span className={css.qName}>{m.name}</span>
              {left !== undefined && (
                <span className={css.qBar} data-level={lv} role="meter" aria-label={w?.label || w?.name || t('quotaTitle')} aria-valuemin={0} aria-valuemax={100} aria-valuenow={left}>
                  <i style={{ width: `${left}%` }} />
                </span>
              )}
              <span className={css.qPct} data-level={lv}>
                {m.quota?.kind === 'api' ? balanceText(m.quota, t) : left !== undefined ? `${left}%` : m.needsLogin === true ? t('quotaNeedLogin') : t('quotaAfterUse')}
              </span>
              {warn80 && (
                <span className={css.qWarnBadge} data-testid="quota-80-warn">
                  {m.warningBadgeText || '≥80%'}
                </span>
              )}
              {resetShort !== '' && <span className={css.qReset}>{resetShort}</span>}
            </button>
          )
        })}
        {overflowEntries.length > 0 && (
          <button
            type="button"
            className={css.qOverflowPill}
            onMouseEnter={() => { setHoverId(undefined); setPinnedId(undefined); setOverflowOpen(true) }}
            onClick={() => { setOverflowOpen(!overflowOpen) }}
          >
            <span>{t('quotaMore', { count: overflowEntries.length })}</span>
          </button>
        )}
      </div>

      {activeEntry !== undefined && (
        <section
          className={css.quotaHoverPop}
          data-testid={testId ? 'desktop-quota-popover' : undefined}
          role="dialog"
          aria-label={t('quotaOf', { name: activeEntry.name })}
        >
          <div className={css.qPopHead}>
            <span className={css.qPopMember}>
              {activeEntry.avatar}
              <b>{activeEntry.name}</b>
            </span>
            {activeEntry.model !== undefined && (
              <span className={css.qPopModel}>{activeEntry.model}</span>
            )}
          </div>
          {activeEntry.quota?.kind === 'api' ? (
            <div className={css.qPopEmpty}>{t('balanceTitle')}: {balanceText(activeEntry.quota, t)}</div>
          ) : measuredWindows(activeEntry.quota).length === 0 ? (
            <div className={css.qPopEmpty}>{activeEntry.needsLogin === true ? t('quotaNoneLogin') : t('quotaNone')}</div>
          ) : (
            <div className={css.qPopWindows}>
              {measuredWindows(activeEntry.quota).map((w, idx) => {
                const left = quotaLeft(w)
                const lv = level(left)
                const reset = (w.reset_after_seconds ?? 0) > 0
                  ? t('quotaReset', { when: fmtLeft(w.reset_after_seconds as number, t) })
                  : ''
                return (
                  <div key={idx} className={css.qPopWinRow}>
                    <div className={css.qPopWinTop}>
                      <span className={css.qPopWinName}>{w.label || w.name || t('quotaTitle')}</span>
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
          {(activeEntry.quotaWarning || (activeEntry.left !== undefined && activeEntry.left <= LOW)) && (
            <div className={css.qPopWarn} data-testid="quota-80-popover-warn">
              {activeEntry.warningDetailText || 'Usage ≥ 80% — prepare a same-vendor backup account or switch model explicitly.'}
            </div>
          )}
          {activeEntry.needsLogin === true && activeEntry.loginCommand && (
            <div className={css.qPopLoginBox} data-testid="quota-login-command-box">
              <code className={css.qPopLoginCmd}>{activeEntry.loginCommand}</code>
              <button
                type="button"
                data-testid="quota-copy-login-cmd"
                className={css.qPopCopyBtn}
                onClick={() => { void copyCommand(activeEntry.id, activeEntry.loginCommand!) }}
              >
                {copiedId === activeEntry.id ? (activeEntry.copiedLoginLabel || 'Copied') : (activeEntry.copyLoginLabel || 'Copy login command')}
              </button>
            </div>
          )}
        </section>
      )}

      {overflowOpen && overflowEntries.length > 0 && (
        <section className={css.quotaHoverPop} role="dialog" aria-label={t('quotaTitle')}>
          <div className={css.qPopWindows}>
            {overflowEntries.map(({ left, ...m }) => (
              <div key={m.id} className={css.qPopWinTop}>
                <span className={css.qPopMember}>
                  {m.avatar}
                  <span>{m.name}</span>
                </span>
                <b className={css.qPopWinPct}>{m.quota?.kind === 'api' ? balanceText(m.quota, t) : left !== undefined ? `${left}%` : m.needsLogin === true ? t('quotaNeedLogin') : t('quotaAfterUse')}</b>
              </div>
            ))}
          </div>
        </section>
      )}
    </footer>
  )
}
