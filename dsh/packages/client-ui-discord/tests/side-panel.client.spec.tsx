// @vitest-environment jsdom
// #125: on wide screens the task board sits beside the chat (no backdrop, chat stays usable);
// narrower screens keep the overlay drawer.
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import type { ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

let wide = true
beforeEach(() => {
  localStorage.setItem('dsh-channels-side-panel', 'none')
  wide = true
  vi.stubGlobal('matchMedia', (media: string) => ({
    media, matches: media === '(min-width: 1101px)' ? wide : false,
    addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {}, onchange: null, dispatchEvent: () => false,
  }))
})
afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear() })

const tr = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))
const task = (id: number, over: Partial<ChannelTask> = {}): ChannelTask => ({
  id, room_id: 2, parent_task: null, title: `任务${id}`, owner: 'ju', owner_name: '橘', created_by: 'me', created_by_name: '我',
  status: 'accepted', next_check_at: null, assign_msg_id: 50, result_msg_id: null, note: null, created_at: 1, updated_at: id, returned_at: null, ...over,
})
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: '工作区1', kind: 'workspace', parent_id: 1 }], roomId: 1,
  members: [{ id: 'ju', name: '橘', kind: 'bot', online: true }], thinking: {}, leadId: 'ju', effectiveLeadId: 'ju', messages: [], tasks: [task(7)], taskChat: 1,
}
function props(state: ChannelSnapshot, over: Partial<ChannelsPageProps> = {}): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    t: tr, ...over,
  } as unknown as ChannelsPageProps
}
const open = () => { fireEvent.click(screen.getByRole('button', { name: zh.taskBoardOpen })) }
const title = new RegExp(`^${zh.taskBoard} · general$`)

it('opens the board beside the chat on wide screens: a page column, no modal, no backdrop', () => {
  const view = render(<ChannelsPage {...props(base)} />)
  open()
  const panel = screen.getByRole('region', { name: title })
  expect(screen.queryByRole('dialog')).toBeNull()
  const page = view.container.firstElementChild as HTMLElement
  // 12-11: the board docks at the top of the one right column, above the members.
  const column = screen.getByRole('complementary', { name: zh.activityPanel })
  expect(panel.parentElement?.parentElement).toBe(column)
  expect(column.parentElement).toBe(page)
  expect(page.className).toMatch(/panelOpen/)
  expect(document.body.querySelector('[class*="boardDrawerBackdrop"]')).toBeNull()
  expect(within(panel).getByText('#7 任务7')).toBeTruthy()
  // The chat stays usable while the panel is open.
  const box = screen.getByRole('combobox') as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: '还在打字' } })
  expect(box.value).toBe('还在打字')
  expect(screen.getByRole('region', { name: title })).toBeTruthy()
})

it('closes the side panel with ×, Escape, or the board button again, and frees the column', () => {
  const view = render(<ChannelsPage {...props(base)} />)
  const page = view.container.firstElementChild as HTMLElement
  open()
  fireEvent.click(screen.getByRole('button', { name: zh.taskBoardClose }))
  expect(screen.queryByRole('region', { name: title })).toBeNull()
  expect(page.className).not.toMatch(/panelOpen/)
  open()
  fireEvent.keyDown(screen.getByRole('region', { name: title }), { key: 'Escape' })
  expect(screen.queryByRole('region', { name: title })).toBeNull()
  open()
  open()
  expect(screen.queryByRole('region', { name: title })).toBeNull()
})

it('keeps the side panel open when jumping to a task message in a workspace', () => {
  const selectRoom = vi.fn()
  render(<ChannelsPage {...props(base, { selectRoom })} />)
  open()
  fireEvent.click(within(screen.getByRole('region', { name: title })).getByRole('button', { name: zh.taskOpenAssign }))
  expect(selectRoom).toHaveBeenCalledWith(2)
  expect(screen.getByRole('region', { name: title })).toBeTruthy()
})

it('keeps the overlay drawer on narrower screens', () => {
  wide = false
  const view = render(<ChannelsPage {...props(base)} />)
  open()
  expect(screen.getByRole('dialog', { name: title })).toBeTruthy()
  expect((view.container.firstElementChild as HTMLElement).className).not.toMatch(/panelOpen/)
})

// #3085 + user 12-11 (「成员栏能不能跟任务版放在一起」): the board is open by default with the members under it
// in the same column; closing one keeps the other, and each choice is remembered.
it('#3085 shows the task board by default with the members under it in one column; both are remembered', () => {
  localStorage.clear()
  const first = render(<ChannelsPage {...props(base)} />)
  const page = () => first.container.firstElementChild as HTMLElement
  const column = () => screen.getByRole('complementary', { name: zh.activityPanel })
  expect(within(column()).getByRole('region', { name: title })).toBeTruthy()
  expect(within(column()).getByRole('button', { name: tr('memberPanelOpen', { name: '橘' }) })).toBeTruthy()
  expect(page().className).not.toMatch(/membersHidden/)
  expect(page().className).toMatch(/panelOpen/)
  // No 活动/任务板 switch in the docked board.
  expect(within(screen.getByRole('region', { name: title })).queryByRole('button', { name: zh.activityPanel })).toBeNull()
  // Take the members out; the board stays and the choice survives a reload.
  fireEvent.click(screen.getByRole('button', { name: zh.membersClose }))
  expect(screen.getByRole('region', { name: title })).toBeTruthy()
  expect(page().className).not.toMatch(/membersHidden/)
  expect(within(column()).queryByRole('button', { name: tr('memberPanelOpen', { name: '橘' }) })).toBeNull()
  first.unmount()
  const again = render(<ChannelsPage {...props(base)} />)
  expect(within(screen.getByRole('complementary', { name: zh.activityPanel })).queryByRole('button', { name: tr('memberPanelOpen', { name: '橘' }) })).toBeNull()
  // Close the board too: the whole column goes.
  fireEvent.click(screen.getByRole('button', { name: zh.taskBoardClose }))
  expect((again.container.firstElementChild as HTMLElement).className).toMatch(/membersHidden/)
  fireEvent.click(screen.getByRole('button', { name: zh.membersShow }))
  expect((again.container.firstElementChild as HTMLElement).className).not.toMatch(/membersHidden/)
})

