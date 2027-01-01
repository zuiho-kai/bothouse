import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import DesktopShell from './DesktopShell';
import i18n from '@/i18n';

const mocks = vi.hoisted(() => ({
  inbox: vi.fn(),
  roles: vi.fn(),
  balance: vi.fn(),
  token: vi.fn(),
  channelPage: vi.fn(),
  openChannelPage: vi.fn(),
}));

vi.mock('@/api/inbox', () => ({
  listInbox: mocks.inbox,
}));

vi.mock('@/api/roles', () => ({
  listRoles: mocks.roles,
  getRoleBalance: mocks.balance,
}));

vi.mock('@/api/channelPage', () => ({
  getChannelPage: mocks.channelPage,
  openChannelPage: mocks.openChannelPage,
  dismissChannelPageNotice: vi.fn(),
}));

vi.mock('@/api/client', () => ({
  api: {
    getToken: mocks.token,
  },
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let container: HTMLDivElement;

async function renderShell(initialEntry = '/desktop') {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => {
    root.render(
      <MemoryRouter initialEntries={[initialEntry]}>
        <DesktopShell />
      </MemoryRouter>,
    );
  });
  await act(async () => {});
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.balance.mockRejectedValue(new Error('unavailable'));
  mocks.token.mockReturnValue('tok-test');
  mocks.channelPage.mockRejectedValue(new Error('older bridge'));
  mocks.inbox.mockResolvedValue({ items: [{ id: '1' }, { id: '2' }, { id: '3' }] });
  mocks.roles.mockResolvedValue({
    roles: [
      {
        name: 'ju',
        display_name: '橘',
        agent_type: 'claude',
        model: 'claude-sonnet-4-6',
        online: true,
        busy: true,
        current_task: '#2461',
        paused: false,
        sessions_count: 1,
        platforms: [{ name: 'discord', ready: true }],
        quota: {
          windows: [
            { name: '5h', label: '5 小时窗口', used_percent: 38, remaining_percent: 62 },
            { name: '7d', label: '7 天累计', used_percent: 25, remaining_percent: 75 },
          ],
        },
      },
      {
        name: 'longniang',
        display_name: '龙娘',
        agent_type: 'codex',
        model: 'gpt-5',
        online: true,
        busy: true,
        current_task: '#1203',
        paused: false,
        sessions_count: 1,
        platforms: [{ name: 'discord', ready: true, notice: '缺少成员权限' }],
        quota: {
          windows: [
            {
              name: '5h',
              label: '5 小时窗口',
              used_percent: 82,
              remaining_percent: 18,
              resets_at: new Date(Date.now() + 42 * 60_000).toISOString(),
            },
            { name: '7d', label: '7 天累计', used_percent: 39, remaining_percent: 61 },
          ],
        },
      },
    ],
    dsh: { status: 'running' },
  });
});

afterEach(async () => {
  act(() => root?.unmount());
  container?.remove();
  window.localStorage.removeItem('cc_lang');
  await i18n.changeLanguage('zh');
});

it.each([undefined, { windows: [] }, { windows: [{ name: 'unmeasured' }] }])('missing quota never reports sufficient in the desktop footer: %j', async quota => {
  mocks.roles.mockResolvedValue({ roles: [{ name: 'missing', agent_type: 'codex', model: 'gpt-5', platforms: [{ name: 'discord', ready: true }], online: true, quota }] });
  await renderShell('/desktop?panel=/roles');
  const bar = container.querySelector('[data-testid="desktop-quota-bar"]');
  // #3116 (#3164): a member that has not been measured yet reads 用过后显示, not 未知.
  expect(bar?.textContent).toContain('用过后显示');
  expect(bar?.textContent).not.toMatch(/充足|OK/);
  expect(bar?.querySelector('[role="meter"]')).toBeNull();
});

describe('DesktopShell (#2461 unified 44px rail & State A quota bar)', () => {
  it('updates the rail and an open quota popover without reloading the current page', async () => {
    await renderShell('/desktop?panel=/roles');
    const frame = container.querySelector('[data-testid="desktop-frame-team"]')!;
    const chip = container.querySelector<HTMLButtonElement>('[data-testid="desktop-quota-chip-ju"]')!;
    await act(async () => chip.click());
    const popover = container.querySelector('[data-testid="desktop-quota-popover"]')!;
    expect(popover.getAttribute('aria-label')).toContain('额度');

    await act(async () => {
      window.localStorage.setItem('cc_lang', 'en');
      window.dispatchEvent(new StorageEvent('storage', { key: 'cc_lang', storageArea: window.localStorage }));
    });

    expect(container.querySelector('[data-testid="desktop-nav-settings"]')?.getAttribute('aria-label')).toBe('Settings');
    expect(container.querySelector('[data-testid="desktop-quota-popover"]')).toBe(popover);
    expect(popover.getAttribute('aria-label')).toBe('Quota of 橘');
    expect(container.querySelector('[data-testid="desktop-frame-team"]')).toBe(frame);
    expect(frame.getAttribute('src')).toBe('/roles?embed=desktop');
  });

  it('opens Channels when an embedded empty-state action asks the desktop shell', async () => {
    await renderShell('/desktop?panel=/inbox');
    const inbox = container.querySelector<HTMLIFrameElement>('[data-testid="desktop-frame-inbox"]')!;
    const channels = container.querySelector('[data-testid="desktop-nav-channels"]')!;
    const data = { type: 'bothouse:open-page', page: 'channels' };
    await act(async () => window.dispatchEvent(new MessageEvent('message', { origin: 'https://unrelated.invalid', source: inbox.contentWindow, data })));
    expect(channels.getAttribute('aria-current')).toBeNull();
    await act(async () => window.dispatchEvent(new MessageEvent('message', { origin: window.location.origin, source: inbox.contentWindow, data })));
    expect(channels.getAttribute('aria-current')).toBe('page');
  });
  it('renders the 44px 7-entry rail, inbox badge, settings alert dot, and frames /dsh/collab?embed=desktop without outer DSH sidebar', async () => {
    await renderShell('/desktop');

    const navButtons = ['channels', 'inbox', 'tasks', 'team', 'memory', 'devices', 'settings'].map((k) =>
      container.querySelector(`[data-testid="desktop-nav-${k}"]`),
    );
    expect(navButtons.every(Boolean)).toBe(true);

    expect(container.querySelector('[data-testid="desktop-inbox-badge"]')?.textContent).toBe('3');
    expect(container.querySelector('[data-testid="desktop-settings-dot"]')).toBeTruthy();

    const channelsFrame = container.querySelector<HTMLIFrameElement>('[data-testid="desktop-frame-channels"]');
    expect(channelsFrame).toBeTruthy();
    expect(channelsFrame?.getAttribute('src')).toContain('/dsh/collab?');
    expect(channelsFrame?.getAttribute('src')).toContain('embed=desktop');
  });

  it('shows only the server badge count and hides the badge when accepted results are all there is', async () => {
    mocks.inbox.mockResolvedValue({ items: [{ id: 'result:1', kind: 'result' }], badge_count: 0 });
    await renderShell('/desktop');
    expect(container.querySelector('[data-testid="desktop-inbox-badge"]')).toBeNull();
    act(() => root.unmount());
    container.remove();
    mocks.inbox.mockResolvedValue({
      items: [{ id: 'ask:1', kind: 'ask' }, { id: 'result:1', kind: 'result' }],
      badge_count: 1,
    });
    await renderShell('/desktop');
    expect(container.querySelector('[data-testid="desktop-inbox-badge"]')?.textContent).toBe('1');
  });

  it('opens the page and panel route a frame asks for (bothouse:open-page with panel)', async () => {
    await renderShell('/desktop');
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', {
        origin: window.location.origin,
        data: { type: 'bothouse:open-page', page: 'settings', panel: '/plugins?plugin=dsh-pet' },
      }));
    });
    expect(container.querySelector('[data-testid="desktop-nav-settings"]')?.getAttribute('aria-current')).toBe('page');
    const frame = container.querySelector<HTMLIFrameElement>('[data-testid="desktop-frame-settings"]');
    expect(frame?.getAttribute('src')).toBe('/plugins?plugin=dsh-pet&embed=desktop');
    // an outside path is not a panel route: the entry opens on its own page
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', {
        origin: window.location.origin,
        data: { type: 'bothouse:open-page', page: 'team', panel: '//evil.example/x' },
      }));
    });
    expect(container.querySelector<HTMLIFrameElement>('[data-testid="desktop-frame-team"]')?.getAttribute('src')).toBe('/roles?embed=desktop');
  });

  it('switches to sub-pages with ?embed=desktop and shows State A quota bar sorted ascending with hover dual-window popover and NO collapse button', async () => {
    await renderShell('/desktop?panel=/roles');

    const teamBtn = container.querySelector('[data-testid="desktop-nav-team"]');
    expect(teamBtn?.getAttribute('aria-current')).toBe('page');

    const teamFrame = container.querySelector<HTMLIFrameElement>('[data-testid="desktop-frame-team"]');
    expect(teamFrame?.getAttribute('src')).toBe('/roles?embed=desktop');

    const bar = container.querySelector('[data-testid="desktop-quota-bar"]');
    expect(bar).toBeTruthy();
    // Strict State A: no collapse button / micro-capsule, no connection status or busy noise
    expect(bar?.textContent).not.toContain('收起');
    expect(bar?.textContent).not.toContain('已连接');
    expect(bar?.textContent).not.toContain('工作中');

    const chips = [...container.querySelectorAll('[data-testid^="desktop-quota-chip-"]')];
    expect(chips.length).toBe(2);
    // Low quota (<20%) sorted first on the left with reset countdown
    expect(chips[0].textContent).toContain('龙娘');
    expect(chips[0].textContent).toContain('18%');
    expect(chips[0].querySelector('img')?.getAttribute('src')).toMatch(/\/avatars\/brand-openai\.png$/);
    expect(chips[1].textContent).toContain('橘');
    expect(chips[1].textContent).toContain('62%');
    expect(chips[1].querySelector('img')?.getAttribute('src')).toMatch(/\/avatars\/brand-claude\.png$/);

    // Activating a chip reveals the dual-window detail popover above the bar
    await act(async () => {
      (chips[0] as HTMLButtonElement).click();
    });
    const pop = container.querySelector('[data-testid="desktop-quota-popover"]');
    expect(pop).toBeTruthy();
    expect(pop?.textContent).toContain('5 小时窗口');
    expect(pop?.textContent).toContain('7 天累计');
  });
});


