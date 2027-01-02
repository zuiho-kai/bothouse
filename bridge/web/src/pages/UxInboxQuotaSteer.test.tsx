import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import InboxPage from './Inbox/InboxPage';
import GlobalTasks from './Tasks/GlobalTasks';
import { DesktopQuotaBar } from './Desktop/DesktopQuotaBar';
import SessionChat from './Sessions/SessionChat';
import type { BridgeIncoming, UseBridgeSocketOptions } from '@/hooks/useBridgeSocket';

const mocks = vi.hoisted(() => ({
  listInbox: vi.fn(),
  answerInbox: vi.fn(),
  markInboxSeen: vi.fn(),
  archiveInbox: vi.fn(),
  switchProjectAccountHome: vi.fn(),
  stopProjectAtomic: vi.fn(),
  resetRoleStuck: vi.fn(),
  listAllBoards: vi.fn(),
  getStatus: vi.fn(),
  reloadConfig: vi.fn(),
  listModels: vi.fn(),
  setModel: vi.fn(),
  listTimers: vi.fn(),
  listRoles: vi.fn(),
  getRoleBalance: vi.fn(),
  getProject: vi.fn(),
  getSession: vi.fn(),
  listSessions: vi.fn(),
  sendMessage: vi.fn((_content: string) => `web-${Math.random().toString(36).slice(2, 8)}` as string | undefined),
  sendCardAction: vi.fn(),
  sendPreviewAck: vi.fn(),
}));

let latestSocketOpts: UseBridgeSocketOptions | null = null;
let latestOnBridgeMessage: ((m: BridgeIncoming) => void) | null = null;

vi.mock('@/api/inbox', () => ({
  listInbox: mocks.listInbox,
  answerInbox: mocks.answerInbox,
  markInboxSeen: mocks.markInboxSeen,
}));

vi.mock('@/api/uxActions', () => ({
  archiveInbox: mocks.archiveInbox,
  switchProjectAccountHome: mocks.switchProjectAccountHome,
  stopProjectAtomic: mocks.stopProjectAtomic,
  resetRoleStuck: mocks.resetRoleStuck,
}));

vi.mock('@/api/teamBoard', () => ({
  listAllBoards: mocks.listAllBoards,
}));

vi.mock('@/api/status', () => ({
  getStatus: mocks.getStatus,
  reloadConfig: mocks.reloadConfig,
}));

vi.mock('@/api/providers', () => ({
  listModels: mocks.listModels,
  setModel: mocks.setModel,
}));

vi.mock('@/api/cron', () => ({
  listTimers: mocks.listTimers,
  deleteTimer: vi.fn(),
}));

vi.mock('@/api/roles', () => ({
  listRoles: mocks.listRoles,
  getRoleBalance: mocks.getRoleBalance,
}));

vi.mock('@/api/projects', () => ({
  getProject: mocks.getProject,
  shownName: (p: { display_name?: string; name: string }) => p.display_name || p.name,
}));

vi.mock('@/api/sessions', () => ({
  getSession: mocks.getSession,
  listSessions: mocks.listSessions,
}));

vi.mock('@/hooks/useSessionModel', () => ({
  useSessionModel: () => 'gpt-5',
}));

vi.mock('@/hooks/useBridgeSocket', () => ({
  fetchBridgeConfig: async () => ({ port: 1, path: '/bridge/ws', token: 'tok' }),
  useBridgeSocket: (options: UseBridgeSocketOptions) => {
    latestSocketOpts = options;
    latestOnBridgeMessage = options.onMessage;
    return {
      status: 'connected',
      sendMessage: mocks.sendMessage,
      sendCardAction: mocks.sendCardAction,
      sendPreviewAck: mocks.sendPreviewAck,
      resetSession: vi.fn(),
    };
  },
}));

