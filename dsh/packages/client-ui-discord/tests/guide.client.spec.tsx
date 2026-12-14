// @vitest-environment jsdom
// #2404: the old page's 新手引导 and 安装/登录 moved into the React channel page (guide/).
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import type { ChannelMember, ChannelMessage, ChannelSnapshot } from '../src/client/channel-source.ts'
import { createCliGuide, NO_GUIDE, type CliCheck, type GuideActions, type GuideData } from '../src/client/guide/cli-source.ts'
import { COLLAPSED_KEY, GATE_KEY } from '../src/client/guide/useGuide.tsx'
import { cliCards, connectedChoices, readiness } from '../src/client/guide/guide-model.ts'
import gcss from '../src/client/guide/Guide.module.css'
import pcss from '../src/client/ChannelsPage.module.css'
import { zh } from '../src/client/locales.ts'

beforeEach(() => { localStorage.clear() })
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

const tr = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))
const me = { id: 'me', name: '我', kind: 'human', online: true } as ChannelMember
const check: CliCheck = {
  clis: [{ cli: 'claude', installed: true, login: 'logged_in' }, { cli: 'codex', installed: true, login: 'not_logged_in' }],
  all: [
    { cli: 'claude', installed: true, login: 'logged_in', label: 'Claude Code', install: 'npm i -g @anthropic-ai/claude-code' },
    { cli: 'codex', installed: true, login: 'not_logged_in', label: 'Codex CLI', install: 'npm i -g @openai/codex' },
    { cli: 'antigravity', installed: false, login: null, label: 'Antigravity CLI', install: 'curl -fsSL https://antigravity.google/install.sh | sh' },
    { cli: 'dsh', installed: true, login: 'not_logged_in', label: 'DSH CLI', install: 'npm i -g dsh' },
    { cli: 'opencode', installed: false, login: null, label: 'OpenCode', install: 'npm i -g opencode-ai' },
    { cli: 'kimi', installed: false, login: null, label: 'Kimi CLI', install: 'uv tool install kimi-cli' },
  ],
}
const ready: GuideData = { ...NO_GUIDE, supported: true, check, checkedAt: 1 }
/** Codex logged in too, so two AIs are connected (Codex CLI and the DSH CLI member). */
const codexIn: GuideData = { ...ready, check: { ...check, all: check.all!.map(a => a.cli === 'codex' ? { ...a, login: 'logged_in' } : a) } }
const actions = (): GuideActions => ({
  checkClis: vi.fn(async () => {}), installCli: vi.fn(async () => {}), installCommand: vi.fn(async () => 'npm i -g opencode-ai'),
  loginCli: vi.fn(async () => {}), connectCli: vi.fn(async () => {}), saveDshApi: vi.fn(async () => {}),
})
const base: ChannelSnapshot = {
  phase: 'ready', error: undefined, rooms: [{ id: 1, name: 'general', kind: 'chat' }], roomId: 1,
  members: [me], thinking: {}, leadId: null, messages: [], tasks: [], guide: ready,
}
function props(state: ChannelSnapshot, guide: GuideActions | undefined = actions(), over: Partial<ChannelsPageProps> = {}): ChannelsPageProps {
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send: vi.fn(async () => {}), openModelSettings: () => false, decidePermission: vi.fn(async () => {}), retryMessage: vi.fn(async () => {}),
    listModels: vi.fn(async () => []), listClis: vi.fn(async () => []), listPersonas: vi.fn(async () => []), addMember: vi.fn(async () => {}), updateMember: vi.fn(async () => {}),
    inboxCount: vi.fn(async () => 0),
    guide, t: tr, ...over,
  } as unknown as ChannelsPageProps
}
const card = () => document.querySelector<HTMLElement>('[data-guide-card]')
const step = (id: string) => card()!.querySelector<HTMLElement>(`[data-step="${id}"]`)!
const states = () => [...card()!.querySelectorAll<HTMLElement>('[data-step]')].map(li => [li.dataset.step, li.dataset.state])
const mainButtons = () => [...card()!.querySelectorAll<HTMLElement>(`.${pcss.primaryButton}`)]
const foot = () => document.querySelector<HTMLElement>('[data-guide-foot]')