it.each([{ amount: 12.34, currency: 'USD' }, { amount: 0, currency: 'CNY' }, null])('API accounts show money or balance unknown, never a quota meter: %j', async balance => {
  mocks.roles.mockResolvedValue({ roles: [{ name: 'api', agent_type: 'codex', model: 'gpt', platforms: [], quota: { kind: 'api', balance } }] });
  await renderShell('/desktop?panel=/roles');
  const chip = container.querySelector('[data-testid="desktop-quota-chip-api"]');
  expect(chip?.textContent).toContain(balance ? balance.currency + ' ' + balance.amount.toFixed(2) : '余额未知');
  expect(chip?.querySelector('[role="meter"]')).toBeNull();
  await act(async () => { (chip as HTMLButtonElement).click(); });
  expect(container.querySelector('[role="dialog"]')?.textContent).toContain(balance ? balance.currency + ' ' + balance.amount.toFixed(2) : '余额未知');
});

it('renders members before pending balance resolves', async () => {
  let finish!: (value: unknown) => void;
  mocks.balance.mockReturnValue(new Promise(resolve => { finish = resolve; }));
  mocks.roles.mockResolvedValue({ roles: [{ name: 'api', agent_type: 'codex', model: 'gpt', platforms: [], quota: { kind: 'api', windows: [{ name: 'stale', remaining_percent: 90 }] } }] });
  await renderShell('/desktop?panel=/roles');
  const chip = () => container.querySelector('[data-testid="desktop-quota-chip-api"]');
  expect(chip()?.textContent).toContain('余额未知');
  expect(chip()?.querySelector('[role="meter"]')).toBeNull();
  expect(container.querySelector('[data-testid="desktop-inbox-badge"]')?.textContent).toBe('3');
  await act(async () => { finish({ kind: 'api', balance: { amount: 0, currency: 'USD' } }); });
  expect(chip()?.textContent).toContain('USD 0.00');
});

