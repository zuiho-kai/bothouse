// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mentionsMember } from '../../../collab/cloudweb.mjs'
import { ChannelsPage, type ChannelsPageProps } from '../src/client/ChannelsPage.tsx'
import { ServiceError, createChannelSource, type ChannelSnapshot, type ChannelTransport } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'
import { MarkdownText } from '@deepseek-ai/dsh-client-ui-primitives'
import css from '../src/client/ChannelsPage.module.css'

afterEach(() => { cleanup(); localStorage.clear() })
// #3083: row hover actions are gone; edit/remove live on the member card opened by picking the row.
// User 12-11: a member-list row opens the member card beside it; a right click @-mentions (as in Discord).
const memberRow = (name: string): HTMLElement => within(screen.getByRole('complementary', { name: zh.activityPanel })).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', name) })
const pickMember = (name: string): void => { fireEvent.click(memberRow(name)) }

const ready: ChannelSnapshot = {
  phase: 'ready', error: undefined,
  rooms: [{ id: 1, name: 'general' }, { id: 2, name: 'other' }], roomId: 1,
  members: [{ id: 'ju', name: '橘', kind: 'bot', online: true }], thinking: { 1: ['ju'] },
  leadId: 'ju', effectiveLeadId: 'ju',
  messages: [{ id: 1, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '<script>alert(1)</script>', created_at: 1, card: null, from_turn: null }],
}

function props(state: ChannelSnapshot, send: ChannelsPageProps['send'] = async () => {}): ChannelsPageProps {
  // This panel consumes only its private injected seats; unused main-panel
  // framework seats are deliberately absent so an accidental new read fails.
  return {
    useChannels: (select: (s: ChannelSnapshot) => unknown) => select(state),
    selectRoom: vi.fn(), send, openModelSettings: () => false,
    createRoom: vi.fn(async () => {}), renameRoom: vi.fn(async () => {}), listModels: vi.fn(async () => []), listClis: vi.fn(async () => []),
    addMember: vi.fn(async () => {}), updateMember: vi.fn(async () => {}), removeMember: vi.fn(async () => {}),
    setLead: vi.fn(async () => {}), setDispatchMode: vi.fn(async () => {}),
    t: (key: keyof typeof zh, values?: Record<string, unknown>) => Object.entries(values ?? {})
      .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key])),
  } as unknown as ChannelsPageProps
}

