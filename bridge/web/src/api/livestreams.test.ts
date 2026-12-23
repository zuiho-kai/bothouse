import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import LivestreamDashboard from '@/pages/Livestreams/LivestreamDashboard';
import api from './client';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

it('polls visible rooms without overlap and recovers from a stale snapshot', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.useFakeTimers();
  const host = document.createElement('div');
  const root = createRoot(host);
  const rooms = [{ name: 'twitch', add_path: '/setup', livestream_rooms: [
    { project: 'studio', id: '42', login: 'demo', kind: 'twitch_channel', runtime: { state: 'connected', refreshes: 0 } },
  ] }];
  let resolve!: (value: typeof rooms) => void;
  const get = vi.spyOn(api, 'get').mockResolvedValue(rooms)
    .mockImplementationOnce(() => new Promise<typeof rooms>(done => { resolve = done; }))
    .mockRejectedValueOnce(new Error('offline'));
  try {
    await act(async () => root.render(createElement(MemoryRouter, {}, createElement(LivestreamDashboard))));
    expect(get).toHaveBeenCalledWith('/livestreams/status');
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(get).toHaveBeenCalledTimes(1);
    await act(async () => resolve(rooms));
    expect(host.textContent).toContain('monitor.connected');
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(host.textContent).toContain('monitor.stale');
    expect(host.textContent).toContain('demo');
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
    expect(get).toHaveBeenCalledTimes(2);
    visibility.mockReturnValue('visible');
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(host.textContent).toContain('monitor.connected');
    expect(get).toHaveBeenCalledTimes(3);
  } finally {
    act(() => root.unmount());
    vi.restoreAllMocks();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});
