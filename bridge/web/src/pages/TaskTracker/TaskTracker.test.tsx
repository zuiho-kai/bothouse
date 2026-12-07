import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getActivity, type ActivitySnapshot } from '@/api/activity';
import { activityMap } from './activityMap';
import TaskTracker from './TaskTracker';

vi.mock('@/api/activity', () => ({ getActivity: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }) }));

const snapshot: ActivitySnapshot = {
  projects: [
    { name: 'lead', display_name: 'Claude', sessions: [
      { key: 's1', name: 'Plan the release', channel_key: 'a', channel_name: 'planning', session_id: 's1' },
    ] },
    { name: 'build', display_name: 'Codex', sessions: [
      { key: 's2', name: 'Build the feature', channel_key: 'b', channel_name: 'workspace', session_id: 's2' },
      { key: 'r1', name: '', channel_key: 'b', relay: true,
        relay_from: { project: 'lead', display_name: 'Claude', channel_key: 'a', platform: 'discord' } },
      { key: 'r2', name: '', channel_key: 'b', relay: true,
        relay_from: { project: 'review', display_name: 'Gemini', channel_key: 'b', platform: 'discord' } },
    ] },
  ],
  dsh: { status: 'running' },
  dsh_channels: [{ key: '1', channel_key: 'dsh-room', name: 'planning', members: ['Whale'] }],
  channel_leads: { b: { name: 'Gemini' }, 'dsh-room': { name: 'Claude' } },
};
const noActivity: ActivitySnapshot = { projects: [], dsh_channels: [], dsh: { status: 'stopped' } };

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe('tracker activity map', () => {
  it('groups sessions by identity, preserves same-name rooms, and draws only cross-channel links', () => {
    const { channels, connections, relays } = activityMap(snapshot);
    expect(channels.filter(channel => channel.name === 'planning')).toHaveLength(2);
    expect(channels.find(channel => channel.key === 'b')?.sessions).toHaveLength(3);
    expect(connections.map(({ from, to }) => [from.key, to.key])).toEqual([['a', 'b']]);
    expect(relays.find(({ from, to }) => from === to)?.sender).toBe('Gemini');
  });

  it('keeps an origin-only channel and never guesses links for old snapshots', () => {
    const next = structuredClone(snapshot);
    next.projects.shift();
    const graph = activityMap(next);
    expect(graph.channels.find(channel => channel.key === 'a')?.sessions).toEqual([]);
    delete next.projects[0].sessions[1].relay_from;
    expect(activityMap(next).connections).toEqual([]);
  });
});

describe('tracker drill-down', () => {
  let container: HTMLDivElement;
  let root: ReturnType<typeof createRoot>;

  beforeEach(async () => {
    vi.stubGlobal('ResizeObserver', class {
      observe() {}
      disconnect() {}
    });
    vi.mocked(getActivity).mockResolvedValue(snapshot);
    container = document.createElement('div');
    document.body.append(container);
    root = createRoot(container);
    await act(async () => root.render(<MemoryRouter><TaskTracker /></MemoryRouter>));
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
    vi.unstubAllGlobals();
  });

  it('reveals sessions and local communication only after selecting their channel', () => {
    const panel = container.querySelector('aside')!;
    const channel = container.querySelector<HTMLButtonElement>('[data-channel-key="b"]')!;
    expect(panel.textContent).not.toContain('Build the feature');
    expect(panel.textContent).not.toContain('Gemini');
    act(() => channel.click());
    expect(channel.getAttribute('aria-expanded')).toBe('true');
    expect(panel.textContent).toContain('Build the feature');
    expect(panel.querySelector('.tracker-session-text strong')?.textContent).toBe('build');
    expect(panel.textContent).toContain('tracker.inChannel');
    expect(panel.querySelector('a')?.getAttribute('href')).toBe('/sessions/build/s2');
    act(() => panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
    expect(channel.getAttribute('aria-expanded')).toBe('false');
    expect(document.activeElement).toBe(channel);
    expect(panel.textContent).not.toContain('Gemini');
  });

  it('uses the channel lead for its portrait even when someone else is working', () => {
    const workspace = container.querySelector('[data-channel-key="b"]')!;
    const dshRoom = container.querySelector('[data-channel-key="dsh-room"]')!;
    const unmapped = container.querySelector('[data-channel-key="a"]')!;
    expect(workspace.querySelector('.tracker-lead')?.textContent).toBe('Gemini');
    expect(dshRoom.querySelector('.tracker-lead')?.textContent).toBe('Claude');
    expect(workspace.querySelector('img')?.getAttribute('src')).toContain('/gemini/');
    expect(dshRoom.querySelector('img')?.getAttribute('src')).toContain('/claude/');
    expect(unmapped.querySelector('img')).toBeNull();
  });

  it('renders the last snapshot after a failed refresh and closes channels that finish', async () => {
    const channel = container.querySelector<HTMLButtonElement>('[data-channel-key="b"]')!;
    act(() => channel.click());
    vi.mocked(getActivity).mockRejectedValueOnce(new Error('offline'));
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.textContent).toContain('tracker.refreshError');
    expect(channel.getAttribute('aria-expanded')).toBe('true');
    vi.mocked(getActivity).mockResolvedValueOnce(noActivity);
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.textContent).toContain('tracker.emptyTitle');
    expect(container.querySelector('aside')).toBeNull();
  });
});
