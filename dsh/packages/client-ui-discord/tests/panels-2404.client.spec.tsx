// @vitest-environment jsdom
// #2404 & #2461: quota bars, State A persistent bottom quota micro-bar, join requests merged into DecideTray,
// and standalone panel helpers.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { withDesktopRail } from '../src/client/DesktopRailShell.tsx'
import { resetSchemeCache } from '../src/client/scheme.ts'
import { ServiceError, type ChannelSnapshot, type CliAccounts } from '../src/client/channel-source.ts'
import { AccountsCard } from '../src/client/panels/AccountsCard.tsx'
import { GearMenu, INBOX_POLL_MS } from '../src/client/panels/GearMenu.tsx'
import { fmtLeft, QuotaSection } from '../src/client/panels/MemberQuota.tsx'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup(); vi.useRealTimers() })

it.each([null, { windows: [] }, { windows: [{ name: 'unmeasured' }] }])('missing quota never reports sufficient in the bottom bar: %j', async quota => {
  render(<ChannelsPage {...props(base, { memberQuota: vi.fn(async () => quota) })} />)
  const footer = screen.getByRole('contentinfo', { name: zh.quotaTitle })
  await waitFor(() => expect(footer.textContent).toContain('未知'))
  expect(footer.textContent).not.toMatch(/充足|OK/)
  expect(within(footer).queryAllByRole('meter')).toHaveLength(0)
})


const tr = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }], roomId: 1,
  members: [
    { id: 'owner', name: '我', kind: 'human', online: true },
    { id: 'ju', name: '橘', kind: 'bot', online: true },
    { id: 'cx', name: 'Codex', kind: 'dsh', cli: 'codex', online: true, editable: true },
  ],
  thinking: {}, leadId: 'ju', effectiveLeadId: 'ju', messages: [], local: true, me: 'owner', accountsTick: 1,
}
const ACCOUNTS: CliAccounts[] = [{ cli: 'codex', label: 'Codex', accounts: [{ id: 'a1', email: 'a@x.dev' }], active: null }]
function props(state: ChannelSnapshot, over: Partial<ChannelsPageProps> = {}): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    listAccounts: vi.fn(async () => ACCOUNTS), selectAccount: vi.fn(async () => {}), addAccount: vi.fn(async () => {}),
    memberQuota: vi.fn(async (id: string) => id === 'cx'
      ? ({ windows: [{ name: '5 小时窗口', remaining_percent: 18, reset_after_seconds: 2520 }, { name: '7 天累计窗口', remaining_percent: 61 }] })
      : ({ windows: [{ name: '5 小时窗口', remaining_percent: 62, reset_after_seconds: 5400 }] })),
    decideJoin: vi.fn(async () => {}), inboxCount: vi.fn(async () => 3),
    listModels: vi.fn(async () => []), listClis: vi.fn(async () => []),
    t: tr, ...over,
  } as unknown as ChannelsPageProps
}

it('quota times and bars read as the old page', () => {
  expect(fmtLeft(30, tr)).toBe(tr('quotaMinutes', { m: 1 }))
  expect(fmtLeft(5400, tr)).toBe(tr('quotaHoursMinutes', { h: 1, m: 30 }))
  expect(fmtLeft(7200, tr)).toBe(tr('quotaHours', { h: 2 }))
  expect(fmtLeft(86400 + 3600 * 3, tr)).toBe(tr('quotaDaysHours', { d: 1, h: 3 }))
  render(<QuotaSection cli="codex" quota={{ windows: [{ name: 'a', remaining_percent: 10 }, { name: 'b', used_percent: 60 }, { name: 'c', remaining_percent: 80 }] }} t={tr} />)
  expect(screen.getAllByRole('meter').map(m => [m.getAttribute('aria-valuenow'), m.dataset.level])).toEqual([['10', 'low'], ['40', 'mid'], ['80', 'ok']])
  cleanup()
  const { container } = render(<QuotaSection cli="gemini" quota={null} t={tr} />)
  expect(container.textContent).toBe('')
})

