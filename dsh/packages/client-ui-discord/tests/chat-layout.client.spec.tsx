// @vitest-environment jsdom
// #113: where messages and cards sit — grouped runs, system dividers, inline failures,
// the permission tray above the composer, and the activity column.
import { cleanup, fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ChannelsPage, cardRole, continues, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import type { ChannelMessage, ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'
import css from '../src/client/ChannelsPage.module.css'

afterEach(() => { cleanup(); localStorage.clear() }) // #3085: the side-panel choice persists in localStorage

const msg = (id: number, over: Partial<ChannelMessage> = {}): ChannelMessage => ({
  id, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: `m${id}`, created_at: id * 10, card: null, from_turn: null, ...over,
})
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: '工作区1', kind: 'workspace', parent_id: 1 }], roomId: 1,
  members: [{ id: 'ju', name: '橘', kind: 'bot', online: true }, { id: 'ds', name: '鲸', kind: 'dsh', online: true }], thinking: {},
  leadId: 'ju', effectiveLeadId: 'ju', messages: [],
}
function props(state: ChannelSnapshot, over: Partial<ChannelsPageProps> = {}): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    t: (key: keyof typeof zh, values?: Record<string, unknown>) => Object.entries(values ?? {})
      .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key])),
    ...over,
  } as unknown as ChannelsPageProps
}

it('classifies cards by where they sit', () => {
  expect(cardRole(undefined)).toBe('none')
  expect(cardRole({ title: 'a · 处理中', state: 'running', steps: 2 })).toBe('progress')
  expect(cardRole({ title: 'job', state: 'running' })).toBe('progress')
  expect(cardRole({ title: '成员出错', state: 'failed', action: 'configure-model' })).toBe('failure')
  expect(cardRole({ kind: 'permission', state: 'pending' })).toBe('permission')
  expect(cardRole({ kind: 'task', task_id: 1 })).toBe('task')
  expect(cardRole({ title: 'approval' })).toBe('other')
})

it('groups a run of one author within five minutes, but not across a reply, a system line or a gap', () => {
  expect(continues(msg(1), msg(2))).toBe(true)
  expect(continues(msg(1), msg(2, { card: JSON.stringify({ title: 'x', state: 'running', steps: 1 }) }))).toBe(true)
  expect(continues(msg(1), msg(2, { author: 'ds', name: '鲸' }))).toBe(false)
  expect(continues(msg(1), msg(2, { reply_to: { id: 1, author_kind: 'role', author: 'ju', name: '橘', text: 'x' } }))).toBe(false)
  expect(continues(msg(1, { author_kind: 'system', author: 'system' }), msg(2, { author_kind: 'system', author: 'system' }))).toBe(false)
  expect(continues(msg(1), msg(400))).toBe(false)
  expect(continues(msg(1), msg(2, { card: JSON.stringify({ kind: 'permission', state: 'pending' }) }))).toBe(false)
})

it('shows a grouped message without repeating the author, and a system notice as a divider', () => {
  const view = render(<ChannelsPage {...props({ ...base, messages: [msg(1), msg(2), msg(3, { author_kind: 'system', author: 'system', name: '任务提醒', text: '到了检查时间' })] })} />)
  const row = (id: number) => view.container.querySelector(`[data-message-id="${id}"]`) as HTMLElement
  expect(row(1).querySelector(`.${css.author}`)?.textContent).toBe('橘')
  expect(row(2).querySelector(`.${css.author}`)).toBeNull()
  expect(row(2).querySelector('[aria-haspopup="menu"]')).toBeNull()
  expect(within(row(2)).getByText('m2')).toBeTruthy()
  expect(row(3).getAttribute('role')).toBe('note')
  expect(within(row(3)).queryByText('任务提醒')).toBeNull()
})

it('shows a member failure as an inline bar with retry', () => {
  const retryMessage = vi.fn(async () => {})
  const card = JSON.stringify({ title: '成员出错', state: 'failed', action: 'configure-model' })
  const view = render(<ChannelsPage {...props({ ...base, messages: [msg(1, { author_kind: 'system', author: 'system', name: 'system', text: '中转站返回 429', card })] }, { retryMessage })} />)
  const bar = view.container.querySelector('[data-message-id="1"]') as HTMLElement
  expect(bar.getAttribute('role')).toBe('alert')
  fireEvent.click(within(bar).getByRole('button', { name: zh.retry }))
  expect(retryMessage).toHaveBeenCalledWith(1)
})

const PROMPT = '⚠️ **权限请求**\n\nAgent 请求使用 **Bash**：\n\n```\nrm -rf /tmp/demo\n```'

