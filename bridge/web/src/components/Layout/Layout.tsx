import { Outlet, NavLink, useLocation, useSearchParams } from 'react-router-dom';
import Header from './Header';
import Footer from './Footer';
import MobileNav from './MobileNav';
import { cn } from '@/lib/utils';
import { KeyRequestPrompt } from '@/pages/KeyRequest/KeyRequestPrompt';

const EMBED_STORAGE_KEY = 'bothouse_desktop_embed';

interface SubTab {
  label: string;
  to: string;
}

function subHeaderFor(pathname: string): { title: string; tabs: SubTab[] } | null {
  if (pathname.startsWith('/task-tracker') || pathname.startsWith('/cron')) {
    return {
      title: '全局任务与定时',
      tabs: [
        { label: '全局任务流', to: '/task-tracker' },
        { label: '定时任务', to: '/cron' },
      ],
    };
  }
  if (pathname.startsWith('/forum') || pathname.startsWith('/wiki-galaxy') || pathname.startsWith('/library')) {
    return {
      title: '共享记忆',
      tabs: [
        { label: '记忆论坛', to: '/forum' },
        { label: '知识星河', to: '/wiki-galaxy' },
        { label: '角色与经验库', to: '/library' },
      ],
    };
  }
  if (
    pathname.startsWith('/system') ||
    pathname.startsWith('/features') ||
    pathname.startsWith('/apps') ||
    pathname.startsWith('/providers') ||
    pathname.startsWith('/plugins') ||
    pathname.startsWith('/skills') ||
    pathname.startsWith('/image-gen') ||
    pathname.startsWith('/gate') ||
    pathname.startsWith('/isolation') ||
    pathname.startsWith('/sessions')
  ) {
    return {
      title: '设置',
      tabs: [
        { label: '系统与开关', to: '/system' },
        { label: '功能开关', to: '/features' },
        { label: '聊天平台', to: '/apps' },
        { label: '服务商', to: '/providers' },
        { label: '插件', to: '/plugins' },
        { label: '技能', to: '/skills' },
        { label: '接话与隔离', to: '/gate' },
        { label: '会话记录', to: '/sessions' },
      ],
    };
  }
  return null;
}

export default function Layout() {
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

  const subHeader = isDesktopEmbed ? subHeaderFor(pathname) : null;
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
                    'whitespace-nowrap rounded-[7px] px-2.5 py-1 text-[11.5px] font-semibold transition-colors',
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
