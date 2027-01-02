import { useState, useEffect, useRef, useCallback } from 'react';
import { Navigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { api } from '@/api/client';
import { getChannelPage, openChannelPage } from '@/api/channelPage';
import { readDSHDraft } from '@/pages/Setup/DSHSetup';
import { listInbox } from '@/api/inbox';
import { shownName } from '@/api/projects';
import { listRoles, type RoleInfo } from '@/api/roles';
import { BASE_PATH } from '@/lib/basePath';
import { dshOnlyRows } from '@/lib/dshMerge';
import { useThemeStore } from '@/store/theme';
import { ChannelPageNotice } from '@/components/ChannelPageNotice';
import { ChannelPageStart } from '@/components/ChannelPageStart';
import { DesktopQuotaBar } from './DesktopQuotaBar';
import {
  DESKTOP_RAIL_ENTRIES,
  DESKTOP_RAIL_ICONS,
  RAIL_BADGE_MAX,
  RAIL_ICON_SIZE,
  RAIL_ICON_STROKE,
  desktopPanelEmbedUrl,
  resolveDesktopStart,
  type DesktopPage,
  type DesktopRailEntrySpec,
} from '../../../../../dsh/packages/client-ui-discord/src/shared/desktopRail';
import '../../../../../dsh/packages/client-ui-discord/src/shared/desktopRail.css';

export type { DesktopPage };

interface Entry {
  key: DesktopPage;
  group: 'top' | 'bottom';
  label: string;
  src: string;
}

// No ?token=: the frames render after the shell's first signed call (getChannelPage), which set the
// proxy's /dsh/ cookie (#3110).
function dshUrl(path: string, scheme: 'light' | 'dark'): string {
  const base = BASE_PATH.replace(/\/+$/, '');
  const q = new URLSearchParams();
  q.set('embed', 'desktop');
  q.set('scheme', scheme);
  return `${base}/dsh${path}?${q.toString()}`;
}

function entrySrc(
  entry: DesktopRailEntrySpec,
  start: { page: DesktopPage; customPanel?: string },
  scheme: 'light' | 'dark',
): string {
  if (entry.kind === 'channels') return dshUrl('/collab', scheme);
  if (entry.kind === 'devices') return dshUrl('/collab/devices', scheme);
  const path = start.page === entry.key && start.customPanel ? start.customPanel : (entry.bridgePath ?? '/');
  return desktopPanelEmbedUrl(BASE_PATH, path);
}

function renderRailIcon(page: DesktopPage) {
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
      {DESKTOP_RAIL_ICONS[page].map(([tag, attrs], index) => {
        if (tag === 'path') return <path key={index} d={attrs.d} />;
        if (tag === 'circle') return <circle key={index} cx={attrs.cx} cy={attrs.cy} r={attrs.r} />;
        if (tag === 'rect') return <rect key={index} width={attrs.width} height={attrs.height} x={attrs.x} y={attrs.y} rx={attrs.rx} ry={attrs.ry} />;
        return <polyline key={index} points={attrs.points} />;
      })}
    </svg>
  );
}

/**
 * #2453 & #2461: Unified Desktop Window Shell (/desktop).
 * - 44px ultra-slim unified icon rail shared with DSH via `dsh/packages/client-ui-discord/src/shared/desktopRail`.
 * - Eliminates nested left sidebars and duplicate sub-page top bars (?embed=desktop).
 * - Persistent State A bottom quota micro-bar below the rounded floating stage.
 */