it('shows a pending permission request once, above the composer, and its outcome in the log', () => {
  const decidePermission = vi.fn(async () => {})
  const card = JSON.stringify({ kind: 'permission', title: '权限请求', state: 'pending', actions: [{ decision: 'allow', label: '允许' }, { decision: 'deny', label: '拒绝' }] })
  const view = render(<ChannelsPage {...props({ ...base, messages: [msg(1, { text: PROMPT, card })] }, { decidePermission })} />)
  // Pending: nothing of it in the log, one card in the tray.
  expect(view.container.querySelectorAll(`.${css.permCard}`).length).toBe(1)
  expect(within(screen.getByRole('log')).queryByText('rm -rf /tmp/demo')).toBeNull()
  const tray = screen.getByRole('region', { name: zh.permTray.replace('{count}', '1') })
  expect(tray.compareDocumentPosition(screen.getByRole('combobox')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  // One title (who, which tool), the command, the buttons after the command.
  const title = within(tray).getByText(zh.permTitle.replace('{name}', '橘').replace('{tool}', 'Bash'))
  expect(within(tray).queryByText('权限请求')).toBeNull()
  const command = within(tray).getByText('rm -rf /tmp/demo')
  const allow = within(tray).getByRole('button', { name: zh.permAllowOnce })
  expect(title.compareDocumentPosition(command) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(command.compareDocumentPosition(allow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(allow.closest(`.${css.permActions}`)!.previousElementSibling).toBe(command)
  fireEvent.click(allow)
  expect(decidePermission).toHaveBeenCalledWith(1, 'allow')
  // Decided: the tray goes away and the log keeps the request with its outcome.
  view.rerender(<ChannelsPage {...props({ ...base, messages: [msg(1, { text: PROMPT, card: JSON.stringify({ kind: 'permission', state: 'allowed', actions: [] }) })] }, { decidePermission })} />)
  expect(screen.queryByRole('region', { name: zh.permTray.replace('{count}', '1') })).toBeNull()
  const log = screen.getByRole('log')
  expect(view.container.querySelectorAll(`.${css.permCard}`).length).toBe(1)
  expect(within(log).getByRole('status').textContent).toBe(zh.permAllowed)
  expect(within(log).getByText('rm -rf /tmp/demo')).toBeTruthy()
  expect(within(log).queryByRole('button', { name: zh.permAllowOnce })).toBeNull()
})

it('keeps a request it cannot parse as written, under the asker\'s name', () => {
  const card = JSON.stringify({ kind: 'permission', state: 'pending', actions: [{ decision: 'allow', label: '允许' }] })
  render(<ChannelsPage {...props({ ...base, messages: [msg(1, { text: '想运行 rm', card })] })} />)
  const tray = screen.getByRole('region', { name: zh.permTray.replace('{count}', '1') })
  expect(within(tray).getByText(zh.permAsks.replace('{name}', '橘'))).toBeTruthy()
  expect(within(tray).getByText('想运行 rm')).toBeTruthy()
})

it('puts the buttons in one row: allow once solid, the rest outlined, deny last', () => {
  const decidePermission = vi.fn(async () => {})
  const card = JSON.stringify({ kind: 'permission', state: 'pending', actions: [{ decision: 'allow', label: '允许' }, { decision: 'deny', label: '拒绝' }, { decision: 'allow_all', label: '一直允许' }] })
  render(<ChannelsPage {...props({ ...base, messages: [msg(1, { text: PROMPT, card })] }, { decidePermission })} />)
  const tray = screen.getByRole('region', { name: zh.permTray.replace('{count}', '1') })
  const buttons = within(tray).getAllByRole('button').filter(b => b.closest(`.${css.permActions}`) !== null)
  expect(buttons.map(b => b.textContent)).toEqual([zh.permAllowOnce, zh.permAllowSession, '拒绝'])
  expect(buttons.map(b => b.className)).toEqual([css.primaryButton, css.secondaryButton, css.secondaryButton])
  expect(within(tray).queryByText('一直允许')).toBeNull()
  fireEvent.click(buttons[1]!)
  expect(decidePermission).toHaveBeenCalledWith(1, 'allow_all')
})

it('offers "stop asking in this channel" between always-allow and deny, and sends allow_channel (#2841)', () => {
  const decidePermission = vi.fn(async () => {})
  const card = JSON.stringify({ kind: 'permission', state: 'pending', actions: ['allow', 'allow_all', 'allow_channel', 'deny'].map(decision => ({ decision, label: decision })) })
  render(<ChannelsPage {...props({ ...base, messages: [msg(1, { text: PROMPT, card })] }, { decidePermission })} />)
  const tray = screen.getByRole('region', { name: zh.permTray.replace('{count}', '1') })
  const buttons = within(tray).getAllByRole('button').filter(b => b.closest(`.${css.permActions}`) !== null)
  expect(buttons.map(b => b.textContent)).toEqual([zh.permAllowOnce, zh.permAllowSession, zh.permAllowChannel, expect.any(String)])
  fireEvent.click(buttons[2]!)
  expect(decidePermission).toHaveBeenCalledWith(1, 'allow_channel')
})

it('shows who is at work in the topbar avatar pill (including lead ★) without duplicate left/right busy lists (#2461)', () => {
  render(<ChannelsPage {...props({ ...base, thinking: { 2: ['ds'] } })} />)
  // Duplicate left-rail leadCard and right-drawer activityNow are removed by subtraction.
  expect(screen.queryByRole('region', { name: zh.activityNow })).toBeNull()
  expect(screen.queryByRole('group', { name: zh.leadCard })).toBeNull()
  const avatars = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')
  // Lead sits first with data-lead, teammate '鲸' reflects busy in workspace 1.
  expect(avatars[0]!.getAttribute('data-lead')).toBe('true')
  expect(avatars[0]!.getAttribute('aria-label')).toContain('橘')
  expect(avatars[1]!.getAttribute('data-state')).toBe('busy')
  expect(avatars[1]!.getAttribute('aria-label')).toContain('鲸')
  expect(screen.getByRole('button', { name: '工作区1' })).toBeTruthy()
})

it('leaves a task parked by the hourly wrap-up out of the busy marks, like the board (paused_at)', () => {
  const task = (id: number, over: Partial<ChannelTask> = {}): ChannelTask => ({
    id, room_id: 2, parent_task: null, title: `任务${id}`, owner: 'ds', owner_name: '鲸', created_by: 'ju', created_by_name: '橘',
    status: 'accepted', next_check_at: null, assign_msg_id: null, result_msg_id: null, created_at: 1, updated_at: 1, paused_at: null, ...over,
  } as ChannelTask)
  const view = render(<ChannelsPage {...props({ ...base, tasks: [task(7, { paused_at: 100 })] })} />)
  expect(screen.queryByRole('region', { name: zh.activityNow })).toBeNull()
  // 12-11: a compact member row is avatar + name + a presence dot carrying the state.
  const row = (name: string) => within(screen.getByRole('complementary', { name: zh.activityPanel })).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', name) }).querySelector('[data-status]')
  expect(row('鲸')?.getAttribute('data-status')).toBe('online')
  // Resumed (paused_at cleared): single-source busy updates both topbar avatar and member drawer card.
  view.rerender(<ChannelsPage {...props({ ...base, tasks: [task(7)] })} />)
  expect(row('鲸')?.getAttribute('data-status')).toBe('busy')
  const dsAvatar = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button').find(b => b.getAttribute('aria-label')?.startsWith('鲸'))!
  expect(dsAvatar.getAttribute('data-state')).toBe('busy')
  fireEvent.click(dsAvatar)
  expect(within(screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', '鲸') })).getByText('#7 任务7')).toBeTruthy()
})

describe('live header integration (#113, #2461)', () => {
  it('marks the channel\'s own lead with ★ first in the topbar avatar pill, scoped to this channel\'s workspaces', () => {
    const view = render(<ChannelsPage {...props({ ...base, rooms: [{ ...base.rooms[0], lead_id: 'ds', effective_lead_id: 'ds' }, base.rooms[1]], thinking: { 2: ['ds'] } })} />)
    const first = () => within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')[0]!
    expect(first().getAttribute('data-lead')).toBe('true')
    expect(first().getAttribute('aria-label')).toContain('鲸')
    expect(first().getAttribute('data-state')).toBe('busy')
    view.rerender(<ChannelsPage {...props({ ...base, rooms: [{ ...base.rooms[0], lead_id: 'ds', effective_lead_id: 'ds' }, base.rooms[1]], thinking: { 9: ['ds'] } })} />)
    expect(first().getAttribute('data-state')).toBe('idle')
  })

  it('a room without its own lead marks the global lead with ★ in the topbar', () => {
    render(<ChannelsPage {...props({ ...base, rooms: [{ ...base.rooms[0], lead_id: null, effective_lead_id: null }] })} />)
    const first = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')[0]!
    expect(first.getAttribute('data-lead')).toBe('true')
    expect(first.getAttribute('aria-label')).toContain('橘')
  })

  it('opens channel settings directly when clicking the room title dropdown (#general ▾)', () => {
    render(<ChannelsPage {...props({ ...base, leadId: null, effectiveLeadId: null, rooms: [{ ...base.rooms[0], lead_id: null, effective_lead_id: null }] })} />)
    const avatars = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')
    expect(avatars.every(b => b.getAttribute('data-lead') === null)).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    expect(screen.getByRole('combobox', { name: zh.channelLead })).toBeTruthy()
  })

  it('names the task the lead is on in both the topbar avatar tooltip and the right member hero card', () => {
    const task = (id: number, over: Record<string, unknown>) => ({ id, room_id: 2, parent_task: null, title: `任务${id}`, owner: 'ju', owner_name: '橘', created_by: 'me', created_by_name: '我', status: 'accepted', next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at: id, returned_at: null, ...over })
    render(<ChannelsPage {...props({ ...base, thinking: { 2: ['ju'] }, tasks: [task(1, {}), task(2, { status: 'returned' }), task(3, { paused_at: 5 }), task(4, { room_id: 99 })] } as ChannelSnapshot)} />)
    const leadBtn = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')[0]!
    expect(leadBtn.getAttribute('aria-label')).toContain('#1 任务1')
    fireEvent.click(leadBtn)
    expect(screen.getByText('任务1')).toBeTruthy()
  })

  it.each([
    { online: false, error: undefined, state: 'offline' },
    { online: true, error: 'unavailable', state: 'error' },
  ])('keeps a primary role state truthful in the topbar avatar pill: $state', ({ online, error, state }) => {
    render(<ChannelsPage {...props({ ...base, members: [{ ...base.members[0], online, error }] })} />)
    const leadBtn = within(screen.getByRole('group', { name: zh.headTeam })).getAllByRole('button')[0]!
    expect(leadBtn.getAttribute('data-state')).toBe(state)
  })

  // 12-11: the members now sit compactly in the right column by default (under the board when it is open).
  it('keeps the shortened task pill available in the header while the right column shows the members, without a redundant right-sidebar toggle button', () => {
    const view = render(<ChannelsPage {...props(base)} />)
    expect(view.container.firstElementChild?.classList.contains(css.membersHidden)).toBe(false)
    expect(screen.queryByRole('button', { name: zh.expandMembers })).toBeNull()
    const board = screen.getByRole('button', { name: zh.taskBoardOpen })
    expect(view.container.querySelector('header')?.contains(board)).toBe(true)
    fireEvent.click(board)
    fireEvent.click(board)
    expect(view.container.firstElementChild?.classList.contains(css.membersHidden)).toBe(false)
  })
})

describe('mobile drawer focus lifecycle (#117)', () => {
  beforeEach(() => {
    // jsdom has no layout; browser regressions separately check real visibility.
    vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList)
  })
  afterEach(() => { vi.restoreAllMocks() })

  it.each(['rooms', 'members'] as const)('takes focus, traps Tab and restores the %s opener on Escape', kind => {
    const view = render(<ChannelsPage {...props(base)} />)
    const opener = screen.getByRole('button', { name: kind === 'rooms' ? zh.showRooms : zh.showMembers })
    fireEvent.click(opener)
    const drawer = screen.getByRole('dialog', { name: kind === 'rooms' ? zh.rooms : zh.activityPanel })
    expect(drawer.contains(document.activeElement)).toBe(true)
    expect(view.container.querySelector('section')?.inert).toBe(true)
    const controls = Array.from(drawer.querySelectorAll<HTMLElement>('button:not(:disabled)'))
    controls[controls.length - 1]?.focus()
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Tab' })
    expect(document.activeElement).toBe(controls[0])
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(controls[controls.length - 1])
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.activeElement).toBe(opener)
    expect(view.container.querySelector('section')?.inert).toBeFalsy()
  })

  it('restores the room opener after selecting a room or pressing the backdrop', () => {
    const selectRoom = vi.fn()
    render(<ChannelsPage {...props(base, { selectRoom })} />)
    const opener = screen.getByRole('button', { name: zh.showRooms })
    fireEvent.click(opener)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'general' }))
    expect(selectRoom).toHaveBeenCalledWith(1)
    expect(document.activeElement).toBe(opener)
    fireEvent.click(opener)
    fireEvent.click(screen.getByRole('button', { name: zh.closeDrawer }))
    expect(document.activeElement).toBe(opener)
  })

  it('returns to the activity opener when a settings dialog closes after the drawer', () => {
    render(<ChannelsPage {...props(base)} />)
    const opener = screen.getByRole('button', { name: zh.showMembers })
    fireEvent.click(opener)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: zh.channelSettings }))
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    expect(document.activeElement).toBe(opener)
  })
})

it.each(['Escape', 'Enter'])('returns to the recreated edit button after %s', async key => {
  const editMessage = vi.fn(async () => {})
  render(<ChannelsPage {...props({ ...base, messages: [msg(1, { author_kind: 'user', author: 'owner', name: '我' })] }, { editMessage })} />)
  fireEvent.click(screen.getByRole('button', { name: zh.messageEdit }))
  const editor = screen.getByRole('textbox', { name: zh.messageEdit })
  fireEvent.change(editor, { target: { value: 'changed' } })
  fireEvent.keyDown(editor, { key })
  await waitFor(() => { expect(document.activeElement).toBe(screen.getByRole('button', { name: zh.messageEdit })) })
  expect(editMessage).toHaveBeenCalledTimes(key === 'Enter' ? 1 : 0)
})
