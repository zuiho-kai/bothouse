import { useState, useEffect, useRef, useCallback } from 'react';
import { Navigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import {
  MessagesSquare,
  Inbox,
  CalendarClock,
  Users,
  Sparkles,
  Smartphone,
  Settings,
} from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { api } from '@/api/client';
import { getChannelPage } from '@/api/channelPage';
import { listInbox } from '@/api/inbox';
import { shownName } from '@/api/projects';
import { listRoles, type RoleInfo } from '@/api/roles';
import { BASE_PATH } from '@/lib/basePath';
import { dshOnlyRows } from '@/lib/dshMerge';
import { cn } from '@/lib/utils';
import { useThemeStore } from '@/store/theme';
import { DesktopQuotaBar } from './DesktopQuotaBar';

/**
 * #2453 & #2461: Unified Desktop Window Shell (/desktop).
 * - 44px ultra-slim unified icon rail flush on Warm Stone (#F3F1EC) / Obsidian Dark (#0D0E12) canvas.
 * - Eliminates nested left sidebars and duplicate sub-page top bars (?embed=desktop).
 * - Persistent State A bottom quota micro-bar below the rounded floating stage.
 */
export type DesktopPage = 'channels' | 'inbox' | 'tasks' | 'team' | 'memory' | 'devices' | 'settings';

interface Entry {
  key: DesktopPage;
  group: 'top' | 'bottom';
  icon: LucideIcon;
  label: string;
  src: string;
}

function dshUrl(path: string, token: string, scheme: 'light' | 'dark'): string {
  const base = BASE_PATH.replace(/\/+$/, '');
  const q = new URLSearchParams();
  if (token) q.set('token', token);
  q.set('embed', 'desktop');
  q.set('scheme', scheme);
  return `${base}/dsh${path}?${q.toString()}`;
}

function panelUrl(path: string): string {
  const base = BASE_PATH.replace(/\/+$/, '');
  const sep = path.includes('?') ? '&' : '?';
  return `${base}${path}${sep}embed=desktop`;
}

function mapLegacyPanelToPage(panelPath: string): { page: DesktopPage; customPanel?: string } {
  const clean = panelPath.split('?')[0];
  if (clean === '/inbox') return { page: 'inbox' };
  if (clean === '/roles' || clean === '/usage' || clean.startsWith('/projects')) return { page: 'team', customPanel: panelPath };
  if (clean === '/task-tracker' || clean === '/cron') return { page: 'tasks', customPanel: panelPath };
  if (clean === '/forum' || clean === '/wiki-galaxy' || clean === '/library') return { page: 'memory', customPanel: panelPath };
  if (clean === '/devices') return { page: 'devices' };
  if (clean === '/') return { page: 'team' };
  return { page: 'settings', customPanel: panelPath };
}

function resolveStart(params: URLSearchParams): { page: DesktopPage; customPanel?: string } {
  const page = params.get('page');
  const panel = params.get('panel');
  if (page === 'channels' || page === 'inbox' || page === 'tasks' || page === 'team' || page === 'memory' || page === 'devices' || page === 'settings') {
    return { page };
  }
  if (page === 'panel' || panel) {
    const p = panel && panel.startsWith('/') && !panel.startsWith('//') ? panel : '/roles';
    return mapLegacyPanelToPage(p);
  }
  return { page: 'channels' };
}

export default function DesktopShell() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const resolvedScheme = useThemeStore((s) => s.resolved);
  const start = resolveStart(params);

  const [active, setActive] = useState<DesktopPage>(start.page);
  const [opened, setOpened] = useState<Set<DesktopPage>>(() => new Set([start.page]));
  const [inboxCount, setInboxCount] = useState(0);
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [hasAlert, setHasAlert] = useState(false);
  const frameRefs = useRef<Record<string, HTMLIFrameElement | null>>({});
  const token = api.getToken();
  // #2590: a fresh install picks where to use bothouse first (the wizard, in this same window)
  const [firstRun, setFirstRun] = useState<boolean | null>(null);
  useEffect(() => { getChannelPage().then((r) => setFirstRun(!!r?.first_run)).catch(() => setFirstRun(false)); }, []);

  const refreshShellState = useCallback(async () => {
    try {
      const [ib, rl] = await Promise.all([
        listInbox().catch(() => ({ items: [] })),
        listRoles().catch(() => ({ roles: [], dsh: undefined })),
      ]);
      setInboxCount(ib.items?.length ?? 0);
      const rawRows = rl.roles ?? [];
      const bridgeFiltered = dshOnlyRows(
        rawRows,
        rawRows.filter((r) => r.source !== 'dsh').map((r) => r.name),
      );
      const bridgeDisplayNames = new Set(
        bridgeFiltered.filter((r) => r.source !== 'dsh').map((r) => shownName(r).trim().toLowerCase()),
      );
      const roleRows = bridgeFiltered.filter(
        (r) => r.source !== 'dsh' || !bridgeDisplayNames.has(shownName(r).trim().toLowerCase()),
      );
      setRoles(roleRows);
      const anyNotice =
        rl.dsh?.status === 'error' ||
        roleRows.some((r) => r.platforms?.some((p) => Boolean(p.notice)));
      setHasAlert(anyNotice);
    } catch {
      // keep previous snapshot
    }
  }, []);

  useEffect(() => {
    refreshShellState();
    const timer = setInterval(refreshShellState, 15_000);
    return () => clearInterval(timer);
  }, [refreshShellState]);

  // Listen for theme picks inside embedded sub-frames (e.g. Settings -> 全局窗口主题).
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === 'cc_theme') {
        useThemeStore.getState().init();
      }
    };
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== window.location.origin) return;
      const t = e.data?.type === 'bothouse:set-theme' ? e.data.theme : null;
      if (t === 'yellow' || t === 'light' || t === 'dark' || t === 'system') {
        useThemeStore.getState().setTheme(t);
      }
    };
    window.addEventListener('storage', onStorage);
    window.addEventListener('message', onMessage);
    return () => {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener('message', onMessage);
    };
  }, []);

  // Broadcast Warm Stone / Obsidian Dark scheme changes immediately to every mounted frame.
  useEffect(() => {
    try {
      localStorage.setItem('dsh-channels-scheme', resolvedScheme);
    } catch {
      // ignore
    }
    for (const frame of Object.values(frameRefs.current)) {
      try {
        frame?.contentWindow?.postMessage({ type: 'bothouse:scheme', scheme: resolvedScheme }, window.location.origin);
      } catch {
        // cross-frame not ready yet
      }
    }
  }, [resolvedScheme]);

  const entries: Entry[] = [
    { key: 'channels', group: 'top', icon: MessagesSquare, label: t('desktop.channels', '对话'), src: dshUrl('/collab', token, resolvedScheme) },
    { key: 'inbox', group: 'top', icon: Inbox, label: t('desktop.inbox', '收件箱'), src: panelUrl('/inbox') },
    { key: 'tasks', group: 'top', icon: CalendarClock, label: t('desktop.tasks', '全局任务与定时'), src: panelUrl(start.page === 'tasks' && start.customPanel ? start.customPanel : '/task-tracker') },
    { key: 'team', group: 'top', icon: Users, label: t('desktop.team', '团队与角色'), src: panelUrl(start.page === 'team' && start.customPanel ? start.customPanel : '/roles') },
    { key: 'memory', group: 'top', icon: Sparkles, label: t('desktop.memory', '共享记忆论坛与星河'), src: panelUrl(start.page === 'memory' && start.customPanel ? start.customPanel : '/forum') },
    { key: 'devices', group: 'bottom', icon: Smartphone, label: t('desktop.devices', '设备与外接端'), src: dshUrl('/collab/devices', token, resolvedScheme) },
    { key: 'settings', group: 'bottom', icon: Settings, label: t('desktop.settings', '设置'), src: panelUrl(start.page === 'settings' && start.customPanel ? start.customPanel : '/system') },
  ];

  const open = (key: DesktopPage) => {
    setActive(key);
    setOpened((prev) => (prev.has(key) ? prev : new Set(prev).add(key)));
  };

  const renderRailButton = ({ key, icon: Icon, label }: Entry) => {
    const isActive = active === key;
    return (
      <button
        key={key}
        type="button"
        onClick={() => open(key)}
        aria-current={isActive ? 'page' : undefined}
        aria-label={label}
        title={label}
        data-testid={`desktop-nav-${key}`}
        className={cn(
          'relative flex h-8 w-8 items-center justify-center rounded-[9px] transition-all duration-150',
          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#E07A2F]',
          isActive
            ? 'bg-white text-[#161618] shadow-[0_0_0_1px_rgba(24,24,27,0.08),0_1px_2px_rgba(16,16,24,0.05)] dark:bg-[#1E2029] dark:text-[#F4F4F6] dark:shadow-[0_0_0_1px_rgba(255,255,255,0.08)]'
            : 'text-[#78767E] hover:bg-[#E7E4DC] hover:text-[#161618] dark:text-[#7C7F8E] dark:hover:bg-[#181A22] dark:hover:text-[#ECECEF]',
        )}
      >
        {isActive && (
          <span
            aria-hidden
            className="absolute -left-1.5 bottom-2 top-2 w-[3px] rounded-r-[3px] bg-[#E07A2F]"
          />
        )}
        <Icon size={17.5} strokeWidth={1.75} />
        {key === 'inbox' && inboxCount > 0 && (
          <span
            data-testid="desktop-inbox-badge"
            className="absolute -right-1 -top-1 flex h-[15px] min-w-[15px] items-center justify-center rounded-full bg-[#E07A2F] px-1 text-[10px] font-bold text-white shadow-[0_0_0_2px_#F3F1EC] dark:shadow-[0_0_0_2px_#0D0E12]"
          >
            {inboxCount > 99 ? '99+' : inboxCount}
          </span>
        )}
        {key === 'settings' && hasAlert && (
          <span
            data-testid="desktop-settings-dot"
            className="absolute right-1 top-1 h-1.5 w-1.5 rounded-full bg-[#E07A2F] shadow-[0_0_0_2px_#F3F1EC] dark:shadow-[0_0_0_2px_#0D0E12]"
          />
        )}
      </button>
    );
  };

  const topEntries = entries.filter((e) => e.group === 'top');
  const bottomEntries = entries.filter((e) => e.group === 'bottom');

  if (firstRun) return <Navigate to="/setup?desktop=1" replace />;
  if (firstRun === null) return <div className="h-screen w-screen bg-[#F3F1EC] dark:bg-[#0D0E12]" />;

  return (
    <div
      className="flex h-screen w-screen overflow-hidden bg-[#F3F1EC] text-[#161618] dark:bg-[#0D0E12] dark:text-[#ECECEF]"
      data-testid="desktop-shell"
    >
      {/* 44px Ultra-Slim Unified Icon Rail (Normal connection = silent, no green online orb) */}
      <nav
        className="flex w-[44px] shrink-0 select-none flex-col items-center justify-between py-2.5"
        aria-label={t('desktop.nav', '页面')}
      >
        <div className="flex w-full flex-col items-center gap-1.5">
          {topEntries.map(renderRailButton)}
        </div>
        <div className="flex w-full flex-col items-center gap-1.5">
          {bottomEntries.map(renderRailButton)}
        </div>
      </nav>

      {/* Right Stage Column: Channels frame owns its 166px flush room tree + rounded chat stage + bottom quota bar;
          single-view pages sit inside a 15px rounded floating canvas with the persistent State A quota bar below. */}
      <div className="flex min-w-0 flex-1 flex-col">
        <main
          className={cn(
            'relative min-h-0 min-w-0 flex-1',
            active !== 'channels' && 'mr-2 mt-2 overflow-hidden rounded-[15px] bg-white shadow-[0_0_0_1px_rgba(24,24,27,0.065),0_2px_6px_rgba(24,22,18,0.03),0_10px_26px_-10px_rgba(24,22,18,0.06)] dark:bg-[#15171E] dark:shadow-[0_0_0_1px_rgba(255,255,255,0.07)]',
          )}
        >
          {entries
            .filter((e) => opened.has(e.key))
            .map((e) => (
              <iframe
                key={e.key}
                ref={(el) => {
                  frameRefs.current[e.key] = el;
                }}
                src={e.src}
                title={e.label}
                data-testid={`desktop-frame-${e.key}`}
                onLoad={(ev) => {
                  try {
                    ev.currentTarget.contentWindow?.postMessage(
                      { type: 'bothouse:scheme', scheme: resolvedScheme },
                      window.location.origin,
                    );
                  } catch {
                    // ignore
                  }
                }}
                className={cn(
                  'absolute inset-0 h-full w-full border-0 bg-transparent',
                  active !== e.key && 'invisible pointer-events-none',
                )}
                allow="clipboard-read; clipboard-write; microphone; camera"
              />
            ))}
        </main>
        {active !== 'channels' && (
          <div className="pb-1 pr-2">
            <DesktopQuotaBar roles={roles} />
          </div>
        )}
      </div>
    </div>
  );
}
