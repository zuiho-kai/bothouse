/**
 * DSH / standalone non-desktop 44px icon rail wrapper around ChannelsPage.
 * Shares entry list, icons, routes, and CSS directly with `bridge/web/src/pages/Desktop/DesktopShell.tsx`.
 */
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import {
  DESKTOP_RAIL_ENTRIES,
  DESKTOP_RAIL_ICONS,
  RAIL_BADGE_MAX,
  RAIL_ICON_SIZE,
  RAIL_ICON_STROKE,
  dshSubpageUrl,
  type DesktopPage,
  type DesktopRailEntrySpec,
  type DesktopRailIconNode,
} from '../shared/desktopRail.ts'
import '../shared/desktopRail.css'
import type { ChannelActions, ChannelMember, ChannelSnapshot } from './channel-source.ts'
import type { ChannelsPageProps } from './ChannelsPage.tsx'
import type { ChannelsKey } from './locales.ts'
import type { T } from './task-board.ts'
import { StatusBar } from './panels/StatusBar.tsx'
import { isDesktopEmbed, setScheme, useScheme, type Scheme } from './scheme.ts'

// 沿用 GearMenu.tsx INBOX_POLL_MS = 60_000（每分钟轮询管理端待回复角标）。
const INBOX_POLL_MS = 60_000
// 沿用 DesktopShell.tsx setInterval(refreshShellState, 15_000)（每 15 秒刷新设置异常红点）。
const ALERT_POLL_MS = 15_000

const RAIL_LOCALE_KEY: Readonly<Record<DesktopPage, ChannelsKey>> = {
  channels: 'desktopChannels',
  inbox: 'desktopInbox',
  tasks: 'desktopTasks',
  team: 'desktopTeam',
  memory: 'desktopMemory',
  devices: 'desktopDevices',
  settings: 'desktopSettings',
}

interface RolesAlertResponse {
  readonly dsh?: { readonly status?: string }
  readonly roles?: readonly { readonly platforms?: readonly { readonly notice?: string }[] }[]
}

function resolveThemePayload(theme: unknown): Scheme | undefined {
  if (theme === 'dark') return 'dark'
  if (theme === 'light' || theme === 'yellow') return 'light'
  if (theme === 'system') {
    return globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  }
  return undefined
}

export function renderRailIcon(page: DesktopPage): ReactNode {
  const nodes: readonly DesktopRailIconNode[] = DESKTOP_RAIL_ICONS[page]
  return (
    <svg
      width={RAIL_ICON_SIZE}
      height={RAIL_ICON_SIZE}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={RAIL_ICON_STROKE}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {nodes.map(([tag, attrs], index) => {
        if (tag === 'path') return <path key={index} d={attrs.d} />
        if (tag === 'circle') return <circle key={index} cx={attrs.cx} cy={attrs.cy} r={attrs.r} />
        if (tag === 'rect') return <rect key={index} width={attrs.width} height={attrs.height} x={attrs.x} y={attrs.y} rx={attrs.rx} ry={attrs.ry} />
        return <polyline key={index} points={attrs.points} />
      })}
    </svg>
  )
}

export function DesktopMobileNav({ onSelect, t }: { readonly onSelect: (page: DesktopPage) => void; readonly t: T }) {
  return (
    <div className="bhDesktopMobileNav" aria-label={t('desktopNav')}>
      {DESKTOP_RAIL_ENTRIES.filter(entry => entry.key !== 'channels').map(entry => (
        <button
          key={entry.key}
          type="button"
          className="bhDesktopMobileNavBtn"
          onClick={() => onSelect(entry.key)}
        >
          {t(RAIL_LOCALE_KEY[entry.key])}
        </button>
      ))}
    </div>
  )
}

export interface DesktopRailShellProps {
  readonly scheme: Scheme
  readonly active: DesktopPage
  readonly onSelect: (page: DesktopPage) => void
  readonly inboxCount?: ChannelActions['inboxCount']
  readonly state: ChannelSnapshot
  readonly visibleMembers: readonly ChannelMember[]
  readonly memberQuota?: ChannelActions['memberQuota']
  readonly t: T
  readonly children: ReactNode
}