it('State A bottom quota bar sorts low-quota roles first, excludes connection/busy/model noise, and shows dual-window popover on hover (#2461)', async () => {
  const p = props(base)
  render(<ChannelsPage {...p} />)
  const footer = screen.getByRole('contentinfo', { name: zh.quotaTitle })
  await waitFor(() => {
    const chips = within(footer).getAllByRole('button')
    expect(chips[0]?.textContent).toContain('Codex')
    expect(chips[0]?.textContent).toContain('18%')
    expect(chips[1]?.textContent).toContain('橘')
    expect(chips[1]?.textContent).toContain('62%')
  })
  // State A exclusions: no collapse button, no connection words, no busy/idle words.
  expect(footer.textContent).not.toContain(zh.statusConnected)
  expect(footer.textContent).not.toContain(zh.statusWorking)
  expect(footer.textContent).not.toContain('收起')
  // Hover opens dual-window detail popover above the bar.
  fireEvent.mouseEnter(within(footer).getAllByRole('button')[0]!)
  const pop = await screen.findByRole('dialog', { name: tr('quotaOf', { name: 'Codex' }) })
  expect(within(pop).getByText('5 小时窗口')).toBeTruthy()
  expect(within(pop).getByText('7 天累计窗口')).toBeTruthy()
})

it('AccountsCard standalone component lists CLIs, switches, and asks before adding a login', async () => {
  const selectAccount = vi.fn(async () => {})
  const addAccount = vi.fn(async () => {})
  render(<AccountsCard listAccounts={async () => ACCOUNTS} selectAccount={selectAccount} addAccount={addAccount} roomId={1} tick={1} memberCount={2} t={tr} />)
  const card = await screen.findByRole('region', { name: zh.acctTitle })
  const select = within(card).getByLabelText('Codex')
  fireEvent.change(select, { target: { value: 'a1' } })
  await waitFor(() => { expect(selectAccount).toHaveBeenCalledWith('codex', 'a1') })
  expect(await within(card).findByText(zh.acctSwitched)).toBeTruthy()
  fireEvent.click(within(card).getByRole('button', { name: zh.acctAdd }))
  expect(addAccount).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: zh.acctAddOk }))
  await waitFor(() => { expect(addAccount).toHaveBeenCalledWith('codex', 1) })
})

// User 12-11: a member-list row opens the member card; 「…」 → 更多设置 opens the full member dialog.
const memberRow = (name: string): HTMLElement => within(screen.getByRole('complementary', { name: zh.activityPanel })).getByRole('button', { name: tr('memberPanelOpen', { name }) })
const openMemberDialog = (name: string): void => {
  fireEvent.click(memberRow(name))
  fireEvent.click(screen.getByRole('button', { name: zh.memberMore }))
  fireEvent.click(screen.getByRole('menuitem', { name: zh.memberMoreSettings }))
}

// #3083: the rows' 额度 button is gone; the picked member's card shows the quota, and so does the member dialog.
it('the member card shows a member\'s quota (no 额度 button on rows); the member dialog shows it too', async () => {
  const p = props(base)
  render(<ChannelsPage {...p} />)
  expect(screen.queryByRole('button', { name: zh.quotaOpen })).toBeNull()
  fireEvent.click(memberRow('橘'))
  expect((await screen.findAllByText(tr('quotaLeft', { left: 62 }) + tr('quotaReset', { when: tr('quotaHoursMinutes', { h: 1, m: 30 }) }))).length).toBeGreaterThan(0)
  expect(p.memberQuota).toHaveBeenCalledWith('ju')
  openMemberDialog('Codex')
  expect(await screen.findByRole('dialog')).toBeTruthy()
  await waitFor(() => { expect(p.memberQuota).toHaveBeenCalledWith('cx') })
})

it('GearMenu standalone component reads inbox badge now and every minute', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const inboxCount = vi.fn(async () => 3)
  render(<GearMenu inboxCount={inboxCount} onAddMember={vi.fn()} onDispatch={vi.fn()} t={tr} />)
  const gear = await screen.findByRole('button', { name: tr('gearLabelInbox', { count: 3 }) })
  expect(gear.textContent).toBe('3')
  await act(async () => { vi.advanceTimersByTime(INBOX_POLL_MS) })
  expect(inboxCount).toHaveBeenCalledTimes(2)
  fireEvent.click(gear)
  const menu = screen.getByRole('menu')
  expect(within(menu).getByText(zh.gearPlatforms).closest('a')!.getAttribute('href')).toBe('collab/panel/setup')
  fireEvent.keyDown(document, { key: 'Escape' })
  expect(screen.getByRole('menu').getAttribute('data-state')).toBe('closing')
  await act(async () => { vi.advanceTimersByTime(170) })
  expect(screen.queryByRole('menu')).toBeNull()
})