// #2703: an old user without DSH whose chat page is not running sees a start button, not the proxy's
// 「DSH 没有在运行」 text; one click starts the page and shows it in the channels frame.
describe('DesktopShell channels without DSH', () => {
  it('opens local chat on first launch without visiting platform setup', async () => {
    mocks.channelPage.mockResolvedValue({ offered: true, fresh: true, first_run: true, running: false });
    mocks.openChannelPage.mockResolvedValue({ url: 'http://127.0.0.1:9830/collab' });
    await renderShell();
    expect(mocks.openChannelPage).toHaveBeenCalledTimes(1);
    expect(container.querySelector('[data-testid="desktop-frame-channels"]')).toBeTruthy();
    expect(container.querySelector('[data-testid="channel-page-start"]')).toBeNull();
  });

  it('respects an explicit platform setup link on a fresh install', async () => {
    mocks.channelPage.mockResolvedValue({ offered: true, fresh: true, first_run: true, running: false });
    await renderShell('/desktop?panel=/setup%3Fadd%3D1%26platform%3Ddiscord');
    expect(mocks.openChannelPage).not.toHaveBeenCalled();
    expect(container.querySelector('[data-testid="desktop-frame-settings"]')?.getAttribute('src')).toContain('platform=discord');
  });

  it('offers to start the chat page, then frames it', async () => {
    mocks.channelPage.mockResolvedValue({ offered: true, fresh: false, first_run: false, notice: true, running: false });
    mocks.openChannelPage.mockResolvedValue({ url: 'http://127.0.0.1:9830/collab' });
    await renderShell();
    expect(container.querySelector('[data-testid="channel-page-start"]')).toBeTruthy();
    expect(container.querySelector('[data-testid="desktop-frame-channels"]')).toBeNull();
    expect(container.querySelector('[data-testid="channel-page-notice"]')).toBeNull();
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="channel-page-start-go"]')?.click();
    });
    expect(mocks.openChannelPage).toHaveBeenCalledTimes(1);
    expect(container.querySelector('[data-testid="channel-page-start"]')).toBeNull();
    expect(container.querySelector('[data-testid="desktop-frame-channels"]')?.getAttribute('src')).toContain('/dsh/collab?');
  });

  it('DSH users keep the channels frame', async () => {
    mocks.channelPage.mockResolvedValue({ offered: false, fresh: false, first_run: false, notice: false, running: false });
    await renderShell();
    expect(container.querySelector('[data-testid="channel-page-start"]')).toBeNull();
    expect(container.querySelector('[data-testid="desktop-frame-channels"]')).toBeTruthy();
  });

  it('a running page is framed directly', async () => {
    mocks.channelPage.mockResolvedValue({ offered: true, fresh: false, first_run: false, notice: false, running: true });
    await renderShell();
    expect(container.querySelector('[data-testid="channel-page-start"]')).toBeNull();
    expect(container.querySelector('[data-testid="desktop-frame-channels"]')).toBeTruthy();
  });
});