it('starts in the composer with multiple ready tools and keeps explicit mentions', async () => {
  const send = vi.fn(async () => {})
  const claude: ChannelMember = { id: 'a', name: 'Claude', kind: 'bot', online: true, cli: 'claude' }
  const codex: ChannelMember = { id: 'b', name: 'Codex', kind: 'bot', online: true, cli: 'codex' }
  const state = { ...base, standalone: true, guide: codexIn, members: [me, claude, codex], leadId: 'a', leadPicked: false }
  render(<ChannelsPage {...props(state, actions(), { send })} />)
  expect(card()).toBeNull()
  expect(screen.getByText(tr('firstTaskResponder', { name: 'Claude' }))).toBeTruthy()
  const input = screen.getByRole('combobox')
  expect(document.activeElement).toBe(input)
  fireEvent.change(input, { target: { value: '@Codex hello' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(send).toHaveBeenCalledWith('@Codex hello', undefined, undefined, 1))
})

it('keeps the task until an AI is connected and the user sends it', async () => {
  const send = vi.fn(async () => {})
  const state = { ...base, standalone: true, leadPicked: false }
  const { rerender } = render(<ChannelsPage {...props(state, actions(), { send })} />)
  const input = screen.getByRole('combobox') as HTMLTextAreaElement
  fireEvent.change(input, { target: { value: 'hello' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(send).not.toHaveBeenCalled()
  expect(card()).toBeTruthy()
  expect(card()?.textContent).not.toContain(zh.guidePrimaryTitle)
  expect(card()?.textContent).not.toContain(zh.guideGateTitle)
  const claude: ChannelMember = { id: 'a', name: 'Claude', kind: 'bot', online: true, cli: 'claude' }
  rerender(<ChannelsPage {...props({ ...state, members: [me, claude] }, actions(), { send })} />)
  expect(card()).toBeNull()
  expect(input.value).toBe('hello')
  expect(send).not.toHaveBeenCalled()
  fireEvent.keyDown(input, { key: 'Enter' })
  await waitFor(() => expect(send).toHaveBeenCalledWith('@Claude hello', undefined, undefined, 1))
})

it('keeps an existing local conversation out of first-task setup', () => {
  const said = { id: 1, room_id: 1, author_kind: 'user', author: 'me', name: '我', text: 'hello', created_at: 10, card: null, from_turn: null } as unknown as ChannelMessage
  render(<ChannelsPage {...props({ ...base, standalone: true, messages: [said] })} />)
  expect(card()).toBeNull()
  expect(document.querySelector('[data-first-task]')).toBeNull()
  expect(screen.getByText('hello')).toBeTruthy()
})

it('keeps the first-message example empty until a member is ready', () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: false, login: 'Sign in', cli: 'codex' } as ChannelMember
  const { rerender } = render(<ChannelsPage {...props({ ...base, members: [me, codex] })} />)
  expect(card()!.dataset.current).toBe('ai')
  expect(card()!.textContent).not.toContain(tr('guideFirstText', { name: 'Codex CLI' }))
  rerender(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, { ...codex, online: true, login: undefined }] })} />)
  fireEvent.click(within(card()!).getByRole('button', { name: zh.guideFirstFill }))
  expect((document.querySelector('textarea') as HTMLTextAreaElement).value).toBe(tr('guideFirstText', { name: 'Codex CLI' }))
})

it('shows no guide, no foot and no errors where the host has no CLI routes (DSH plugin host)', () => {
  render(<ChannelsPage {...props({ ...base, guide: { ...NO_GUIDE, supported: false } })} />)
  expect(card()).toBeNull()
  expect(foot()).toBeNull()
  // The old empty-channel block stays, and 添加成员 opens MemberDialog as before.
  fireEvent.click(screen.getAllByRole('button', { name: zh.addMember })[0]!)
  expect(screen.getByRole('dialog', { name: zh.memberDialogAdd })).toBeTruthy()
})

it('runs the first check once on mount, and none on a friend\'s page or without guide actions', () => {
  const a = actions()
  render(<ChannelsPage {...props({ ...base, guide: undefined }, a)} />)
  expect(a.checkClis).toHaveBeenCalledTimes(1)
  cleanup()
  const g = actions()
  render(<ChannelsPage {...props({ ...base, guide: undefined, guest: true }, g)} />)
  expect(g.checkClis).not.toHaveBeenCalled()
  expect(card()).toBeNull()
  cleanup()
  render(<ChannelsPage {...{ ...props({ ...base, guide: ready }), guide: undefined } as ChannelsPageProps} />)
  expect(card()).toBeNull()
})

it('on the standalone page the card shows 正在检查本机… while the first check runs; elsewhere nothing shows until it answers', () => {
  const scanning: GuideData = { ...NO_GUIDE, checking: true }
  render(<ChannelsPage {...props({ ...base, guide: scanning, standalone: true })} />)
  const c = card()!
  expect(c).toBeTruthy()
  expect(within(c).getAllByText(zh.guideDescScan).length).toBeGreaterThan(0)
  expect(foot()).toBeNull()
  cleanup()
  render(<ChannelsPage {...props({ ...base, guide: scanning })} />)
  expect(card()).toBeNull()
})

