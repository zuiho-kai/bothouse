import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { ChatListRedirect, ChatRoleRedirect } from './chatRedirects';

const sessionsByProject: Record<string, { id: string; updated_at: string; created_at: string }[]> = {
  coder: [
    { id: 'old', updated_at: '2026-11-01T00:00:00Z', created_at: '2026-11-01T00:00:00Z' },
    { id: 'new', updated_at: '2026-11-05T00:00:00Z', created_at: '2026-11-01T00:00:00Z' },
  ],
  idle: [],
};
vi.mock('@/api/sessions', () => ({
  listSessions: async (project: string) => {
    if (project === 'broken') throw new Error('boom');
    return { sessions: sessionsByProject[project] ?? [], active_keys: {} };
  },
}));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
const goToChannels = vi.fn();
vi.mock('@/api/channelPage', () => ({ getChannelPage: vi.fn(), openChannelPage: vi.fn() }));
vi.mock('@/components/OpenChannels', () => ({
  goToChannels: (replace?: boolean) => goToChannels(replace),
  inDesktopFrame: (params: URLSearchParams) => params.get('embed') === 'desktop' && window.parent !== window,
  openDesktopChannels: vi.fn(),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;
afterEach(() => { act(() => root.unmount()); host.remove(); });

function Where() {
  const { pathname, search } = useLocation();
  return <output>{`${pathname}${search}`}</output>;
}

async function land(path: string) {
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<MemoryRouter initialEntries={[path]}>
    <Routes>
      <Route path="/chat" element={<ChatListRedirect />} />
      <Route path="/chat/:name" element={<ChatRoleRedirect />} />
      <Route path="*" element={<Where />} />
    </Routes>
  </MemoryRouter>));
  await act(async () => {});
  return host.querySelector('output')?.textContent;
}

// Round-2 walk: #3440 fixed the 「对话」 button, but the old /chat route still landed on the session history.
it('sends /chat to the channels page, not the session history', async () => {
  goToChannels.mockReset().mockResolvedValue(undefined);
  const where = await land('/chat');
  expect(goToChannels).toHaveBeenCalledWith(true);
  expect(where).toBeUndefined();
  expect(host.textContent).not.toContain('/sessions');
});

it('says why when the channels page cannot open, instead of landing on another page', async () => {
  goToChannels.mockReset().mockRejectedValue(new Error('node missing'));
  await land('/chat');
  await act(async () => {});
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('node missing');
  expect(host.querySelector('output')).toBeNull();
});

it('sends /chat/:name to the role latest session and keeps other params', async () => {
  expect(await land('/chat/coder?embed=desktop')).toBe('/sessions/coder/new?embed=desktop');
});

it('honours an explicit ?session= on /chat/:name', async () => {
  expect(await land('/chat/coder?session=old&embed=desktop')).toBe('/sessions/coder/old?embed=desktop');
});

it('sends a role with no session to its Web session', async () => {
  expect(await land('/chat/idle')).toBe('/sessions/idle');
});

it('falls back to the Web session when the session list cannot load', async () => {
  expect(await land('/chat/broken')).toBe('/sessions/broken');
});
