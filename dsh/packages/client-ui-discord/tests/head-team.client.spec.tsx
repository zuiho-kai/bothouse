// @vitest-environment jsdom
// #125 & #2461: topbar avatar pill is the single home for channel busy state and primary role (★).
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { HEAD_TEAM_MAX, headTeam } from '../src/client/HeadTeam.tsx'
import type { ChannelMember, ChannelSnapshot, ChannelTask } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear() })

const tr = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))
const task = (id: number, owner: string, over: Partial<ChannelTask> = {}): ChannelTask => ({
  id, room_id: 2, parent_task: null, title: `任务${id}`, owner, owner_name: owner, created_by: 'me', created_by_name: '我',
  status: 'accepted', next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at: id, returned_at: null, ...over,
})
const bot = (id: string, over: Partial<ChannelMember> = {}): ChannelMember => ({ id, name: id, kind: 'bot', online: true, ...over })
const members = [bot('lead'), bot('a'), bot('b'), bot('c', { error: '429' }), bot('d', { online: false }), { id: 'me', name: '我', kind: 'human', online: true } as ChannelMember]
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: '工作区1', kind: 'workspace', parent_id: 1 }, { id: 9, name: 'other', kind: 'chat' }], roomId: 1,
  members, thinking: { 2: ['b'] }, leadId: 'lead', effectiveLeadId: 'lead', messages: [], tasks: [task(7, 'a'), task(8, 'b', { room_id: 9 })],
}
function props(state: ChannelSnapshot): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    t: tr,
  } as unknown as ChannelsPageProps
}
const team = () => screen.getByRole('group', { name: zh.headTeam })

it('derives busy/idle/error/offline from this channel only, placing lead first and excluding humans', () => {
  const rooms = new Set([1, 2])
  const got = headTeam(members, 'lead', [task(7, 'a'), task(9, 'a', { paused_at: 5 }), task(8, 'b', { room_id: 9 })], { 2: ['b'] }, rooms)
  expect(got.map(m => [m.member.id, m.isLead, m.state, m.task?.id, m.replying])).toEqual([
    ['lead', true, 'idle', undefined, false],
    ['a', false, 'busy', 7, false],
    ['b', false, 'busy', undefined, true],
    ['c', false, 'error', undefined, false],
    ['d', false, 'offline', undefined, false],
  ])
  expect(headTeam([bot('x')], null, [task(8, 'x', { room_id: 9 })], {}, rooms)[0]?.state).toBe('idle')
})

it('shows the primary role ★ and each teammate state in the title bar', () => {
  render(<ChannelsPage {...props(base)} />)
  const lead = within(team()).getByRole('button', { name: `lead · ${zh.leadPinned} · ${zh.mateIdle}` })
  expect(lead.dataset.lead).toBe('true')
  const a = within(team()).getByRole('button', { name: `a · ${zh.mateBusy} · ${tr('mateTask', { id: 7, title: '任务7' })}` })
  expect(a.dataset.state).toBe('busy')
  expect(within(team()).getByRole('button', { name: `b · ${zh.mateBusy} · ${zh.mateReplying}` }).dataset.state).toBe('busy')
  expect(within(team()).getByRole('button', { name: `c · ${zh.mateError}` }).dataset.state).toBe('error')
  expect(within(team()).getByRole('button', { name: `d · ${zh.mateOffline}` }).dataset.state).toBe('offline')
})

it('caps the portraits and folds the rest into +n', () => {
  const many = [bot('lead'), ...Array.from({ length: HEAD_TEAM_MAX + 1 }, (_, i) => bot(`m${i}`))]
  render(<ChannelsPage {...props({ ...base, members: many, tasks: [], thinking: {} })} />)
  expect(within(team()).getAllByRole('button').length).toBe(HEAD_TEAM_MAX + 1)
  expect(within(team()).getByRole('button', { name: tr('headTeamMore', { count: 2 }) }).textContent).toBe('+2')
})

// User 12-11 (「类似discord」): a title-bar avatar opens the member card under it; the same avatar or Esc closes it.
it('opens the member card under a title-bar avatar; the avatar again closes it', () => {
  render(<ChannelsPage {...props(base)} />)
  const a = within(team()).getAllByRole('button')[1]!
  fireEvent.click(a)
  const card = screen.getByRole('dialog', { name: tr('memberCard', { name: 'a' }) })
  expect(a.getAttribute('aria-expanded')).toBe('true')
  expect(within(card).getByText('#7 任务7')).toBeTruthy()
  fireEvent.click(a)
  expect(screen.queryByRole('dialog', { name: tr('memberCard', { name: 'a' }) })).toBeNull()
  fireEvent.click(a)
  fireEvent.keyDown(screen.getByRole('dialog', { name: tr('memberCard', { name: 'a' }) }), { key: 'Escape' })
  expect(screen.queryByRole('dialog', { name: tr('memberCard', { name: 'a' }) })).toBeNull()
})

it('opens the card on narrow screens too, and 「+N」 opens the member drawer', () => {
  vi.stubGlobal('matchMedia', (media: string) => ({ media, matches: media === '(max-width: 900px)', addEventListener: () => {}, removeEventListener: () => {} }))
  const many = [bot('lead'), ...Array.from({ length: HEAD_TEAM_MAX + 1 }, (_, i) => bot(`m${i}`))]
  render(<ChannelsPage {...props({ ...base, members: many, tasks: [], thinking: {} })} />)
  fireEvent.click(within(team()).getAllByRole('button')[0]!)
  expect(screen.getByRole('dialog', { name: tr('memberCard', { name: 'lead' }) })).toBeTruthy()
  fireEvent.click(within(team()).getByRole('button', { name: tr('headTeamMore', { count: 2 }) }))
  expect(screen.getByRole('dialog', { name: zh.activityPanel })).toBeTruthy()
})

it('#1798 a member whose CLI is not logged in says 需登录 with ! badge and how to log in', () => {
  const hint = '在终端运行 codex login，按提示登录一次'
  render(<ChannelsPage {...props({ ...base, members: [bot('lead'), bot('cx', { online: false, login: hint })], tasks: [], thinking: {} })} />)
  const cxBtn = within(team()).getByRole('button', { name: `cx · ${zh.needsLogin}：${hint}` })
  expect(cxBtn.dataset.state).toBe('login')
  fireEvent.click(cxBtn)
  const status = within(screen.getByRole('dialog', { name: tr('memberCard', { name: 'cx' }) })).getByText(zh.needsLogin)
  expect(status.getAttribute('title')).toBe(hint)
  expect(status.dataset.state).toBe('login')
})