it('#2733 puts the guide card at the top of the log, one step at a time: step 1 of 3 open, the rest only titles', () => {
  render(<ChannelsPage {...props(base)} />)
  const c = card()!
  expect(c.closest('[role="log"]')).toBeTruthy()
  expect(within(c).getByText(tr('guideStepOf', { n: 1, total: 3 }))).toBeTruthy()
  expect(within(c).getByRole('progressbar').getAttribute('aria-valuenow')).toBe('0')
  expect(within(c).getByRole('button', { name: zh.guideClose })).toBeTruthy()
  expect(within(c).queryByRole('button', { name: '稍后再说' })).toBeNull()
  expect(states()).toEqual([['ai', 'current'], ['primary', 'todo'], ['first', 'todo']])
  expect(step('ai').getAttribute('aria-current')).toBe('step')
  // Step 1 lists what this machine can use; what is not installed folds under 更多.
  const usable = [...step('ai').querySelectorAll<HTMLElement>(':scope > div > ul > li')].map(li => [li.dataset.cli, li.dataset.kind])
  expect(usable).toEqual([['claude', 'scan'], ['codex', 'login'], ['dsh', 'login']])
  const more = step('ai').querySelector<HTMLDetailsElement>('details')!
  expect(more.open).toBe(false)
  expect(within(more).getByText(tr('guideMoreLater', { count: 3 }))).toBeTruthy()
  expect([...more.querySelectorAll<HTMLElement>('li[data-cli]')].map(li => li.dataset.cli)).toEqual(['antigravity', 'opencode', 'kimi'])
  // One main button: log in to the first usable CLI; 接 API, 安装 and 重新检测本机 are secondary.
  expect(mainButtons().map(b => b.textContent)).toEqual([zh.guideLogin])
  expect(mainButtons()[0]!.closest('li')!.dataset.cli).toBe('codex')
  // Later steps show only their title, no buttons.
  expect(step('first').textContent).toBe('3' + zh.guideFirstTitle)
  expect(step('primary').querySelector('button')).toBeNull()
  // The old 「还没有成员」 block gives way to the card.
  expect(screen.queryByText(zh.guideNoMembers)).toBeNull()
  // While the card is open the foot has no readiness line and no reopen entry.
  expect(foot()).toBeNull()
})

it('stays at the top of the log even after a member is connected and messages are sent, including across reloads, until × is clicked', () => {
  const claude: ChannelMember = { id: 'claude', name: 'Claude', kind: 'bot', online: true, cli: 'claude' } as ChannelMember
  const said = { id: 1, room_id: 1, author_kind: 'user', author: 'me', name: '我', text: 'hi', created_at: 10, card: null, from_turn: null } as unknown as ChannelMessage
  const afterChat: ChannelSnapshot = { ...base, members: [me, claude], messages: [said] }
  render(<ChannelsPage {...props(afterChat)} />)
  expect(card()).toBeTruthy()
  expect(within(card()!).getByText(zh.guideAllDone)).toBeTruthy()
  expect(within(card()!).getByText(zh.guideFirstDone)).toBeTruthy()
  expect(foot()).toBeNull()
  // Simulated reload: still expanded because × was never clicked.
  cleanup()
  render(<ChannelsPage {...props(afterChat)} />)
  expect(card()).toBeTruthy()
  expect(localStorage.getItem(COLLAPSED_KEY)).toBeNull()
})

it('× collapses it persistently with no standing 新手引导 button in the main UI; gear menu reopens it and scrolls to top', async () => {
  const claude: ChannelMember = { id: 'claude', name: 'Claude', kind: 'bot', online: true, cli: 'claude' } as ChannelMember
  const said = { id: 1, room_id: 1, author_kind: 'user', author: 'me', name: '我', text: 'hi', created_at: 10, card: null, from_turn: null } as unknown as ChannelMessage
  const afterChat: ChannelSnapshot = { ...base, members: [me, claude], messages: [said] }
  render(<ChannelsPage {...props(afterChat)} />)
  fireEvent.click(within(card()!).getByRole('button', { name: zh.guideClose }))
  expect(card()).toBeNull()
  expect(localStorage.getItem(COLLAPSED_KEY)).toBe('1')
  // No standing 新手引导 button or redundant left-bottom CLI counter in the subtracted main UI (#2461).
  expect(screen.queryByRole('button', { name: /新手引导/ })).toBeNull()
  expect(foot()).toBeNull()
  // Simulated reload keeps it collapsed.
  cleanup()
  render(<ChannelsPage {...props(afterChat)} />)
  expect(card()).toBeNull()
})

it('/guide slash command reopens the collapsed guide card without sending a message and scrolls to top', () => {
  const send = vi.fn(async () => {})
  localStorage.setItem(COLLAPSED_KEY, '1')
  render(<ChannelsPage {...props(base, actions(), { send })} />)
  expect(card()).toBeNull()
  const log = screen.getByRole('log')
  log.scrollTop = 360
  const input = screen.getByRole('combobox') as HTMLTextAreaElement
  fireEvent.change(input, { target: { value: '/guide' } })
  const menu = within(screen.getByRole('region', { name: zh.slashTitle }))
  const item = menu.getByRole('option', { name: /^\/guide/ })
  expect(item.getAttribute('aria-disabled')).toBeNull()
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(card()).toBeTruthy()
  expect(localStorage.getItem(COLLAPSED_KEY)).toBeNull()
  expect(input.value).toBe('')
  expect(send).not.toHaveBeenCalled()
  expect(log.scrollTop).toBe(0)
})