vi.mock('./Tasks/NextReview', () => ({ default: () => null }));
vi.mock('@/pages/Cron/CronList', () => ({ default: () => null }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let host: HTMLDivElement;

async function mount(node: React.ReactNode) {
  host = document.createElement('div');
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => { root.render(node); });
  await act(async () => {});
}

beforeEach(async () => {
  vi.clearAllMocks();
  latestSocketOpts = null;
  latestOnBridgeMessage = null;
  Element.prototype.scrollIntoView ??= vi.fn();
  await i18n.changeLanguage('en');

  mocks.markInboxSeen.mockResolvedValue({ seen_at: '2026-12-01T00:00:00Z' });
  mocks.archiveInbox.mockResolvedValue({ archived: 'ok' });
  mocks.answerInbox.mockResolvedValue({ answered: 'ok' });
  mocks.switchProjectAccountHome.mockResolvedValue({ home: '/accounts/codex-backup', changed: true });
  mocks.stopProjectAtomic.mockResolvedValue({
    stopped_sessions: ['web:s1'],
    cancelled_retries: 2,
    cancelled_idle_wakes: 0,
    watchdog_paused: true,
    pause_key: 'web:s1',
    projects_affected: ['codex-bot'],
  });
  mocks.resetRoleStuck.mockResolvedValue({
    role: 'codex-bot',
    status: 'reset',
    reset_sessions: 1,
    canceled_retries: 1,
    message: 'reset',
  });
  mocks.getStatus.mockResolvedValue({
    status: 'running',
    uptime_seconds: 120,
    projects_count: 1,
  });
  mocks.reloadConfig.mockResolvedValue({
    message: 'reloaded',
    projects_added: [],
    projects_removed: [],
    projects_updated: [],
  });
  mocks.listModels.mockResolvedValue({ models: ['gpt-5', 'gpt-5-mini'], current: 'gpt-5' });
  mocks.setModel.mockResolvedValue({ model: 'gpt-5-mini', message: 'ok' });
  mocks.listTimers.mockResolvedValue({ timers: [] });
  mocks.getRoleBalance.mockRejectedValue(new Error('n/a'));
  mocks.getProject.mockResolvedValue({ name: 'codex-bot', agent_type: 'codex' });
  mocks.getSession.mockResolvedValue({ id: 's1', name: 'main', session_key: 'web:s1', history: [] });
  mocks.listSessions.mockResolvedValue({
    sessions: [{ id: 's1', name: 'main', session_key: 'web:s1', active: true, live: false, history_count: 0, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' }],
    active_keys: {},
  });
});

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
});

describe('Needs You inbox, 4-state task board, 80% quota bar, and Steer/Queue + rate-limit UI', () => {
  it('filters Needs You into 4 categories, renders stale progress strip, forbids clear-all, and handles items in slide-over drawer', async () => {
    mocks.listInbox.mockResolvedValue({
      badge_count: 3,
      items: [
        {
          id: 'perm:1',
          kind: 'permission',
          decision_category: 'approval',
          project: 'codex-bot',
          who: 'codex-bot',
          title: 'Run database migration',
          text: 'Allow running schema migration script?',
          channel: 'discord:1',
          channel_name: 'ops',
          at: '2026-12-01T00:00:00Z',
        },
        {
          id: 'review:2',
          kind: 'result',
          decision_category: 'review',
          project: 'claude-bot',
          who: 'claude-bot',
          title: 'Cross-model review complete',
          text: 'All findings resolved.',
          channel: 'discord:1',
          channel_name: 'ops',
          at: '2026-12-01T00:01:00Z',
        },
        {
          id: 'ratelimit:codex-bot',
          kind: 'exception',
          decision_category: 'rate_limit',
          project: 'codex-bot',
          who: 'codex-bot',
          title: 'Rate limited',
          text: 'Quota exhausted for primary account',
          channel: 'discord:1',
          channel_name: 'ops',
          vendor: 'openai',
          backup_homes: ['/accounts/codex-backup'],
          at: '2026-12-01T00:02:00Z',
        },
      ],
      progress: [
        {
          id: 'progress:10',
          who: 'worker-a',
          title: 'Build frontend',
          summary: 'Compiling assets',
          stale: true,
          heartbeat_age_sec: 420,
        },
      ],
    });

    await mount(<MemoryRouter><InboxPage /></MemoryRouter>);

    // No clear-all button exists; explicit policy hint is shown.
    expect(host.querySelector('[data-testid="inbox-no-clear-hint"]')).toBeTruthy();
    // Stale running progress sits in its own single-row strip, separate from decision cards.
    const progressStrip = host.querySelector('[data-testid="inbox-progress-strip"]');
    expect(progressStrip?.textContent).toContain('Build frontend');
    expect(progressStrip?.querySelector('[data-testid="inbox-progress-stale"]')).toBeTruthy();

    // Filter to rate_limit category only.
    const rlTab = host.querySelector<HTMLButtonElement>('[data-testid="inbox-cat-rate_limit"]')!;
    await act(async () => rlTab.click());
    expect(host.textContent).toContain('Rate limited');
    expect(host.textContent).not.toContain('Run database migration');

    // Open in-place slide-over drawer and switch to same-vendor backup account.
    const openBtn = host.querySelector<HTMLButtonElement>('[data-testid="inbox-row"]')!;
    await act(async () => openBtn.click());
    const drawer = host.querySelector('[data-testid="inbox-drawer"]')!;
    expect(drawer).toBeTruthy();
    expect(drawer.textContent).toContain('Quota exhausted for primary account');
    const switchBtn = drawer.querySelector<HTMLButtonElement>('[data-testid="inbox-switch-backup-btn"]')!;
    await act(async () => switchBtn.click());
    expect(mocks.switchProjectAccountHome).toHaveBeenCalledWith('codex-bot', '/accounts/codex-backup');

    // Explicit single-item archive inside the drawer.
    const archiveBtn = drawer.querySelector<HTMLButtonElement>('[data-testid="inbox-archive-btn"]')!;
    await act(async () => archiveBtn.click());
    expect(mocks.archiveInbox).toHaveBeenCalledWith('ratelimit:codex-bot');
  });

  it('shows 4-state overview, 1-line checkpoint, Unpriced label, in-place Stop/Reset, and config drift banner on GlobalTasks', async () => {
    mocks.getStatus.mockResolvedValue({
      status: 'running',
      uptime_seconds: 120,
      projects_count: 1,
      appliedConfigHash: 'aaaa1111bbbb',
      savedConfigHash: 'cccc2222dddd',
      configDrift: true,
    });
    mocks.listAllBoards.mockResolvedValue({
      items: [
        {
          id: 42,
          name: 'Refactor API',
          who: 'codex-bot',
          state: 'stuck',
          canonical_state: 'blocked',
          checkpoint: 'Waiting on rate limit reset',
          elapsed_seconds: 185,
          unpriced: true,
          note: 'Blocked on upstream 429',
        },
        {
          id: 43,
          name: 'Review PR',
          who: 'claude-bot',
          state: 'review',
          canonical_state: 'in_review',
          checkpoint: 'Diff ready for final sign-off',
          elapsed_seconds: 95,
          cost_usd: 0.42,
          unpriced: false,
        },
      ],
    });

    await mount(<MemoryRouter><GlobalTasks /></MemoryRouter>);

    // Config drift banner is shown and triggers shared reloadConfig().
    const drift = host.querySelector('[data-testid="config-drift-banner"]')!;
    expect(drift).toBeTruthy();
    expect(drift.textContent).toContain('aaaa1111');
    expect(drift.textContent).toContain('cccc2222');
    const reloadBtn = drift.querySelector<HTMLButtonElement>('[data-testid="config-drift-reload"]')!;
    await act(async () => reloadBtn.click());
    expect(mocks.reloadConfig).toHaveBeenCalledTimes(1);

    // 4-state overview bar & card metadata.
    expect(host.querySelector('[data-testid="board-4state-bar"]')).toBeTruthy();
    expect(host.querySelector('[data-testid="canonical-state-42"]')?.getAttribute('data-canonical-state')).toBe('blocked');
    expect(host.querySelector('[data-testid="checkpoint-42"]')?.textContent).toContain('Waiting on rate limit reset');
    expect(host.querySelector('[data-testid="elapsed-42"]')?.textContent).toContain('3m');
    expect(host.querySelector('[data-testid="cost-42"]')?.textContent).toBe('Unpriced');
    expect(host.querySelector('[data-testid="cost-43"]')?.textContent).toBe('$0.42');

    // In-place Stop and Reset Stuck buttons.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="action-stop-42"]')?.click();
    });
    expect(mocks.stopProjectAtomic).toHaveBeenCalledWith('codex-bot', { pause_watchdog: true });

    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="action-reset-42"]')?.click();
    });
    expect(mocks.resetRoleStuck).toHaveBeenCalledWith('codex-bot');
  });

  it('supports snake_case config drift fields, renders interpolated in-sync hash without placeholder leak, and degrades gracefully when hashes are absent', async () => {
    mocks.listAllBoards.mockResolvedValue({ items: [] });

    // 1) snake_case drift fields from /status
    mocks.getStatus.mockResolvedValue({
      status: 'running',
      uptime_seconds: 60,
      projects_count: 1,
      applied_config_hash: '11223344aabb',
      saved_config_hash: '55667788ccdd',
      config_drift: true,
    });
    await mount(<MemoryRouter><GlobalTasks /></MemoryRouter>);
    const snakeDrift = host.querySelector('[data-testid="config-drift-banner"]')!;
    expect(snakeDrift).toBeTruthy();
    expect(snakeDrift.textContent).toContain('11223344');
    expect(snakeDrift.textContent).toContain('55667788');
    await act(async () => {
      snakeDrift.querySelector<HTMLButtonElement>('[data-testid="config-drift-reload"]')?.click();
    });
    expect(mocks.reloadConfig).toHaveBeenCalledTimes(1);

    act(() => root.unmount());
    host.remove();

    // 2) in-sync pill interpolates short hash once with no {{hash}} leak
    mocks.getStatus.mockResolvedValue({
      status: 'running',
      uptime_seconds: 60,
      projects_count: 1,
      applied_config_hash: '99887766eeee',
      saved_config_hash: '99887766eeee',
      config_drift: false,
    });
    await mount(<MemoryRouter><GlobalTasks /></MemoryRouter>);
    expect(host.querySelector('[data-testid="config-drift-banner"]')).toBeNull();
    const syncPill = host.querySelector('[data-testid="config-sync-pill"]')!;
    expect(syncPill).toBeTruthy();
    expect(syncPill.textContent).toContain('99887766');
    expect(syncPill.textContent).not.toContain('{{hash}}');
    expect(syncPill.textContent?.match(/99887766/g)).toHaveLength(1);

    act(() => root.unmount());
    host.remove();

    // 3) backend omits config hash fields -> degrades gracefully without rendering banner or pill
    mocks.getStatus.mockResolvedValue({
      status: 'running',
      uptime_seconds: 60,
      projects_count: 1,
    });
    await mount(<MemoryRouter><GlobalTasks /></MemoryRouter>);
    expect(host.querySelector('[data-testid="config-drift-banner"]')).toBeNull();
    expect(host.querySelector('[data-testid="config-sync-pill"]')).toBeNull();
  });

  it('highlights 80% used quota warning and offers one-click login command copy when expired', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    await mount(
      <DesktopQuotaBar
        roles={[
          {
            name: 'codex-bot',
            display_name: 'Codex',
            agent_type: 'codex',
            model: 'gpt-5',
            online: true,
            busy: false,
            current_task: '',
            paused: false,
            platforms: [],
            sessions_count: 1,
            quota: {
              windows: [{ name: '5h', used_percent: 80, remaining_percent: 20 }],
            },
          },
          {
            name: 'claude-bot',
            display_name: 'Claude',
            agent_type: 'claudecode',
            model: 'claude-sonnet-4-6',
            online: false,
            login: 'session expired',
            login_command: 'claude login',
            busy: false,
            current_task: '',
            paused: false,
            platforms: [],
            sessions_count: 0,
          },
        ]}
      />,
    );

    const warnChip = host.querySelector('[data-testid="desktop-quota-chip-codex-bot"]')!;
    expect(warnChip.getAttribute('data-quota-warning')).toBe('true');
    expect(warnChip.querySelector('[data-testid="quota-80-warn"]')?.textContent).toContain('80%');

    const loginChip = host.querySelector<HTMLButtonElement>('[data-testid="desktop-quota-chip-claude-bot"]')!;
    await act(async () => loginChip.click());
    const copyBtn = host.querySelector<HTMLButtonElement>('[data-testid="quota-copy-login-cmd"]')!;
    expect(copyBtn).toBeTruthy();
    await act(async () => copyBtn.click());
    expect(writeText).toHaveBeenCalledWith('claude login');
  });

  it('queues prompts during rate limit, resumes after same-vendor backup switch, toggles Steer/Queue, and runs atomic Stop', async () => {
    mocks.listRoles.mockResolvedValue({
      roles: [
        {
          name: 'codex-bot',
          display_name: 'Codex',
          agent_type: 'codex',
          model: 'gpt-5',
          vendor: 'openai',
          online: true,
          busy: false,
          current_task: '',
          paused: false,
          platforms: [],
          sessions_count: 1,
          cooling_until: new Date(Date.now() + 90_000).toISOString(),
          account_home: '/accounts/codex-main',
          backup_account_homes: ['/accounts/codex-backup'],
        },
      ],
    });

    await mount(
      <MemoryRouter initialEntries={['/sessions/codex-bot/s1']}>
        <Routes>
          <Route path="/sessions/:project/:id" element={<SessionChat />} />
        </Routes>
      </MemoryRouter>,
    );

    // Rate-limit blocker card is rendered.
    expect(host.querySelector('[data-testid="ratelimit-blocker-card"]')).toBeTruthy();

    // Sending while cooling puts message into the countdown queue without dropping it.
    const input = host.querySelector('input') as HTMLInputElement;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
      setter.call(input, 'continue deployment');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    act(() => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    expect(mocks.sendMessage).not.toHaveBeenCalled();
    expect(host.querySelector('[data-testid="ratelimit-countdown-queue"]')?.textContent).toContain('continue deployment');

    // Switch to same-vendor backup account -> immediately flushes queued prompt.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="ratelimit-switch-backup"]')?.click();
    });
    expect(mocks.switchProjectAccountHome).toHaveBeenCalledWith('codex-bot', '/accounts/codex-backup');
    expect(mocks.sendMessage).toHaveBeenCalledWith('continue deployment');

    // Toggle Steer vs Queue delivery mode.
    expect(latestSocketOpts?.deliveryMode).toBe('queue');
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="composer-mode-steer"]')?.click();
    });
    expect(latestSocketOpts?.deliveryMode).toBe('steer');

    // Trigger atomic Stop and verify watchdogs-paused notice.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="composer-stop-btn"]')?.click();
    });
    expect(mocks.stopProjectAtomic).toHaveBeenCalledWith('codex-bot', { session_key: 'web:s1', pause_watchdog: true });
    const stopNotice = host.querySelector('[data-testid="composer-stop-notice"]');
    expect(stopNotice).toBeTruthy();
    expect(stopNotice?.textContent).toContain('2 retries cleared');

    // Trigger rate-limit WS error frame -> opens explicit model switch panel (never auto-switches).
    act(() => {
      latestOnBridgeMessage?.({ type: 'error', code: '429', message: 'rate limit reached' });
    });
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="ratelimit-switch-model-toggle"]')?.click();
    });
    expect(mocks.setModel).not.toHaveBeenCalled();
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="ratelimit-switch-model-confirm"]')?.click();
    });
    expect(mocks.setModel).toHaveBeenCalledWith('codex-bot', 'gpt-5-mini');
  });
});
