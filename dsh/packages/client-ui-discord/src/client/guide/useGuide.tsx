/**
 * #2404: everything ChannelsPage needs from the guide, as one hook: the card for the top of the log, the foot for
 * the bottom of the channel column, the 添加 AI 队友 dialog, and `openInstall` for the 添加成员 buttons.
 * Nothing shows when the host has no /collab/api/clis routes (DSH plugin host) or on a friend's page.
 */
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { TranslateNS } from '@deepseek-ai/dsh-client-ui-slots'
import type { NS } from '../locales.ts'
import type { ChannelMember, ChannelMessage } from '../channel-source.ts'
import { copyText } from '../clipboard.ts'
import { NO_GUIDE, type GateInfo, type GateMode, type GuideActions, type GuideData } from './cli-source.ts'
import { aiConnected, cliCards, connectedChoices, connectedNames, firstMessage, guideSteps, moreCards, nextCli, primaryDone, readiness, splitUsable, talked as hasTalked } from './guide-model.ts'
import { HeartbeatRow } from '../../shared/HeartbeatControl.tsx'
import type { RowHandlers, RowUi } from './CliRow.tsx'
import { GuideCard, GuideFoot, InstallDialog } from './GuideViews.tsx'

type T = TranslateNS<typeof NS>

/** Same key as the old page, so a guide closed there stays closed here. */
export const COLLAPSED_KEY = 'bothouse.guide.collapsed'

const readCollapsed = (): boolean => { try { return globalThis.localStorage?.getItem(COLLAPSED_KEY) === '1' } catch { return false } }
const writeCollapsed = (value: boolean): void => {
  try { if (value) globalThis.localStorage?.setItem(COLLAPSED_KEY, '1'); else globalThis.localStorage?.removeItem(COLLAPSED_KEY) } catch { /* private mode */ }
}
/** #2734 谁来接话 was answered in the guide (the mode itself lives in the bridge config), so it stays done across reloads. */
export const GATE_KEY = 'bothouse.guide.gate'
const readGate = (): boolean => { try { return globalThis.localStorage?.getItem(GATE_KEY) === '1' } catch { return false } }
const writeGate = (): void => { try { globalThis.localStorage?.setItem(GATE_KEY, '1') } catch { /* private mode */ } }
const messageOf = (error: unknown): string => error instanceof Error ? error.message : String(error)

export interface GuideInput {
  readonly actions: GuideActions | undefined
  readonly data: GuideData | undefined
  readonly guest: boolean | undefined
  /** Run by standalone.mjs, whose host always has the CLI routes: the card shows 正在检查本机… while the first check runs. */
  readonly standalone?: boolean | undefined
  readonly roomId: number | undefined
  /** A private chat shows no card (the foot stays). */
  readonly dm: boolean
  /** #3150: onboarding belongs to the first channel only; later channels start blank. */
  readonly primary?: boolean
  readonly members: readonly ChannelMember[]
  readonly messages: readonly ChannelMessage[]
  /** #2731 选主 bot: the product-wide primary role now (selected, else the fallback) and whether the user picked it. */
  readonly leadId?: string | null | undefined
  readonly leadPicked?: boolean | undefined
  /** Put text in the composer (发第一条消息). */
  readonly fill: (text: string) => void
  /** Open MemberDialog to add (null) or edit a member. */
  readonly openMember: (member: ChannelMember | null) => void
  /** #2800: sets a member's heartbeat; absent = the dialog does not offer it. */
  readonly setHeartbeat?: (id: string, mins: number) => Promise<unknown>
  readonly t: T
}

export interface GuideOutput {
  /** The host answered the CLI check: the guide and the install list exist. */
  readonly available: boolean
  readonly card: ReactNode
  readonly foot: ReactNode
  readonly dialog: ReactNode
  /** Opens 添加 AI 队友; undefined when unavailable (callers fall back to MemberDialog). */
  readonly openInstall: (() => void) | undefined
  /** Reopens the onboarding guide card (clears manual dismissal); undefined in DMs or when guide is unavailable. */
  readonly reopen: (() => void) | undefined
}