it('hides /guide in a DM or where guide routes are unsupported', () => {
  const dmState: ChannelSnapshot = {
    ...base,
    rooms: [{ id: 2, name: 'dm', kind: 'chat', dm_member: 'claude' }],
    roomId: 2,
    members: [me, { id: 'claude', name: 'Claude', kind: 'bot', online: true, cli: 'claude' } as ChannelMember],
  }
  render(<ChannelsPage {...props(dmState)} />)
  expect(card()).toBeNull()
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '/guide' } })
  expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
  cleanup()
  render(<ChannelsPage {...props({ ...base, guide: { ...NO_GUIDE, supported: false } })} />)
  fireEvent.change(screen.getByRole('combobox'), { target: { value: '/guide' } })
  expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
})

it('添加成员 opens only the install list; 自定义添加 opens the member dialog', () => {
  render(<ChannelsPage {...props(base)} />)
  fireEvent.click(screen.getAllByRole('button', { name: `+ ${zh.addMember}` })[0]!)
  const dialog = screen.getByRole('dialog', { name: zh.guideInstallTitle })
  expect(screen.queryByRole('dialog', { name: zh.memberDialogAdd })).toBeNull()
  expect([...dialog.querySelectorAll<HTMLElement>('li[data-cli]')].map(li => li.dataset.cli)).toEqual(['claude', 'codex', 'antigravity', 'dsh', 'opencode', 'kimi'])
  fireEvent.click(within(dialog).getByRole('button', { name: zh.guideInstallCustom }))
  expect(screen.queryByRole('dialog', { name: zh.guideInstallTitle })).toBeNull()
  expect(screen.getByRole('dialog', { name: zh.memberDialogAdd })).toBeTruthy()
})

it('keeps the subtracted left column free of the redundant CLI readiness footer (#2461)', () => {
  localStorage.setItem(COLLAPSED_KEY, '1')
  render(<ChannelsPage {...props(base)} />)
  expect(foot()).toBeNull()
})

it('installs, logs in and connects through the guide actions', () => {
  const a = actions()
  const withConnect: GuideData = { ...ready, check: { ...check, all: check.all!.map(c => c.cli === 'opencode' ? { ...c, installed: true, login: null } : c) } }
  render(<ChannelsPage {...props({ ...base, guide: withConnect }, a)} />)
  const row = (cli: string) => card()!.querySelector<HTMLElement>(`li[data-cli="${cli}"]`)!
  fireEvent.click(within(row('antigravity')).getByRole('button', { name: zh.guideInstall }))
  expect(a.installCli).toHaveBeenCalledWith('antigravity')
  fireEvent.click(within(row('codex')).getByRole('button', { name: zh.guideLogin }))
  expect(a.loginCli).toHaveBeenCalledWith('codex', 1)
  expect(row('opencode').dataset.kind).toBe('connect')
  fireEvent.click(within(row('opencode')).getByRole('button', { name: zh.guideConnect }))
  expect(a.connectCli).toHaveBeenCalledWith('opencode')
})

it('shows install progress, and on failure the hand command with copy and 重试', () => {
  const running: GuideData = { ...ready, installs: { antigravity: { state: 'running', elapsed_s: 7, line: 'downloading' } } }
  const { rerender } = render(<ChannelsPage {...props({ ...base, guide: running })} />)
  const row = () => card()!.querySelector<HTMLElement>('li[data-cli="antigravity"]')!
  expect(within(row()).getByText(`${tr('guideInstalling', { sec: 7 })} · downloading`)).toBeTruthy()
  expect((within(row()).getByRole('button', { name: zh.guideWaitInstalling }) as HTMLButtonElement).disabled).toBe(true)
  const failed: GuideData = { ...ready, installs: { antigravity: { state: 'failed', error: 'not-detected', typed: 'curl -fsSL x | sh' } } }
  rerender(<ChannelsPage {...props({ ...base, guide: failed })} />)
  expect(within(row()).getByText(tr('guideInstallFailed', { error: zh.guideNotDetected }), { exact: false })).toBeTruthy()
  expect(within(row()).getByText('curl -fsSL x | sh')).toBeTruthy()
  expect(within(row()).getByRole('button', { name: zh.guideCopyCommand })).toBeTruthy()
  expect(within(row()).getByRole('button', { name: zh.guideRetry })).toBeTruthy()
})

it('「让我的 AI 装」 shows the install prompt with the bridge\'s command', async () => {
  render(<ChannelsPage {...props(base)} />)
  const row = card()!.querySelector<HTMLElement>('li[data-cli="antigravity"]')!
  fireEvent.click(within(row).getByRole('button', { name: zh.guideAskAi }))
  const box = await within(row).findByRole('textbox')
  expect((box as HTMLTextAreaElement).value).toBe(tr('guideAiPrompt', { name: 'Antigravity CLI', typed: 'npm i -g opencode-ai' }))
  expect(within(row).getByRole('button', { name: zh.guideAskAiHide })).toBeTruthy()
})

