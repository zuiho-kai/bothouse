/** #2404: the old page's askConfirm (dsh/collab/page.html): title, one paragraph, 取消 and the action. */
import { useEffect, useRef } from 'react'
import type { T } from '../task-board.ts'
import shared from '../ChannelsPage.module.css'

export function ConfirmDialog({ title, text, okLabel, onDone, t }: { title: string; text: string; okLabel: string; onDone: (ok: boolean) => void; t: T }) {
  const yes = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    yes.current?.focus()
    const key = (e: KeyboardEvent) => { if (e.key === 'Escape') { e.stopPropagation(); onDone(false) } }
    document.addEventListener('keydown', key, true)
    return () => { document.removeEventListener('keydown', key, true) }
  }, [onDone])
  return (
    <div className={`${shared.dialogBackdrop} bh-motion-overlay`} onClick={() => { onDone(false) }}>
      <section className={`${shared.dialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={title} onClick={e => { e.stopPropagation() }}>
        <h3>{title}</h3>
        <p>{text}</p>
        <div className={shared.dialogActions}>
          <button type="button" className={shared.secondaryButton} onClick={() => { onDone(false) }}>{t('acctCancel')}</button>
          <button ref={yes} type="button" className={shared.primaryButton} onClick={() => { onDone(true) }}>{okLabel}</button>
        </div>
      </section>
    </div>
  )
}
