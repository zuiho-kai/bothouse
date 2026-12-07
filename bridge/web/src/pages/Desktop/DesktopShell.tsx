import { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { MessagesSquare, LayoutDashboard, Smartphone, Settings } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { api } from '@/api/client';
import { BASE_PATH } from '@/lib/basePath';
import { cn } from '@/lib/utils';

/**
 * #2453: the one page the desktop windows load (macOS WKWebView in cmd/cc-connect/desktop_window_darwin.m,
 * Windows WebView2 in contrib/webview2-window). A left sidebar switches between the channels, this
 * panel, device pairing and settings; each is the existing page in a frame, so there is still one UI
 * to maintain and phones and other computers keep using the same pages in a browser.
 *
 * Every frame is on this origin: the channel pages come through the panel's /dsh/ mount, which reaches
 * DSH or, without DSH, the standalone channel page (core/management_dsh_proxy.go). The standalone page
 * refuses frames from another origin, so it cannot be framed on its own port.
 *
 * A frame is created the first time its entry is opened and then kept, so switching back does not
 * reload a chat or lose a half-typed message.
 */
type DesktopPage = 'channels' | 'panel' | 'devices' | 'settings';

interface Entry {
  key: DesktopPage;
  icon: LucideIcon;
  label: string;
  src: string;
}

function dshUrl(path: string, token: string): string {
  const base = BASE_PATH.replace(/\/+$/, '');
  const query = token ? `?token=${encodeURIComponent(token)}` : '';
  return `${base}/dsh${path}${query}`;
}

function panelUrl(path: string): string {
  return `${BASE_PATH.replace(/\/+$/, '')}${path}`;
}

/** `?page=` picks the first entry; `?panel=/roles` opens the panel entry on that panel path (tray rows). */
function initialPage(params: URLSearchParams): DesktopPage {
  const page = params.get('page');
  if (page === 'channels' || page === 'panel' || page === 'devices' || page === 'settings') return page;
  return params.get('panel') ? 'panel' : 'channels';
}

function panelStart(params: URLSearchParams): string {
  const p = params.get('panel') ?? '/';
  return p.startsWith('/') && !p.startsWith('//') ? p : '/';
}

export default function DesktopShell() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const [active, setActive] = useState<DesktopPage>(() => initialPage(params));
  const [opened, setOpened] = useState<Set<DesktopPage>>(() => new Set([initialPage(params)]));
  const token = api.getToken();

  const entries: Entry[] = [
    { key: 'channels', icon: MessagesSquare, label: t('desktop.channels', '频道'), src: dshUrl('/collab', token) },
    { key: 'panel', icon: LayoutDashboard, label: t('desktop.panel', '管理面板'), src: panelUrl(panelStart(params)) },
    { key: 'devices', icon: Smartphone, label: t('desktop.devices', '设备配对'), src: dshUrl('/collab/devices', token) },
    { key: 'settings', icon: Settings, label: t('desktop.settings', '设置'), src: panelUrl('/system') },
  ];

  const open = (key: DesktopPage) => {
    setActive(key);
    setOpened((prev) => (prev.has(key) ? prev : new Set(prev).add(key)));
  };

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-canvas text-ink" data-testid="desktop-shell">
      {/* 12-07 用户「左边的栏太宽了」: an icon rail like Discord's; the names are hover tooltips. */}
      <nav
        className="flex w-14 shrink-0 flex-col items-center gap-1.5 border-r border-hairline bg-surface py-3"
        aria-label={t('desktop.nav', '页面')}
      >
        <div className="mb-2 flex h-9 w-9 items-center justify-center rounded-control bg-accent text-sm font-bold text-white" aria-hidden>
          B
        </div>
        {entries.map(({ key, icon: Icon, label }) => (
          <button
            key={key}
            type="button"
            onClick={() => open(key)}
            aria-current={active === key ? 'page' : undefined}
            aria-label={label}
            title={label}
            data-testid={`desktop-nav-${key}`}
            className={cn(
              'flex h-10 w-10 items-center justify-center rounded-control transition-colors duration-base',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-text',
              active === key
                ? 'bg-accent-wash text-ink'
                : 'text-ink-soft hover:bg-surface-sunken hover:text-ink',
            )}
          >
            <Icon size={20} />
          </button>
        ))}
      </nav>
      <main className="relative min-w-0 flex-1">
        {entries.filter((e) => opened.has(e.key)).map((e) => (
          <iframe
            key={e.key}
            src={e.src}
            title={e.label}
            data-testid={`desktop-frame-${e.key}`}
            className={cn('absolute inset-0 h-full w-full border-0 bg-canvas', active !== e.key && 'invisible')}
            allow="clipboard-read; clipboard-write; microphone; camera"
          />
        ))}
      </main>
    </div>
  );
}
