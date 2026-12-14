// @vitest-environment jsdom
// #125: the 等你定 tray above the composer — members' questions and the permission list under one folding header.
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { openQuestions } from '../src/client/DecideTray.tsx'
import type { ChannelMessage, ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

afterEach(cleanup)

const tr = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))
const task = (id: number, over: Partial<ChannelTask> = {}): ChannelTask => ({
  id, room_id: 2, parent_task: null, title: `任务${id}`, owner: 'ju', owner_name: '橘', created_by: 'me', created_by_name: '我',
  status: 'asked', next_check_at: null, assign_msg_id: null, result_msg_id: null, note: `问题${id}`, created_at: 1, updated_at: id, returned_at: null, ...over,
})
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: '工作区1', kind: 'workspace', parent_id: 1 }, { id: 9, name: 'other', kind: 'chat' }], roomId: 1,
  members: [{ id: 'ju', name: '橘', kind: 'bot', online: true }], thinking: {}, leadId: 'ju', effectiveLeadId: 'ju', messages: [],
}
function props(state: ChannelSnapshot, over: Partial<ChannelsPageProps> = {}): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    t: tr, ...over,
  } as unknown as ChannelsPageProps
}
const tray = () => screen.getByRole('region', { name: zh.decideTray })

it('lists open questions of this channel and its workspaces, oldest first, not parked or answered ones', () => {
  const rooms = new Set([1, 2])
  const got = openQuestions([task(3), task(1), task(2, { status: 'accepted' }), task(4, { paused_at: 5 }), task(5, { room_id: 9 })], rooms)
  expect(got.map(x => x.id)).toEqual([1, 3])
})

it('pins questions above the composer with the question text, who asks and the task', () => {
  render(<ChannelsPage {...props({ ...base, tasks: [task(7, { note: '左栏收成抽屉还是隐藏？' })] })} />)
  const region = tray()
  expect(region.compareDocumentPosition(screen.getByRole('combobox')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(within(region).getByText(tr('trayAsks', { count: 1 }))).toBeTruthy()
  expect(within(region).getByText('左栏收成抽屉还是隐藏？')).toBeTruthy()
  expect(within(region).getByText(tr('askFrom', { name: '橘', id: 7, title: '任务7' }))).toBeTruthy()
})

it('shows no tray when nothing waits', () => {
  render(<ChannelsPage {...props({ ...base, tasks: [task(7, { status: 'accepted' })] })} />)
  expect(screen.queryByRole('region', { name: zh.decideTray })).toBeNull()
})

it('folds questions and permissions under one header', () => {
  const card = JSON.stringify({ kind: 'permission', state: 'pending', actions: [{ decision: 'allow', label: '允许' }] })
  const msg: ChannelMessage = { id: 1, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '想运行 rm', created_at: 1, card, from_turn: null }
  render(<ChannelsPage {...props({ ...base, messages: [msg], tasks: [task(7)] })} />)
  const head = within(tray()).getByRole('button', { name: new RegExp(tr('trayAsks', { count: 2 })) })
  expect(head.getAttribute('aria-expanded')).toBe('true')
  expect(within(tray()).getByRole('button', { name: zh.permAllowOnce })).toBeTruthy()
  fireEvent.click(head)
  expect(head.getAttribute('aria-expanded')).toBe('false')
  // The body stays mounted (folding must not lose drafts) but collapses away through the shared
  // grid-rows transition; visibility:hidden in the same layer takes it out of the a11y tree.
  expect(tray().querySelector('.bh-motion-collapse')?.getAttribute('data-state')).toBe('closed')
  fireEvent.click(head)
  expect(within(tray()).getByRole('button', { name: zh.permAllowOnce })).toBeTruthy()
})
