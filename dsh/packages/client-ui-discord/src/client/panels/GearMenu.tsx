/**
 * #2404: the owner's 设置 menu, moved from the old page's top bar (dsh/collab/page.html #settingsWrap,
 * setupSettings, pollInbox; #2353). The links open the management page (collab/panel/…, relative to
 * the page base like every collab path) in a new tab. The badge counts the management inbox's items
 * waiting for the owner, read now and every minute. 派活方式 lives in channel settings here, so the
 * menu only leads there.
 */
import { useEffect, useRef, useState } from 'react'
import type { ChannelActions } from '../channel-source.ts'
import type { T } from '../task-board.ts'
import { usePresence } from '../interaction.ts'
import css from './panels.module.css'

/** page.html setupSettings: setInterval(pollInbox, 60_000). */
export const INBOX_POLL_MS = 60_000
const BADGE_MAX = 99 // page.html pollInbox: more shows as 99+

export interface GearMenuProps {
  readonly inboxCount: NonNullable<ChannelActions['inboxCount']>
  readonly onAddMember: () => void
  readonly onDispatch: () => void
  readonly onGuide?: () => void
  readonly t: T
}

export function GearMenu({ inboxCount, onAddMember, onDispatch, onGuide, t }: GearMenuProps) {
  const [open, setOpen] = useState(false)
  const presence = usePresence(open)
  const [count, setCount] = useState(0)
  const wrap = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let live = true
    const poll = () => { inboxCount().then(n => { if (live) setCount(n) }, () => { if (live) setCount(0) }) }
    poll()
    const timer = setInterval(poll, INBOX_POLL_MS)
    return () => { live = false; clearInterval(timer) }
  }, [inboxCount])
  useEffect(() => {
    if (!open) return
    const click = (e: MouseEvent) => { if (wrap.current !== null && !wrap.current.contains(e.target as Node)) setOpen(false) }
    const key = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('click', click)
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('click', click); document.removeEventListener('keydown', key) }
  }, [open])
  const close = () => { setOpen(false) }
  const label = count ? t('gearLabelInbox', { count }) : t('gearLabel')
  return (
    <div ref={wrap} className={css.gearWrap}>
      <button type="button" className={css.gearButton} aria-haspopup="true" aria-expanded={open} aria-label={label} title={t('gearLabel')} onClick={e => { e.stopPropagation(); setOpen(!open) }}>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="3" /><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h0a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h0a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v0a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" /></svg>
        {count > 0 && <span className={css.gearBadge}>{count > BADGE_MAX ? `${BADGE_MAX}+` : String(count)}</span>}
      </button>
      {presence.mounted && (
        <div className={`${css.gearMenu} bh-motion-popover bh-motion-popover-down`} data-state={presence.state} role="menu">
          <button type="button" role="menuitem" className={css.gearItem} onClick={() => { close(); onAddMember() }}>{t('gearAddMember')}<small>{t('gearAddMemberSub')}</small></button>
          <a role="menuitem" className={css.gearItem} href="collab/panel/setup" target="_blank" rel="noopener" onClick={close}>{t('gearPlatforms')}<small>{t('gearPlatformsSub')}</small></a>
          <a role="menuitem" className={css.gearItem} href="collab/panel/inbox" target="_blank" rel="noopener" onClick={close}>{count ? t('gearInboxCount', { count }) : t('gearInbox')}<small>{t('gearInboxSub')}</small></a>
          <button type="button" role="menuitem" className={css.gearItem} onClick={() => { close(); onDispatch() }}>{t('gearDispatch')}<small>{t('gearDispatchSub')}</small></button>
          {onGuide !== undefined && <button type="button" role="menuitem" className={css.gearItem} onClick={() => { close(); onGuide() }}>{t('gearGuide')}<small>{t('gearGuideSub')}</small></button>}
          <a role="menuitem" className={css.gearItem} href="collab/panel/" target="_blank" rel="noopener" onClick={close}>{t('gearAdmin')}<small>{t('gearAdminSub')}</small></a>
        </div>
      )}
    </div>
  )
}
