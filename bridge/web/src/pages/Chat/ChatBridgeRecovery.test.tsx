import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { fetchBridgeConfig, useBridgeSocket } from '@/hooks/useBridgeSocket';
import ChatView from './ChatView';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/api/projects', async (original) => ({
  ...(await original<object>()), getProject: vi.fn().mockResolvedValue({ name: 'harbor', agent_type: 'acp' }),
}));
vi.mock('@/api/sessions', () => ({
  listSessions: vi.fn().mockResolvedValue({ sessions: [{ id: 's7' }] }),
  getSession: vi.fn().mockResolvedValue({ id: 's7', session_key: 'bridge:chosen', history: [] }),
}));
vi.mock('@/hooks/useSessionModel', () => ({ useSessionModel: () => '' }));
vi.mock('@/hooks/useBridgeSocket', () => ({
  fetchBridgeConfig: vi.fn(),
  useBridgeSocket: vi.fn(({ bridgeCfg }) => ({ status: bridgeCfg ? 'connected' : 'disconnected' })),
}));

it('opens diagnostics separately and rechecks the original selected chat in place', async () => {
  (globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const scroll = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollIntoView');
  HTMLElement.prototype.scrollIntoView = vi.fn();
  const config = { port: 9810, path: '/bridge/ws', token: 'fixture' };
  vi.mocked(fetchBridgeConfig).mockResolvedValueOnce(null).mockResolvedValueOnce(config);
  const el = document.createElement('div');
  const root = createRoot(el);
  try {
    await act(async () => root.render(
      <MemoryRouter basename="/panel" initialEntries={['/panel/chat/harbor?session=s7#bookmark']}>
        <Routes><Route path="/chat/:name" element={<ChatView />} /></Routes>
      </MemoryRouter>,
    ));
    expect(el.querySelector('a[href="/panel/bridge"]')?.getAttribute('target')).toBe('_blank');
    const recheck = [...el.querySelectorAll('button')].find(b => b.textContent === 'sessions.recheckBridge');
    expect(recheck).toBeDefined();
    await act(async () => recheck!.click());
    expect(useBridgeSocket).toHaveBeenLastCalledWith(expect.objectContaining({
      projectName: 'harbor', sessionKey: 'bridge:chosen', bridgeCfg: config,
    }));
    expect(el.querySelector('input[placeholder="chat.inputPlaceholder"]')).not.toBeNull();
  } finally {
    await act(async () => root.unmount());
    if (scroll) Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', scroll);
    else Reflect.deleteProperty(HTMLElement.prototype, 'scrollIntoView');
  }
});
