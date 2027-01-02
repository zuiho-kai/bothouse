import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getStatus, type SystemStatus } from '@/api/status';
import { listAllBoards, type BoardRow } from '@/api/teamBoard';
import GlobalTasks, { rowLink } from './GlobalTasks';

vi.mock('@/api/status', () => ({
  getStatus: vi.fn().mockResolvedValue({}),
  reloadConfig: vi.fn().mockResolvedValue({ message: 'reloaded' }),
}));
vi.mock('@/api/projects', () => ({ listProjects: vi.fn().mockResolvedValue({ projects: [] }) }));
vi.mock('@/api/teamBoard', () => ({ listAllBoards: vi.fn() }));
vi.mock('@/api/cron', () => ({
  listTimers: vi.fn().mockResolvedValue({ timers: [{ id: 't1', project: 'lead', session_key: 'discord:1', scheduled_at: '2026-12-11T09:00:00+09:00', prompt: 'p', description: '复查' }] }),
  deleteTimer: vi.fn(),
}));
vi.mock('@/pages/Cron/CronList', () => ({ default: () => <div data-testid="cron-list" /> }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, vars: Record<string, string> = {}) => {
  if (key === 'globalTasks.goalProgress') return `${vars.complete}/${vars.total}`;
  if (key === 'globalTasks.dependsOn') return `after ${vars.ids}`;
  return key;
}, i18n: { language: 'zh' } }) }));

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
      row(10, 'running', 'discord:a', { goal: true, goal_owner: 'owner', goal_steps: [11, 12, 13, 15, 17] }),
      row(11, 'waiting', 'discord:a', { depends_on: [7], note: 'Choose region' }),
      row(12, 'running', 'discord:a', { what: 'Review changes', card: 'https://example.org/task/12' }),
      row(13, 'done', 'discord:a', { goal: true, goal_steps: [14] }),
      row(14, 'done', 'discord:a'),
      row(15, 'running', 'discord:a', { goal: true, goal_steps: [16] }),
      row(16, 'review', 'discord:a'),
      row(17, 'running', 'discord:b'),
      row(20, 'running', 'discord:a', { goal: true, goal_steps: [21] }),
      row(21, 'running', 'discord:a', { goal: true, goal_steps: [20] }),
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

  const rows = () => container.querySelectorAll('[data-testid=global-board] > article');
  const toggle = async (id: number) => act(async () => container.querySelector<HTMLButtonElement>(`[data-testid=flow-toggle-${id}]`)!.click());

  it('lists one item per goal or simple task, user questions and blockers first', () => {
    expect(rows()).toHaveLength(5);
    expect(rows()[0].textContent).toContain('Choose region');
    expect(rows()[0].textContent).toContain('globalTasks.states.waiting');
    expect(rows()[1].textContent).toContain('task 2');
    expect(container.querySelector('table')).toBeNull();
    expect(container.querySelector('[data-testid=flow-toggle-1]')).toBeNull();
    expect(container.querySelector('[data-testid=cron-list]')).not.toBeNull();
    expect(container.querySelectorAll('[data-testid=global-timers] li')).toHaveLength(1);
  });

  it('shows Next as the first workspace only when ready, preserving the board and both schedules', async () => {
    expect(container.querySelector('[data-testid=next-workspace]')).toBeNull();
    const originalBoard = Array.from(rows(), row => row.textContent);
    vi.mocked(getStatus).mockResolvedValueOnce({ next_ready: true } as SystemStatus);
    await act(async () => root.render(<MemoryRouter key="upgraded" initialEntries={['/tasks?embed=desktop']}><GlobalTasks /></MemoryRouter>));
    expect(container.querySelector('section')?.dataset.testid).toBe('next-workspace');
    expect(container.querySelector('[data-testid=next-review]')).toBeNull();
    expect(container.querySelector('[role=dialog]')).toBeNull();
    expect(Array.from(rows(), row => row.textContent)).toEqual(originalBoard);
    expect(container.querySelector('[data-testid=cron-list]')).not.toBeNull();
    expect(container.querySelectorAll('[data-testid=global-timers] li')).toHaveLength(1);
  });

  it('filters by channel and by state', async () => {
    const select = container.querySelector<HTMLSelectElement>('[data-testid=board-channel-filter]')!;
    await act(async () => {
      select.value = 'discord:a';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(rows()).toHaveLength(3);
    await act(async () => {
      select.value = 'all';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid=board-state-stuck]')!.click());
    expect(rows()).toHaveLength(1);
    expect(rows()[0].textContent).toContain('task 2');
  });

  it('shows zero for a selected state after switching to a channel with no matches', async () => {
    const stuck = container.querySelector<HTMLButtonElement>('[data-testid=board-state-stuck]')!;
    await act(async () => stuck.click());
    const select = container.querySelector<HTMLSelectElement>('[data-testid=board-channel-filter]')!;
    await act(async () => {
      select.value = 'discord:a';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(rows()).toHaveLength(0);
    expect(stuck.getAttribute('aria-selected')).toBe('true');
    expect(stuck.querySelector('span')?.textContent).toBe('0');
  });

  it('shows task numbers on cards, nested steps and the selected detail', async () => {
    expect(container.querySelector('[data-testid=board-row-2] h3')?.textContent).toBe('#2 task 2');
    expect(container.querySelector('[data-testid=goal-10] h3')?.textContent).toBe('#10 task 10');
    await toggle(10);
    const step = container.querySelector<HTMLButtonElement>('[data-testid=board-row-14] button')!;
    expect(step.textContent).toContain('#14 task 14');
    await act(async () => step.click());
    expect(container.querySelector('[data-testid=detail-10] h4')?.textContent).toBe('#14 task 14');
  });

  it.each([undefined, 30])('keeps shared waiting evidence selectable in both goals (direct parent %s)', async (step_goal) => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(30, 'running', 'dsh:x', { goal: true, goal_steps: [31] }),
      row(40, 'running', 'dsh:x', { goal: true, goal_steps: [31] }),
      row(31, 'waiting', 'dsh:y', { step_goal, note: 'Choose region', evidence: [{ name: 'R1', proof: 'Both regions available' }] }),
    ] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(rows()).toHaveLength(2);
    for (const id of [30, 40]) {
      const goal = container.querySelector(`[data-testid=goal-${id}]`)!;
      expect(goal.textContent).toContain('globalTasks.states.waiting');
      expect(goal.textContent).toContain('Choose region');
      expect(goal.textContent).toContain('0/1');
      await toggle(id);
      await act(async () => goal.querySelector<HTMLButtonElement>('button[aria-pressed=false]')!.click());
      expect(goal.textContent).not.toContain('Both regions available');
      await act(async () => goal.querySelector<HTMLButtonElement>('[data-testid=board-row-31] button, [data-testid=step-ref-31] button')!.click());
      expect(goal.textContent).toContain('Both regions available');
    }
    expect(container.querySelectorAll('[data-testid=board-row-31]')).toHaveLength(1);
    expect(container.querySelectorAll('[data-testid=step-ref-31]')).toHaveLength(1);
  });

  it('links a row to its post, else its channel', () => {
    expect(container.querySelector<HTMLAnchorElement>('[data-testid=board-link-1]')?.href).toContain('/channels/g/p/p');
    expect(container.querySelector<HTMLAnchorElement>('[data-testid=board-link-2]')?.href).toContain('/channels/g/b');
    expect(rowLink(row(4, 'running', 'dsh:x'))).toBe('');
  });

  it('counts milestone leaves once even when root and branch both list them', async () => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(30, 'running', 'dsh:x', { goal: true, goal_owner: 'owner', goal_steps: [46, 2, 47] }),
      row(2, 'running', 'dsh:x', { goal: true, whole_task: true, goal_steps: [46, 47] }),
      row(46, 'done', 'dsh:x', { step_goal: 2 }),
      row(47, 'stuck', 'dsh:x', { note: '27 hours ago', status: 'Missing input', depends_on: [46] }),
    ] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    const goal = container.querySelector('[data-testid=goal-30]')!;
    expect(goal.textContent).toContain('1/2');
    expect(goal.textContent).toContain('Missing input');
    expect(goal.textContent).toContain('owner');
    const toggle = goal.querySelector<HTMLButtonElement>('[data-testid=flow-toggle-30]')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(goal.querySelector('[data-testid=board-row-46]')).toBeNull();
    await act(async () => toggle.click());
    expect(goal.querySelectorAll('[data-testid=board-row-46]')).toHaveLength(1);
    expect(goal.querySelectorAll('[data-testid=board-row-47]')).toHaveLength(1);
    expect(goal.querySelector('[data-testid=board-row-47]')?.textContent).toContain('after task 46');
    expect(goal.textContent).not.toContain('globalTasks.parallel');
    expect(goal.querySelectorAll('[data-testid=goal-2] [data-testid^=board-row-]')).toHaveLength(2);
  });

  it('groups real goal steps and shows dependency links separately', async () => {
    await toggle(10);
    const goal = container.querySelector('[data-testid="goal-10"]')!;
    expect(goal.textContent).toContain('1/5');
    expect(goal.querySelectorAll('[data-testid^="board-row-"]')).toHaveLength(5);
    expect(goal.querySelector('[data-testid="goal-13"] [data-testid="board-row-14"]')).not.toBeNull();
    expect(goal.querySelector('[data-testid="goal-15"] [data-testid="board-row-16"]')).not.toBeNull();
    expect(goal.querySelector('[data-testid="board-row-17"]')?.textContent).toContain('#discord:b');
    expect(goal.textContent).toContain('after #7');
    expect(goal.textContent).toContain('globalTasks.parallel');
    expect(container.querySelector('[data-testid="board-row-10"]')).toBeNull();
  });

  it('keeps evidence inside the selected step and prioritizes a rejected script over completed or running work', async () => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(30, 'running', 'dsh:x', { goal: true, goal_steps: [31, 32, 33] }),
      row(31, 'done', 'dsh:x', { review_accepted_at: '2026-12-20T02:00:00Z', pr_url: 'https://github.com/example/repo/pull/1',
        evidence: [{ name: 'R1', proof: 'Tabs switched correctly' }] }),
      row(32, 'running', 'dsh:x'),
      row(33, 'stuck', 'dsh:x', { review_rejected: 'Script exited 1', status: 'Script exited 1' }),
    ] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    const goal = container.querySelector('[data-testid=goal-30]')!;
    expect(goal.textContent).toContain('1/3');
    expect(goal.textContent).toContain('globalTasks.states.stuck');
    expect(goal.textContent).not.toContain('Tabs switched correctly');
    expect(container.querySelector('[data-testid=board-state-done]')).toBeNull();
    await toggle(30);
    const detail = goal.querySelector('[data-testid=detail-30]')!;
    expect(detail.textContent).toContain('Script exited 1');
    await act(async () => goal.querySelector<HTMLButtonElement>('[data-testid=board-row-31] button')!.click());
    expect(detail.textContent).toContain('Tabs switched correctly');
    expect(detail.textContent).toContain('globalTasks.acceptedAt');
    expect(detail.querySelector('a')?.href).toBe('https://github.com/example/repo/pull/1');
    await act(async () => goal.querySelector<HTMLButtonElement>('[data-testid=board-row-32] button')!.click());
    expect(detail.textContent).toContain('globalTasks.noEvidence');
    expect(detail.textContent).not.toContain('Tabs switched correctly');
  });

  it('opens step details and preserves selection on refresh', async () => {
    await toggle(10);
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid=board-row-12] button')!.click());
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.querySelector('[data-testid=detail-10]')?.textContent).toContain('Review changes');
    expect(container.querySelector<HTMLAnchorElement>('[data-testid=board-link-12]')?.href).toContain('/task/12');
    await toggle(10);
    expect(container.querySelector('[data-testid=detail-10]')).toBeNull();
  });

  it('keeps cyclic goals visible and stops recursive rendering', async () => {
    await toggle(20);
    expect(container.querySelector('[data-testid="goal-20"]')).not.toBeNull();
    expect(container.querySelectorAll('[data-testid="goal-20"] [data-testid="goal-21"]')).toHaveLength(1);
    expect(container.querySelectorAll('[data-testid="goal-21"] [data-testid="goal-20"]')).toHaveLength(0);
  });

  it('filters by the displayed item status and keeps the whole workflow', async () => {
    expect(container.querySelector('[data-testid=board-state-done]')).toBeNull();
    expect(container.querySelector('[data-testid=board-state-review]')).toBeNull();
    expect(container.querySelector('[data-testid=board-state-running] span')?.textContent).toBe('3');
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid=board-state-waiting]')!.click());
    expect(container.querySelector('[data-testid="goal-10"]')).not.toBeNull();
    expect(rows()).toHaveLength(1);
    await toggle(10);
    expect(container.querySelector('[data-testid="goal-15"] [data-testid="board-row-16"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="board-row-11"]')).not.toBeNull();
  });

  it('does not show held or paused work as running in parallel after an upstream archive', async () => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(30, 'running', 'dsh:x', { goal: true, goal_steps: [31, 33] }),
      row(31, 'done', 'dsh:x'),
      row(33, 'on_hold', 'dsh:x', { depends_on: [], status: '前置 #32 已归档，待核对' }),
      row(40, 'running', 'dsh:x', { goal: true, goal_steps: [41] }),
      row(41, 'paused', 'dsh:x', { status: 'Execution paused' }),
    ] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.querySelector('[data-testid=goal-30]')?.textContent).toContain('前置 #32 已归档，待核对');
    expect(container.querySelector('[data-testid=goal-30]')?.textContent).toContain('globalTasks.states.on_hold');
    expect(container.querySelector('[data-testid=goal-40]')?.textContent).toContain('globalTasks.states.paused');
    expect(container.querySelector('[data-testid=board-state-running]')).toBeNull();
    await toggle(30);
    expect(container.textContent).not.toContain('globalTasks.parallel');
  });

  it('shows the current update, keeps incomplete progress and warns on stale refresh', async () => {
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [
      row(30, 'running', 'dsh:x', { goal: true, goal_owner: 'owner', goal_steps: [31, 32, 33] }),
      row(31, 'done', 'dsh:x'),
      row(32, 'running', 'dsh:x', { status: 'Testing export', note: '10m' }),
    ] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(rows()[0].textContent).toContain('Testing export');
    expect(rows()[0].textContent).toContain('1/3');
    expect(rows()[0].textContent).toContain('globalTasks.unavailable');
    vi.mocked(listAllBoards).mockRejectedValueOnce(new Error('disconnected'));
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.querySelector('[role=alert]')?.textContent).toContain('globalTasks.loadError');
    expect(rows()).toHaveLength(1);
  });

  it('offers a next step in Channels when the task board is empty', async () => {
    expect(container.querySelector('a[href="/dsh/collab"]')).toBeNull();
    vi.mocked(listAllBoards).mockResolvedValue({ team: true, items: [] });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(rows()).toHaveLength(0);
    expect(container.querySelector('a[href="/dsh/collab"]')?.textContent).toBe('desktop.channels');
  });
});