it('the DSH CLI\'s 接 API form checks its fields and sends the key once', async () => {
  const a = actions()
  render(<ChannelsPage {...props(base, a)} />)
  const row = card()!.querySelector<HTMLElement>('li[data-cli="dsh"]')!
  expect(within(row).getByText(tr('guideRowApi', { name: 'DSH CLI' }))).toBeTruthy()
  fireEvent.click(within(row).getByRole('button', { name: zh.guideApi }))
  fireEvent.click(within(row).getByRole('button', { name: zh.guideSave }))
  expect(within(row).getByText(zh.guideDshNeedKey)).toBeTruthy()
  fireEvent.click(within(row).getByLabelText(zh.guideDshRelay))
  fireEvent.click(within(row).getByRole('button', { name: zh.guideSave }))
  expect(within(row).getByText(zh.guideDshNeedBase)).toBeTruthy()
  fireEvent.change(within(row).getByPlaceholderText(zh.guideDshBasePlaceholder), { target: { value: 'https://relay.example/anthropic' } })
  fireEvent.change(within(row).getByLabelText(zh.guideDshKey), { target: { value: 'sk-test' } })
  fireEvent.click(within(row).getByRole('button', { name: zh.guideSave }))
  await waitFor(() => { expect(a.saveDshApi).toHaveBeenCalledWith({ mode: 'relay', apiKey: 'sk-test', baseUrl: 'https://relay.example/anthropic' }) })
})

it('发第一条消息 fills the composer with an @ to the connected member', () => {
  const claude: ChannelMember = { id: 'claude', name: 'Claude', kind: 'bot', online: true, cli: 'claude' } as ChannelMember
  render(<ChannelsPage {...props({ ...base, members: [me, claude] })} />)
  expect(within(card()!).getByText(tr('guideStepOf', { n: 3, total: 3 }))).toBeTruthy()
  expect(mainButtons().map(b => b.textContent)).toEqual([zh.guideFirstFill])
  fireEvent.click(within(card()!).getByRole('button', { name: zh.guideFirstFill }))
  const input = document.querySelector('textarea') as HTMLTextAreaElement
  expect(input.value).toBe(tr('guideFirstText', { name: 'Claude' }))
})

it('cli source: a 404 marks the host unsupported; a finished install that is still missing says so', async () => {
  let data = NO_GUIDE
  const host = (answer: (path: string) => unknown) => ({
    request: async <T,>(path: string): Promise<T> => answer(path) as T,
    get: () => data, set: (next: typeof data) => { data = next }, delay: async () => {}, alive: () => true,
  })
  const none = createCliGuide(host(() => { throw Object.assign(new Error('nope'), { status: 404 }) }))
  await none.checkClis()
  expect(data.supported).toBe(false)
  data = NO_GUIDE
  const polls = [{ state: 'running', elapsed_s: 1 }, { state: 'done', typed: 'sh x' }]
  const g = createCliGuide(host((path) => {
    if (path === 'collab/api/clis/check') return { clis: [], all: [{ cli: 'kimi', installed: false, login: null }] }
    if (path.startsWith('collab/api/clis/install?')) return polls.shift()
    return { state: 'running', elapsed_s: 0 }
  }))
  await g.installCli('kimi')
  expect(data.supported).toBe(true)
  expect(data.installs.kimi).toMatchObject({ state: 'failed', error: 'not-detected', typed: 'sh x' })
})

it('#2731 选主 bot lists only the AI members connected here (no Claude Code assumed) and sets the one clicked', async () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  const a = { ...actions(), setPrimary: vi.fn(async () => {}) }
  // the install's auto pick is codex; the user has not picked yet
  render(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'codex-cli', effectiveLeadId: 'codex-cli', leadPicked: false }, a)} />)
  const row = card()!.querySelector<HTMLElement>('[data-step="primary"]')!
  expect(row.dataset.state).toBe('current')
  expect(within(row).getByText(zh.guidePrimaryTitle)).toBeTruthy()
  expect(within(row).getByText(zh.guidePrimaryDesc)).toBeTruthy()
  const options = within(row).getAllByRole('radio').map(b => b.textContent)
  expect(options).toEqual(['Codex CLI', 'DSH CLI'])
  expect(row.textContent).not.toContain('Claude')
  expect(within(row).queryByText('✓')).toBeNull()
  // #2733 the choices are not main buttons; 设为主 bot is the step's one main button.
  expect(mainButtons().map(b => b.textContent)).toEqual([zh.guidePrimaryConfirm])
  fireEvent.click(within(row).getByRole('radio', { name: 'DSH CLI' }))
  expect(a.setPrimary).not.toHaveBeenCalled()
  expect(within(row).getByRole('radio', { name: 'DSH CLI' }).getAttribute('aria-checked')).toBe('true')
  fireEvent.click(within(row).getByRole('button', { name: zh.guidePrimaryConfirm }))
  await waitFor(() => { expect(a.setPrimary).toHaveBeenCalledWith('dsh-cli') })
})