describe('channels page', () => {
  it('renders a structured question as a choice and reflects the server answer', async () => {
    const decidePermission = vi.fn(async () => {})
    const question = { ...ready.messages[0], text: 'Which style?', card: JSON.stringify({ kind: 'question', state: 'pending', actions: [{ decision: 'askq:0:1', label: 'Casual' }] }) }
    const view = render(<ChannelsPage {...props({ ...ready, messages: [question] })} decidePermission={decidePermission} />)
    expect(screen.getByText('橘 提问')).toBeTruthy()
    expect(screen.getAllByText('Which style?')).toHaveLength(1)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Casual' })) })
    expect(decidePermission).toHaveBeenCalledWith(question.id, 'askq:0:1')
    view.rerender(<ChannelsPage {...props({ ...ready, messages: [{ ...question, card: JSON.stringify({ kind: 'question', state: 'answered', actions: [] }) }] })} decidePermission={decidePermission} />)
    expect(screen.queryByRole('button', { name: 'Casual' })).toBeNull()
    expect(screen.getByText(zh.questionAnswered)).toBeTruthy()
  })
  it('#3237 uses the current author name and avatar on loaded and refreshed history', () => {
    const first = { ...ready.messages[0]!, name: 'Original', text: 'Written by Original' }
    const messages = [
      first,
      { ...first, id: 2, author: 'other', text: 'Different member' },
      { ...first, id: 3, author: '', text: 'Legacy message' },
      { ...first, id: 4, author_kind: 'user' as const, text: 'Reply', reply_to: { id: first.id, author_kind: first.author_kind, author: first.author, name: first.name, text: first.text } },
    ]
    const original = { ...ready.members[0]!, name: 'Original', avatar: 'orange' }
    const renamed = { ...original, name: 'Renamed', avatar: 'upload:avatar.png', avatarVersion: 'new' }
    const other = { ...original, id: 'other', name: 'Original', avatar: 'blue' }
    const state = { ...ready, thinking: {}, messages }
    const page = ({ members }: Pick<ChannelSnapshot, 'members'>) => <ChannelsPage {...props({ ...state, members })} />
    const { container, rerender, unmount } = render(page({ members: [original, other] }))
    const row = (root: HTMLElement, id: number) => root.querySelector(`[data-message-id="${id}"]`)!
    const author = (root: HTMLElement, id: number) => row(root, id).querySelector(`.${css.author}`)?.textContent
    expect(author(container, 1)).toBe('Original')
    expect(row(container, 1).querySelector(`.${css.avatar}`)?.textContent).toBe('O')
    expect(row(container, 1).querySelector(`.${css.avatarImage}`)?.getAttribute('src')).toContain('orange')

    const current = { members: [renamed, other] }
    rerender(page(current))
    const expectCurrent = (root: HTMLElement) => {
      expect(author(root, 1)).toBe('Renamed')
      expect(row(root, 1).querySelector(`.${css.avatar}`)?.textContent).toBe('R')
      expect(row(root, 1).querySelector(`.${css.avatarImage}`)?.getAttribute('src')).toContain('avatar.png?v=new')
      expect(row(root, 1).textContent).toContain('Written by Original')
      expect(author(root, 2)).toBe('Original')
      expect(author(root, 3)).toBe('Original')
      expect(author(root, 4)).toBe('Original')
      expect(row(root, 4).querySelector(`.${css.quoteAuthor}`)?.textContent).toBe('Renamed')
      expect(row(root, 4).textContent).toContain('Written by Original')
    }
    expectCurrent(container)
    unmount()
    const refreshed = render(page(current))
    expectCurrent(refreshed.container)

    const human = { ...original, kind: 'human' as const, name: 'Same ID human' }
    refreshed.rerender(page({ members: [other, human] }))
    expect(author(refreshed.container, 1)).toBe('Original')
    expect(row(refreshed.container, 1).querySelector(`.${css.avatarImage}`)).toBeNull()
    expect(row(refreshed.container, 1).querySelector(`.${css.avatarButton}`)).toBeNull()
    expect(row(refreshed.container, 4).querySelector(`.${css.quoteAuthor}`)?.textContent).toBe('Original')
  })

  it('displays the running model from the bridge on a DSH CLI member panel', async () => {
    const fetchModel = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => Response.json({ model: 'deepseek-reported' }))
    try {
      render(<ChannelsPage {...props({ ...ready, members: [{ ...ready.members[0], model: 'dsh' }] })} />)
      pickMember('橘')
      const card = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', '橘') })
      expect(fetchModel).toHaveBeenCalledWith('collab/api/members/ju/model', expect.objectContaining({ signal: expect.any(AbortSignal) }))
      expect(await within(card).findByText('deepseek-reported')).toBeTruthy()
      expect(within(card).queryByText('dsh')).toBeNull()
    } finally {
      fetchModel.mockRestore()
    }
  })

  it('colors valid mentions while composing, preserves raw tags and sends the original text', async () => {
    const send = vi.fn(async () => {})
    const members = [{ id: 'ju', name: '橘', mentionId: '12345', kind: 'bot' as const, online: true }]
    const { container } = render(<ChannelsPage {...props({ ...ready, members, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const text = '你好 @橘 <@12345> @unknown user@ju.com <script>alert(1)</script>\n下一行'
    fireEvent.change(input, { target: { value: text, selectionStart: text.length } })
    const mirror = container.querySelector('[data-composer-highlights]')!
    expect(mirror).not.toBeNull()
    expect(mirror.getAttribute('aria-hidden')).toBe('true')
    expect(Array.from(mirror.querySelectorAll('[data-mention]'), el => el.textContent)).toEqual(['@橘', '<@12345>'])
    expect(mirror.textContent).toBe(text + '\n')
    expect(mirror.querySelector('script')).toBeNull()
    expect(input.value).toBe(text)
    expect(input.selectionStart).toBe(text.length)
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    // #197 binds every post to the room it was written in, so submit always passes replyTo, attachments and roomId;
    // the other send assertions in this file expect the same four arguments (undefined padding is allowed by the API).
    expect(send).toHaveBeenCalledExactlyOnceWith(text, undefined, undefined, 1)
    expect(mirror.textContent).toBe('\n')
  })

  it('updates composer colors for candidate selection, edits, room changes and member changes', () => {
    const p = props({ ...ready, thinking: {} })
    const { container, rerender } = render(<ChannelsPage {...p} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const mentions = () => Array.from(container.querySelectorAll('[data-composer-highlights] [data-mention]'), el => el.textContent)
    fireEvent.change(input, { target: { value: '@', selectionStart: 1 } })
    fireEvent.click(screen.getByRole('option'))
    expect(mentions()).toEqual(['@橘'])
    expect(input.value).toBe('@橘 ')
    expect(input.selectionStart).toBe(input.value.length)
    fireEvent.change(input, { target: { value: '@不存在' } })
    expect(mentions()).toEqual([])
    fireEvent.change(input, { target: { value: '@橘' } })
    rerender(<ChannelsPage {...props({ ...ready, roomId: 2, thinking: {} })} />)
    expect(mentions()).toEqual([])
    rerender(<ChannelsPage {...p} />)
    expect(mentions()).toEqual(['@橘'])
    rerender(<ChannelsPage {...props({ ...ready, members: [], thinking: {} })} />)
    expect(mentions()).toEqual([])
  })

  it('keeps the native textarea during IME composition and synchronizes highlight scrolling', () => {
    const send = vi.fn(async () => {})
    const { container } = render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const text = '@橘\n你好\n'
    fireEvent.compositionStart(input)
    fireEvent.change(input, { target: { value: text } })
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true, keyCode: 229 })
    expect(send).not.toHaveBeenCalled()
    expect(input.parentElement?.classList.contains(css.inputComposing)).toBe(true)
    fireEvent.compositionEnd(input, { data: '你好' })
    expect(input.parentElement?.classList.contains(css.inputComposing)).toBe(false)
    const mirror = container.querySelector('[data-composer-highlights]') as HTMLElement
    expect(mirror.textContent).toBe(text + '\n')
    input.scrollTop = 80
    input.scrollLeft = 12
    fireEvent.scroll(input)
    expect(mirror.scrollTop).toBe(80)
    expect(mirror.scrollLeft).toBe(12)
  })

  it('saves the channel directory before asking to renew and supports later or immediate recreation', async () => {
    const p = props({ ...ready, rooms: [{ id: 1, name: 'general', workspace_path: '/old', effective_lead_id: 'ju' }] })
    const save = vi.fn(async () => {})
    const renew = vi.fn(async () => {})
    render(<ChannelsPage {...p} setWorkspacePath={save} renewRoom={renew} />)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsWorkspace }))
    expect((screen.getByLabelText(zh.workingDirectory) as HTMLInputElement).value).toBe('/old')
    expect(screen.getByText(zh.workingDirectoryHint)).toBeTruthy()
    fireEvent.change(screen.getByLabelText(zh.workingDirectory), { target: { value: '/new' } })
    await act(async () => { fireEvent.submit(screen.getByLabelText(zh.workingDirectory).closest('form')!) })
    expect(save).toHaveBeenCalledWith(1, '/new')
    expect(renew).not.toHaveBeenCalled()
    expect(screen.getByRole('alertdialog')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: zh.renewLater }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    fireEvent.change(screen.getByLabelText(zh.workingDirectory), { target: { value: '/next' } })
    await act(async () => { fireEvent.submit(screen.getByLabelText(zh.workingDirectory).closest('form')!) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.renewNow })) })
    expect(renew).toHaveBeenCalledExactlyOnceWith(1)
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('keeps an offline primary visible with offline styling and its selected name', () => {
    render(<ChannelsPage {...props({
      ...ready, thinking: {}, messages: [],
      members: [{ id: 'ju', name: '橘', kind: 'bot', online: false }],
    })} />)
    const member = memberRow('橘')
    expect(member.parentElement?.classList.contains(css.offline)).toBe(true)
    expect(member.getAttribute('title')).toContain(zh.offline)
    expect(member.querySelector('[data-status]')?.getAttribute('data-status')).toBe('offline')
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    const lead = screen.getByLabelText(zh.channelLead) as HTMLSelectElement
    expect(lead.selectedOptions[0].textContent).toContain('橘')
  })

  it('filters member list and mention candidates by the workspace parent channel', () => {
    const state: ChannelSnapshot = {
      ...ready, roomId: 1000000, messages: [], thinking: {},
      rooms: [...ready.rooms, { id: 1000000, name: '工作区1', kind: 'workspace', parent_id: 2 }],
      members: [
        { id: 'a', name: 'GameOnly', kind: 'dsh', online: true, rooms: [1] },
        { id: 'b', name: 'OfficeOnly', kind: 'dsh', online: true, rooms: [2] },
      ],
    }
    render(<ChannelsPage {...props(state)} />)
    expect(screen.queryByText('GameOnly')).toBeNull()
    expect(screen.getAllByText('OfficeOnly').length).toBeGreaterThan(0)
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '@' } })
    expect(screen.getAllByRole('option').some(o => o.textContent?.includes('OfficeOnly'))).toBe(true)
    expect(screen.getAllByRole('option').some(o => o.textContent?.includes('GameOnly'))).toBe(false)
    fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Escape' })
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    const lead = within(screen.getByRole('combobox', { name: zh.channelLead }))
    expect(lead.queryByRole('option', { name: 'GameOnly' })).toBeNull()
    expect(lead.getByRole('option', { name: 'OfficeOnly' })).toBeTruthy()
  })
  it('edits the three channel settings through shared actions and shows rename failures', async () => {
    const p = props({ ...ready, members: [...ready.members, { id: 'ds', name: '鲸鱼娘', kind: 'dsh', online: true }] })
    const renameRoom = vi.fn(async () => { throw Error('rename failed') })
    render(<ChannelsPage {...p} renameRoom={renameRoom} />)
    const sidebar = within(screen.getByRole('complementary'))
    expect(sidebar.queryByRole('button', { name: zh.lead })).toBeNull()
    expect(sidebar.queryByRole('group', { name: zh.dispatchMode })).toBeNull()
    expect(sidebar.queryByRole('button', { name: zh.channelSettings })).toBeNull()
    expect(screen.getByRole('button', { name: zh.channelSettings })).toBeTruthy()
    expect(screen.getByRole('button', { name: `+ ${zh.addMember}` })).toBeTruthy()
    expect(sidebar.getByRole('button', { name: zh.memberPanelOpen.replace('{name}', '橘') })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    const dialog = within(screen.getByRole('dialog', { name: zh.channelSettings }))
    fireEvent.click(dialog.getByRole('tab', { name: zh.settingsDispatch }))
    fireEvent.click(dialog.getByRole('radio', { name: zh.dispatchTeam }))
    expect(p.setDispatchMode).not.toHaveBeenCalled()
    await act(async () => { fireEvent.change(dialog.getByRole('combobox', { name: zh.channelLead }), { target: { value: 'ds' } }) })
    expect(p.setLead).not.toHaveBeenCalled()
    await act(async () => { fireEvent.click(dialog.getByRole('button', { name: zh.messageSave })) })
    expect(p.setDispatchMode).toHaveBeenCalledWith(1, 'team')
    expect(p.setLead).toHaveBeenCalledWith('ds', 1)
    fireEvent.click(dialog.getByRole('tab', { name: zh.settingsBasic }))
    const name = dialog.getByRole('textbox', { name: zh.channelName })
    fireEvent.change(name, { target: { value: 'bad name' } })
    expect((dialog.getByRole('button', { name: zh.messageSave }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(name, { target: { value: '新频道' } })
    await act(async () => { fireEvent.click(dialog.getByRole('button', { name: zh.messageSave })) })
    expect(renameRoom).toHaveBeenCalledWith(1, '新频道')
    expect(dialog.getByRole('alert').textContent).toBe('rename failed')
  })

  it('keeps workspace names fixed in settings', () => {
    render(<ChannelsPage {...props({ ...ready, rooms: [{ id: 1, name: '工作区1', kind: 'workspace', parent_id: 2 }] })} />)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    const dialog = within(screen.getByRole('dialog', { name: zh.channelSettings }))
    expect((dialog.getByRole('textbox', { name: zh.channelName }) as HTMLInputElement).disabled).toBe(true)
    expect(dialog.getByText(zh.workspaceNameFixed)).toBeTruthy()
  })

  it('opens the / command menu, runs a picked command at the primary role, and keeps the capability help behind /help', async () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: 'ordinary message' } })
    expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
    fireEvent.change(input, { target: { value: '/' } })
    const menu = within(screen.getByRole('region', { name: zh.slashTitle }))
    expect(menu.getAllByRole('option').map(o => /^\/[a-z]+(?: all)?/.exec(o.textContent ?? '')?.[0])).toEqual(['/stop', '/stop all', '/ps', '/new', '/compress', '/model', '/reasoning', '/status', '/usage', '/cron', '/board', '/help'])
    // #1017: the bare menu is split into 控制 / 模型 / 查看.
    for (const title of [zh.slashGroupControl, zh.slashGroupModel, zh.slashGroupView]) expect(menu.getByText(title)).toBeTruthy()
    expect(menu.getByText(zh.slashTitleLead.replace('{name}', '橘'))).toBeTruthy()
    // Filter, then Enter runs the highlighted command.
    fireEvent.change(input, { target: { value: '/mo' } })
    expect(within(screen.getByRole('region', { name: zh.slashTitle })).getAllByRole('option')[0]?.textContent).toContain('/model')
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('@橘 /model')
    // /stop all is not addressed: every bot takes it.
    fireEvent.change(input, { target: { value: '/' } })
    await act(async () => { fireEvent.click(within(screen.getByRole('region', { name: zh.slashTitle })).getByText(zh.slashStopAll)) })
    expect(send).toHaveBeenLastCalledWith('/stop all')
    // /ps fills the composer instead of sending.
    fireEvent.change(input, { target: { value: '/ps' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(input.value).toBe('@橘 /ps ')
    expect(send).toHaveBeenCalledTimes(2)
    // /help shows the existing capability help, with no side effects.
    fireEvent.change(input, { target: { value: '/help' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    const help = within(screen.getByRole('region', { name: zh.capabilities }))
    for (const [name, usage] of [[zh.capabilityTaskBoard, zh.capabilityTaskBoardHelp], [zh.capabilityLead, zh.capabilityLeadHelp]]) {
      fireEvent.click(help.getByRole('button', { name }))
      expect(help.getByRole('status').textContent).toBe(usage)
    }
    fireEvent.click(help.getByRole('button', { name: zh.close }))
    expect(screen.queryByRole('region', { name: zh.capabilities })).toBeNull()
    expect(send).toHaveBeenCalledTimes(2)
  })
  it('addresses a typed command with arguments to the primary role', async () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '/model gpt-6' } })
    expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('@橘 /model gpt-6', undefined, undefined, 1)
  })
  it('refuses an addressed command when the primary role is not a bothouse bot', async () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props({ ...ready, members: [{ id: 'ju', name: '橘', kind: 'dsh', online: true }] }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '/new' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).not.toHaveBeenCalled()
    expect(screen.getByRole('alert').textContent).toBe(zh.slashNoLead)
  })
  it('closes the command menu on an outside press and preserves the slash draft', () => {
    render(<ChannelsPage {...props(ready)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '/' } })
    expect(screen.getByRole('region', { name: zh.slashTitle })).toBeTruthy()
    fireEvent.mouseDown(screen.getByRole('log').parentElement as HTMLElement)
    expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
    expect(input.value).toBe('/')
  })
  it('sends the slash draft with Enter after the command menu is dismissed', async () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '/' } })
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('region', { name: zh.slashTitle })).toBeNull()
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('/', undefined, undefined, 1)
  })
  it('turns the send key into a stop key for the answering DSH member while the draft is empty (#299)', async () => {
    const send = vi.fn(async () => {})
    const dshTeam: ChannelSnapshot = {
      ...ready, members: [{ id: 'ds', name: 'DeepSeek', kind: 'dsh', online: true }],
      leadId: 'ds', effectiveLeadId: 'ds', thinking: { 1: ['ds'] },
    }
    render(<ChannelsPage {...props(dshTeam, send)} />)
    // Before #299 workingBots kept only kind === 'bot', so a DSH team had no stop key at all.
    const stop = screen.getByRole('button', { name: zh.stopReply.replace('{name}', 'DeepSeek') })
    expect(screen.queryByRole('button', { name: zh.sendButton })).toBeNull()
    await act(async () => { fireEvent.click(stop) })
    expect(send).toHaveBeenCalledExactlyOnceWith('@DeepSeek /stop')
    expect(screen.getByRole('status').textContent).toBe(zh.stopPending.replace('{name}', 'DeepSeek'))
  })
  it('offers /stop all in the menu for a DSH team and sends it bare (#299)', async () => {
    const send = vi.fn(async () => {})
    const dshTeam: ChannelSnapshot = {
      ...ready, members: [{ id: 'ds', name: 'DeepSeek', kind: 'dsh', online: true }],
      leadId: 'ds', effectiveLeadId: 'ds', thinking: { 1: ['ds'] },
    }
    render(<ChannelsPage {...props(dshTeam, send)} />)
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '/' } })
    const menu = screen.getByRole('region', { name: zh.slashTitle })
    // /stop all is the channel-wide one: it needs no target member, so it stays enabled in a DSH team.
    const item = within(menu).getByRole('option', { name: /^\/stop all/ })
    expect(item.getAttribute('aria-disabled')).toBeNull()
    await act(async () => { fireEvent.click(item) })
    // Channel-wide, so it goes out without an @ and without a target bot.
    expect(send).toHaveBeenCalledExactlyOnceWith('/stop all')
  })
  it('turns the send key into a stop key for the answering bot while the draft is empty (#1017)', async () => {
    const send = vi.fn(async () => {})
    const view = render(<ChannelsPage {...props(ready, send)} />)
    // No standing interrupt bar: 停频道全部 and 改方向 live in the / menu.
    expect(screen.queryByRole('group', { name: '打断' })).toBeNull()
    const stop = screen.getByRole('button', { name: zh.stopReply.replace('{name}', '橘') })
    expect(screen.queryByRole('button', { name: zh.sendButton })).toBeNull()
    await act(async () => { fireEvent.click(stop) })
    expect(send).toHaveBeenCalledExactlyOnceWith('@橘 /stop')
    expect(screen.getByRole('status').textContent).toBe(zh.stopPending.replace('{name}', '橘'))
    // A second click while stopping sends nothing more.
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.stopReply.replace('{name}', '橘') })) })
    expect(send).toHaveBeenCalledTimes(1)
    // 已停止 only once the bot no longer answers here.
    view.rerender(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    expect(screen.getByText(zh.stopDone.replace('{name}', '橘'))).toBeTruthy()
    // Typing gives the send key back.
    view.rerender(<ChannelsPage {...props(ready, send)} />)
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '换个方向' } })
    expect(screen.getByRole('button', { name: zh.sendButton })).toBeTruthy()
  })
  it('keeps the plain send key when no bot is answering', () => {
    render(<ChannelsPage {...props({ ...ready, thinking: {} })} />)
    expect(screen.queryByRole('button', { name: zh.stopReply.replace('{name}', '橘') })).toBeNull()
    expect(screen.getByRole('button', { name: zh.sendButton })).toBeTruthy()
  })
  it('shows an owner command as one thin line with the bot answer folded in (#1017)', () => {
    const messages: ChannelSnapshot['messages'] = [
      { id: 1, room_id: 1, author_kind: 'user', author: 'owner', name: '我', text: '@橘 /model deepseek-v4', created_at: 1, card: null, from_turn: null },
      { id: 2, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '模型已切到 deepseek-v4\n下一条消息生效', created_at: 2, card: null, from_turn: 0 },
      { id: 3, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '正文回复', created_at: 3, card: null, from_turn: 1 },
    ]
    render(<ChannelsPage {...props({ ...ready, thinking: {}, messages })} />)
    const line = document.querySelector('[data-message-id="1"]') as HTMLElement
    expect(line.className).toContain(css.cmdLine)
    expect(line.textContent).toContain('/model deepseek-v4')
    expect(line.textContent).toContain(zh.cmdTo.replace('{name}', '橘'))
    // The answer is folded into the line (first line; click for the rest), not a bubble of its own.
    expect(document.querySelector('[data-message-id="2"]')).toBeNull()
    const answer = within(line).getByRole('button', { name: '模型已切到 deepseek-v4' })
    fireEvent.click(answer)
    expect(answer.textContent).toContain('下一条消息生效')
    expect(screen.getByText('正文回复')).toBeTruthy()
    // The bot's next real reply keeps its own header: the hidden answer above it is not a bubble to group under.
    expect((document.querySelector('[data-message-id="3"]') as HTMLElement).className).not.toContain(css.grouped)
  })
  it('puts a message on the task board for the primary role and copies its Markdown', async () => {
    const dispatchTask = vi.fn(async () => {})
    const writeText = vi.fn(async () => {})
    Object.defineProperty(globalThis.navigator, 'clipboard', { value: { writeText }, configurable: true })
    const long = '第一行要做的事'.repeat(8)
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0]!, text: `\n${long}\n细节` }] })} dispatchTask={dispatchTask} />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.toolTask })) })
    expect(dispatchTask).toHaveBeenCalledExactlyOnceWith(1, { title: `${long.slice(0, 40)}…`, owner: 'ju', messageId: 1 })
    expect(screen.getByText(zh.toolTasked)).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.toolCopy })) })
    expect(writeText).toHaveBeenCalledExactlyOnceWith(`\n${long}\n细节`)
    expect(screen.getByText(zh.toolCopied)).toBeTruthy()
  })
  it('hides 转任务 without the endpoint', () => {
    render(<ChannelsPage {...props(ready)} />)
    expect(screen.queryByRole('button', { name: zh.toolTask })).toBeNull()
    expect(screen.getByRole('button', { name: zh.reply })).toBeTruthy()
  })
  it('selects dispatch mode and reports a failed save', async () => {
    const save = vi.fn(async () => { throw Error('save failed') })
    render(<ChannelsPage {...props(ready)} setDispatchMode={save} />)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    const selector = screen.getByRole('radio', { name: zh.dispatchMixed })
    expect((selector as HTMLInputElement).checked).toBe(true)
    expect(screen.getByText(zh.dispatchSolo)).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: zh.dispatchTeam })) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.messageSave })) })
    expect(save).toHaveBeenCalledWith(1, 'team')
    expect(screen.getByRole('alert').textContent).toBe('save failed')
    expect((screen.getByRole('radio', { name: zh.dispatchTeam }) as HTMLInputElement).checked).toBe(true)
  })

  it('keeps task owners working in the member list without claiming they are typing', () => {
    const state: ChannelSnapshot = { ...ready, thinking: {}, tasks: [{
      id: 1, room_id: 1, title: 'task', owner: 'ju', owner_name: '橘', status: 'assigned',
      created_by: 'owner', created_by_name: '我', created_at: 1, updated_at: 1,
      parent_task: null, next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, returned_at: null,
    }] }
    const view = render(<ChannelsPage {...props(state)} />)
    const dot = (): string | null | undefined => memberRow('橘').querySelector('[data-status]')?.getAttribute('data-status')
    expect(screen.queryByText('橘 正在输入…')).toBeNull()
    expect(dot()).toBe('busy')
    view.rerender(<ChannelsPage {...props({ ...state, thinking: { 1: ['ju'] } })} />)
    expect(screen.getByText('橘 正在输入…')).toBeTruthy()
    view.rerender(<ChannelsPage {...props({ ...state, thinking: { 2: ['ju'] } })} />)
    expect(screen.queryByText('橘 正在输入…')).toBeNull()
    expect(dot()).toBe('busy')
    expect(memberRow('橘').getAttribute('title')).toContain(zh.working)
  })

  it('hangs a dispatched task card under its dispatch message and keeps the record card once', () => {
    const task = (id: number, status: 'assigned' | 'accepted', assign: number | null, parent: number | null = null) => ({
      id, room_id: 1, title: `title ${id}`, owner: 'ju', owner_name: '橘', status,
      created_by: 'owner', created_by_name: '我', created_at: 1, updated_at: 1,
      parent_task: parent, next_check_at: null, assign_msg_id: assign, result_msg_id: null, note: null, returned_at: null,
    })
    const state: ChannelSnapshot = { ...ready, thinking: {}, messages: [
      { id: 1, room_id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '@橘 title 1', created_at: 1, card: null, from_turn: null },
      { id: 2, room_id: 1, author_kind: 'system', author: 'system', name: '任务', text: '派活 #3 → 橘（我 派）', created_at: 2, card: JSON.stringify({ kind: 'task', task_id: 3, event: 'assign' }), from_turn: null },
    ], tasks: [task(1, 'assigned', 1), task(2, 'assigned', 1, 1), task(3, 'assigned', 2)] }
    const view = render(<ChannelsPage {...props(state)} />)
    const row = (id: number) => view.container.querySelector(`[data-message-id="${id}"]`)!
    expect(within(row(1) as HTMLElement).getAllByText('#1 title 1')).toHaveLength(1)
    expect(row(1).querySelectorAll('[data-anchored-task]')).toHaveLength(1)
    expect(within(row(1) as HTMLElement).getByText('title 2')).toBeTruthy()
    expect(within(row(2) as HTMLElement).getAllByText('#3 title 3')).toHaveLength(1)
    expect(row(2).querySelectorAll('[data-anchored-task]')).toHaveLength(0)
    view.rerender(<ChannelsPage {...props({ ...state, tasks: [task(1, 'accepted', 1), task(2, 'assigned', 1, 1), task(3, 'assigned', 2)] })} />)
    expect(row(1).querySelector('[data-anchored-task="1"] [data-status]')!.getAttribute('data-status')).toBe('accepted')
  })

  it('shows the primary-role selector and saves a changed member', async () => {
    const setLead = vi.fn(async () => {})
    const state: ChannelSnapshot = { ...ready, members: [
      { id: 'ju', name: '橘', kind: 'bot', online: true },
      { id: 'ds', name: '鲸鱼娘', kind: 'dsh', online: true },
    ] }
    render(<ChannelsPage {...props(state)} setLead={setLead} />)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    const lead = screen.getByLabelText(zh.channelLead) as HTMLSelectElement
    expect(lead.selectedOptions[0].textContent).toContain('橘')
    await act(async () => { fireEvent.change(lead, { target: { value: 'ds' } }) })
    expect(setLead).not.toHaveBeenCalled()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.messageSave })) })
    expect(setLead).toHaveBeenCalledExactlyOnceWith('ds', 1)
  })

  it('keeps save disabled when the effective role is unchanged', async () => {
    const setLead = vi.fn(async () => {})
    const state: ChannelSnapshot = { ...ready, leadId: null, effectiveLeadId: 'ju' }
    render(<ChannelsPage {...props(state)} setLead={setLead} />)
    fireEvent.click(screen.getByRole('button', { name: zh.channelSettings }))
    fireEvent.click(screen.getByRole('tab', { name: zh.settingsDispatch }))
    const lead = screen.getByLabelText(zh.channelLead) as HTMLSelectElement
    await act(async () => { fireEvent.change(lead, { target: { value: 'ju' } }) })
    expect((screen.getByRole('button', { name: zh.messageSave }) as HTMLButtonElement).disabled).toBe(true)
    expect(setLead).not.toHaveBeenCalled()
  })

  it('renders a room with a message and a configure-model card without throwing', () => {
    // Regression: the message list once referenced a prop the page never destructured,
    // so any room with a message threw and blanked the whole main panel.
    const card = JSON.stringify({ title: 'model', state: 'error', action: 'configure-model' })
    const withCard: ChannelSnapshot = { ...ready, messages: [...ready.messages, { ...ready.messages[0], id: 2, text: 'need model', card }] }
    expect(() => render(<ChannelsPage {...props(withCard)} />)).not.toThrow()
    expect(screen.getByText('need model')).toBeTruthy()
    expect(screen.getByRole('button', { name: zh.configureModel })).toBeTruthy()
  })

  it('offers model configuration only where a shell can open it', () => {
    const card = JSON.stringify({ title: 'model', state: 'error', action: 'configure-model' })
    const state = { ...ready, messages: [{ ...ready.messages[0], card }] }
    const openModelSettings = vi.fn()
    const view = render(<ChannelsPage {...props(state)} openModelSettings={openModelSettings} />)
    fireEvent.click(screen.getByRole('button', { name: zh.configureModel }))
    expect(openModelSettings).toHaveBeenCalledOnce()
    view.rerender(<ChannelsPage {...props(state)} openModelSettings={undefined} />)
    expect(screen.queryByRole('button', { name: zh.configureModel })).toBeNull()
  })

  it('renders configured rooms, members, working state and message text without interpreting HTML', () => {
    const view = render(<ChannelsPage {...props(ready)} />)
    expect(screen.getByRole('button', { name: 'general' })).toBeTruthy()
    expect(screen.getByText('橘 正在输入…')).toBeTruthy()
    expect(screen.getByText('<script>alert(1)</script>')).toBeTruthy()
    expect(view.container.querySelector('script')).toBeNull()
    view.rerender(<ChannelsPage {...props({ ...ready, phase: 'unavailable' })} />)
    expect(screen.getByRole('status').textContent).toBe(zh.unavailable)
  })

  // #216: a busy lock is not a missing configuration; the page names the holder and its pid.
  it('says which DSH holds the channel data and how to switch, instead of asking to configure collab.yml', () => {
    const holder = { pid: 58278, startedAt: 1_760_000_000_000, dataDir: '/Users/u/.conest-collab', host: 'mac' }
    render(<ChannelsPage {...props({ ...ready, phase: 'locked', lockHolder: holder })} />)
    const notice = screen.getByRole('status').textContent ?? ''
    expect(notice).toContain('58278')
    expect(notice).toContain('/Users/u/.conest-collab')
    expect(notice).toContain('关掉')
    // A reload alone does not bring the refused plugin back, so the advice says restart DSH.
    expect(notice).toContain('重开')
    expect(notice).not.toContain('collab.yml')
    expect(notice).not.toBe(zh.unavailable)
  })

  // #216: busy with no holder record is still "held", never "configure it in collab.yml" —
  // and it must point at the shared directory and the lock file instead of inventing a pid.
  it('says another DSH holds the data even when its record is missing, without inventing a pid', () => {
    render(<ChannelsPage {...props({
      ...ready, phase: 'locked', lockHolder: undefined,
      lockDataDir: '/Users/u/.conest-collab', lockPath: '/Users/u/.conest-collab/collab.lock',
    })} />)
    const notice = screen.getByRole('status').textContent ?? ''
    expect(notice).toContain('另一个 DSH')
    expect(notice).toContain('/Users/u/.conest-collab')
    expect(notice).toContain('lsof /Users/u/.conest-collab/collab.lock')
    // Windows users need a path that works there too; the notice must not be macOS-only.
    expect(notice).toContain('Windows')
    // The pid is unknown, so it must not be invented and the named-holder wording must not run.
    expect(notice).toContain('进程 ' + zh.lockedUnknown)
    // The named-holder wording says when the holder took the lock; this one must not claim it.
    expect(notice).not.toContain('打开，数据目录')
    expect(notice).not.toContain('collab.yml')
    expect(notice).not.toBe(zh.unavailable)
  })

  // #216: the holder quit; a reload is not enough, so the notice asks for a DSH restart.
  it('asks for a DSH restart once the lock is free, not to reload the page', () => {
    render(<ChannelsPage {...props({ ...ready, phase: 'locked', lockFree: true })} />)
    const notice = screen.getByRole('status').textContent ?? ''
    expect(notice).toBe(zh.lockedFree)
    expect(notice).toContain('重开')
    expect(notice).not.toContain('collab.yml')
  })

  // User 12-11 (「还不如做成小弹唱窗 类似discord」): an author's avatar opens the member card beside it.
  it('opens the member card from a message avatar; outside press and Esc close it; @ inserts at the caret, keeping the draft (#123)', () => {
    const send = vi.fn(async () => {})
    const people = { ...ready, thinking: {}, members: [{ id: 'ju', name: '橘', kind: 'human' as const, online: true }], messages: ready.messages.map(message => ({ ...message, author_kind: 'user' as const })) }
    render(<ChannelsPage {...props(people, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '你好世界', selectionStart: 2, selectionEnd: 2 } })
    const avatar = within(screen.getByRole('log')).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', '橘') })
    const card = (): HTMLElement | null => screen.queryByRole('dialog', { name: zh.memberCard.replace('{name}', '橘') })

    // Outside press closes the card; draft untouched, nothing sent.
    fireEvent.click(avatar)
    expect(card()).toBeTruthy()
    expect(avatar.getAttribute('aria-expanded')).toBe('true')
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.pointerDown(screen.getByRole('log'))
    expect(card()).toBeNull()
    expect(input.value).toBe('你好世界')

    // Esc closes it too; the same avatar toggles it.
    fireEvent.click(avatar)
    fireEvent.keyDown(card()!, { key: 'Escape' })
    expect(card()).toBeNull()
    fireEvent.click(avatar)
    fireEvent.click(avatar)
    expect(card()).toBeNull()

    // Pressing inside keeps it open; the @ button inserts at the caret and closes the card.
    fireEvent.click(avatar)
    fireEvent.pointerDown(card()!)
    expect(card()).toBeTruthy()
    fireEvent.click(within(card()!).getByRole('button', { name: zh.memberActionMention }))
    expect(card()).toBeNull()
    expect(input.value).toBe('你好 @橘 世界')
    expect(send).not.toHaveBeenCalled()
  })

  it('right-clicks the exact author avatar to mention at the caret, keeping the draft and focus without sending', () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props({ ...ready, members: [...ready.members, { id: 'bai', name: '小白', kind: 'dsh', online: true }], messages: [ready.messages[0]!, { ...ready.messages[0]!, id: 2, author: 'bai', name: '小白' }] }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '你好 世界', selectionStart: 3, selectionEnd: 3 } })
    fireEvent.select(input, { target: { selectionStart: 3, selectionEnd: 3 } })
    const target = within(screen.getByRole('log')).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', '小白') })
    expect(fireEvent.contextMenu(target)).toBe(false)
    expect(input.value).toBe('你好 @小白 世界')
    expect(document.activeElement).toBe(input)
    expect(send).not.toHaveBeenCalled()
  })

  it.each(['context menu', 'profile card'])('#3237 sends mentions to the selected channel member from the %s', async (entry) => {
    const send = vi.fn(async (_text: string) => {})
    const current = [
      { id: 'here', name: 'Same Name', kind: 'dsh' as const, online: true, rooms: [1] },
      { id: 'also-here', name: 'Different Name', kind: 'dsh' as const, online: true, rooms: [1] },
    ]
    const departed = { ...current[0]!, id: 'departed', rooms: [2] }
    const messages = [departed, current[0]!].map((member, index) => ({
      ...ready.messages[0]!, id: index + 1, author: member.id, name: 'Previous name',
    }))
    const { container } = render(<ChannelsPage {...props({ ...ready, members: [departed, ...current], messages, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox')
    const mentionFrom = (id: number) => {
      const row = container.querySelector<HTMLElement>(`[data-message-id="${id}"]`)!
      const avatar = within(row).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', 'Same Name') })
      if (entry === 'context menu') {
        fireEvent.contextMenu(avatar)
      } else {
        fireEvent.click(avatar)
        const card = within(screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', 'Same Name') }))
        const mention = card.queryByRole('button', { name: zh.memberActionMention })
        if (mention !== null) fireEvent.click(mention)
      }
    }
    const submit = async () => {
      await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
      expect(send).toHaveBeenCalledOnce()
      const text = send.mock.calls[0]![0]
      send.mockClear()
      return current.filter(member => mentionsMember(text, member)).map(member => member.id)
    }

    fireEvent.change(input, { target: { value: 'Draft' } })
    mentionFrom(1)
    expect(await submit()).toEqual([])

    mentionFrom(2)
    expect(await submit()).toEqual(['here'])
  })

  it('keeps system messages and departed authors as plain avatars', () => {
    const messages = [
      { ...ready.messages[0], id: 2, author_kind: 'system' as const },
      { ...ready.messages[0], id: 3, author: 'gone', name: '走了' },
    ]
    render(<ChannelsPage {...props({ ...ready, messages, thinking: {} })} />)
    expect(within(screen.getByRole('log')).queryByRole('button', { name: /的成员操作|的资料/ })).toBeNull()
  })

  it('keeps the draft until acknowledgement, blocks duplicate sends and respects IME and Shift+Enter', async () => {
    let finish!: () => void
    const send = vi.fn(() => new Promise<void>(resolve => { finish = resolve }))
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '@橘 你好' } })
    fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    expect(send).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledExactlyOnceWith('@橘 你好', undefined, undefined, 1)
    expect(input.value).toBe('@橘 你好')
    expect(input.disabled).toBe(true)
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledTimes(1)
    await act(async () => { finish() })
    expect(input.value).toBe('')
    expect(input.disabled).toBe(false)
  })

  it('sends from the send button through the same path as Enter, multi-line drafts included', async () => {
    const send = vi.fn(() => Promise.resolve())
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const button = screen.getByRole('button', { name: '发送' }) as HTMLButtonElement
    expect(input.getAttribute('enterkeyhint')).toBe('send')
    expect(button.disabled).toBe(true)
    fireEvent.change(input, { target: { value: '第一行\n第二行' } })
    expect(button.disabled).toBe(false)
    fireEvent.click(button)
    expect(send).toHaveBeenCalledExactlyOnceWith('第一行\n第二行', undefined, undefined, 1)
    await act(async () => {})
    expect(input.value).toBe('')
  })

  it('#1445 blocks a plain text over the service character cap before any request is sent', () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    // The service compares text.length against MAX_TEXT (collab/store.mjs:8); 131072 「超」字 is
    // ~400 KB, well under the 8 MiB byte budget, so only a character check refuses it here.
    fireEvent.change(input, { target: { value: '超'.repeat(131_072 + 1) } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).not.toHaveBeenCalled()
    expect(screen.getByRole('alert').textContent).toBe('消息太长：一条消息不能超过 131072 字符')
    expect(input.value.length).toBe(131_072 + 1)
  })

  it('#1445 sends a 20000-character message as usual', async () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const text = '字'.repeat(20_000)
    fireEvent.change(input, { target: { value: text } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledExactlyOnceWith(text, undefined, undefined, 1)
    await act(async () => {})
  })

  it('#1445 words a service `too-long` refusal in Chinese instead of its English sentence', async () => {
    const send = vi.fn(async () => { throw new ServiceError(400, 'message exceeds 131072 characters', 'too-long') })
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: 'hello' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(screen.getByRole('alert').textContent).toBe('消息太长：一条消息不能超过 131072 字符')
    expect(screen.getByRole('alert').textContent).not.toContain('message exceeds')
    // The draft stays, so the person can shorten it rather than retype it.
    expect(input.value).toBe('hello')
  })

  it('#1445 words the same refusal on the slash-command send path', async () => {
    const send = vi.fn(async () => { throw new ServiceError(400, 'message exceeds 131072 characters', 'too-long') })
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '/status' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    // sendCommand posts the addressed line directly, without a room id (dsh/packages/client-ui-discord/src/client/ChannelsPage.tsx).
    expect(send).toHaveBeenCalledExactlyOnceWith('@橘 /status')
    expect(screen.getByRole('alert').textContent).toBe('消息太长：一条消息不能超过 131072 字符')
  })

  it('#1445 quotes the cap the service reported, not a hard-coded one', () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props({ ...ready, thinking: {}, maxTextChars: 64 }, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '字'.repeat(65) } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).not.toHaveBeenCalled()
    expect(screen.getByRole('alert').textContent).toBe('消息太长：一条消息不能超过 64 字符')
  })

  it('does not send on the Enter that confirms an iOS/Safari IME composition (keyCode 229)', () => {
    const send = vi.fn(() => Promise.resolve())
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: 'ni hao' } })
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })
    expect(send).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledExactlyOnceWith('ni hao', undefined, undefined, 1)
  })

  it('does not save a message edit on the IME-confirming Enter (keyCode 229)', async () => {
    const mine: ChannelSnapshot = {
      ...ready,
      messages: [{ id: 9, room_id: 1, author_kind: 'user', author: 'owner', name: '我', text: '旧', created_at: 1, card: null, from_turn: null }],
    }
    const editMessage = vi.fn(async () => {})
    render(<ChannelsPage {...props(mine)} editMessage={editMessage} withdrawMessage={vi.fn(async () => {})} />)
    fireEvent.click(screen.getByRole('button', { name: zh.messageEdit }))
    const box = screen.getByRole('textbox', { name: zh.messageEdit })
    fireEvent.change(box, { target: { value: 'xin' } })
    fireEvent.keyDown(box, { key: 'Enter', keyCode: 229 })
    expect(editMessage).not.toHaveBeenCalled()
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(editMessage).toHaveBeenCalledExactlyOnceWith(9, 'xin')
  })

  it('keeps focus in the new edit box when switching the edit to another own message (PR934 F2)', () => {
    const mine: ChannelSnapshot = {
      ...ready,
      messages: [
        { id: 9, room_id: 1, author_kind: 'user', author: 'owner', name: '我', text: '一', created_at: 1, card: null, from_turn: null },
        { id: 10, room_id: 1, author_kind: 'user', author: 'owner', name: '我', text: '二', created_at: 2, card: null, from_turn: null },
      ],
    }
    render(<ChannelsPage {...props(mine)} editMessage={vi.fn(async () => {})} withdrawMessage={vi.fn(async () => {})} />)
    fireEvent.click(screen.getAllByRole('button', { name: zh.messageEdit })[0]!)
    expect((screen.getByRole('textbox', { name: zh.messageEdit }) as HTMLTextAreaElement).value).toBe('一')
    fireEvent.click(screen.getByRole('button', { name: zh.messageEdit }))
    const box = screen.getByRole('textbox', { name: zh.messageEdit }) as HTMLTextAreaElement
    expect(box.value).toBe('二')
    expect(document.activeElement).toBe(box)
  })

  it('does not pick an @ candidate on the IME-confirming Enter (keyCode 229)', () => {
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props(ready, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '@', selectionStart: 1, selectionEnd: 1 } })
    expect(screen.getByRole('listbox')).toBeTruthy()
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })
    expect(input.value).toBe('@')
    expect(screen.getByRole('listbox')).toBeTruthy()
    expect(send).not.toHaveBeenCalled()
  })

  it('uses the short placeholder on touch or narrow screens', () => {
    const original = window.matchMedia
    window.matchMedia = ((query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
    try {
      render(<ChannelsPage {...props(ready)} />)
      expect(screen.getByRole('combobox').getAttribute('placeholder')).toBe('发消息到 #general')
    } finally { window.matchMedia = original }
  })

  it('keeps a failed draft and its error in the room where it was sent', async () => {
    let reject!: (reason: Error) => void
    const send = vi.fn(() => new Promise<void>((_resolve, fail) => { reject = fail }))
    const view = render(<ChannelsPage {...props(ready, send)} />)
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'room one draft' } })
    fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Enter' })
    view.rerender(<ChannelsPage {...props({ ...ready, roomId: 2 }, send)} />)
    await act(async () => { reject(new Error('offline')) })
    expect((screen.getByRole('combobox') as HTMLTextAreaElement).value).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()
    view.rerender(<ChannelsPage {...props(ready, send)} />)
    expect((screen.getByRole('combobox') as HTMLTextAreaElement).value).toBe('room one draft')
    expect(screen.getByRole('alert').textContent).toContain('offline')
  })

  it('autocompletes @ like Discord: filter, arrow keys, Enter inserts, Esc closes, button and member list insert', () => {
    const many: ChannelSnapshot = {
      ...ready,
      thinking: {},
      members: [
        { id: 'owner', name: '我', kind: 'human', online: true },
        { id: 'ju', name: '橘', kind: 'bot', online: true },
        { id: 'ds', name: 'DeepSeek', kind: 'dsh', online: true },
      ],
    }
    const send = vi.fn(async () => {})
    render(<ChannelsPage {...props(many, send)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const type = (value: string) => {
      fireEvent.change(input, { target: { value, selectionStart: value.length, selectionEnd: value.length } })
    }

    type('@')
    expect(input.getAttribute('aria-expanded')).toBe('true')
    expect(screen.getAllByRole('option').map(o => o.textContent)).toEqual([
      expect.stringContaining('DeepSeek'), expect.stringContaining('橘'), expect.stringContaining('我'),
    ])

    type('@d')
    expect(screen.getAllByRole('option')).toHaveLength(1)
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(input.value).toBe('@DeepSeek ')
    expect(send).not.toHaveBeenCalled()
    expect(screen.queryByRole('listbox')).toBeNull()

    type('@DeepSeek 叫 @')
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(screen.getAllByRole('option')[1]?.getAttribute('aria-selected')).toBe('true')
    fireEvent.keyDown(input, { key: 'Tab' })
    expect(input.value).toBe('@DeepSeek 叫 @橘 ')

    type('@DeepSeek 叫 @橘 和 @')
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledExactlyOnceWith('@DeepSeek 叫 @橘 和 @', undefined, undefined, 1)
  })

  it('opens the picker from the @ button and inserts a member clicked in the member list', () => {
    render(<ChannelsPage {...props({ ...ready, thinking: {} })} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '看看', selectionStart: 2, selectionEnd: 2 } })
    fireEvent.click(screen.getByRole('button', { name: zh.mentionButton }))
    expect(input.value).toBe('看看 @')
    expect(screen.getByRole('listbox')).toBeTruthy()
    fireEvent.click(screen.getByRole('option'))
    expect(input.value).toBe('看看 @橘 ')
    // A right click on a member-list row mentions it (a left click opens the member card).
    fireEvent.contextMenu(memberRow('橘'))
    expect(input.value).toBe('看看 @橘 @橘 ')
  })

  it('closes the @ picker on an outside press without touching the draft, and reopens (#125)', () => {
    render(<ChannelsPage {...props({ ...ready, thinking: {} })} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '看看', selectionStart: 2, selectionEnd: 2 } })
    const button = screen.getByRole('button', { name: zh.mentionButton })

    fireEvent.click(button)
    expect(screen.getByRole('listbox')).toBeTruthy()
    // Pressing an option or the textarea is inside the composer: stays open, choice still lands.
    fireEvent.mouseDown(input)
    fireEvent.mouseDown(screen.getByRole('option'))
    expect(screen.getByRole('listbox')).toBeTruthy()
    fireEvent.click(screen.getByRole('option'))
    expect(input.value).toBe('看看 @橘 ')

    fireEvent.click(button)
    expect(input.value).toBe('看看 @橘 @')
    fireEvent.mouseDown(screen.getByRole('log').parentElement as HTMLElement)
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(input.value).toBe('看看 @橘 @')

    // Reopen with the button, then Esc closes while focus stays in the input.
    fireEvent.click(button)
    expect(screen.getByRole('listbox')).toBeTruthy()
    expect(document.activeElement).toBe(input)
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(document.activeElement).toBe(input)
    expect(input.value).toBe('看看 @橘 @ @')
  })

  it('creates a channel from the + button', async () => {
    const p = props({ ...ready, thinking: {} })
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    fireEvent.change(input, { target: { value: 'design' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(p.createRoom).toHaveBeenCalledExactlyOnceWith('design')
  })

  it('does not create a channel on the IME-confirming Enter (keyCode 229)', async () => {
    const p = props({ ...ready, thinking: {} })
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    fireEvent.change(input, { target: { value: 'she ji' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 }) })
    expect(p.createRoom).not.toHaveBeenCalled()
  })

  it.each([2, 1000000])('binds a member submitted from room %i to its chat channel', async (roomId) => {
    const posted: unknown[] = []
    const transport: ChannelTransport = {
      url: path => `/${path}`,
      openEvents: () => ({ onopen: null, onmessage: null, onerror: null, close() {} }),
      fetch: async (url, init) => {
        let body: unknown = { messages: [] }
        if (url === '/collab/api/state') body = {
          ...ready,
          rooms: [...ready.rooms, { id: 1000000, name: '工作区1', kind: 'workspace', parent_id: 2 }],
        }
        if (url === '/collab/api/models') body = { routes: [{ provider: 'relay', name: 'Relay', models: [{ id: 'm1', name: 'M1' }] }] }
        // The member dialog reads the persona library on open; an array keeps it rendering.
        if (url === '/collab/api/personas') body = []
        if (url === '/collab/api/members') {
          expect(init?.method).toBe('POST')
          posted.push(JSON.parse(String(init?.body)))
          body = {}
        }
        return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
      },
    }
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    try {
      await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
      await actions.selectRoom(roomId)
      render(<ChannelsPage {...props(source.getSnapshot())} {...actions} />)
      fireEvent.click(screen.getByRole('button', { name: '+ ' + zh.addMember }))
      const dialog = await screen.findByRole('dialog')
      await act(async () => {})
      await act(async () => { fireEvent.submit(dialog) })
      expect(posted).toEqual([expect.objectContaining({ name: 'DSH', rooms: [2] })])
      expect(screen.queryByRole('dialog')).toBeNull()
    } finally {
      unsubscribe()
    }
  })

  it('adds a member with one role pick and keeps the dialog on a refusal (#1798)', async () => {
    const p = props({ ...ready, thinking: {} })
    ;(p as unknown as { listClis: unknown }).listClis = vi.fn(async () => [{ cli: 'codex', path: '/bin/codex' }])
    ;(p.addMember as ReturnType<typeof vi.fn>).mockRejectedValueOnce(new Error('name Codex is already used by Codex'))
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: '+ ' + zh.addMember }))
    const dialog = await screen.findByRole('dialog')
    await act(async () => {})
    const group = within(screen.getByRole('radiogroup', { name: zh.memberRole }))
    expect(group.getAllByRole('radio').map(r => (r as HTMLInputElement).disabled)).toEqual([false, true, false, true])
    // Antigravity is offered; Gemini CLI is not shown (Google stopped serving personal accounts; the adapter stays).
    expect(group.getAllByRole('radio').map(r => r.parentElement?.textContent)).toEqual(['DSH', `Claude Code (${zh.memberCliMissing})`, 'Codex', `Antigravity (${zh.memberCliMissing})`])
    expect((group.getByRole('radio', { name: 'DSH' }) as HTMLInputElement).checked).toBe(true)
    fireEvent.click(group.getByRole('radio', { name: 'Codex' }))
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.memberAddConfirm })) })
    expect(p.addMember).toHaveBeenCalledWith({ name: 'Codex', nameCustomized: false, persona: '', avatar: '', cli: 'codex', permissionPreset: 'workspace-write' })
    expect(screen.getByRole('alert').textContent).toContain('Codex')
    await act(async () => { fireEvent.submit(dialog) })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('keeps an uploaded portrait on the member card across reconnect and persona save, and after reopening', async () => {
    const coder = { id: 'coder', name: 'Coder', kind: 'dsh' as const, online: true, editable: true, avatar: 'orange' }
    const state = { ...ready, members: [...ready.members, coder], thinking: {} }
    const p = props(state)
    const view = render(<ChannelsPage {...p} />)
    pickMember('Coder')
    const card = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', 'Coder') })
    const updated = { ...coder, avatar: 'upload:coder.png', avatarVersion: 'two' }
    view.rerender(<ChannelsPage {...props({ ...state, phase: 'reconnecting' })} />)
    const restored = props({ ...state, members: [...ready.members, updated] })
    view.rerender(<ChannelsPage {...restored} />)
    const activeCard = await screen.findByRole('dialog', { name: zh.memberCard.replace('{name}', 'Coder') })
    expect(activeCard.querySelector('img[src$="uploads/coder.png?v=two"]')).toBeTruthy()
    const persona = within(activeCard).getByLabelText(zh.memberPersonaShort) as HTMLTextAreaElement
    fireEvent.change(persona, { target: { value: 'updated persona' } })
    await act(async () => { fireEvent.blur(persona) })
    expect(restored.updateMember).toHaveBeenCalledWith('coder', { persona: 'updated persona' })
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    pickMember('Coder')
    expect(screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', 'Coder') }).querySelector('img[src$="uploads/coder.png?v=two"]')).toBeTruthy()
    expect(card).toBeTruthy()
  })

  // User 12-11: 「重构一下 这块设计 还不如做成小弹唱窗 类似discord」 — an avatar opens a small card beside it;
  // everything is edited where it shows: avatar, name, persona, model.
  it('opens the member card from a message or member-row avatar and edits avatar, name, persona and model in place', async () => {
    const ds = { id: 'ds', name: '鲸鱼娘', kind: 'dsh' as const, online: true, editable: true, persona: '写代码的鲸鱼', avatar: 'whale' }
    const state: ChannelSnapshot = {
      ...ready, members: [...ready.members, ds], thinking: {},
      messages: [...ready.messages, { id: 2, room_id: 1, author_kind: 'role', author: 'ds', name: '鲸鱼娘', text: '好', created_at: 2, card: null, from_turn: null }],
    }
    const p = props(state)
    ;(p.listModels as ReturnType<typeof vi.fn>).mockResolvedValue([{ provider: 'relay', name: '中转站', models: [{ id: 'deepseek-v4.1-flash', name: 'deepseek-v4.1-flash' }] }])
    render(<ChannelsPage {...p} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.click(within(screen.getByRole('log')).getByRole('button', { name: zh.memberPanelOpen.replace('{name}', '鲸鱼娘') }))
    const card = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', '鲸鱼娘') })
    expect(card.closest('[aria-modal]')).toBeNull()
    await act(async () => {})
    // Two actions, and 移除 at the foot; no 「…」 menu, no second editor.
    expect(within(card).getByRole('button', { name: zh.memberActionMention })).toBeTruthy()
    expect(within(card).getByRole('button', { name: zh.removeMember })).toBeTruthy()
    expect(within(card).queryByRole('menuitem')).toBeNull()
    // Avatar: one click opens the picker, a portrait saves at once.
    fireEvent.click(within(card).getByRole('button', { name: zh.memberAvatarChangeFor.replace('{name}', '鲸鱼娘') }))
    const picker = within(card).getByRole('radiogroup', { name: zh.memberAvatar })
    expect(picker.querySelector('[role="radio"][title="whale"]')?.getAttribute('aria-checked')).toBe('true')
    await act(async () => { fireEvent.click(picker.querySelector('[role="radio"][title="orange"]') as Element) })
    expect(p.updateMember).toHaveBeenCalledWith('ds', { avatar: 'orange' })
    await waitFor(() => { expect(within(card).queryByRole('radiogroup', { name: zh.memberAvatar })).toBeNull() })
    // Name: a click turns it into an input; Enter saves.
    fireEvent.click(within(card).getByRole('button', { name: `鲸鱼娘 · ${zh.memberRenameHint}` }))
    const name = within(card).getByLabelText(zh.memberRenameLabel.replace('{name}', '鲸鱼娘')) as HTMLInputElement
    fireEvent.change(name, { target: { value: '大鲸鱼' } })
    await act(async () => { fireEvent.keyDown(name, { key: 'Enter' }) })
    expect(p.updateMember).toHaveBeenCalledWith('ds', { name: '大鲸鱼', nameCustomized: true })
    // Persona: edited in place, saved on blur.
    const persona = within(card).getByLabelText(zh.memberPersonaShort) as HTMLTextAreaElement
    expect(persona.value).toBe('写代码的鲸鱼')
    fireEvent.change(persona, { target: { value: '写前端的鲸鱼' } })
    await act(async () => { fireEvent.blur(persona) })
    expect(p.updateMember).toHaveBeenCalledWith('ds', { persona: '写前端的鲸鱼' })
    expect(within(card).getByRole('status').textContent).toBe(zh.memberSaved)
    // Model: a dropdown that saves on change.
    const model = within(card).getByLabelText(zh.memberModelLabel) as HTMLSelectElement
    await act(async () => { fireEvent.change(model, { target: { value: 'relay\u0000deepseek-v4.1-flash' } }) })
    expect(p.updateMember).toHaveBeenCalledWith('ds', { model: { provider: 'relay', model: 'deepseek-v4.1-flash' } })
    expect(screen.queryAllByRole('dialog')).toHaveLength(1)
    // A bot from the config file: the same card read-only, no avatar button, no persona box, no error.
    fireEvent.click(memberRow('橘'))
    const bot = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', '橘') })
    expect(within(bot).queryByRole('button', { name: zh.memberAvatarChangeFor.replace('{name}', '橘') })).toBeNull()
    expect(within(bot).queryByLabelText(zh.memberPersonaShort)).toBeNull()
    expect(within(bot).getByText(zh.memberReadOnlyHint)).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
    // The member list: the row opens the card, the draft stays.
    fireEvent.click(memberRow('鲸鱼娘'))
    expect(screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', '鲸鱼娘') })).toBeTruthy()
    expect(input.value).toBe('')
  })

  it('offers edit and remove only for members created in the UI', async () => {
    const state: ChannelSnapshot = {
      ...ready, thinking: {},
      members: [
        { id: 'ds', name: 'DeepSeek', kind: 'dsh', online: true, model: null, persona: '', editable: false },
        { id: 'coder', name: 'Coder', kind: 'dsh', online: true, model: { provider: 'relay', model: 'm1' }, persona: '写代码', editable: true },
      ],
    }
    const p = props(state)
    render(<ChannelsPage {...p} />)
    // #3083: no hover toolbar on the rows any more.
    expect(screen.queryByRole('button', { name: zh.editMember })).toBeNull()
    // The config-file member's card: its model as text, nothing to edit or remove.
    pickMember('DeepSeek')
    const ds = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', 'DeepSeek') })
    expect(within(ds).getByText(zh.defaultModel)).toBeTruthy()
    expect(within(ds).queryByRole('button', { name: zh.removeMember })).toBeNull()
    pickMember('Coder')
    const coder = screen.getByRole('dialog', { name: zh.memberCard.replace('{name}', 'Coder') })
    await act(async () => {})
    expect((within(coder).getByLabelText(zh.memberModelLabel) as HTMLSelectElement).value).toBe('relay\u0000m1')
    expect((within(coder).getByLabelText(zh.memberPersonaShort) as HTMLTextAreaElement).value).toBe('写代码')
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => { fireEvent.click(within(coder).getByRole('button', { name: zh.removeMember })) })
    expect(p.removeMember).toHaveBeenCalledExactlyOnceWith('coder')
    confirm.mockRestore()
  })

  it('shows member portraits in the list and on messages, and falls back to the initial when the image fails', () => {
    const state: ChannelSnapshot = {
      ...ready, thinking: {},
      members: [
        { id: 'ju', name: '橘', kind: 'bot', online: true, avatar: 'orange' },
        { id: 'far', name: 'Far', kind: 'bot', online: true, avatar: 'http://127.0.0.1:9820/api/v1/library/avatar-image/senpai' },
      ],
    }
    const { container } = render(<ChannelsPage {...props(state)} />)
    const srcs = [...container.querySelectorAll('img')].map(i => i.getAttribute('src'))
    expect(srcs.filter(s => s === 'collab/avatars/orange.png').length).toBeGreaterThanOrEqual(2)
    expect(srcs).toContain('http://127.0.0.1:9820/api/v1/library/avatar-image/senpai')
    const img = container.querySelector('img[src="collab/avatars/orange.png"]') as HTMLImageElement
    fireEvent.error(img)
    expect(img.isConnected).toBe(false)
  })

  it('a member card shows its level in this channel and switches it (#2841)', async () => {
    const state: ChannelSnapshot = {
      ...ready, thinking: {},
      members: [{ id: 'cc', name: 'CC', kind: 'dsh', online: true, cli: 'claude', persona: '', editable: true }],
    }
    const folders = { workspace_path: '/w', extra_paths: [], folder_set: true, shared_with: [], access: { level: 'ask', choice: null, fence: 'full', members: [{ id: 'cc', name: 'CC', mode: 'default', level: 'ask', source: 'channel', fence: 'full', switchable: true }] } }
    const p = { ...props(state), roomFolders: vi.fn(async () => folders), setRoomAccess: vi.fn(async () => ({ ...folders, access: { ...folders.access, level: 'full', members: [{ ...folders.access.members[0]!, level: 'full', source: 'member' }] } })) } as unknown as ChannelsPageProps
    await act(async () => { render(<ChannelsPage {...p} />) })
    pickMember('CC')
    const group = screen.getByRole('radiogroup', { name: zh.memberPermission })
    expect(screen.getByRole('radio', { name: zh.accessAsk }).getAttribute('aria-checked')).toBe('true')
    expect(group.querySelectorAll('[role="radio"]').length).toBe(4)
    expect(screen.getByText(zh.fenceFull)).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: zh.accessFull })) })
    expect(p.setRoomAccess).toHaveBeenCalledExactlyOnceWith(ready.roomId, { level: 'full', member: 'cc' })
  })
  it('keeps the header folder tag after immediately dismissing the folder dialog on a newly created channel', async () => {
    const resolvers = new Map<number, Array<(value: unknown) => void>>()
    const roomFolders = vi.fn((roomId: number) => new Promise(resolve => {
      const list = resolvers.get(roomId) ?? []
      list.push(resolve)
      resolvers.set(roomId, list)
    }))
    const folderActions = {
      roomFolders,
      setRoomFolders: vi.fn(),
      setRoomAccess: vi.fn(),
      pickFolder: vi.fn(async () => ({ cancelled: true })),
      listFolders: vi.fn(async () => ({ path: '/w', parent: '/', home: '/w', dirs: [] })),
      recentFolders: vi.fn(async () => []),
    }
    const baseState: ChannelSnapshot = { ...ready, thinking: {} }
    const view = render(<ChannelsPage {...props(baseState)} {...folderActions} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    fireEvent.change(input, { target: { value: 'design' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })

    const createdState: ChannelSnapshot = {
      ...baseState,
      roomId: 2,
      rooms: [...baseState.rooms, { id: 2, name: 'design', lead_id: null, workspace_path: '/w', kind: 'chat', folder_set: false }],
    }
    await act(async () => { view.rerender(<ChannelsPage {...props(createdState)} {...folderActions} />) })
    expect(screen.getByRole('heading', { name: zh.folderAskTitle })).toBeTruthy()
    const newRoomResolvers = resolvers.get(2) ?? []
    expect(newRoomResolvers.length).toBe(2)

    fireEvent.click(screen.getByRole('button', { name: zh.folderSkip }))
    expect(screen.queryByRole('heading', { name: zh.folderAskTitle })).toBeNull()

    const data = { workspace_path: '/w', extra_paths: [], folder_set: false, shared_with: [], access: { level: 'readonly', choice: 'readonly', members: [] } }
    await act(async () => {
      for (const resolve of newRoomResolvers) resolve(data)
    })
    expect(screen.getByRole('button', { name: new RegExp(zh.folderChoose) })).toBeTruthy()
  })

  it('a member card explains why full access is disabled without a channel folder', async () => {
    const state: ChannelSnapshot = {
      ...ready, thinking: {},
      members: [{ id: 'cc', name: 'CC', kind: 'dsh', online: true, cli: 'claude', persona: '', editable: true }],
    }
    const folders = { workspace_path: '/w', extra_paths: [], folder_set: false, shared_with: [], access: { level: 'readonly', choice: 'readonly', members: [{ id: 'cc', name: 'CC', mode: 'plan', level: 'readonly', source: 'channel', switchable: true }] } }
    const p = { ...props(state), roomFolders: vi.fn(async () => folders), setRoomAccess: vi.fn() } as unknown as ChannelsPageProps
    await act(async () => { render(<ChannelsPage {...p} />) })
    pickMember('CC')
    expect((screen.getByRole('radio', { name: zh.accessFull }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(zh.accessChooseFolder)).toBeTruthy()
  })
  it('guides to add a member when the channel has no role members', async () => {
    const p = props({ ...ready, members: [{ id: 'owner', name: '我', kind: 'human', online: true }], messages: [], thinking: {} })
    render(<ChannelsPage {...p} />)
    expect(screen.getByText(zh.guideNoMembers)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: zh.addMember }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
  })

  it('hides the add-member guide once a role member exists', () => {
    render(<ChannelsPage {...props(ready)} />)
    expect(screen.queryByText(zh.guideNoMembers)).toBeNull()
  })
  it('collapses and restores each side column independently without losing room, draft or messages (#124)', () => {
    const selectRoom = vi.fn()
    const view = render(<ChannelsPage {...props(ready)} selectRoom={selectRoom} />)
    const page = view.container.firstElementChild as HTMLElement
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '草稿' } })
    // 12-11: the members sit in the right column by default; × takes them out, the head button brings them back.
    const baseline = page.className
    fireEvent.click(screen.getByRole('button', { name: zh.collapseRooms }))
    const roomsOnly = page.className
    expect(screen.getByRole('button', { name: zh.expandRooms }).getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(screen.getByRole('button', { name: zh.membersClose }))
    const both = page.className
    expect(new Set([baseline, roomsOnly, both]).size).toBe(3)
    expect(screen.getByRole('button', { name: zh.expandRooms })).toBeTruthy()
    expect((screen.getByRole('combobox') as HTMLTextAreaElement).value).toBe('草稿')
    expect(screen.getByText('<script>alert(1)</script>')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: zh.expandRooms }))
    fireEvent.click(screen.getByRole('button', { name: zh.membersShow }))
    expect(page.className).toBe(baseline)
    expect(screen.getByRole('button', { name: 'general' }).getAttribute('aria-current')).toBe('true')
    expect((screen.getByRole('combobox') as HTMLTextAreaElement).value).toBe('草稿')
    expect(selectRoom).not.toHaveBeenCalled()
  })

  it('groups workspaces into a collapsible 任务工作区 section, auto-exposes running/unread ones with parent tag, and keeps delete on expand', () => {
    const rooms = [
      { id: 1, name: 'general', kind: 'chat' as const, parent_id: null, active: 0 },
      { id: 2, name: 'dev', kind: 'chat' as const, parent_id: null, active: 2 },
      { id: 3, name: '工作区1', kind: 'workspace' as const, parent_id: 1, active: 0, free: true },
      { id: 4, name: '工作区2', kind: 'workspace' as const, parent_id: 1, active: 0, free: false },
      { id: 5, name: '工作区3', kind: 'workspace' as const, parent_id: 2, active: 0, free: true },
    ]
    const deleteWorkspace = vi.fn(async () => {})
    const view = render(<ChannelsPage {...props({ ...ready, rooms, unread: { 5: 2 } })} deleteWorkspace={deleteWorkspace} />)
    const nav = view.container.querySelector('nav') as HTMLElement
    const buttons = [...nav.querySelectorAll('button[aria-current]')].map(b => b.textContent)
    // Chat channels stay separate; running (工作区2) and unread (工作区3) workspaces surface with parent channel tags, idle (工作区1) is collapsed.
    expect(buttons).toEqual(['#general', '#dev', '工作区2general', '工作区3dev2'])
    const wsActive = screen.getByRole('button', { name: '工作区2' })
    expect(wsActive.className).toContain('workspace')
    expect(wsActive.querySelector('[class*="pulseAmber"]')).not.toBeNull()
    expect(screen.queryByRole('button', { name: '工作区1' })).toBeNull()
    expect(within(nav).getByText(zh.workspacesRunning.replace('{count}', '1'))).toBeTruthy()
    // Expand collapsed idle workspaces and verify delete button on idle workspace.
    fireEvent.click(within(nav).getByRole('button', { name: new RegExp(zh.workspacesGroup) }))
    const wsIdle = screen.getByRole('button', { name: '工作区1' })
    expect(wsIdle.querySelector('[class*="pulseAmber"]')).toBeNull()
    expect(wsIdle.textContent).toContain('general')
    expect(within(nav).getByRole('button', { name: zh.workspaceDeleteNamed.replace('{name}', '工作区1') })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'general' }).className).not.toContain('workspace')
    expect(zh.panel).toBe('BotHouse')
  })

  it('replies from a message, shows the quote, cancels, and degrades a deleted original', async () => {
    const send = vi.fn(async () => {})
    const quoted: ChannelSnapshot = {
      ...ready,
      messages: [
        { ...ready.messages[0], id: 1, text: '原话' },
        { ...ready.messages[0], id: 2, author_kind: 'user', author: 'owner', name: '我', text: '回一下', reply_to: { id: 1, author_kind: 'role', author: 'ju', name: '橘', text: '原话' } },
        { ...ready.messages[0], id: 3, author_kind: 'user', author: 'owner', name: '我', text: '回已删', reply_to: { id: 99, deleted: true } },
        { ...ready.messages[0], id: 4, author_kind: 'system', author: 'system', name: '系统', text: '系统通知' },
        { ...ready.messages[0], id: 5, text: '进度', card: JSON.stringify({ title: 'job', state: 'running' }) },
      ],
    }
    const view = render(<ChannelsPage {...props(quoted, send)} />)
    expect(screen.getAllByText('原话')).toHaveLength(2)
    expect(screen.getByText(zh.replyDeleted)).toBeTruthy()
    // Only the three conversation messages offer a reply; system notices and progress cards do not.
    expect(screen.getAllByRole('button', { name: zh.reply })).toHaveLength(3)

    fireEvent.click(screen.getAllByRole('button', { name: zh.reply })[0] as HTMLElement)
    expect(screen.getByText('回复 橘')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: zh.cancelReply }))
    expect(screen.queryByText('回复 橘')).toBeNull()

    fireEvent.click(screen.getAllByRole('button', { name: zh.reply })[0] as HTMLElement)
    const input = screen.getByRole('combobox')
    fireEvent.change(input, { target: { value: '收到' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('收到', 1, undefined, 1)
    expect(screen.queryByText('回复 橘')).toBeNull()

    // The original vanishes while a reply is being written: the bar says so.
    fireEvent.click(screen.getAllByRole('button', { name: zh.reply })[0] as HTMLElement)
    view.rerender(<ChannelsPage {...props({ ...quoted, messages: quoted.messages.slice(1) }, send)} />)
    expect(screen.getByText(`回复 橘 · ${zh.replyDeleted}`)).toBeTruthy()
  })

  it.each(['older', 'newer'])('keeps a reply when its original is outside the %s edge of loaded history', async edge => {
    const send = vi.fn(async () => {})
    const original = { ...ready.messages[0]!, id: 10, text: 'Original message' }
    const initial = { ...ready, thinking: {}, messages: [original] }
    const view = render(<ChannelsPage {...props(initial, send)} />)
    fireEvent.click(screen.getByRole('button', { name: zh.reply }))
    const window = {
      ...initial,
      messages: [{ ...original, id: edge === 'older' ? 11 : 9, text: 'Adjacent message' }],
      hasMoreOlder: edge === 'older',
      hasMoreNewer: edge === 'newer',
    }
    view.rerender(<ChannelsPage {...props(window, send)} />)
    expect(screen.getByText('回复 橘')).toBeTruthy()
    expect(screen.queryByText(`回复 橘 · ${zh.replyDeleted}`)).toBeNull()
    const input = screen.getByRole('combobox')
    fireEvent.change(input, { target: { value: 'Keep the quote' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('Keep the quote', 10, undefined, 1)
  })

  it('keeps the draft when the server refuses an unavailable quote', async () => {
    const send = vi.fn<ChannelsPageProps['send']>()
      .mockRejectedValueOnce(new ServiceError(400, 'the message being replied to does not exist', 'reply-missing'))
      .mockResolvedValueOnce(undefined)
    render(<ChannelsPage {...props({ ...ready, thinking: {} }, send)} />)
    fireEvent.click(screen.getByRole('button', { name: zh.reply }))
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: 'Preserve the draft' } })
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(screen.getByRole('alert').textContent).toBe('原消息无法引用。取消回复后可重新发送。')
    expect(input.value).toBe('Preserve the draft')
    fireEvent.click(screen.getByRole('button', { name: zh.cancelReply }))
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenLastCalledWith('Preserve the draft', undefined, undefined, 1)
    expect(input.value).toBe('')
  })
})

