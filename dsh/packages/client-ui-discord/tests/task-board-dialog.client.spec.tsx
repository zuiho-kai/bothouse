// @vitest-environment jsdom
// #2736: one task board — rows grouped by what they need, finished ones folded; a click opens the whole row.
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TaskBoard } from '../src/client/TaskBoard.tsx'
import type { ChannelTask } from '../src/client/channel-source.ts'
import { en, zh } from '../src/client/locales.ts'
import type { T } from '../src/client/task-board.ts'

afterEach(cleanup)

it('keeps all Chinese and English locale keys present and nonempty', () => {
  expect(Object.keys(en).sort()).toEqual(Object.keys(zh).sort())
  for (const key of Object.keys(zh) as (keyof typeof zh)[]) {
    expect(zh[key].trim().length, key).toBeGreaterThan(0)
    expect(en[key].trim().length, key).toBeGreaterThan(0)
  }
})
const rooms = [{ id: 1, name: 'General', kind: 'chat' as const }, { id: 10, name: 'Workspace 1', kind: 'workspace' as const, parent_id: 1 }]
const members = [{ id: 'a', name: 'Alice', kind: 'bot' as const, online: true, avatar: 'orange' }]
const task = (id: number, extra: Partial<ChannelTask> = {}): ChannelTask => ({
  id, room_id: 1, parent_task: null, title: `Task ${id}`, owner: 'a', owner_name: 'Alice',
  created_by: 'a', created_by_name: 'Alice', status: 'accepted', next_check_at: null,
  assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at: 2, returned_at: null, ...extra,
})
for (const [lang, dict] of [['zh', zh], ['en', en]] as const) {
  const t = ((key: keyof typeof zh, values?: Record<string, unknown>) => Object.entries(values ?? {})
    .reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), String(dict[key]))) as T
  const base = { rooms, members, roomId: 1, t, onOpenRoom: vi.fn(), onClose: vi.fn() }
  describe(`task board (${lang})`, () => {
    it('shows every open task at once under its group, and the finished ones on a click', () => {
      const { container } = render(<TaskBoard {...base} tasks={[task(1), task(2, { status: 'failed' }), task(3, { status: 'asked' }), task(4, { paused_at: 5 }), task(5, { status: 'done' })]} />)
      const shown = () => [...container.querySelectorAll('[data-task-id]')].map(node => [Number(node.getAttribute('data-task-id')), node.getAttribute('data-group')])
      expect(shown()).toEqual([[2, 'stuck'], [3, 'decide'], [1, 'working'], [4, 'parked']])
      fireEvent.click(screen.getByRole('button', { name: new RegExp(dict.taskGroupDone) }))
      expect(shown().at(-1)).toEqual([5, 'done'])
    })
    it('a row says who, how far and where; opened, it jumps to its workspace', () => {
      const onOpenRoom = vi.fn()
      const { container } = render(<TaskBoard {...base} onOpenRoom={onOpenRoom} tasks={[task(7, { room_id: 10, progress: 'half way', note: '3 min ago' })]} />)
      const row = container.querySelector<HTMLElement>('[data-task-id="7"]')!
      expect(row.querySelector('img')?.getAttribute('src')).toContain('orange')
      for (const text of ['Task 7', 'half way', 'Alice · Workspace 1 · 3 min ago']) expect(within(row).getByText(text)).toBeTruthy()
      const main = within(row).getByRole('button')
      expect(main.getAttribute('aria-expanded')).toBe('false')
      fireEvent.click(main)
      fireEvent.click(within(row).getByRole('button', { name: t('taskOpenRoom', { room: 'Workspace 1' }) }))
      expect(onOpenRoom).toHaveBeenCalledWith(10)
    })
    it('says so when there is no task, and closes with ×', () => {
      const onClose = vi.fn()
      render(<TaskBoard {...base} onClose={onClose} tasks={[]} />)
      expect(screen.getByText(dict.taskBoardEmpty)).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: dict.taskBoardClose }))
      expect(onClose).toHaveBeenCalledOnce()
    })
  })
}
