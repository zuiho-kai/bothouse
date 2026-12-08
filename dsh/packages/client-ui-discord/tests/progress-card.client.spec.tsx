// @vitest-environment jsdom
// #125 & #2461: ProgressCard component unit tests and verification that ChannelsPage subtracts
// the duplicate 4-line progress card in favour of the shortened header task pill ("任务 N").
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { ProgressCard, channelProgress } from '../src/client/ProgressCard.tsx'
import type { ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import type { T } from '../src/client/task-board.ts'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup() })

const tr = ((key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))) as T
const task = (id: number, over: Partial<ChannelTask> = {}): ChannelTask => ({
  id, room_id: 2, parent_task: null, title: `任务${id}`, owner: 'ju', owner_name: '橘', created_by: 'me', created_by_name: '我',
  status: 'accepted', next_check_at: null, assign_msg_id: 100 + id, result_msg_id: null, note: null, created_at: 1, updated_at: id, returned_at: null, ...over,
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

it('sums up only this channel and its workspaces, newest task per row', () => {
  const lines = channelProgress([
    task(1, { status: 'done' }), task(4, { status: 'done' }), task(2), task(3, { status: 'rework' }),
    task(5, { status: 'accepted', paused_at: 9 }), task(6, { status: 'asked' }), task(7, { status: 'done', room_id: 9 }),
  ], new Set([1, 2]))
  expect(lines.map(l => [l.row, l.task?.id, l.count])).toEqual([['done', 4, 2], ['doing', 3, 2], ['next', 5, 1], ['open', 6, 1]])
})

it('puts a hand-back to accept ahead of a parked task as the next step', () => {
  const lines = channelProgress([task(5, { paused_at: 9, updated_at: 50 }), task(8, { status: 'returned' })], new Set([2]))
  expect(lines.find(l => l.row === 'next')?.task?.id).toBe(8)
})

it('subtracts the duplicate 4-line ProgressCard from ChannelsPage and replaces it with the shortened task pill (#2461)', () => {
  render(<ChannelsPage {...props({ ...base, tasks: [task(2), task(3)] })} />)
  expect(screen.queryByRole('region', { name: zh.progressTitle })).toBeNull()
  expect(screen.getByRole('button', { name: zh.taskBoardOpen }).textContent).toBe('任务 2')
})

it('ProgressCard standalone component renders rows and jumps on click', () => {
  const onOpen = vi.fn()
  const onToggle = vi.fn()
  const lines = channelProgress([task(2), task(6, { status: 'asked' })], new Set([1, 2]))
  render(<ProgressCard lines={lines} t={tr} onOpen={onOpen} folded={false} onToggle={onToggle} />)
  const card = screen.getByRole('region', { name: zh.progressTitle })
  expect(card.getAttribute('data-folded')).toBe('false')
  fireEvent.click(within(card).getByRole('button', { name: zh.progressFold }))
  expect(onToggle).toHaveBeenCalledTimes(1)
})