describe('progress card detail/brief view', () => {
  const progress = (roomId: number, id: number): ChannelSnapshot['messages'][number] => ({
    id, room_id: roomId, author_kind: 'role', author: 'ju', name: '橘', created_at: 1, from_turn: null,
    text: '第 2 步 · 5秒\n🔧 Bash — go test ./...',
    card: JSON.stringify({ title: 'Codex · 处理中', state: 'running', steps: 2, elapsed_sec: 5, brief: '第 2 步 · 5秒\n🔧 Bash · 进行中' }),
  })
  afterEach(() => { localStorage.clear() })

  it('starts brief, switches to detail, and remembers the choice per room', () => {
    const state: ChannelSnapshot = { ...ready, messages: [progress(1, 10)] }
    const first = render(<ChannelsPage {...props(state)} />)
    expect(within(screen.getByRole('log')).getByText(/Bash · 进行中/)).toBeTruthy()
    expect(screen.queryByText(/go test/)).toBeNull()
    expect(screen.getByRole('button', { name: zh.cardViewBrief }).getAttribute('aria-pressed')).toBe('true')
    fireEvent.click(screen.getByRole('button', { name: zh.cardViewDetail }))
    expect(screen.getByText(/go test/)).toBeTruthy()
    expect(screen.getByRole('button', { name: zh.cardViewDetail }).getAttribute('aria-pressed')).toBe('true')
    first.unmount()

    // A fresh page (reload) starts in the remembered view for that room ...
    render(<ChannelsPage {...props(state)} />)
    expect(screen.getByText(/go test/)).toBeTruthy()
    cleanup()
    // ... while another room keeps the default.
    render(<ChannelsPage {...props({ ...ready, roomId: 2, messages: [progress(2, 11)] })} />)
    expect(within(screen.getByRole('log')).getByText(/Bash · 进行中/)).toBeTruthy()
  })

  it('cards without a brief rendering show their text and no switch', () => {
    const card = JSON.stringify({ title: 'model', state: 'error', action: 'configure-model' })
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], id: 2, text: 'need model', card }] })} />)
    expect(screen.getByText('need model')).toBeTruthy()
    expect(screen.queryByRole('button', { name: zh.cardViewBrief })).toBeNull()
  })
  it('shows a bot voice clip as an audio player with a download link', () => {
    const withAudio: ChannelSnapshot = { ...ready, messages: [{ ...ready.messages[0], id: 3, text: '', attachments: [
      { id: '33333333-3333-3333-3333-333333333333', name: 'voice.mp3', mime: 'audio/mpeg', size: 1024 },
    ] }] }
    const { container } = render(<ChannelsPage {...props(withAudio, vi.fn(async () => {}))} />)
    const audio = container.querySelector('audio')
    expect(audio?.getAttribute('src')).toBe('collab/api/attachments/33333333-3333-3333-3333-333333333333')
    expect(audio?.hasAttribute('controls')).toBe(true)
    expect(screen.getByText(/voice\.mp3/).closest('a')?.getAttribute('download')).toBe('voice.mp3')
  })

  it('#144 shows message attachments and sends a pasted image without text', async () => {
    const withFiles: ChannelSnapshot = { ...ready, messages: [{ ...ready.messages[0], id: 2, text: '', attachments: [
      { id: '11111111-1111-1111-1111-111111111111', name: 'shot.png', mime: 'image/png', size: 4 },
      { id: '22222222-2222-2222-2222-222222222222', name: 'run.log', mime: 'text/plain', size: 2048 },
    ] }] }
    const send = vi.fn(async () => {})
    // #197: the image preview comes from an object URL of the picked File, not a base64 copy.
    vi.stubGlobal('URL', Object.assign(Object.create(URL), {
      createObjectURL: vi.fn(() => 'blob:paste'), revokeObjectURL: vi.fn(),
    }))
    // The file streams up first; the message names what the service stored.
    const uploadAttachment = vi.fn(async (file: File) => ({ id: '33333333-3333-3333-3333-333333333333', name: file.name, mime: file.type, size: file.size }))
    render(<ChannelsPage {...props(withFiles, send)} uploadAttachment={uploadAttachment} />)
    expect((screen.getByAltText('shot.png') as HTMLImageElement).getAttribute('src')).toBe('collab/api/attachments/11111111-1111-1111-1111-111111111111')
    expect(screen.getByText(/run\.log/).closest('a')?.getAttribute('download')).toBe('run.log')

    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const file = new File([new Uint8Array([1, 2, 3])], 'paste.png', { type: 'image/png' })
    await act(async () => { fireEvent.paste(input, { clipboardData: { files: [file], types: ['Files'] } }) })
    await vi.waitFor(() => expect(screen.getByAltText('paste.png')).toBeTruthy())
    expect(uploadAttachment).toHaveBeenCalledOnce()
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).toHaveBeenCalledExactlyOnceWith('', undefined, [{ id: '33333333-3333-3333-3333-333333333333', name: 'paste.png', mime: 'image/png', size: 3 }], 1)
    vi.unstubAllGlobals()
  })

  it('#197 refuses a file over the channel limit while picking it, and sends nothing', async () => {
    const send = vi.fn(async () => {})
    const uploadAttachment = vi.fn(async (file: File) => ({ id: 'x', name: file.name, mime: file.type, size: file.size }))
    render(<ChannelsPage {...props({ ...ready, maxUploadBytes: 1024 }, send)} uploadAttachment={uploadAttachment} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    const file = new File([new Uint8Array(4096)], 'movie.mp4', { type: 'video/mp4' })
    await act(async () => { fireEvent.paste(input, { clipboardData: { files: [file], types: ['Files'] } }) })
    expect(uploadAttachment).not.toHaveBeenCalled()
    // The pending chip names the file, its size and why it cannot go, in human units.
    expect(screen.getAllByText(/movie\.mp4/).length).toBeGreaterThan(0)
    expect(screen.getByText('4 KB')).toBeTruthy()
    // The chip itself says which limit it broke, so the reason is visible before Enter.
    expect(screen.getAllByText(/超过单个文件上限 1 KB/).length).toBe(1)
    await act(async () => { fireEvent.keyDown(input, { key: 'Enter' }) })
    expect(send).not.toHaveBeenCalled()
    expect(screen.getByRole('alert').textContent).toContain('movie.mp4')
    expect(screen.getByRole('alert').textContent).toContain('1 KB')
  })
})