it('#2731 选主 bot is done once picked, and by itself when only one AI is connected', () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  render(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'dsh-cli', effectiveLeadId: 'dsh-cli', leadPicked: true })} />)
  let row = card()!.querySelector<HTMLElement>('[data-step="primary"]')!
  // #2733 done steps fold to ✓ with a one-line summary; the next step is the open one.
  expect(row.dataset.state).toBe('done')
  expect(within(row).getByText(tr('guidePrimaryPicked', { name: 'DSH CLI' }))).toBeTruthy()
  expect(within(row).getByText('✓')).toBeTruthy()
  expect(within(row).queryAllByRole('radio')).toHaveLength(0)
  expect(card()!.dataset.current).toBe('first')
  // Unfolding it shows the pick, to change it later.
  fireEvent.click(within(row).getByRole('button', { name: new RegExp(zh.guidePrimaryTitle) }))
  expect(within(row).getByRole('radio', { name: 'DSH CLI' }).getAttribute('aria-checked')).toBe('true')
  cleanup()
  render(<ChannelsPage {...props({ ...base, members: [me, dsh], leadId: 'dsh-cli', leadPicked: false })} />)
  row = card()!.querySelector<HTMLElement>('[data-step="primary"]')!
  expect(row.dataset.state).toBe('done')
  expect(within(row).getByText(tr('guidePrimaryAuto', { name: 'DSH CLI' }))).toBeTruthy()
  expect(within(row).queryAllByRole('radio')).toHaveLength(0)
  expect(within(row).getByText('✓')).toBeTruthy()
})

it('#2731 发第一条消息 @s the main bot the user picked', () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  render(<ChannelsPage {...props({ ...base, members: [me, codex, dsh], leadId: 'dsh-cli', effectiveLeadId: 'dsh-cli', leadPicked: true })} />)
  fireEvent.click(within(card()!).getByRole('button', { name: zh.guideFirstFill }))
  expect((document.querySelector('textarea') as HTMLTextAreaElement).value).toBe(tr('guideFirstText', { name: 'DSH CLI' }))
})

it('#2733 moves to the next step by itself as each one is done, folding the done ones to ✓', () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  const said = { id: 1, room_id: 1, author_kind: 'user', author: 'me', name: '我', text: 'hi', created_at: 10, card: null, from_turn: null } as unknown as ChannelMessage
  const a = { ...actions(), setPrimary: vi.fn(async () => {}) }
  const { rerender } = render(<ChannelsPage {...props(base, a)} />)
  expect(card()!.dataset.current).toBe('ai')
  // Codex is a member (added on first start) but not logged in, so only DSH CLI is connected:
  // 选主 bot does not list Codex, passes by itself and writes DSH CLI as the main bot (#2733 返工).
  rerender(<ChannelsPage {...props({ ...base, members: [me, codex, dsh], leadId: 'codex-cli', leadPicked: false }, a)} />)
  expect(states()).toEqual([['ai', 'done'], ['primary', 'done'], ['first', 'current']])
  expect(within(step('ai')).getByText(tr('guideAiDone', { names: 'DSH CLI' }))).toBeTruthy()
  expect(within(step('primary')).getByText(tr('guidePrimaryAuto', { name: 'DSH CLI' }))).toBeTruthy()
  expect(step('primary').textContent).not.toContain('Codex')
  expect(a.setPrimary).toHaveBeenCalledWith('dsh-cli')
  expect(within(card()!).getByText(tr('guideStepOf', { n: 3, total: 3 }))).toBeTruthy()
  // Logging Codex in makes two connected: now the user picks.
  rerender(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'codex-cli', leadPicked: false }, a)} />)
  expect(states()).toEqual([['ai', 'done'], ['primary', 'current'], ['first', 'todo']])
  expect(within(card()!).getByText(tr('guideStepOf', { n: 2, total: 3 }))).toBeTruthy()
  rerender(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'dsh-cli', leadPicked: true }, a)} />)
  expect(card()!.dataset.current).toBe('first')
  rerender(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'dsh-cli', leadPicked: true, messages: [said] }, a)} />)
  expect(card()!.dataset.current).toBe('done')
  expect(within(card()!).getByText(zh.guideAllDone)).toBeTruthy()
})

it('#2733 never changes the main bot behind the user: not over their pick, not while the check runs, not with the guide closed', () => {
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const one: ChannelSnapshot = { ...base, members: [me, codex, dsh], leadId: 'codex-cli', leadPicked: false }
  const a = { ...actions(), setPrimary: vi.fn(async () => {}) }
  render(<ChannelsPage {...props({ ...one, leadPicked: true }, a)} />)
  cleanup()
  render(<ChannelsPage {...props({ ...one, guide: { ...ready, check: null, checking: true } }, a)} />)
  cleanup()
  localStorage.setItem(COLLAPSED_KEY, '1')
  render(<ChannelsPage {...props(one, a)} />)
  expect(a.setPrimary).not.toHaveBeenCalled()
})