it('join requests merged into DecideTray: 同意 / 不同意 answer the service; a remote page is told only this machine can', async () => {
  const alert = vi.fn()
  vi.stubGlobal('alert', alert)
  const decideJoin = vi.fn(async (_id: string, approve: boolean) => { if (!approve) throw new ServiceError(403, 'forbidden') })
  render(<ChannelsPage {...props({ ...base, joins: [{ id: 'j1', name: '小明' }] }, { decideJoin })} />)
  const tray = screen.getByRole('region', { name: zh.decideTray })
  expect(within(tray).getByText(tr('joinAsk', { name: '小明' }))).toBeTruthy()
  fireEvent.click(within(tray).getByRole('button', { name: zh.joinYes }))
  expect(decideJoin).toHaveBeenCalledWith('j1', true)
  await waitFor(() => { expect((within(tray).getByRole('button', { name: zh.joinNo }) as HTMLButtonElement).disabled).toBe(true) })
  cleanup()
  render(<ChannelsPage {...props({ ...base, joins: [{ id: 'j2', name: '小红' }] }, { decideJoin })} />)
  fireEvent.click(screen.getByRole('button', { name: zh.joinNo }))
  await waitFor(() => { expect(screen.getByRole('alert').textContent).toBe(zh.joinLocalOnly) })
  expect(alert).not.toHaveBeenCalled()
  vi.unstubAllGlobals()
})

it('friends show among the people; a friend\'s page has no settings, quota, accounts, devices or joins', async () => {
  const guests = [{ id: 'g1', name: '小明', kind: 'human' as const, online: true }]
  render(<ChannelsPage {...props({ ...base, guests })} />)
  expect(screen.getByText('小明')).toBeTruthy()
  cleanup()
  const p = props({ ...base, guest: true, me: 'g1', guests, joins: [{ id: 'j1', name: '小红' }] })
  render(<ChannelsPage {...p} />)
  expect(screen.getByText(tr('guestMe', { name: '小明' }))).toBeTruthy()
  expect(screen.getByText(zh.guestOwner)).toBeTruthy()
  for (const gone of [zh.channelSettings, zh.devicesLink, zh.quotaOpen, zh.joinYes]) expect(screen.queryByText(gone)).toBeNull()
  expect(screen.queryByRole('button', { name: zh.gearLabel })).toBeNull()
  expect(screen.queryByRole('region', { name: zh.acctTitle })).toBeNull()
  expect(p.listAccounts).not.toHaveBeenCalled()
  expect(p.inboxCount).not.toHaveBeenCalled()
})

it('shows 44px Desktop-synced rail and AccountsCard in !desktopEmbed and hides them in ?embed=desktop', async () => {
  const BotHousePage = withDesktopRail(ChannelsPage)
  window.history.replaceState(null, '', '/')
  try {
    render(<BotHousePage {...props(base)} />)
    expect(screen.getByTestId('dsh-desktop-shell')).toBeTruthy()
    for (const key of ['channels', 'inbox', 'tasks', 'team', 'memory', 'devices', 'settings']) {
      expect(screen.getByTestId(`desktop-nav-${key}`)).toBeTruthy()
    }
    expect((await screen.findByTestId('desktop-inbox-badge')).textContent).toBe('3')
    expect(screen.queryByRole('button', { name: tr('gearLabelInbox', { count: 3 }) })).toBeNull()
    expect(screen.queryByRole('link', { name: zh.devicesLink })).toBeNull()
    expect(screen.queryByRole('button', { name: zh.schemeToLight })).toBeNull()
    expect(await screen.findByRole('region', { name: zh.acctTitle })).toBeTruthy()

    // Clicking a 44px rail entry opens the corresponding embedded panel frame and keeps quota bar visible
    fireEvent.click(screen.getByTestId('desktop-nav-inbox'))
    const inboxFrame = screen.getByTestId('desktop-frame-inbox') as HTMLIFrameElement
    expect(inboxFrame.getAttribute('src')).toContain('collab/panel/inbox?embed=desktop')

    fireEvent.click(screen.getByTestId('desktop-nav-devices'))
    const devicesFrame = screen.getByTestId('desktop-frame-devices') as HTMLIFrameElement
    expect(devicesFrame.getAttribute('src')).toContain('collab/devices?embed=desktop')
    cleanup()

    window.history.replaceState(null, '', '?embed=desktop')
    render(<BotHousePage {...props(base)} />)
    expect(screen.queryByTestId('dsh-desktop-shell')).toBeNull()
    expect(screen.queryByTestId('desktop-nav-inbox')).toBeNull()
    expect(screen.queryByRole('button', { name: /^设置/ })).toBeNull()
    expect(screen.queryByRole('link', { name: zh.devicesLink })).toBeNull()
    expect(screen.queryByRole('button', { name: zh.schemeToLight })).toBeNull()
    expect(screen.queryByRole('region', { name: zh.acctTitle })).toBeNull()
  } finally {
    window.history.replaceState(null, '', '/')
  }
})

