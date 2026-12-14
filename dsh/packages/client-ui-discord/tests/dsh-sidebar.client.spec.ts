// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MainPanelId } from '@deepseek-ai/dsh-client-ui-layout/client'
import { autoCollapseDshSidebar, type DshSidebarLayout } from '../src/client/dsh-sidebar.ts'

const CHANNELS = 'channels' as MainPanelId
const PLUGINS = 'plugins' as MainPanelId

function fakeLayout(initial: MainPanelId | null) {
  let current = initial
  const listeners = new Set<() => void>()
  const toggleSidebar = vi.fn(() => {
    const frame = document.getElementById('frame')
    if (!frame) return
    if (frame.hasAttribute('data-sidebar-collapsed')) frame.removeAttribute('data-sidebar-collapsed')
    else frame.setAttribute('data-sidebar-collapsed', 'true')
  })
  const layout: DshSidebarLayout = {
    panelInfo: {
      getSnapshot: () => ({ activePanelId: current }),
      subscribe: fn => {
        listeners.add(fn)
        return () => { listeners.delete(fn) }
      },
    },
    toggleSidebar,
  }
  const select = (next: MainPanelId | null) => {
    current = next
    for (const fn of listeners) fn()
  }
  return { layout, toggleSidebar, select }
}

function mountAppFrame(collapsed = false) {
  const frame = document.createElement('div')
  frame.id = 'frame'
  if (collapsed) frame.setAttribute('data-sidebar-collapsed', 'true')
  const bottom = document.createElement('div')
  bottom.setAttribute('data-shell-bottom', 'true')
  frame.appendChild(bottom)
  document.body.appendChild(frame)
  return frame
}

describe('autoCollapseDshSidebar', () => {
  beforeEach(() => {
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => { cb(0); return 1 })
    vi.stubGlobal('cancelAnimationFrame', vi.fn())
  })

  afterEach(() => {
    document.body.innerHTML = ''
    vi.unstubAllGlobals()
  })

  it('collapses expanded DSH sidebar on initial load into BotHouse', () => {
    mountAppFrame(false)
    const { layout, toggleSidebar } = fakeLayout(CHANNELS)
    const dispose = autoCollapseDshSidebar(layout, CHANNELS)
    expect(toggleSidebar).toHaveBeenCalledTimes(1)
    expect(document.querySelector('[data-sidebar-collapsed]')).not.toBeNull()
    dispose()
  })

  it('does not toggle when DSH sidebar is already collapsed', () => {
    mountAppFrame(true)
    const { layout, toggleSidebar } = fakeLayout(CHANNELS)
    const dispose = autoCollapseDshSidebar(layout, CHANNELS)
    expect(toggleSidebar).not.toHaveBeenCalled()
    expect(document.querySelector('[data-sidebar-collapsed]')).not.toBeNull()
    dispose()
  })

  it('collapses on transition into BotHouse and respects manual re-expansion while staying in BotHouse', () => {
    const frame = mountAppFrame(false)
    const { layout, toggleSidebar, select } = fakeLayout(null)
    const dispose = autoCollapseDshSidebar(layout, CHANNELS)
    expect(toggleSidebar).not.toHaveBeenCalled()

    select(CHANNELS)
    expect(toggleSidebar).toHaveBeenCalledTimes(1)
    expect(frame.hasAttribute('data-sidebar-collapsed')).toBe(true)

    // User manually opens DSH sidebar while still in BotHouse -> should not fight them
    frame.removeAttribute('data-sidebar-collapsed')
    select(CHANNELS)
    expect(toggleSidebar).toHaveBeenCalledTimes(1)

    // Leave to plugins, then re-enter BotHouse -> collapses again
    select(PLUGINS)
    select(CHANNELS)
    expect(toggleSidebar).toHaveBeenCalledTimes(2)
    dispose()
  })

  it('no-ops outside DSH AppFrame', () => {
    const { layout, toggleSidebar } = fakeLayout(CHANNELS)
    const dispose = autoCollapseDshSidebar(layout, CHANNELS)
    expect(toggleSidebar).not.toHaveBeenCalled()
    dispose()
  })
})
