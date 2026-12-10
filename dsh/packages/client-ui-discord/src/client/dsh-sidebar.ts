/**
 * Auto-collapse the DSH host's own left sidebar (`Plugins`, `Schedules`, `Workspaces`, etc.)
 * whenever the user enters BotHouse (`PANEL_ID = 'channels'`).
 *
 * `@deepseek-ai/dsh-client-ui-layout`'s `ctx.layout` exposes `toggleSidebar()` (no direct
 * `setSidebarCollapsed` setter). The host `AppFrame` always mounts `[data-shell-bottom]` and sets
 * `[data-sidebar-collapsed]` whenever the sidebar is collapsed, so checking those two attributes
 * guarantees we only collapse an expanded DSH sidebar and never expand an already-collapsed one.
 */
import type { MainPanelId } from '@deepseek-ai/dsh-client-ui-layout/client'

export interface DshSidebarLayout {
  readonly panelInfo: {
    getSnapshot(): { readonly activePanelId: MainPanelId | null }
    subscribe(listener: () => void): () => void
  }
  toggleSidebar(): void
}

// 实测：首次启动时 AppFrame 与 channels 面板注册可能跨 1-2 个动画帧完成挂载；最多等待 10 帧避免无限调度。
const MAX_WAIT_FRAMES = 10

export function isDshSidebarExpanded(doc: Document = document): boolean {
  return doc.querySelector('[data-shell-bottom]') !== null && doc.querySelector('[data-sidebar-collapsed]') === null
}

export function autoCollapseDshSidebar(layout: DshSidebarLayout, panelId: MainPanelId, doc: Document = document): () => void {
  let prev: MainPanelId | null = layout.panelInfo.getSnapshot().activePanelId
  let rafId: number | undefined
  let disposed = false

  const cancelPending = () => {
    if (rafId !== undefined && typeof globalThis.cancelAnimationFrame === 'function') {
      globalThis.cancelAnimationFrame(rafId)
    }
    rafId = undefined
  }

  const scheduleCollapse = (attempt = 0) => {
    cancelPending()
    const step = () => {
      rafId = undefined
      if (disposed || layout.panelInfo.getSnapshot().activePanelId !== panelId) return
      if (doc.querySelector('[data-shell-bottom]') === null) {
        if (attempt < MAX_WAIT_FRAMES) scheduleCollapse(attempt + 1)
        return
      }
      if (isDshSidebarExpanded(doc)) layout.toggleSidebar()
    }
    if (typeof globalThis.requestAnimationFrame === 'function') {
      rafId = globalThis.requestAnimationFrame(step)
    } else {
      step()
    }
  }

  if (prev === panelId) scheduleCollapse()

  const unsub = layout.panelInfo.subscribe(() => {
    const next = layout.panelInfo.getSnapshot().activePanelId
    const entered = prev !== panelId && next === panelId
    prev = next
    if (entered) scheduleCollapse()
    else if (next !== panelId) cancelPending()
  })

  return () => {
    disposed = true
    cancelPending()
    unsub()
  }
}