it('with no AI installed, show one install and keep other tools folded', () => {
  const none: GuideData = { ...ready, check: { clis: [], all: check.all!.map(c => ({ ...c, installed: false, login: null })) } }
  render(<ChannelsPage {...props({ ...base, guide: none })} />)
  expect(within(step('ai')).getByText(zh.guideAiNone)).toBeTruthy()
  expect(step('ai').querySelector<HTMLDetailsElement>('details')!.open).toBe(false)
  expect(step('ai').querySelectorAll(':scope > div > ul > li')).toHaveLength(1)
  expect(mainButtons().map(b => [b.textContent, b.closest('li')!.dataset.cli])).toEqual([[zh.guideInstall, 'claude']])
})

it('scanning, unknown login and offline members do not count as ready or block a usable tool', () => {
  const members: ChannelMember[] = ['claude', 'codex', 'dsh'].map(cli => ({ id: cli, name: cli, kind: 'bot', online: cli !== 'dsh', cli }))
  expect(readiness(cliCards(null, members)).installed).toBe(0)
  const cards = cliCards({ clis: members.map(({ id }) => ({ cli: id, installed: true, login: id === 'claude' ? 'unknown' : 'logged_in' })) }, members)
  expect(cards.map(card => card.kind)).toEqual(['unknown', 'ready', 'missing', 'offline'])
  expect(connectedChoices(cards, members).map(member => member.id)).toEqual(['codex'])
})

it('a failed first check offers retry instead of installation and keeps the last good result on later failures', async () => {
  let data = NO_GUIDE
  let fail = true
  const guide = createCliGuide({
    get: () => data, set: next => { data = next }, delay: async () => {}, alive: () => true,
    request: async <Result,>() => { if (fail) throw new Error('unavailable'); return check as Result },
  })
  await guide.checkClis()
  expect(data.supported).toBe(true)
  render(<ChannelsPage {...props({ ...base, guide: data }, guide)} />)
  expect(within(step('ai')).getByRole('alert').textContent).toBe(zh.guideDetectionFailed)
  expect(step('ai').querySelector('li[data-cli]')).toBeNull()
  fail = false
  await guide.checkClis()
  expect(data.check?.error).toBeUndefined()
  fail = true
  await guide.checkClis()
  expect(data.check?.all).toEqual(check.all)
  expect(data.checkedAt).toBe(0)
})

it('login finishing during a stale scan triggers a fresh scan, even before the login POST returns', async () => {
  let data = ready
  let scans = 0
  let finish!: (answer: CliCheck) => void
  const stale = new Promise<CliCheck>(resolve => { finish = resolve })
  const guide = createCliGuide({
    get: () => data, set: next => { data = next }, delay: async () => {}, alive: () => true,
    request: async <Result,>(path: string): Promise<Result> => {
      if (path.endsWith('/login')) { guide.onClisEvent('codex', 'logged_in'); return {} as Result }
      return (scans++ === 0 ? await stale : codexIn.check) as Result
    },
  })
  const initial = guide.checkClis()
  await guide.loginCli('codex')
  finish(check)
  await initial
  await waitFor(() => { expect(data.check).toEqual(codexIn.check) })
  expect(scans).toBe(2)
  expect(data.loggingIn.codex).toBeUndefined()
})

it('#2733 a CLI member added on first start but not logged in yet does not pass 接上一个 AI', () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  render(<ChannelsPage {...props({ ...base, members: [me, codex], leadId: 'codex-cli' })} />)
  expect(card()!.dataset.current).toBe('ai')
  expect(mainButtons().map(b => [b.textContent, b.closest('li')!.dataset.cli])).toEqual([[zh.guideLogin, 'codex']])
})

