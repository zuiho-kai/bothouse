// @vitest-environment jsdom
// #125 & unified 44px rail: the channels page is dark by default whatever the DSH host/system theme says;
// scheme changes from Settings (postMessage) or setScheme persist in plugin storage without duplicating a topbar toggle.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { withDesktopRail } from '../src/client/DesktopRailShell.tsx'
import { TaskBoard } from '../src/client/TaskBoard.tsx'
import type { ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import type { T } from '../src/client/task-board.ts'
import { zh } from '../src/client/locales.ts'
import { SCHEME_KEY, resetSchemeCache, setScheme } from '../src/client/scheme.ts'

const state: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }], roomId: 1,
  members: [{ id: 'ju', name: '橘', kind: 'bot', online: true }], thinking: {}, leadId: 'ju', effectiveLeadId: 'ju', messages: [],
}
const t = ((key: keyof typeof zh, values?: Record<string, unknown>) => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))) as T
const props = { useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state), selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, t } as unknown as ChannelsPageProps
const page = (container: HTMLElement) => container.querySelector('[data-dc-scheme]') as HTMLElement

const store = new Map<string, string>()
const memoryStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => { store.set(k, String(v)) }, removeItem: (k: string) => { store.delete(k) }, clear: () => { store.clear() } }
beforeEach(() => { vi.stubGlobal('localStorage', memoryStorage); store.clear(); resetSchemeCache() })
afterEach(() => { cleanup(); document.body.removeAttribute('data-ds-dark-theme'); store.clear(); resetSchemeCache(); vi.unstubAllGlobals() })

// #2422: the page opens dark by default (the approved redesign is dark), whatever the host body says.
it('opens dark even when the host body is in its light palette', () => {
  const { container } = render(<ChannelsPage {...props} />)
  expect(page(container).getAttribute('data-dc-scheme')).toBe('dark')
})

it('syncs theme from embedded settings postMessage, remembers it in plugin storage, and leaves topbar free of duplicate theme toggle', () => {
  const BotHousePage = withDesktopRail(ChannelsPage)
  const { container, unmount } = render(<BotHousePage {...props} />)
  expect(screen.queryByRole('button', { name: zh.schemeToLight })).toBeNull()
  act(() => {
    window.dispatchEvent(new MessageEvent('message', {
      origin: window.location.origin,
      data: { type: 'bothouse:set-theme', theme: 'yellow' },
    }))
  })
  expect(page(container).getAttribute('data-dc-scheme')).toBe('light')
  expect(localStorage.getItem(SCHEME_KEY)).toBe('light')
  expect(document.body.hasAttribute('data-ds-dark-theme')).toBe(false)
  unmount(); resetSchemeCache()
  const again = render(<BotHousePage {...props} />)
  expect(page(again.container).getAttribute('data-dc-scheme')).toBe('light')
  act(() => {
    window.dispatchEvent(new MessageEvent('message', {
      origin: window.location.origin,
      data: { type: 'bothouse:set-theme', theme: 'dark' },
    }))
  })
  expect(page(again.container).getAttribute('data-dc-scheme')).toBe('dark')
  expect(localStorage.getItem(SCHEME_KEY)).toBe('dark')
})

it('ignores a garbage stored value and falls back to the dark default', () => {
  localStorage.setItem(SCHEME_KEY, 'system')
  const { container } = render(<ChannelsPage {...props} />)
  expect(page(container).getAttribute('data-dc-scheme')).toBe('dark')
})

it('carries the plugin scheme onto the task board dialog it portals into the body', () => {
  act(() => { setScheme('dark') })
  const task: ChannelTask = { id: 1, room_id: 1, parent_task: null, title: 'T', owner: 'a', owner_name: 'A', created_by: 'a', created_by_name: 'A', status: 'accepted', next_check_at: null, assign_msg_id: 5, result_msg_id: 6, note: null, created_at: 1, updated_at: 2, returned_at: null }
  render(<TaskBoard tasks={[task]} rooms={state.rooms} chatId={1} roomId={1} t={t} onOpen={vi.fn()} />)
  fireEvent.click(screen.getAllByRole('button')[0]!)
  const backdrop = screen.getByRole('dialog').closest('[data-dc-scheme]')
  expect(backdrop?.getAttribute('data-dc-scheme')).toBe('dark')
  expect(backdrop?.parentElement).toBe(document.body)
})