// #118: exercise the host renderer, rather than mocking Markdown into plain text.
it('renders Markdown and KaTeX for history, incremental replies and permission text (#118)', () => {
  const body = '| name | value |'+String.fromCharCode(10)+'| --- | --- |'+String.fromCharCode(10)+'| row | cell |'+String.fromCharCode(10,10)+'**bold**\n\n- item\n\n$7^3 = 7 \\times 7 \\times 7 = 343$'
  const message = { ...ready.messages[0], text: body }
  const view = render(<ChannelsPage {...props({ ...ready, messages: [message] })} />)
  expect(view.container.querySelector('strong')?.textContent).toBe('bold')
  expect(view.container.querySelector('table td')?.textContent).toBe('row')
  expect(view.container.querySelector('li')?.textContent).toBe('item')
  expect(view.container.querySelector('.katex')).not.toBeNull()
  view.rerender(<ChannelsPage {...props({ ...ready, messages: [{ ...message, text: '**new**' }] })} />)
  expect(view.container.querySelector('strong')?.textContent).toBe('new')
  view.rerender(<ChannelsPage {...props({ ...ready, messages: [{ ...message, card: JSON.stringify({ title: 'approval' }) }] })} />)
  expect(view.container.querySelector('.katex')).not.toBeNull()
})