it('#2734 谁来接话 shows up only once a second AI is connected: three choices with a line each, 点名才回 by default, one main button', async () => {
  const codex = { id: 'codex-cli', name: 'Codex CLI', kind: 'bot', online: true, cli: 'codex' } as ChannelMember
  const dsh = { id: 'dsh-cli', name: 'DSH CLI', kind: 'bot', online: true } as ChannelMember
  const a = { ...actions(), setPrimary: vi.fn(async () => {}), gateMode: vi.fn(async () => ({ mode: 'smart' as const })),
    setGateMode: vi.fn(async (mode: 'addressed' | 'smart' | 'off') => ({ mode, note: mode === 'smart' ? '判断模型还在准备：正在下载它要用的 Python，下好后会自动启动' : '', pending: true })) }
  // One AI (Codex not logged in): no 谁来接话.
  const { rerender } = render(<ChannelsPage {...props({ ...base, members: [me, codex, dsh], leadId: 'dsh-cli', leadPicked: false }, a)} />)
  expect(states().map(s => s[0])).toEqual(['ai', 'primary', 'first'])
  expect(a.gateMode).not.toHaveBeenCalled()
  // The second one connects and the main bot is picked: 谁来接话 is the step to do now.
  rerender(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'dsh-cli', leadPicked: true }, a)} />)
  expect(states()).toEqual([['ai', 'done'], ['primary', 'done'], ['gate', 'current'], ['first', 'todo']])
  await waitFor(() => { expect(a.gateMode).toHaveBeenCalled() })
  const row = step('gate')
  expect(within(row).getByText(zh.guideGateDesc)).toBeTruthy()
  const radios = within(row).getAllByRole('radio')
  expect(radios.map(r => r.dataset.mode)).toEqual(['addressed', 'smart', 'off'])
  for (const hint of [zh.guideGateAddressedHint, zh.guideGateSmartHint, zh.guideGateOffHint]) expect(within(row).getByText(hint)).toBeTruthy()
  // Not picked in the guide yet: 点名才回 is the default, whatever the config says now.
  expect(radios.find(r => r.getAttribute('aria-checked') === 'true')!.dataset.mode).toBe('addressed')
  expect(mainButtons().map(b => b.textContent)).toEqual([zh.guideGateConfirm])
  fireEvent.click(radios[1]!)
  expect(a.setGateMode).not.toHaveBeenCalled()
  fireEvent.click(within(row).getByRole('button', { name: zh.guideGateConfirm }))
  await waitFor(() => { expect(a.setGateMode).toHaveBeenCalledWith('smart') })
  // Saved: the step folds to ✓ with the pick, says the judge model is still preparing, and stays done on reload.
  await waitFor(() => { expect(step('gate').dataset.state).toBe('done') })
  expect(within(step('gate')).getByText(zh.guideGateSmart)).toBeTruthy()
  expect(within(step('gate')).getByRole('status').textContent).toContain('判断模型还在准备')
  expect(localStorage.getItem(GATE_KEY)).toBe('1')
  expect(card()!.dataset.current).toBe('first')
  cleanup()
  render(<ChannelsPage {...props({ ...base, guide: codexIn, members: [me, codex, dsh], leadId: 'dsh-cli', leadPicked: true }, a)} />)
  expect(step('gate').dataset.state).toBe('done')
  await waitFor(() => { expect(within(step('gate')).getByText(zh.guideGateSmart)).toBeTruthy() })
})
it('#3150 the onboarding card shows only in the first channel; a later channel starts blank', () => {
  const twoRooms: ChannelSnapshot = {
    ...base,
    rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: 'second', kind: 'chat' }],
    roomId: 2,
  }
  render(<ChannelsPage {...props(twoRooms)} />)
  expect(card()).toBeNull()
})

it('#3150 the first channel of several still shows the onboarding card', () => {
  const twoRooms: ChannelSnapshot = {
    ...base,
    rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: 'second', kind: 'chat' }],
    roomId: 1,
  }
  render(<ChannelsPage {...props(twoRooms)} />)
  expect(card()).toBeTruthy()
})

it('#3150 /guide in a later channel opens the card there', () => {
  const twoRooms: ChannelSnapshot = {
    ...base,
    rooms: [{ id: 1, name: 'general', kind: 'chat' }, { id: 2, name: 'second', kind: 'chat' }],
    roomId: 2,
  }
  render(<ChannelsPage {...props(twoRooms)} />)
  const input = screen.getByRole('combobox') as HTMLTextAreaElement
  fireEvent.change(input, { target: { value: '/guide', selectionStart: 6, selectionEnd: 6 } })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(card()).toBeTruthy()
})

it('#3119 the card folds to one row and expands back, without the persistent × collapse', () => {
  render(<ChannelsPage {...props(base)} />)
  const fold = within(card()!).getByRole('button', { name: zh.guideFold })
  expect(fold.getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(fold)
  // One row remains: the card is still there, but the welcome and rows are not.
  expect(card()).toBeTruthy()
  expect(screen.queryByText(zh.guideWelcome)).toBeNull()
  expect(within(card()!).getByRole('button', { name: zh.guideUnfold }).getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(within(card()!).getByRole('button', { name: zh.guideUnfold }))
  expect(screen.getByText(zh.guideWelcome)).toBeTruthy()
  expect(localStorage.getItem(COLLAPSED_KEY)).toBeNull()
})

it('#3120 a missing CLI row reads as a verb phrase and the prompt button says what it does', () => {
  render(<ChannelsPage {...props(base)} />)
  const c = card()!
  expect(within(c).getByText(tr('guideRowInstall', { name: 'Antigravity CLI' }))).toBeTruthy()
  // The button is no longer the cryptic 「让我的 AI 装」: it says what clicking gives you.
  const ask = within(c).getAllByRole('button', { name: '看安装提示词' })[0]!
  expect(ask.getAttribute('title')).toBe(zh.guideAskAiTitle)
  // The DSH row reads as one verb phrase, not the telegraphic 「接 API · DSH CLI」.
  expect(within(c).getByText('给 DSH CLI 接 API')).toBeTruthy()
})

it('starts folded on narrow phone viewports and expands on demand', () => {
  const prevWidth = window.innerWidth
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 })
  try {
    render(<ChannelsPage {...props(base)} />)
    const unfold = within(card()!).getByRole('button', { name: zh.guideUnfold })
    expect(unfold.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText(zh.guideWelcome)).toBeNull()
    fireEvent.click(unfold)
    expect(screen.getByText(zh.guideWelcome)).toBeTruthy()
  } finally {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: prevWidth })
  }
})

