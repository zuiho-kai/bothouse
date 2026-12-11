import {
  Activity,
  Workflow,
  MessagesSquare,
  Clock,
  Settings,
  Plug,
  Cpu,
  Puzzle,
  Library,
  Image as ImageIcon,
  Users,
  Smartphone,
  Boxes,
  ShieldCheck,
  ToggleRight,
  Lock,
  Award,
  Sparkles,
  Inbox,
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
  { key: 'taskTracker', path: '/task-tracker', icon: Workflow },
  { key: 'usage', path: '/usage', icon: Activity },
];

export const navGroups: NavGroup[] = [
  {
    key: 'collab',
    items: [
      { key: 'cron', path: '/cron', icon: Clock },
      { key: 'forum', path: '/forum', icon: Award },
      { key: 'library', path: '/library', icon: Library },
      { key: 'wikiGalaxy', path: '/wiki-galaxy', icon: Sparkles },
      { key: 'sessions', path: '/sessions', icon: MessagesSquare },
    ],
  },
  {
    key: 'connect',
    items: [
      { key: 'apps', path: '/apps', icon: Smartphone },
      { key: 'models', path: '/models', icon: Cpu },
      { key: 'providers', path: '/providers', icon: Plug },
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
      { key: 'gate', path: '/gate', icon: ShieldCheck },
      { key: 'features', path: '/features', icon: ToggleRight },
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