it('12-11: the bar between board and members drags, the members fold to one line, and both survive a reload', async () => {
  localStorage.clear()
  const first = render(<ChannelsPage {...props(base)} />)
  const area = () => screen.getByRole('button', { name: tr('membersArea', { count: 1 }) })
  const bar = screen.getByRole('separator', { name: zh.resizeSplit })
  expect(bar.getAttribute('aria-valuenow')).toBe('35')
  // jsdom has no layout: the bar falls back to a 600px column, so 60px up is +10%.
  fireEvent.pointerDown(bar, { button: 0, clientY: 500, pointerId: 1 })
  fireEvent.pointerMove(bar, { clientY: 440, pointerId: 1 })
  fireEvent.pointerUp(bar, { clientY: 440, pointerId: 1 })
  expect(bar.getAttribute('aria-valuenow')).toBe('45')
  expect(area().getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(area())
  expect(area().getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByRole('separator', { name: zh.resizeSplit })).toBeNull()
  // #3087: the fold plays the shared exit transition before the rows unmount.
  await vi.waitFor(() => expect(screen.queryByRole('button', { name: tr('memberPanelOpen', { name: '橘' }) })).toBeNull())
  first.unmount()
  render(<ChannelsPage {...props(base)} />)
  expect(area().getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(area())
  expect(screen.getByRole('separator', { name: zh.resizeSplit }).getAttribute('aria-valuenow')).toBe('45')
  // Double-click resets the split.
  fireEvent.doubleClick(screen.getByRole('separator', { name: zh.resizeSplit }))
  expect(screen.getByRole('separator', { name: zh.resizeSplit }).getAttribute('aria-valuenow')).toBe('35')
})

it('#3085 reads the old single side-panel choice once: members means board closed, members open', () => {
  localStorage.clear()
  localStorage.setItem('dsh-channels-side-panel', 'members')
  const view = render(<ChannelsPage {...props(base)} />)
  expect(screen.queryByRole('region', { name: title })).toBeNull()
  expect((view.container.firstElementChild as HTMLElement).className).not.toMatch(/membersHidden/)
})

it('12-11: drags the right column and the rooms wider within limits and keeps the width after a reload', () => {
  localStorage.clear()
  const first = render(<ChannelsPage {...props(base)} />)
  const page = () => first.container.firstElementChild as HTMLElement
  expect(page().style.getPropertyValue('--bh-side-w')).toBe('300px')
  const handle = screen.getByRole('separator', { name: zh.resizeSide })
  // The handle sits on the column's left edge: dragging left widens it.
  fireEvent.pointerDown(handle, { button: 0, clientX: 800, pointerId: 1 })
  fireEvent.pointerMove(handle, { clientX: 700, pointerId: 1 })
  fireEvent.pointerUp(handle, { clientX: 700, pointerId: 1 })
  expect(page().style.getPropertyValue('--bh-side-w')).toBe('400px')
  fireEvent.keyDown(screen.getByRole('separator', { name: zh.resizeRooms }), { key: 'End' })
  expect(page().style.getPropertyValue('--bh-rooms-w')).toBe('360px')
  first.unmount()
  const again = render(<ChannelsPage {...props(base)} />)
  const style = (again.container.firstElementChild as HTMLElement).style
  expect(style.getPropertyValue('--bh-side-w')).toBe('400px')
  expect(style.getPropertyValue('--bh-rooms-w')).toBe('360px')
  // With the board in it the column keeps room for the board; Home goes to that floor, not to the rail.
  fireEvent.keyDown(screen.getByRole('separator', { name: zh.resizeSide }), { key: 'Home' })
  expect(style.getPropertyValue('--bh-side-w')).toBe('280px')
  // Board closed: the members alone can narrow to an avatar rail; opening the board widens it back to 280.
  fireEvent.click(screen.getByRole('button', { name: zh.taskBoardClose }))
  fireEvent.keyDown(screen.getByRole('separator', { name: zh.resizeSide }), { key: 'Home' })
  expect(style.getPropertyValue('--bh-side-w')).toBe('64px')
  expect(screen.getByRole('complementary', { name: zh.activityPanel }).hasAttribute('data-side-narrow')).toBe(true)
  open()
  expect(style.getPropertyValue('--bh-side-w')).toBe('280px')
  // Double-click puts the column back to its default width.
  fireEvent.doubleClick(screen.getByRole('separator', { name: zh.resizeSide }))
  expect(style.getPropertyValue('--bh-side-w')).toBe('300px')
})

it('#3085 keeps the column closed after the user closes the board', () => {
  localStorage.clear()
  const first = render(<ChannelsPage {...props(base)} />)
  fireEvent.click(screen.getByRole('button', { name: zh.taskBoardClose }))
  first.unmount()
  render(<ChannelsPage {...props(base)} />)
  expect(screen.queryByRole('region', { name: title })).toBeNull()
})