export function DesktopRailShell({
  scheme,
  active,
  onSelect,
  inboxCount: fetchInboxCount,
  state,
  visibleMembers,
  memberQuota,
  t,
  children,
}: DesktopRailShellProps) {
  const [openedSchemes, setOpenedSchemes] = useState<Partial<Record<DesktopPage, Scheme>>>(() => ({ [active]: scheme }))
  const [inboxCount, setInboxCount] = useState(0)
  const [hasAlert, setHasAlert] = useState(false)
  const frameRefs = useRef<Partial<Record<DesktopPage, HTMLIFrameElement | null>>>({})
  const baseUri = typeof document !== 'undefined' ? document.baseURI : 'http://localhost/'

  const openPage = useCallback((key: DesktopPage) => {
    onSelect(key)
    setOpenedSchemes(prev => (prev[key] !== undefined ? prev : { ...prev, [key]: scheme }))
  }, [onSelect, scheme])

  useEffect(() => {
    setOpenedSchemes(prev => (prev[active] !== undefined ? prev : { ...prev, [active]: scheme }))
  }, [active, scheme])

  // Poll inbox count for the inbox icon badge (same cadence as GearMenu).
  useEffect(() => {
    if (fetchInboxCount === undefined) return
    let live = true
    const poll = () => {
      fetchInboxCount().then(
        n => { if (live) setInboxCount(n) },
        () => { if (live) setInboxCount(0) },
      )
    }
    poll()
    const timer = setInterval(poll, INBOX_POLL_MS)
    return () => { live = false; clearInterval(timer) }
  }, [fetchInboxCount])

  // Best-effort alert check via bridge panel proxy (silent in standalone / DSH-only without bridge).
  useEffect(() => {
    if (typeof globalThis.fetch !== 'function') return
    let live = true
    let stopped = false
    let timer: ReturnType<typeof setInterval> | undefined
    const stop = () => {
      stopped = true
      if (timer !== undefined) {
        clearInterval(timer)
        timer = undefined
      }
    }
    const pollAlert = async () => {
      try {
        const url = new URL('collab/panel/api/v1/roles', baseUri && baseUri !== 'about:blank' ? baseUri : 'http://localhost/')
        const res = await globalThis.fetch(url, { headers: { accept: 'application/json' }, credentials: 'same-origin' })
        if (!res.ok) {
          if (res.status >= 400 && res.status < 500) stop()
          return
        }
        const body = await res.json() as RolesAlertResponse
        const anyNotice =
          body.dsh?.status === 'error' ||
          Boolean(body.roles?.some(r => r.platforms?.some(p => Boolean(p.notice))))
        if (live) setHasAlert(anyNotice)
      } catch {
        // Standalone or bridge offline: keep previous state silently.
      }
    }
    void pollAlert()
    if (!stopped) {
      timer = setInterval(() => { void pollAlert() }, ALERT_POLL_MS)
    }
    return () => { live = false; stop() }
  }, [baseUri])

  // Sync theme changes between embedded sub-page iframes and DSH host.
  useEffect(() => {
    if (typeof globalThis.addEventListener !== 'function') return
    const onMessage = (event: MessageEvent) => {
      if (event.origin !== globalThis.location?.origin) return
      const data = event.data as { type?: unknown; theme?: unknown; page?: unknown } | null
      if (data?.type === 'bothouse:open-page' && data.page === 'channels' && event.source && Object.values(frameRefs.current).some(frame => frame?.contentWindow === event.source)) {
        openPage('channels')
        return
      }
      if (data?.type !== 'bothouse:set-theme') return
      const next = resolveThemePayload(data.theme)
      if (next !== undefined) setScheme(next)
    }
    globalThis.addEventListener('message', onMessage)
    return () => { globalThis.removeEventListener('message', onMessage) }
  }, [openPage])

  useEffect(() => {
    const origin = globalThis.location?.origin
    if (!origin) return
    for (const frame of Object.values(frameRefs.current)) {
      try {
        frame?.contentWindow?.postMessage({ type: 'bothouse:scheme', scheme }, origin)
      } catch {
        // Frame not ready yet.
      }
    }
  }, [scheme])

  const renderRailButton = (entry: DesktopRailEntrySpec) => {
    const isActive = active === entry.key
    const label = t(RAIL_LOCALE_KEY[entry.key])
    return (
      <button
        key={entry.key}
        type="button"
        onClick={() => openPage(entry.key)}
        aria-current={isActive ? 'page' : undefined}
        aria-label={label}
        title={label}
        data-testid={`desktop-nav-${entry.key}`}
        className={`bhDesktopRailBtn${isActive ? ' bhDesktopRailBtnActive' : ''}`}
      >
        {isActive && <span aria-hidden="true" className="bhDesktopRailIndicator" />}
        {renderRailIcon(entry.key)}
        {entry.key === 'inbox' && inboxCount > 0 && (
          <span data-testid="desktop-inbox-badge" className="bhDesktopRailBadge">
            {inboxCount > RAIL_BADGE_MAX ? `${RAIL_BADGE_MAX}+` : String(inboxCount)}
          </span>
        )}
        {entry.key === 'settings' && hasAlert && (
          <span data-testid="desktop-settings-dot" className="bhDesktopRailDot" />
        )}
      </button>
    )
  }

  const topEntries = DESKTOP_RAIL_ENTRIES.filter(e => e.group === 'top')
  const bottomEntries = DESKTOP_RAIL_ENTRIES.filter(e => e.group === 'bottom')
  const subEntries = DESKTOP_RAIL_ENTRIES.filter(e => e.key !== 'channels' && openedSchemes[e.key] !== undefined)

  return (
    <div
      className="bhDesktopShell"
      data-dc-scheme={scheme}
      data-responsive-rail="true"
      data-testid="dsh-desktop-shell"
    >
      <nav className="bhDesktopRail" aria-label={t('desktopNav')}>
        <div className="bhDesktopRailGroup">{topEntries.map(renderRailButton)}</div>
        <div className="bhDesktopRailGroup">{bottomEntries.map(renderRailButton)}</div>
      </nav>

      <div className="bhDesktopStageCol">
        <main className={`bhDesktopStageMain${active !== 'channels' ? ' bhDesktopStageCard' : ''}`}>
          {active !== 'channels' && (
            <div className="bhDesktopMobileBack">
              <button
                type="button"
                className="bhDesktopMobileBackBtn"
                onClick={() => openPage('channels')}
              >
                ← {t('desktopBackToChannels')}
              </button>
              <span>{t(RAIL_LOCALE_KEY[active])}</span>
            </div>
          )}
          <div className="bhDesktopFrameWrap">
            <div className={`bhDesktopFrame${active !== 'channels' ? ' bhDesktopFrameHidden' : ''}`}>
              {children}
            </div>
            {subEntries.map(entry => {
              const src = dshSubpageUrl(baseUri, entry, openedSchemes[entry.key] ?? scheme)
              if (src === undefined) return null
              const label = t(RAIL_LOCALE_KEY[entry.key])
              return (
                <iframe
                  key={entry.key}
                  ref={el => { frameRefs.current[entry.key] = el }}
                  src={src}
                  title={label}
                  data-testid={`desktop-frame-${entry.key}`}
                  onLoad={ev => {
                    const origin = globalThis.location?.origin
                    if (!origin) return
                    try {
                      ev.currentTarget.contentWindow?.postMessage({ type: 'bothouse:scheme', scheme }, origin)
                    } catch {
                      // Ignore cross-frame timing issues.
                    }
                  }}
                  className={`bhDesktopFrame${active !== entry.key ? ' bhDesktopFrameHidden' : ''}`}
                  allow="clipboard-read; clipboard-write; microphone; camera"
                />
              )
            })}
          </div>
        </main>
        {active !== 'channels' && (
          <div className="bhDesktopQuotaWrap">
            <StatusBar
              state={state}
              members={visibleMembers}
              memberQuota={memberQuota}
              t={t}
            />
          </div>
        )}
      </div>
    </div>
  )
}

export function withDesktopRail(ChannelComponent: (props: ChannelsPageProps) => ReactNode) {
  return function BotHouseRailPage(props: ChannelsPageProps) {
    const scheme = useScheme()
    const state = props.useChannels(s => s)
    const [active, setActive] = useState<DesktopPage>('channels')
    const desktopEmbed = isDesktopEmbed()

    if (desktopEmbed || state.guest) {
      return <ChannelComponent {...props} />
    }

    const room = state.rooms.find(r => r.id === state.roomId)
    const channelId = room?.parent_id ?? room?.id
    const dmWith = room?.dm_member ?? undefined
    const visibleMembers = dmWith !== undefined
      ? state.members.filter(m => m.kind === 'human' || m.id === dmWith)
      : state.members.filter(m => !m.rooms?.length || (channelId !== undefined && m.rooms.includes(channelId)))

    return (
      <DesktopRailShell
        scheme={scheme}
        active={active}
        onSelect={setActive}
        inboxCount={props.inboxCount}
        state={state}
        visibleMembers={visibleMembers}
        memberQuota={props.memberQuota}
        t={props.t}
      >
        <ChannelComponent {...props} onSelectDesktopPage={setActive} />
      </DesktopRailShell>
    )
  }
}
