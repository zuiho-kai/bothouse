/**
 * Shared 44px Desktop/DSH icon rail specification — single source of truth imported by
 * both `bridge/web/src/pages/Desktop/DesktopShell.tsx` and `dsh/packages/client-ui-discord`.
 * Kept React-free so React 18 (DSH) and React 19 (bridge/web) share entries, icons, and routes
 * with zero runtime dependency conflicts.
 */

export type DesktopPage = 'channels' | 'inbox' | 'tasks' | 'team' | 'memory' | 'devices' | 'settings'

export type DesktopRailIconNode =
  | readonly ['path', { readonly d: string }]
  | readonly ['circle', { readonly cx: string; readonly cy: string; readonly r: string }]
  | readonly ['rect', { readonly width: string; readonly height: string; readonly x: string; readonly y: string; readonly rx: string; readonly ry: string }]
  | readonly ['polyline', { readonly points: string }]

export interface DesktopRailEntrySpec {
  readonly key: DesktopPage
  readonly group: 'top' | 'bottom'
  readonly i18nKey: string
  readonly zhLabel: string
  readonly enLabel: string
  /** Bridge web route (used directly by DesktopShell, and under `collab/panel` inside DSH). */
  readonly bridgePath?: string
  /** Whether this entry opens a DSH collab sub-route rather than a bridge panel route. */
  readonly kind: 'channels' | 'panel' | 'devices'
}

// 沿用 bridge/web/src/pages/Desktop/DesktopShell.tsx 的 7 个图标位顺序与 99+ 角标上限。
export const RAIL_BADGE_MAX = 99
// 沿用 DesktopShell.tsx icon size={17.5} strokeWidth={1.75}。
export const RAIL_ICON_SIZE = 17.5
export const RAIL_ICON_STROKE = 1.75

export const DESKTOP_RAIL_ENTRIES: readonly DesktopRailEntrySpec[] = [
  {
    key: 'channels',
    group: 'top',
    i18nKey: 'desktop.channels',
    zhLabel: '对话',
    enLabel: 'Channels',
    kind: 'channels',
  },
  {
    key: 'inbox',
    group: 'top',
    i18nKey: 'desktop.inbox',
    zhLabel: '收件箱',
    enLabel: 'Inbox',
    bridgePath: '/inbox',
    kind: 'panel',
  },
  {
    key: 'tasks',
    group: 'top',
    i18nKey: 'desktop.tasks',
    zhLabel: '全局任务与定时',
    enLabel: 'Tasks & schedules',
    bridgePath: '/tasks',
    kind: 'panel',
  },
  {
    key: 'team',
    group: 'top',
    i18nKey: 'desktop.team',
    zhLabel: '团队与角色',
    enLabel: 'Team & roles',
    bridgePath: '/roles',
    kind: 'panel',
  },
  {
    key: 'memory',
    group: 'top',
    i18nKey: 'desktop.memory',
    zhLabel: '共享记忆论坛与星河',
    enLabel: 'Shared memory & galaxy',
    bridgePath: '/forum',
    kind: 'panel',
  },
  {
    key: 'devices',
    group: 'bottom',
    i18nKey: 'desktop.devices',
    zhLabel: '设备与外接端',
    enLabel: 'Devices & remotes',
    kind: 'devices',
  },
  {
    key: 'settings',
    group: 'bottom',
    i18nKey: 'desktop.settings',
    zhLabel: '设置',
    enLabel: 'Settings',
    bridgePath: '/system',
    kind: 'panel',
  },
] as const

