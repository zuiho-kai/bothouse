/** #2404: 手机与其他设备 in the top bar (dsh/collab/page.html #devicesLink, #2186 审稿 11): this machine's owner only. */
import type { T } from '../task-board.ts'
import css from './panels.module.css'

export function DevicesLink({ t }: { t: T }) {
  return (
    <a className={css.devices} href="collab/devices" title={t('devicesTitle')}>
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="6" y="2" width="12" height="20" rx="2" /><path d="M11 18h2" /></svg>
      <span className={css.devicesText}>{t('devicesLink')}</span>
    </a>
  )
}