it('keeps DesktopRailShell, ChannelsPage draft, and open subpage iframe mounted across reconnecting phase', () => {
  const BotHousePage = withDesktopRail(ChannelsPage)
  window.history.replaceState(null, '', '/')
  try {
    const { rerender } = render(<BotHousePage {...props(base)} />)
    const shell = screen.getByTestId('dsh-desktop-shell')
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '未发送草稿', selectionStart: 5 } })

    fireEvent.click(screen.getByTestId('desktop-nav-inbox'))
    const inboxFrame = screen.getByTestId('desktop-frame-inbox')
    expect(inboxFrame.classList.contains('bhDesktopFrameHidden')).toBe(false)

    rerender(<BotHousePage {...props({ ...base, phase: 'reconnecting' })} />)
    expect(screen.getByTestId('dsh-desktop-shell')).toBe(shell)
    expect(screen.getByTestId('desktop-frame-inbox')).toBe(inboxFrame)
    expect(inboxFrame.classList.contains('bhDesktopFrameHidden')).toBe(false)

    rerender(<BotHousePage {...props(base)} />)
    expect(screen.getByTestId('dsh-desktop-shell')).toBe(shell)
    expect(screen.getByTestId('desktop-frame-inbox')).toBe(inboxFrame)
    expect(inboxFrame.classList.contains('bhDesktopFrameHidden')).toBe(false)

    fireEvent.click(screen.getByTestId('desktop-nav-channels'))
    expect((screen.getByRole('combobox') as HTMLTextAreaElement).value).toBe('未发送草稿')
  } finally {
    window.history.replaceState(null, '', '/')
  }
})

it('does not reload already-opened subpage iframes when theme changes', () => {
  const BotHousePage = withDesktopRail(ChannelsPage)
  const store = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => { store.set(k, String(v)) },
    removeItem: (k: string) => { store.delete(k) },
    clear: () => { store.clear() },
  })
  resetSchemeCache()
  window.history.replaceState(null, '', '/')
  try {
    render(<BotHousePage {...props(base)} />)
    fireEvent.click(screen.getByTestId('desktop-nav-inbox'))
    const inboxFrame = screen.getByTestId('desktop-frame-inbox') as HTMLIFrameElement
    const initialSrc = inboxFrame.getAttribute('src')
    expect(initialSrc).toContain('scheme=dark')

    act(() => {
      window.dispatchEvent(new MessageEvent('message', {
        origin: window.location.origin,
        data: { type: 'bothouse:set-theme', theme: 'yellow' },
      }))
    })

    expect(inboxFrame.getAttribute('src')).toBe(initialSrc)

    fireEvent.click(screen.getByTestId('desktop-nav-devices'))
    const devicesFrame = screen.getByTestId('desktop-frame-devices') as HTMLIFrameElement
    expect(devicesFrame.getAttribute('src')).toContain('scheme=light')
  } finally {
    resetSchemeCache()
    vi.unstubAllGlobals()
    window.history.replaceState(null, '', '/')
  }
})

it('stops alert polling after a 404 response in standalone mode', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const fetchMock = vi.fn(async () => ({ ok: false, status: 404 }))
  vi.stubGlobal('fetch', fetchMock)
  const BotHousePage = withDesktopRail(ChannelsPage)
  window.history.replaceState(null, '', '/')
  try {
    render(<BotHousePage {...props(base)} />)
    await waitFor(() => { expect(fetchMock).toHaveBeenCalledTimes(1) })
    await act(async () => { vi.advanceTimersByTime(45_000) })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  } finally {
    vi.unstubAllGlobals()
    window.history.replaceState(null, '', '/')
  }
})

it.each([{ amount: 12.34, currency: 'USD' }, { amount: 0, currency: 'CNY' }, null])('API balance survives the channel bottom bar and member dialog: %j', async balance => {
  render(<ChannelsPage {...props(base, { memberQuota: vi.fn(async () => ({ kind: 'api' as const, balance })) })} />)
  const footer = screen.getByRole('contentinfo', { name: zh.quotaTitle })
  const money = balance ? balance.currency + ' ' + balance.amount.toFixed(2) : '余额未知'
  await waitFor(() => expect(footer.textContent).toContain(money))
  expect(within(footer).queryAllByRole('meter')).toHaveLength(0)
  openMemberDialog('Codex')
  const dialog = await screen.findByRole('dialog')
  await waitFor(() => expect(dialog.textContent).toContain(money))
})
