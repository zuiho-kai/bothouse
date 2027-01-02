import {
  Activity,
  Workflow,
  MessagesSquare,
  Settings,
  Plug,
  Cpu,
  Puzzle,
  Library,
  Image as ImageIcon,
  Users,
  Smartphone,
  MonitorSmartphone,
  Boxes,
  ShieldCheck,
  ToggleRight,
  Lock,
  Award,
  Sparkles,
  Inbox,
  Radio,
  GitPullRequest,
} from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

export interface NavItem {
  key: string;
  path: string;
  icon: LucideIcon;
}

export interface NavGroup {
  key: string;
  items: NavItem[];
}

// #2458 & #2461 subtraction: merged and removed 5 duplicate pages (dashboard /, chat /chat,
// bridge /bridge, devices /devices, projects /projects) so each capability has a single home.
export const primaryNav: NavItem[] = [
  { key: 'inbox', path: '/inbox', icon: Inbox },
  { key: 'roles', path: '/roles', icon: Users },
  { key: 'taskTracker', path: '/tasks', icon: Workflow },
  { key: 'usage', path: '/usage', icon: Activity },
];

export const navGroups: NavGroup[] = [
  // #2739: grouped like the desktop window's rail — 团队与角色 holds the role library and the
  // session history, 共享记忆 the forum and the galaxy.
  {
    key: 'team',
    items: [
      { key: 'library', path: '/library', icon: Library },
      { key: 'sessions', path: '/sessions', icon: MessagesSquare },
    ],
  },
  {
    key: 'collab',
    items: [
      { key: 'review', path: '/review', icon: GitPullRequest },
      { key: 'forum', path: '/forum', icon: Award },
      { key: 'wikiGalaxy', path: '/wiki-galaxy', icon: Sparkles },
    ],
  },
  {
    key: 'connect',
    items: [
      { key: 'apps', path: '/apps', icon: Smartphone },
      { key: 'mobileControl', path: '/mobile', icon: MonitorSmartphone },
      { key: 'livestreams', path: '/livestreams', icon: Radio },
      { key: 'models', path: '/models', icon: Cpu },
      { key: 'providers', path: '/providers', icon: Plug },
      // #3110: the one 设备与外接端 page (DevicesRedirect opens it); a browser has no desktop rail to reach it.
      { key: 'devices', path: '/devices', icon: MonitorSmartphone },
    ],
  },
  {
    key: 'extend',
    items: [
      { key: 'plugins', path: '/plugins', icon: Boxes },
      { key: 'skills', path: '/skills', icon: Puzzle },
      { key: 'imageGen', path: '/image-gen', icon: ImageIcon },
    ],
  },
  {
    key: 'settings',
    items: [
      { key: 'features', path: '/features', icon: ToggleRight },
      { key: 'gate', path: '/gate', icon: ShieldCheck },
      { key: 'isolation', path: '/isolation', icon: Lock },
      { key: 'system', path: '/system', icon: Settings },
    ],
  },
];

const allItems: NavItem[] = [...primaryNav, ...navGroups.flatMap((g) => g.items)];

/** Nav item of the page at `pathname` (longest matching route). */
export function navItemFor(pathname: string): NavItem | undefined {
  if (pathname === '/') return primaryNav[1];
  let best: NavItem | undefined;
  for (const item of allItems) {
    if (item.path === '/') continue;
    if ((pathname === item.path || pathname.startsWith(`${item.path}/`)) && (!best || item.path.length > best.path.length)) best = item;
  }
  return best;
}

/** Nav key of the page at `pathname`, for the header's page title. */
export function navKeyFor(pathname: string): string | undefined {
  if (pathname.startsWith('/setup')) return 'addRole';
  return navItemFor(pathname)?.key;
}

export function isPrimary(item: NavItem | undefined): boolean {
  return !!item && primaryNav.includes(item);
}