/** Match ChannelsPage.module.css coarse/mobile breakpoint so phones start with the guide folded. */
function defaultFoldedMobile(): boolean {
  if (typeof window === 'undefined') return false
  if (window.matchMedia?.('(hover: none), (pointer: coarse), (max-width: 768px)')?.matches === true) return true
  return window.innerWidth > 0 && window.innerWidth <= 768
}

export function useGuide({ actions, data = NO_GUIDE, guest, standalone, roomId, dm, primary = true, members, messages, leadId, leadPicked, fill, openMember, setHeartbeat, t }: GuideInput): GuideOutput {
  const [collapsed, setCollapsed] = useState(readCollapsed)
  const [folded, setFolded] = useState(defaultFoldedMobile)
  // /guide typed in a later channel opens the card there.
  const [openedIn, setOpenedIn] = useState<number | undefined>(undefined)
  const [installOpen, setInstallOpen] = useState(false)
  const [gatePicked, setGatePicked] = useState(readGate)
  const [gateInfo, setGateInfo] = useState<GateInfo | undefined>(undefined)
  const [gateBusy, setGateBusy] = useState(false)
  const [gateError, setGateError] = useState('')
  const [ui, setUi] = useState<Readonly<Record<string, RowUi>>>({})
  // #2800: the heartbeat picked in 添加 AI 队友, for the CLIs installed, connected or logged in from it.
  const [wake, setWake] = useState<number>()
  const [joining, setJoining] = useState<readonly string[]>([])
  const [, setTick] = useState(0)
  const patchUi = useCallback((cli: string, next: Partial<RowUi>): void => {
    setUi(previous => ({ ...previous, [cli]: { ...previous[cli], ...next } }))
  }, [])

  const enabled = actions !== undefined && guest !== true
  const available = enabled && data.supported === true
  // The first check takes 15 s on Windows (#2404 走查); the old page showed its rows as 正在检查本机… meanwhile, not nothing.
  const scanning = enabled && standalone === true && data.supported === undefined

  // The first check (the old page ran it on load).
  useEffect(() => {
    if (enabled && data.supported === undefined && !data.checking) void actions.checkClis()
  }, [enabled, actions, data.supported, data.checking])

  // 「✓ 已检测」 shows for two seconds after a check.
  useEffect(() => {
    if (data.checkedAt === 0) return
    const left = data.checkedAt + 2000 - Date.now()
    if (left <= 0) return
    const timer = setTimeout(() => { setTick(n => n + 1) }, left + 20)
    return () => { clearTimeout(timer) }
  }, [data.checkedAt])

  const cards = useMemo(() => cliCards(data.check, members), [data.check, members])
  const more = useMemo(() => moreCards(data.check, members), [data.check, members])
  const choices = useMemo(() => connectedChoices([...cards, ...more], members), [cards, more, members])
  const primaryOk = primaryDone(choices, leadId, leadPicked === true)
  const [primaryBusy, setPrimaryBusy] = useState('')
  const [primaryError, setPrimaryError] = useState('')
  const pickPrimary = (id: string): void => {
    if (actions?.setPrimary === undefined) return
    setPrimaryBusy(id); setPrimaryError('')
    actions.setPrimary(id).then(
      () => { setPrimaryBusy('') },
      (error: unknown) => { setPrimaryBusy(''); setPrimaryError(t('guidePrimaryFailed', { message: messageOf(error) })) },
    )
  }
  const canShow = (available || scanning) && roomId !== undefined && !dm
  const cardShown = canShow && !collapsed && (primary || openedIn === roomId)
  // Only one AI connected: it is the main bot by itself, written to the main role once (#2733 返工「只接了 X，自动设为主 bot」).
  // Only while the guide is on screen and its check has answered, and never over the user's own pick: a CLI that is
  // logged out for a moment must not change the main bot behind their back.
  const only = cardShown && data.check !== null && leadPicked === false && choices.length === 1 ? choices[0]!.id : undefined
  const autoTried = useRef('')
  useEffect(() => {
    if (only === undefined || only === leadId || autoTried.current === only || actions?.setPrimary === undefined) return
    autoTried.current = only
    actions.setPrimary(only).catch((error: unknown) => { setPrimaryError(t('guidePrimaryFailed', { message: messageOf(error) })) })
  }, [only, leadId, actions, t])
  // #2734 谁来接话 shows up once a second AI is connected; it reads the bridge's current mode to show it after a reload.
  const gateListed = choices.length >= 2 && actions?.setGateMode !== undefined
  useEffect(() => {
    if (!gateListed || actions?.gateMode === undefined) return
    let live = true
    actions.gateMode().then((info) => { if (live) setGateInfo(info) }, () => { /* the step still works; the pick says why if it fails */ })
    return () => { live = false }
  }, [gateListed, actions])
  const pickGate = (mode: GateMode): void => {
    if (actions?.setGateMode === undefined) return
    setGateBusy(true); setGateError('')
    actions.setGateMode(mode).then(
      (info) => { setGateBusy(false); setGateInfo(info); writeGate(); setGatePicked(true) },
      (error: unknown) => { setGateBusy(false); setGateError(t('guideGateFailed', { message: messageOf(error) })) },
    )
  }
  const { usable, later } = splitUsable(cards, more)
  const aiOk = aiConnected([...cards, ...more], choices)
  const talked = hasTalked(messages)
  const { steps, current } = guideSteps({ aiDone: aiOk, primaryDone: primaryOk, gate: gateListed, gateDone: gatePicked, talked })
  // One main button in step 1: the first usable row to log in or connect, else (nothing usable yet) the first to install.
  const next = nextCli(usable) ?? (usable.some(c => c.kind === 'ready' || c.kind === 'scan') ? undefined : later[0]?.cli)

  // Back from the browser after 一键登录 (or from a terminal after a hand install): check again (old page 2188).
  const waiting = ((cardShown || installOpen) && [...cards, ...more].some(c => c.kind !== 'ready')) || Object.keys(data.loggingIn).length > 0
  useEffect(() => {
    if (!available || !waiting || typeof window === 'undefined') return
    const onFocus = (): void => { void actions!.checkClis() }
    window.addEventListener('focus', onFocus)
    return () => { window.removeEventListener('focus', onFocus) }
  }, [available, waiting, actions])

  const joined = wake === undefined ? '' : [...cards, ...more].filter(c => c.kind === 'ready' && c.member !== undefined && joining.includes(c.cli)).map(c => `${c.cli} ${c.member!.id}`).join('\n')
  useEffect(() => {
    if (joined === '' || wake === undefined || setHeartbeat === undefined) return
    for (const line of joined.split('\n')) {
      const [cli, id] = line.split(' ') as [string, string]
      setHeartbeat(id, wake).catch((error: unknown) => { patchUi(cli, { error: t('heartbeatFailed', { message: messageOf(error) }) }) })
    }
  }, [joined, wake, setHeartbeat, patchUi])
  const join = (cli: string): void => { setJoining(previous => previous.includes(cli) ? previous : [...previous, cli]) }
  const openInstall = (): void => { setWake(undefined); setJoining([]); setInstallOpen(true) }

  const promptFor = useCallback(async (cli: string, label: string): Promise<string> => {
    const typed = actions === undefined ? '' : await actions.installCommand(cli)
    return typed !== '' ? t('guideAiPrompt', { name: label, typed }) : t('guideAiPromptNoCmd', { name: label })
  }, [actions, t])

  const labelOf = (cli: string): string => [...cards, ...more].find(c => c.cli === cli)?.label ?? cli

  const on: RowHandlers = {
    recheck() { void actions?.checkClis() },
    install(cli) { join(cli); patchUi(cli, { error: undefined, commandCopy: undefined }); void actions?.installCli(cli) },
    togglePrompt(cli) {
      if (ui[cli]?.prompt !== undefined) { patchUi(cli, { prompt: undefined, promptCopy: undefined }); return }
      void promptFor(cli, labelOf(cli)).then((prompt) => { patchUi(cli, { prompt, promptCopy: undefined }) })
    },
    copyPrompt(cli) {
      const prompt = ui[cli]?.prompt
      if (prompt !== undefined) void copyText(prompt).then((ok) => { patchUi(cli, { promptCopy: ok ? 'ok' : 'fail' }) })
    },
    copyCommand(cli, command) { void copyText(command).then((ok) => { patchUi(cli, { commandCopy: ok ? 'ok' : 'fail' }) }) },
    login(cli) {
      join(cli)
      patchUi(cli, { error: undefined })
      actions?.loginCli(cli, roomId).catch((error: unknown) => { patchUi(cli, { error: t('guideLoginFailed', { message: messageOf(error) }) }) })
    },
    connect(cli) {
      join(cli)
      patchUi(cli, { error: undefined, connecting: true })
      actions?.connectCli(cli).then(
        () => { patchUi(cli, { connecting: false }) },
        (error: unknown) => { patchUi(cli, { connecting: false, error: t('guideConnectFailed', { message: messageOf(error) }) }) },
      )
    },
    toggleApi(cli) { patchUi(cli, { apiOpen: ui[cli]?.apiOpen !== true }) },
    async saveApi(cli, mode, apiKey, baseUrl) {
      if (actions === undefined) return undefined
      join(cli)
      try {
        await actions.saveDshApi({ mode, apiKey, baseUrl: mode === 'relay' ? baseUrl : undefined })
        patchUi(cli, { apiOpen: false })
        return undefined
      } catch (error) { return messageOf(error) }
    },
    openMember(member) { setInstallOpen(false); openMember(member) },
  }

  const check = (): void => { void actions?.checkClis() }
  const reopen = canShow ? (): void => { writeCollapsed(false); setCollapsed(false); setFolded(false); setOpenedIn(roomId) } : undefined
  const first = firstMessage(choices, leadId)
  const firstText = first === undefined ? undefined : t('guideFirstText', { name: first })

  const rows = { cards, more, data, ui, on, t }
  return {
    available,
    openInstall: available ? openInstall : undefined,
    reopen,
    card: cardShown
      ? <GuideCard
          {...rows}
          connectOnly={standalone === true && primary && openedIn !== roomId && !talked && !aiOk}
          steps={steps}
          current={current}
          ai={{ usable, later, next, scanning: data.check === null, connected: connectedNames([...cards, ...more], choices) }}
          primary={{ choices, leadId: only ?? leadId ?? null, done: primaryOk, busy: primaryBusy, error: primaryError, onPick: actions?.setPrimary === undefined ? undefined : pickPrimary }}
          gate={{ mode: gateInfo?.mode ?? '', picked: gatePicked, note: gatePicked && gateInfo?.mode === 'smart' ? gateInfo.note ?? '' : '', busy: gateBusy, error: gateError, onPick: pickGate }}
          firstText={firstText}
          folded={folded}
          onToggleFold={() => { setFolded(previous => !previous) }}
          onFill={fill}
          onCheck={check}
          onClose={() => { writeCollapsed(true); setCollapsed(true) }}
        />
      : null,
    foot: available
      ? <GuideFoot
          readiness={readiness(cards)}
          showReadiness={!cardShown}
          onInstall={openInstall}
          t={t}
        />
      : null,
    dialog: available && installOpen
      ? <InstallDialog
          {...rows}
          heartbeat={setHeartbeat === undefined ? null : <HeartbeatRow id="new-members-heartbeat" label={t('heartbeatNewMembers')} mins={wake ?? 0} onChange={setWake} t={t} />}
          onCheck={check}
          onCustom={() => { setInstallOpen(false); openMember(null) }}
          onClose={() => { setInstallOpen(false) }}
        />
      : null,
  }
}