it('keeps code dollars literal and blocks raw HTML and unsafe links (#118)', () => {
  const body = ['~~~sh', 'echo "$HOME"', '~~~', '', '<script>alert(1)</script>', '', '[bad](javascript:alert(1))', '', '$\\notacommand$'].join('\n')
  const view = render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], text: body }] })} />)
  expect(view.container.querySelector('pre code')?.textContent).toContain('$HOME')
  expect(view.container.querySelector('pre .katex')).toBeNull()
  expect(view.container.querySelector('script')).toBeNull()
  expect(view.container.querySelector('a[href^="javascript:"]')).toBeNull()
  expect(view.container.textContent).toContain('notacommand')
})

// #146: the retry label must end. "Retrying" is shown only while the request is in
// flight; once it settles the server marks the card 'retried' and the button goes away.
it('shows retrying only while the retry request is pending, then hides the button (#146)', async () => {
  let finish: () => void = () => {}
  const retryMessage = vi.fn(() => new Promise<void>(resolve => { finish = resolve }))
  const card = JSON.stringify({ title: 'err', state: 'failed', action: 'configure-model' })
  const failed: ChannelSnapshot = { ...ready, messages: [{ ...ready.messages[0], id: 2, text: 'boom', card }] }
  const view = render(<ChannelsPage {...{ ...props(failed), retryMessage }} />)
  fireEvent.click(screen.getByRole('button', { name: zh.retry }))
  expect(screen.getByRole('button', { name: zh.retrying })).toBeTruthy()
  await act(async () => { finish() })
  expect(screen.queryByRole('button', { name: zh.retrying })).toBeNull()
  const settled = { ...failed, messages: [{ ...failed.messages[0], card: JSON.stringify({ title: 'err', state: 'retried', action: 'configure-model' }) }] }
  view.rerender(<ChannelsPage {...{ ...props(settled), retryMessage }} />)
  expect(screen.queryByRole('button', { name: zh.retry })).toBeNull()
  expect(screen.queryByRole('button', { name: zh.retrying })).toBeNull()
  expect(screen.getByRole('button', { name: zh.configureModel })).toBeTruthy()
})

