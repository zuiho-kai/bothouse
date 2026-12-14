import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import type { BridgeIncoming, UseBridgeSocketOptions } from '@/hooks/useBridgeSocket';
import SessionChat from './SessionChat';

// #2584: a page showing storage session s1 must not send into the key's active session s2.
let receive: (frame: BridgeIncoming) => void;
let socketOptions: UseBridgeSocketOptions;
const send = vi.fn((_content: string) => 'web-1' as string | undefined);
let detail: Record<string, unknown> = {};
vi.mock('@/hooks/useBridgeSocket', () => ({
  fetchBridgeConfig: async () => ({ port: 1, path: '/bridge/ws', token: 'fixture' }),
  useBridgeSocket: (options: UseBridgeSocketOptions) => {
    receive = options.onMessage;
    socketOptions = options;
    return { status: 'connected', sendPreviewAck: vi.fn(), sendMessage: send, sendCardAction: vi.fn() };
  },
}));
vi.mock('@/api/sessions', () => ({
  getSession: async () => ({ id: 's1', name: 'old', session_key: 'test', history: [], ...detail }),
  listSessions: async () => ({ sessions: [], active_keys: {} }),
}));
vi.mock('@/api/projects', () => ({ getProject: async () => ({ name: 'harbor' }), shownName: () => 'harbor' }));
vi.mock('@/hooks/useSessionModel', () => ({ useSessionModel: () => '' }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;

async function mount(path: string) {
  Element.prototype.scrollIntoView ??= vi.fn();
  send.mockClear();
  host = document.createElement('div');
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root.render(<MemoryRouter initialEntries={[path]}>
    <Routes>
      <Route path="/sessions/:project/:id" element={<SessionChat />} />
    </Routes>
  </MemoryRouter>));
}
afterEach(() => { act(() => root.unmount()); host.remove(); detail = {}; });

function activeLink() {
  return Array.from(host.querySelectorAll('a')).find(a => a.textContent === 'sessions.openActiveSession');
}

it('opens an inactive session read-only with a link to the active one', async () => {
  detail = { active: false, active_session_id: 's2' };
  await mount('/sessions/harbor/s1');
  expect(host.querySelector('input')).toBeNull();
  expect(host.textContent).toContain('sessions.historyReadOnly');
  expect(activeLink()?.getAttribute('href')).toBe('/sessions/harbor/s2');
  expect(socketOptions.bridgeCfg).toBeNull();
});

it('keeps the draft and links to the active session when another tab switched before sending', async () => {
  detail = { active: true, active_session_id: 's1' };
  await mount('/sessions/harbor/s1');
  expect(socketOptions.expectedSessionId).toBe('s1');
  const input = host.querySelector('input') as HTMLInputElement;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, '  follow-up ');
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  act(() => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
  expect(send).toHaveBeenCalledTimes(1);
  act(() => receive({
    type: 'session_changed', project: 'harbor', session_key: 'test', msg_id: 'web-1',
    expected_session_id: 's1', active_session_id: 's2', draft: '  follow-up ',
  } as BridgeIncoming));
  expect(host.querySelector('input')).toBeNull();
  expect((host.querySelector('textarea') as HTMLTextAreaElement).value).toBe('  follow-up ');
  expect(activeLink()?.getAttribute('href')).toBe('/sessions/harbor/s2');
  expect(Array.from(host.querySelectorAll('p')).filter(p => p.textContent === 'follow-up')).toHaveLength(0);
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)); }); // let the send spinner reset
});
