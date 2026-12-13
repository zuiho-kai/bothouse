import { useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from './locales.ts'
import { avatarPng, AvatarOutputSizeError, cropRect } from './avatar-upload.ts'
import css from './ChannelsPage.module.css'
import { getScheme } from './scheme.ts'

// #3226: the gap kept between the dragged dialog and the window edge.
const EDGE = 16 // 沿用 .dialogBackdrop 的 padding: 16px

/** One axis of the dialog's drag offset, kept inside the window; a dialog wider than the window is centered. */
function clampAxis(value: number, start: number, size: number, view: number) {
  const min = EDGE - start, max = view - EDGE - size - start
  return max < min ? (min + max) / 2 : Math.min(Math.max(value, min), max)
}

export function AvatarCropDialog({ image, onConfirm, onCancel, t }: {
  image: HTMLImageElement
  onConfirm: (png: string) => void
  onCancel: () => void
  t: TranslateNS<typeof NS>
}) {
  const minimum = 256 / Math.min(image.naturalWidth, image.naturalHeight)
  const [rect, setRect] = useState(() => cropRect(image.naturalWidth, image.naturalHeight, minimum,
    (image.naturalWidth - 256 / minimum) / 2, (image.naturalHeight - 256 / minimum) / 2))
  const [error, setError] = useState<string>()
  const frame = useRef<HTMLDivElement>(null)
  const modal = useRef<HTMLDivElement>(null)
  const drag = useRef<{ id: number; x: number; y: number }>()
  // #3226: the title bar moves the whole dialog; the offset is a translate from its centered place.
  const [offset, setOffset] = useState({ x: 0, y: 0 })
  const shift = useRef(offset)
  shift.current = offset
  const move = useRef<{ id: number; x: number; y: number; ox: number; oy: number }>()
  const fit = (next: { x: number; y: number }) => {
    const box = modal.current!.getBoundingClientRect()
    return {
      x: clampAxis(next.x, box.left - shift.current.x, box.width, window.innerWidth),
      y: clampAxis(next.y, box.top - shift.current.y, box.height, window.innerHeight),
    }
  }
  useLayoutEffect(() => {
    const resize = () => {
      const current = shift.current
      const next = fit(current)
      if (next.x !== current.x || next.y !== current.y) setOffset(next)
    }
    // Export errors can grow or wrap after a drag without a viewport resize.
    const observer = typeof ResizeObserver === 'function' ? new ResizeObserver(resize) : undefined
    observer?.observe(modal.current!, { box: 'border-box' })
    window.addEventListener('resize', resize)
    return () => { observer?.disconnect(); window.removeEventListener('resize', resize) }
  }, [])
  useLayoutEffect(() => {
    const previous = document.activeElement as HTMLElement | null
    modal.current?.focus()
    return () => previous?.focus()
  }, [])
  const zoom = (scale: number) => setRect(old => {
    const next = cropRect(image.naturalWidth, image.naturalHeight, scale, 0, 0)
    return cropRect(image.naturalWidth, image.naturalHeight, next.scale,
      old.x + (old.size - next.size) / 2, old.y + (old.size - next.size) / 2)
  })
  useLayoutEffect(() => {
    const element = frame.current!
    const wheel = (event: WheelEvent) => { event.preventDefault(); zoom(rect.scale * Math.exp(-event.deltaY * 0.001)) }
    element.addEventListener('wheel', wheel, { passive: false })
    return () => element.removeEventListener('wheel', wheel)
  }, [rect.scale])
  const confirm = () => {
    try { onConfirm(avatarPng(image, rect)) } catch (reason) {
      setError(reason instanceof AvatarOutputSizeError
        ? t('memberAvatarOutputSizeError', { kb: (reason.bytes / 1024).toFixed(1) })
        : t('memberAvatarConvertError'))
    }
  }
  return createPortal(<div className={`${css.dialogBackdrop} ${css.avatarCropBackdrop} bh-motion-overlay`} data-dc-scheme={getScheme()} onMouseDown={event => {
    event.stopPropagation()
    if (event.target === event.currentTarget) onCancel()
  }}>
    <div className={`${css.dialog} bh-motion-modal`} role="dialog" aria-modal="true" aria-label={t('memberAvatarCrop')} tabIndex={-1} ref={modal}
      // The translate property, not transform: .bh-motion-modal animates transform with fill-mode both,
      // which would win over an inline transform and pin the dialog in place.
      style={{ translate: `${offset.x}px ${offset.y}px` }}
      onKeyDown={event => {
        event.stopPropagation()
        if (event.key === 'Escape') { event.preventDefault(); onCancel() }
        if (event.key === 'Enter') { event.preventDefault(); confirm() }
        if (event.key === 'Tab') {
          const controls = modal.current!.querySelectorAll<HTMLElement>('input, button')
          const first = controls[0], last = controls[controls.length - 1]
          if (event.shiftKey && (document.activeElement === first || document.activeElement === modal.current)) { event.preventDefault(); last?.focus() }
          else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first?.focus() }
        }
      }}>
      <h2 className={`${css.dialogTitle} ${css.avatarCropHandle}`}
        onPointerDown={event => {
          if (!event.isPrimary || event.button !== 0) return
          event.stopPropagation()
          event.currentTarget.setPointerCapture(event.pointerId)
          move.current = { id: event.pointerId, x: event.clientX, y: event.clientY, ox: shift.current.x, oy: shift.current.y }
        }}
        onPointerMove={event => {
          const old = move.current
          if (!old || old.id !== event.pointerId) return
          setOffset(fit({ x: old.ox + event.clientX - old.x, y: old.oy + event.clientY - old.y }))
        }}
        onLostPointerCapture={() => { move.current = undefined }}
        onPointerCancel={() => { move.current = undefined }}
        onPointerUp={event => { move.current = undefined; event.currentTarget.releasePointerCapture(event.pointerId) }}>
        {t('memberAvatarCrop')}
      </h2>
      <p>{t('memberAvatarCropHint')}</p>
      <div className={css.avatarCropStage}>
        <div ref={frame} className={css.avatarCropFrame} aria-label={t('memberAvatarCrop')}
          onPointerDown={event => {
            if (!event.isPrimary || event.button !== 0) return
            event.stopPropagation()
            event.currentTarget.setPointerCapture(event.pointerId)
            drag.current = { id: event.pointerId, x: event.clientX, y: event.clientY }
          }}
          onPointerMove={event => {
            const old = drag.current
            if (!old || old.id !== event.pointerId) return
            const ratio = rect.size / event.currentTarget.getBoundingClientRect().width
            const dx = (event.clientX - old.x) * ratio, dy = (event.clientY - old.y) * ratio
            drag.current = { id: old.id, x: event.clientX, y: event.clientY }
            setRect(value => cropRect(image.naturalWidth, image.naturalHeight, value.scale, value.x - dx, value.y - dy))
          }}
          onLostPointerCapture={() => { drag.current = undefined }}
          onPointerCancel={() => { drag.current = undefined }}
          onPointerUp={event => { drag.current = undefined; event.currentTarget.releasePointerCapture(event.pointerId) }}>
          <img src={image.src} alt="" draggable={false} style={{
            width: `${image.naturalWidth / rect.size * 100}%`, height: `${image.naturalHeight / rect.size * 100}%`,
            left: `${-rect.x / rect.size * 100}%`, top: `${-rect.y / rect.size * 100}%`,
          }} />
        </div>
      </div>
      <label className={css.field}>{t('memberAvatarZoom')}<input type="range" min={minimum} max={Math.max(4, minimum)} step="any" value={rect.scale} onChange={event => zoom(Number(event.target.value))} /></label>
      {error && <div role="alert" className="bh-feedback" data-tone="error">{error}</div>}
      <div className={css.dialogActions}>
        <button type="button" className={css.secondaryButton} onClick={onCancel}>{t('cancel')}</button>
        <button type="button" className={css.primaryButton} onClick={confirm}>{t('memberAvatarConfirm')}</button>
      </div>
    </div>
  </div>, document.body)
}
