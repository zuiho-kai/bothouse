import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { RoomMonitor } from './RoomMonitor';
import type { LivestreamRoom, LivestreamStatus } from '@/api/modules';
import api from '@/api/client';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ i18n: { language: 'en' }, t: (key: string) => key }) }));

it('follows the priority queue and waits for live confirmation of a targeted refresh', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const post = vi.spyOn(api, 'post').mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('Retry later'));
  const room: LivestreamRoom = { project: 'studio', kind: 'twitch_channel', login: 'demo', id: '123', agent: 'fixture', disabled: false };
  const runtime: LivestreamStatus = {
    state: 'connected', refreshes: 0, received: 6, dropped: 1, replied: 0, failed: 1, merged: 1, capacity: 32,
    current: { kind: 'chat', count: 1, text: 'active' },
    pending: [{ kind: 'gift', count: 1, text: 'gift event' }, { kind: 'chat', count: 2, text: 'ordinary' }],
  };
  const render = (status: LivestreamStatus | undefined, stale = false) => act(() => root.render(
    <RoomMonitor room={{ ...room, runtime: status }} stale={stale} configure={null} />,
  ));
  try {
    await render(runtime);
    const button = host.querySelector('button')!;
    const details = host.querySelector('details')!;
    details.open = true;
    expect(details.textContent).toContain('2 / 32');
    expect(details.textContent).toContain('×2');
    expect(details.querySelectorAll('li')).toHaveLength(3);
    act(() => host.querySelector('input')!.click());
    expect(details.querySelectorAll('li')).toHaveLength(1);
    expect(details.textContent).toContain('gift event');
    await act(async () => button.click());
    expect(post).toHaveBeenCalledWith('/livestreams/refresh', { project: 'studio', kind: 'twitch_channel', id: '123' });
    expect(button.disabled).toBe(true);
    expect(host.textContent).toContain('monitor.connecting');
    await render({ ...runtime, refreshes: 1, state: 'disconnected', problem: 'authorization' });
    expect(host.textContent).toContain('monitor.authorization');
    expect(button.disabled).toBe(false);
    expect(details.open).toBe(true);
    await act(async () => button.click());
    expect(host.querySelector('[role="alert"]')?.textContent).toBe('Retry later');
    await render(runtime, true);
    expect(button.disabled).toBe(true);
    expect(host.textContent).toContain('monitor.stale');
    await render(undefined);
    expect(button.disabled).toBe(true);
    expect(host.textContent).toContain('monitor.unloaded');
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});