/** Exact Lucide 24×24 stroke definitions matching DesktopShell icons. */
export const DESKTOP_RAIL_ICONS: Readonly<Record<DesktopPage, readonly DesktopRailIconNode[]>> = {
  channels: [
    ['path', { d: 'M14 9a2 2 0 0 1-2 2H6l-4 4V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2z' }],
    ['path', { d: 'M18 9h2a2 2 0 0 1 2 2v11l-4-4h-6a2 2 0 0 1-2-2v-1' }],
  ],
  inbox: [
    ['polyline', { points: '22 12 16 12 14 15 10 15 8 12 2 12' }],
    ['path', { d: 'M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z' }],
  ],
  tasks: [
    ['path', { d: 'M21 7.5V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h3.5' }],
    ['path', { d: 'M16 2v4' }],
    ['path', { d: 'M8 2v4' }],
    ['path', { d: 'M3 10h5' }],
    ['path', { d: 'M17.5 17.5 16 16.3V14' }],
    ['circle', { cx: '16', cy: '16', r: '6' }],
  ],
  team: [
    ['path', { d: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2' }],
    ['circle', { cx: '9', cy: '7', r: '4' }],
    ['path', { d: 'M22 21v-2a4 4 0 0 0-3-3.87' }],
    ['path', { d: 'M16 3.13a4 4 0 0 1 0 7.75' }],
  ],
  memory: [
    ['path', { d: 'M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z' }],
    ['path', { d: 'M20 3v4' }],
    ['path', { d: 'M22 5h-4' }],
    ['path', { d: 'M4 17v2' }],
    ['path', { d: 'M5 18H3' }],
  ],
  devices: [
    ['rect', { width: '14', height: '20', x: '5', y: '2', rx: '2', ry: '2' }],
    ['path', { d: 'M12 18h.01' }],
  ],
  settings: [
    ['path', { d: 'M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z' }],
    ['circle', { cx: '12', cy: '12', r: '3' }],
  ],
}

export function isDesktopPage(value: string | null): value is DesktopPage {
  return value === 'channels' || value === 'inbox' || value === 'tasks' || value === 'team' || value === 'memory' || value === 'devices' || value === 'settings'
}

export function mapLegacyPanelToPage(panelPath: string): { page: DesktopPage; customPanel?: string } {
  const clean = panelPath.split('?')[0]
  if (clean === '/inbox') return { page: 'inbox' }
  if (clean === '/roles' || clean === '/usage' || clean === '/library' || clean.startsWith('/sessions') || clean.startsWith('/projects')) return { page: 'team', customPanel: panelPath }
  if (clean === '/tasks' || clean === '/task-tracker' || clean === '/cron') return { page: 'tasks', customPanel: panelPath }
  if (clean === '/forum' || clean === '/wiki-galaxy') return { page: 'memory', customPanel: panelPath }
  if (clean === '/devices') return { page: 'devices' }
  if (clean === '/') return { page: 'team' }
  return { page: 'settings', customPanel: panelPath }
}

export function resolveDesktopStart(params: URLSearchParams): { page: DesktopPage; customPanel?: string } {
  const page = params.get('page')
  const panel = params.get('panel')
  if (isDesktopPage(page)) return { page }
  if (page === 'panel' || panel) {
    const p = panel && panel.startsWith('/') && !panel.startsWith('//') ? panel : '/roles'
    return mapLegacyPanelToPage(p)
  }
  return { page: 'channels' }
}

export function desktopPanelEmbedUrl(base: string, path: string): string {
  const cleanBase = base.replace(/\/+$/, '')
  const sep = path.includes('?') ? '&' : '?'
  return `${cleanBase}${path}${sep}embed=desktop`
}

export function dshSubpageUrl(baseUri: string, entry: DesktopRailEntrySpec, scheme: 'light' | 'dark'): string | undefined {
  const originBase = baseUri && baseUri !== 'about:blank' ? baseUri : 'http://localhost/'
  if (entry.kind === 'devices') {
    return new URL(`collab/devices?embed=desktop&scheme=${scheme}`, originBase).toString()
  }
  if (entry.kind === 'panel' && entry.bridgePath !== undefined) {
    const rel = `collab/panel${entry.bridgePath}?embed=desktop&scheme=${scheme}`
    return new URL(rel, originBase).toString()
  }
  return undefined
}