export default function DesktopShell() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const resolvedScheme = useThemeStore((s) => s.resolved);
  const start = resolveDesktopStart(params);

  const [active, setActive] = useState<DesktopPage>(start.page);
  const [opened, setOpened] = useState<Set<DesktopPage>>(() => new Set([start.page]));
  const [inboxCount, setInboxCount] = useState(0);
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [hasAlert, setHasAlert] = useState(false);
  const frameRefs = useRef<Record<string, HTMLIFrameElement | null>>({});
  // A panel page another frame asked for (bothouse:open-page with `panel`), per rail entry.
  const [panelPaths, setPanelPaths] = useState<Partial<Record<DesktopPage, string>>>({});
  const [entry, setEntry] = useState<'loading' | 'setup' | 'ready'>('loading');
  // #2703: no DSH and the chat page is not running (an old user): the channels page offers to start it
  const [needStart, setNeedStart] = useState(false);
  useEffect(() => {
    let active = true;
    getChannelPage().then(async (offer) => {
      if (!active) return;
      if (offer?.first_run && start.page === 'channels') {
        if (readDSHDraft()) {
          setEntry('setup');
          return;
        }
        try {
          await openChannelPage();
        } catch {
          if (active) setEntry('setup');
          return;
        }
        if (!active) return;
        setNeedStart(false);
      } else {
        setNeedStart(!!offer?.offered && offer.running === false);
      }
      setEntry('ready');
    }, () => { if (active) setEntry('ready'); });
    return () => { active = false; };
  }, [start.page]);

  const refreshShellState = useCallback(async () => {
    try {
      const [ib, rl] = await Promise.all([
        listInbox().catch(() => ({ items: [], badge_count: 0 })),
        listRoles().catch(() => ({ roles: [], dsh: undefined })),
      ]);
      setInboxCount(ib.badge_count ?? (ib.items ?? []).filter(item => item.kind !== 'result').length);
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
    // 沿用原 DesktopShell 15s 轮询间隔。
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
      // a panel asks to show another page (全局任务与定时 opens a DSH channel's row on 频道, #2739)
      if (e.data?.type === 'bothouse:open-page' && DESKTOP_RAIL_ENTRIES.some((spec) => spec.key === e.data.page)) {
        const page = e.data.page as DesktopPage;
        // `panel` picks the route inside that entry (设备页桌宠卡 opens 设置 → 桌宠与插件, #3091):
        // the asking frame stays where it is instead of navigating itself away.
        const panel: unknown = e.data.panel;
        const spec = DESKTOP_RAIL_ENTRIES.find((s) => s.key === page);
        if (spec?.kind === 'panel' && typeof panel === 'string' && panel.startsWith('/') && !panel.startsWith('//')) {
          setPanelPaths((prev) => ({ ...prev, [page]: panel }));
          // already mounted (and maybe on another tab since): point it there now
          const frame = frameRefs.current[page];
          if (frame) frame.src = desktopPanelEmbedUrl(BASE_PATH, panel);
        }
        setActive(page);
        setOpened((prev) => (prev.has(page) ? prev : new Set(prev).add(page)));
        return;
      }
      const t = e.data?.type === 'bothouse:set-theme' ? e.data.theme : null;
      if (t === 'yellow' || t === 'light' || t === 'dark' || t === 'system') {
        useThemeStore.getState().setTheme(t);
      }
      if (e.data?.type === 'bothouse:inbox-seen') {
        refreshShellState();
      }
    };
    window.addEventListener('storage', onStorage);
    window.addEventListener('message', onMessage);
    return () => {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener('message', onMessage);
    };
  }, [refreshShellState]);

  // Tell a panel when it becomes the visible frame again, so viewing the inbox can mark items read.
  useEffect(() => {
    const frame = frameRefs.current[active];
    try {
      frame?.contentWindow?.postMessage({ type: 'bothouse:page-active' }, window.location.origin);
    } catch {
      // frame not loaded yet; its own first load marks read while visible
    }
  }, [active, opened]);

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

  // Global Cmd/Ctrl+Shift+U shortcut: jump directly to Needs You inbox and open the next item.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 'u') {
        e.preventDefault();
        setActive('inbox');
        setOpened((prev) => (prev.has('inbox') ? prev : new Set(prev).add('inbox')));
        try {
          frameRefs.current.inbox?.contentWindow?.postMessage({ type: 'bothouse:jump-next-needs-you' }, window.location.origin);
        } catch {
          // frame not ready yet
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const entries: Entry[] = DESKTOP_RAIL_ENTRIES.map((spec) => ({
    key: spec.key,
    group: spec.group,
    label: t(spec.i18nKey, spec.zhLabel),
    src: spec.kind === 'panel' && panelPaths[spec.key]
      ? desktopPanelEmbedUrl(BASE_PATH, panelPaths[spec.key] as string)
      : entrySrc(spec, start, resolvedScheme),
  }));

  const open = (key: DesktopPage) => {
    setActive(key);
    setOpened((prev) => (prev.has(key) ? prev : new Set(prev).add(key)));
  };

  const renderRailButton = ({ key, label }: Entry) => {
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
        className={`bhDesktopRailBtn${isActive ? ' bhDesktopRailBtnActive' : ''}`}
      >
        {isActive && <span aria-hidden className="bhDesktopRailIndicator" />}
        {renderRailIcon(key)}
        {key === 'inbox' && inboxCount > 0 && (
          <span data-testid="desktop-inbox-badge" className="bhDesktopRailBadge">
            {inboxCount > RAIL_BADGE_MAX ? `${RAIL_BADGE_MAX}+` : inboxCount}
          </span>
        )}
        {key === 'settings' && hasAlert && (
          <span data-testid="desktop-settings-dot" className="bhDesktopRailDot" />
        )}
      </button>
    );
  };

  const topEntries = entries.filter((e) => e.group === 'top');
  const bottomEntries = entries.filter((e) => e.group === 'bottom');

  if (entry === 'setup') return <Navigate to="/setup?desktop=1" replace />;
  if (entry === 'loading') return <div role="status" className="grid h-screen w-screen place-items-center bg-[#F3F1EC] dark:bg-[#0D0E12]">{t('desktop.channels', '频道')}…</div>;

  return (
    <div className="bhDesktopShell h-screen w-screen" data-testid="desktop-shell">
      <nav className="bhDesktopRail" aria-label={t('desktop.nav', '页面')}>
        <div className="bhDesktopRailGroup">{topEntries.map(renderRailButton)}</div>
        <div className="bhDesktopRailGroup">{bottomEntries.map(renderRailButton)}</div>
      </nav>

      <div className="bhDesktopStageCol">
        {/* an old user learns of 直接在这里用 once (#2701): it opens in the channels frame */}
        {!needStart && <ChannelPageNotice className="mx-3 mt-3" onOpened={() => {
          const frame = frameRefs.current.channels;
          if (frame) frame.src = entries.find((e) => e.key === 'channels')?.src ?? frame.src; // reload: the page just started
          open('channels');
        }} />}
        <main className={`bhDesktopStageMain${active !== 'channels' ? ' bhDesktopStageCard' : ''}`}>
          {needStart && active === 'channels' && (
            <ChannelPageStart onOpened={() => setNeedStart(false)} />
          )}
          {entries
            .filter((e) => opened.has(e.key) && !(needStart && e.key === 'channels'))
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
                className={`bhDesktopFrame${active !== e.key ? ' bhDesktopFrameHidden' : ''}`}
                allow="clipboard-read; clipboard-write; microphone; camera"
              />
            ))}
        </main>
        {active !== 'channels' && (
          <div className="bhDesktopQuotaWrap">
            <DesktopQuotaBar roles={roles} />
          </div>
        )}
      </div>
    </div>
  );
}
