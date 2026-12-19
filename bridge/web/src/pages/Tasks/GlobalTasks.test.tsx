import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getStatus, type SystemStatus } from '@/api/status';
import { listAllBoards, type BoardRow } from '@/api/teamBoard';
import GlobalTasks, { rowLink } from './GlobalTasks';

vi.mock('@/api/status', () => ({ getStatus: vi.fn().mockResolvedValue({}) }));
vi.mock('@/api/projects', () => ({ listProjects: vi.fn().mockResolvedValue({ projects: [] }) }));
vi.mock('@/api/teamBoard', () => ({ listAllBoards: vi.fn() }));
vi.mock('@/api/cron', () => ({
  listTimers: vi.fn().mockResolvedValue({ timers: [{ id: 't1', project: 'lead', session_key: 'discord:1', scheduled_at: '2026-12-11T09:00:00+09:00', prompt: 'p', description: '复查' }] }),
  deleteTimer: vi.fn(),
}));
vi.mock('@/pages/Cron/CronList', () => ({ default: () => <div data-testid="cron-list" /> }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'zh' } }) }));

const row = (id: number, state: string, chat: string, extra: Partial<BoardRow> = {}): BoardRow =>
  ({ id, name: `task ${id}`, status: '', who: 'w', what: '', state, chats: [chat], chat, chat_name: `#${chat}`, ...extra });

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe('global tasks page', () => {
  let container: HTMLDivElement;
  let root: ReturnType<typeof createRoot>;

  beforeEach(async () => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(1, 'running', 'discord:a', { post: 'https://discord.com/channels/g/p/p' }),
      row(2, 'stuck', 'discord:b', { chat_url: 'https://discord.com/channels/g/b' }),
      row(3, 'running', 'dsh:general'),
    ] });
    container = document.createElement('div');
    document.body.append(container);
    root = createRoot(container);
    await act(async () => root.render(<MemoryRouter><GlobalTasks /></MemoryRouter>));
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
  });

  const rows = () => container.querySelectorAll('[data-testid=global-board] tbody tr');

  it('lists every channel\'s rows, stuck first, with the schedules below', () => {
    expect(rows()).toHaveLength(3);
    expect(rows()[0].textContent).toContain('task 2');
    expect(container.querySelector('[data-testid=cron-list]')).not.toBeNull();
    expect(container.querySelectorAll('[data-testid=global-timers] li')).toHaveLength(1);
  });

  it('shows Next as the first workspace only when ready, preserving the board and both schedules', async () => {
    expect(container.querySelector('[data-testid=next-workspace]')).toBeNull();
    vi.mocked(getStatus).mockResolvedValueOnce({ next_ready: true } as SystemStatus);
    await act(async () => root.render(<MemoryRouter key="upgraded" initialEntries={['/tasks?embed=desktop']}><GlobalTasks /></MemoryRouter>));
    expect(container.querySelector('section')?.dataset.testid).toBe('next-workspace');
    expect(container.querySelector('[data-testid=next-review]')).toBeNull();
    expect(container.querySelector('[role=dialog]')).toBeNull();
    expect(rows()).toHaveLength(3);
    expect(container.querySelector('[data-testid=cron-list]')).not.toBeNull();
    expect(container.querySelectorAll('[data-testid=global-timers] li')).toHaveLength(1);
  });

  it('filters by channel and by state', async () => {
    const select = container.querySelector<HTMLSelectElement>('[data-testid=board-channel-filter]')!;
    await act(async () => {
      select.value = 'discord:a';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(rows()).toHaveLength(1);
    await act(async () => {
      select.value = 'all';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid=board-state-stuck]')!.click());
    expect(rows()).toHaveLength(1);
    expect(rows()[0].textContent).toContain('task 2');
  });

  it('links a row to its post, else its channel', () => {
    expect(container.querySelector<HTMLAnchorElement>('[data-testid=board-link-1]')?.href).toContain('/channels/g/p/p');
    expect(container.querySelector<HTMLAnchorElement>('[data-testid=board-link-2]')?.href).toContain('/channels/g/b');
    expect(rowLink(row(4, 'running', 'dsh:x'))).toBe('');
  });

  it('offers a next step in Channels when the task board is empty', async () => {
    expect(container.querySelector('a[href="/dsh/collab"]')).toBeNull();
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(rows()).toHaveLength(0);
    expect(container.querySelector('a[href="/dsh/collab"]')?.textContent).toBe('desktop.channels');
  });
});
