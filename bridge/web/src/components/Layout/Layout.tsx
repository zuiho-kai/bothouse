import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { useEffect, useState } from 'react';
import { Outlet, NavLink, useLocation, useSearchParams } from 'react-router-dom';
import Header from './Header';
import Footer from './Footer';
import MobileNav from './MobileNav';
import { getImageGen } from '@/api/imagegen';
import { cn } from '@/lib/utils';
import { KeyRequestPrompt } from '@/pages/KeyRequest/KeyRequestPrompt';

const EMBED_STORAGE_KEY = 'bothouse_desktop_embed';

interface SubTab {
  label: string;
  to: string;
}

// #2739: the desktop rail's pages and their tabs. One name per page, the same name the page
// shows and the management nav uses; each page under exactly one rail entry.
function subHeaderFor(pathname: string, imageGenReady: boolean, t: TFunction): { title: string; tabs: SubTab[] } | null {
  const under = (...paths: string[]) => paths.some((p) => pathname === p || pathname.startsWith(`${p}/`));
  if (under('/roles', '/library', '/sessions', '/usage')) {
    return {
      title: t('nav.roles'),
      tabs: [
        { label: t('nav.roles'), to: '/roles' },
        { label: t('nav.library'), to: '/library' },
        { label: t('nav.sessions'), to: '/sessions' },
        { label: t('nav.usage'), to: '/usage' },
      ],
    };
  }
  if (under('/forum', '/wiki-galaxy')) {
    return {
      title: t('desktop.memoryTitle'),
      tabs: [
        { label: t('nav.forum'), to: '/forum' },
        { label: t('nav.wikiGalaxy'), to: '/wiki-galaxy' },
      ],
    };
  }
  if (under('/system', '/features', '/apps', '/livestreams', '/providers', '/models', '/plugins', '/skills', '/image-gen', '/gate', '/isolation')) {
    return {
      title: t('desktop.settings'),
      tabs: [
        { label: t('nav.system'), to: '/system' },
        { label: t('nav.features'), to: '/features' },
        { label: t('nav.apps'), to: '/apps' },
        { label: t('nav.livestreams'), to: '/livestreams' },
        { label: t('nav.models'), to: '/models' },
        { label: t('nav.providers'), to: '/providers' },
        { label: t('nav.plugins'), to: '/plugins' },
        { label: t('nav.skills'), to: '/skills' },
        ...(imageGenReady ? [{ label: t('nav.imageGen'), to: '/image-gen' }] : []),
        { label: t('nav.gate'), to: '/gate' },
        { label: t('nav.isolation'), to: '/isolation' },
      ],
    };
  }
  return null;
}

export default function Layout() {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const [params] = useSearchParams();
  const isSetup = pathname === '/setup';

  const queryEmbed = params.get('embed') === 'desktop';
  if (queryEmbed) {
    try {
      sessionStorage.setItem(EMBED_STORAGE_KEY, '1');
    } catch {
      // ignore
    }
  }
  const isDesktopEmbed =
    queryEmbed ||
    (() => {
      try {
        return sessionStorage.getItem(EMBED_STORAGE_KEY) === '1';
      } catch {
        return false;
      }
    })();

  // 生图 without a service set up is only an explanation, so its tab stays away
  const [imageGenReady, setImageGenReady] = useState(false);
  useEffect(() => {
    if (isDesktopEmbed) getImageGen().then((s) => setImageGenReady(s.status === 'ready')).catch(() => {});
  }, [isDesktopEmbed]);

  const subHeader = isDesktopEmbed ? subHeaderFor(pathname, imageGenReady, t) : null;
  // Page transitions replay per section, not per param: keying by the full pathname would
  // remount /chat/:name-style pages on every in-section switch and drop drafts.
  const section = pathname.split('/')[1];

  return (
    <div
      className={cn(
        'ui-safe-x relative flex h-screen flex-col overflow-hidden text-ink',
        isDesktopEmbed ? 'bg-white dark:bg-[#15171E]' : 'bg-canvas',
        isSetup && 'setup-layout',
      )}
    >
      {!isDesktopEmbed && <Header />}
      {subHeader && (
        <header
          data-testid="desktop-subpage-header"
          className="flex h-[48px] shrink-0 items-center justify-between gap-3 border-b border-black/[0.075] px-6 dark:border-white/[0.075]"
        >
          <span className="shrink-0 text-[15.5px] font-bold tracking-tight text-ink">{subHeader.title}</span>
          <nav className="flex items-center gap-0.5 overflow-x-auto rounded-[9px] bg-[#EFECE6] p-0.5 dark:bg-[#222530]">
            {subHeader.tabs.map((tab) => (
              <NavLink
                key={tab.to}
                to={`${tab.to}?embed=desktop`}
                className={({ isActive }) =>
                  cn(
                    'whitespace-nowrap rounded-[7px] px-2.5 py-1 text-[11.5px] font-semibold transition-[background-color,color,transform] duration-base active:scale-[0.96] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100',
                    isActive || pathname.startsWith(tab.to)
                      ? 'bg-white text-[#161618] shadow-sm dark:bg-[#15171E] dark:text-[#ECECEF]'
                      : 'text-[#78767E] hover:text-[#161618] dark:text-[#8C90A0] dark:hover:text-[#ECECEF]',
                  )
                }
              >
                {tab.label}
              </NavLink>
            ))}
          </nav>
        </header>
      )}
      <main
        className={cn(
          'ui-safe-main flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-4 sm:px-6 md:px-7',
          isDesktopEmbed ? 'pb-6 pt-5' : 'pt-5 md:pt-8',
        )}
      >
        <div key={section} className="bh-motion-page mx-auto flex w-full max-w-[1240px] flex-1 flex-col">
          <Outlet />
        </div>
        {!isDesktopEmbed && <Footer />}
      </main>
      {!isSetup && !isDesktopEmbed && <MobileNav />}
      {/* the desktop window shows its own key page (/key-request); the panel and a paired phone get this dialog */}
      {!isDesktopEmbed && <KeyRequestPrompt />}
    </div>
  );
}