describe('multi-line messages and the narrow composer', () => {
  const cssText = () => readFileSync(join(import.meta.dirname, '../src/client/ChannelsPage.module.css'), 'utf8').replace(/\r\n/g, '\n')
  const rule = (selector: string) => {
    const at = cssText().indexOf(selector + ' {')
    expect(at).toBeGreaterThanOrEqual(0)
    return cssText().slice(at, cssText().indexOf('}', at))
  }

  it('keeps single newlines of a message as line breaks, without breaking code blocks or lists', () => {
    const text = '回车测试甲\n回车测试乙\n\n```\ncode 1\ncode 2\n```\n\n- 一\n- 二'
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], id: 3, text }] })} />)
    const paragraph = screen.getByText(/回车测试甲/)
    expect(paragraph.tagName).toBe('P')
    expect(paragraph.querySelectorAll('br')).toHaveLength(1)
    expect(paragraph.textContent?.replace(/\n/g, '')).toBe('回车测试甲回车测试乙')
    expect(document.querySelector('pre')?.textContent).toContain('code 1\ncode 2')
    expect(document.querySelector('pre br')).toBeNull()
    expect(Array.from(document.querySelectorAll('li')).map(li => li.textContent)).toEqual(['一', '二'])
    expect(document.querySelectorAll('li br')).toHaveLength(0)
    // Line breaks come from <br>, not from whitespace styling, so markdown's own "\n" text stays invisible.
    // The composer mirror preserves raw whitespace; Markdown message text still must not.
    expect(rule('.text')).not.toContain('pre-wrap')
  })

  // Before this fix (develop) messages went to MarkdownText unchanged; these shapes must render the same.
  it.each([
    ['loose list', '- 一\n\n- 二\n\n- 三'],
    ['list item with sub-list and code', '- 一\n  - 子\n- 二\n\n  ```\n  x = 1\n  ```'],
    ['hard breaks', '行一  \n行二\\\n行三'],
    ['table', '| a | b |\n| --- | --- |\n| 1 | 2 |'],
  ])('renders a %s exactly as before (no extra blank lines)', (_name, text) => {
    const labels = { code: { copyLabel: zh.copyCode, copiedLabel: zh.copiedCode }, footnotes: zh.footnotes }
    const markdown = () => document.querySelector('[class*="_markdown_"]')?.innerHTML
    render(<MarkdownText text={text} labels={labels} />)
    const before = markdown()
    expect(before).toBeTruthy()
    cleanup()
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], id: 3, text }] })} />)
    expect(markdown()).toBe(before)
  })

  // Markdown that members actually send, with the edge cases earlier line-regex versions got wrong.
  // Against develop (text unchanged) the only difference allowed is a <br> where a paragraph had a
  // soft line ending; code, math, tables and HTML render byte for byte the same.
  it.each([
    ['inline code at line start', '```x``` 是行内\n甲\n乙', 2],
    ['fence on a list item line', '- ```bash\n  a\n  b\n  ```\n\n甲\n乙', 1],
    ['fence in a block quote', '> 引\n> ```\n> a\n> b\n> ```\n> 尾', 0],
    ['fence in a nested list', '- 外\n  - 内\n    ```\n    a\n    b\n    ```', 0],
    ['unclosed fence', '前\n甲\n\n```\na\nb', 1],
    ['quoted fence ended by the quote', '> ```\n> a\n\n甲\n乙', 1],
    ['inline code across lines', '用 `a\nb` 跑\n下一行', 1],
    ['trailing backslash and spaces', '行一  \n行二\\\n行三\n行四', 1],
    ['math block', '前\n\n$$\na\nb\n$$\n\n后\n行', 1],
    ['TeX display math', '\\[\na \\\\\nb\n\\]\n\n后', 0],
    ['table', '说明\n\n| a | b |\n| --- | --- |\n| 1 | 2 |', 0],
    ['HTML block', '<div>\na\nb\n</div>', 0],
    ['CRLF', '甲\r\n乙\r\n\r\n```\r\na\r\nb\r\n```', 1],
  ])('renders %s like develop plus line breaks', (_name, text, breaks) => {
    const labels = { code: { copyLabel: zh.copyCode, copiedLabel: zh.copiedCode }, footnotes: zh.footnotes }
    const markdown = () => document.querySelector('[class*="_markdown_"]')?.innerHTML ?? ''
    const codes = () => Array.from(document.querySelectorAll('pre, code, .katex-display')).map(node => node.textContent?.replace(/\r/g, ''))
    render(<MarkdownText text={text} labels={labels} />)
    const before = markdown()
    const beforeCodes = codes()
    const beforeBreaks = document.querySelectorAll('br').length
    expect(before).toBeTruthy()
    cleanup()
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], id: 3, text }] })} />)
    expect(document.querySelectorAll('[class*="_markdown_"] br').length - beforeBreaks).toBe(breaks)
    expect(codes()).toEqual(beforeCodes)
    for (const code of codes()) expect(code).not.toMatch(/ \n/)
    // CRLF becomes LF before parsing, so code copied from a CRLF message has LF line endings.
    const plain = (html: string) => html.replace(/<br>\n?/g, '\n').replace(/\r/g, '')
    expect(plain(markdown())).toBe(plain(before))
  })

  it('breaks a continued list item onto its own line', () => {
    render(<ChannelsPage {...props({ ...ready, messages: [{ ...ready.messages[0], id: 3, text: '- 甲\n  续行\n- 乙' }] })} />)
    const items = document.querySelectorAll('li')
    expect(items).toHaveLength(2)
    expect(items[0].querySelectorAll('br')).toHaveLength(1)
    expect(items[1].querySelectorAll('br')).toHaveLength(0)
  })

  it('keeps the composer placeholder on one line and the text box flexible', () => {
    const placeholder = rule('.input::placeholder')
    expect(placeholder).toContain('white-space: nowrap')
    expect(placeholder).toContain('text-overflow: ellipsis')
    const input = rule('.input')
    expect(input).toContain('flex: 1')
    expect(input).toContain('min-width: 0')
    expect(cssText()).toMatch(/@media \(max-width: 600px\) \{\n {2}\.composer \{ padding: 0 8px 8px; \}/)
  })

  // 用户 2026-11-06 09:15「dsh肥鱼这个头像被压扁了 修一下」：左栏主角色卡是 flex 行，
  // 头像固定 36px 但没挡收缩，名称+状态+提示一长就被压窄（无头 Chrome 实测 22.9×36）。
  it('keeps member avatars square and removes the subtracted left-rail lead card (#2461)', () => {
    const avatar = rule('.avatar')
    expect(avatar).toContain('width: 36px')
    expect(avatar).toContain('height: 36px')
    expect(avatar).toContain('flex: 0 0 auto')
    const view = render(<ChannelsPage {...props(ready)} />)
    expect(view.container.querySelector(`.${css.leadCard}`)).toBeNull()
  })
  it('#1020 shows 排队 N 条 in the typing line and tags each waiting message, keeping its 撤回 in reach', () => {
    const own = (id: number, text: string) => ({ id, room_id: 1, author_kind: 'user' as const, author: 'owner', name: '我', text, created_at: id, card: null, from_turn: null })
    const state: ChannelSnapshot = { ...ready, messages: [...ready.messages, own(2, '一'), own(3, '二'), own(4, '三')], queued: { 1: { ju: [3, 4] } } }
    const view = render(<ChannelsPage {...props(state)} />)
    expect(screen.getByRole('button', { name: '排队 2 条' })).toBeTruthy()
    const waiting = [...view.container.querySelectorAll('[data-queued]')].map(row => row.getAttribute('data-message-id'))
    expect(waiting).toEqual(['3', '4'])
    const tag = within(view.container.querySelector('[data-message-id="3"]') as HTMLElement).getByText(zh.queuedTag)
    expect(tag.getAttribute('title')).toBe('等 橘 忙完再处理，撤回就不发了')
    expect(within(view.container.querySelector('[data-message-id="3"]') as HTMLElement).getByRole('button', { name: zh.messageWithdraw })).toBeTruthy()
    expect(view.container.querySelector('[data-message-id="2"][data-queued]')).toBeNull()
    view.rerender(<ChannelsPage {...props({ ...state, queued: { 1: {} } })} />)
    expect(screen.queryByRole('button', { name: /排队/ })).toBeNull()
  })

  it('#1020 a reply with memory sources shows a badge that opens to their titles', () => {
    const reply = { id: 5, room_id: 1, author_kind: 'role' as const, author: 'ju', name: '橘', text: '照做了', created_at: 5, card: null, from_turn: 1,
      memories: [{ id: 'bots/team.md#0123456789', ref: '0123456789', page: 'bots/team.md', title: '派活前先看队友状态' }, { id: 'x.md#aaaaaaaaaa', ref: 'aaaaaaaaaa', page: 'x.md', title: '' }] }
    render(<ChannelsPage {...props({ ...ready, messages: [reply] })} />)
    const badge = screen.getByRole('button', { name: /记忆 2/ })
    expect(badge.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('派活前先看队友状态')).toBeNull()
    fireEvent.click(badge)
    const list = screen.getByRole('list', { name: zh.memoryList })
    expect(within(list).getByText('派活前先看队友状态')).toBeTruthy()
    expect(within(list).getByText('bots/team.md #0123456789')).toBeTruthy()
    expect(within(list).getByText(zh.memoryMoved)).toBeTruthy()
  })
  it('#3121 the create button makes a channel and cancel closes the input without one', async () => {
    const p = props({ ...ready, thinking: {} })
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    fireEvent.change(input, { target: { value: 'design' } })
    const create = screen.getByRole('button', { name: zh.newRoomCreate })
    expect((create as HTMLButtonElement).disabled).toBe(false)
    await act(async () => { fireEvent.click(create) })
    expect(p.createRoom).toHaveBeenCalledExactlyOnceWith('design')
  })

  it('#3121 the create button stays disabled on an empty or blank name', () => {
    const p = props({ ...ready, thinking: {} })
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    const create = screen.getByRole('button', { name: zh.newRoomCreate }) as HTMLButtonElement
    expect(create.disabled).toBe(true)
    fireEvent.change(input, { target: { value: '   ' } })
    expect(create.disabled).toBe(true)
    fireEvent.change(input, { target: { value: 'x' } })
    expect(create.disabled).toBe(false)
  })

  it('#3121 cancel closes the input without creating a channel', () => {
    const p = props({ ...ready, thinking: {} })
    render(<ChannelsPage {...p} />)
    fireEvent.click(screen.getByRole('button', { name: zh.newRoom }))
    const input = screen.getByRole('textbox', { name: zh.newRoom })
    fireEvent.change(input, { target: { value: 'design' } })
    fireEvent.click(screen.getByRole('button', { name: zh.cancel }))
    expect(screen.queryByRole('textbox', { name: zh.newRoom })).toBeNull()
    expect(p.createRoom).not.toHaveBeenCalled()
  })

  it('#3117 the @ menu shows no internal id on the human row and no tag the name already says', () => {
    const many: ChannelSnapshot = {
      ...ready,
      thinking: {},
      members: [
        { id: 'owner', name: '我', kind: 'human', online: true },
        { id: 'cx', name: 'Codex CLI', kind: 'bot', cli: 'codex', online: true },
        { id: 'ju', name: '橘', kind: 'bot', online: true },
      ],
    }
    render(<ChannelsPage {...props(many)} />)
    const input = screen.getByRole('combobox') as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '@', selectionStart: 1, selectionEnd: 1 } })
    const ownerRow = screen.getAllByRole('option').find(o => o.textContent?.includes('我'))!
    expect(ownerRow.textContent).not.toContain('@owner')
    const codexRow = screen.getAllByRole('option').find(o => o.textContent?.includes('Codex CLI'))!
    // The name already reads "Codex"; the tag would say it twice (#3117).
    expect(codexRow.querySelector(`.${css.tag}`)).toBeNull()
  })

  it('#3118 a tall message folds behind a toggle and expands back', () => {
    const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollHeight')
    Object.defineProperty(HTMLElement.prototype, 'scrollHeight', {
      configurable: true,
      get(this: HTMLElement) { return this.classList.contains(css.text) ? 600 : 0 },
    })
    try {
      const tall = { id: 7, room_id: 1, author_kind: 'role' as const, author: 'ju', name: '橘', text: 'line\n'.repeat(60), created_at: 7, card: null, from_turn: null }
      render(<ChannelsPage {...props({ ...ready, messages: [tall] })} />)
      const text = document.querySelector(`.${css.text}`)!
      expect(text.classList.contains(css.textFolded)).toBe(true)
      const toggle = screen.getByRole('button', { name: zh.messageFoldMore })
      fireEvent.click(toggle)
      expect(text.classList.contains(css.textFolded)).toBe(false)
      expect(screen.getByRole('button', { name: zh.messageFoldLess })).toBeTruthy()
      cleanup()
      // A reply still streaming in stays open while its text grows past the fold height.
      const view = render(<ChannelsPage {...props({ ...ready, messages: [{ ...tall, text: 'line' }] })} />)
      view.rerender(<ChannelsPage {...props({ ...ready, messages: [tall] })} />)
      expect(document.querySelector(`.${css.text}`)!.classList.contains(css.textFolded)).toBe(false)
    } finally {
      if (original !== undefined) Object.defineProperty(HTMLElement.prototype, 'scrollHeight', original)
      else delete (HTMLElement.prototype as unknown as Record<string, unknown>).scrollHeight
    }
  })

  it('#3125 the jump pill hides once shrunk content fits without a scroll event', () => {
    const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollHeight')
    let height = 1000
    Object.defineProperty(HTMLElement.prototype, 'scrollHeight', {
      configurable: true,
      get(this: HTMLElement) { return this.classList.contains(css.log) ? height : 0 },
    })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
      configurable: true,
      get(this: HTMLElement) { return this.classList.contains(css.log) ? 800 : 0 },
    })
    try {
      const view = render(<ChannelsPage {...props({ ...ready, thinking: {} })} />)
      const log = document.querySelector(`.${css.log}`) as HTMLElement
      // The user scrolled up: no longer at the bottom, the pill appears.
      log.scrollTop = 0
      fireEvent.scroll(log)
      expect(screen.queryByText(new RegExp(zh.jumpLatest))).toBeTruthy()
      // The content shrinks (the guide card closes) but scrollTop never moves: no scroll event.
      height = 700
      view.rerender(<ChannelsPage {...props({ ...ready, thinking: {}, messages: [...ready.messages, { id: 2, room_id: 1, author_kind: 'role' as const, author: 'ju', name: '橘', text: 'more', created_at: 2, card: null, from_turn: null }] })} />)
      expect(screen.queryByText(new RegExp(zh.jumpLatest))).toBeNull()
    } finally {
      if (original !== undefined) Object.defineProperty(HTMLElement.prototype, 'scrollHeight', original)
      else delete (HTMLElement.prototype as unknown as Record<string, unknown>).scrollHeight
      delete (HTMLElement.prototype as unknown as Record<string, unknown>).clientHeight
    }
  })

})
