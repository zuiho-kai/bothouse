import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { BridgeIncoming, UseBridgeSocketOptions } from '@/hooks/useBridgeSocket';
import SessionChat from './SessionChat';

let receive: (frame: BridgeIncoming) => void;
const ack = vi.fn();
vi.mock('@/hooks/useBridgeSocket', () => ({
  fetchBridgeConfig: async () => ({ port: 1, path: '/bridge/ws', token: 'fixture' }),
  useBridgeSocket: (options: UseBridgeSocketOptions) => {
    receive = options.onMessage;
    return { status: 'connected', sendPreviewAck: ack };
  },
}));
vi.mock('@/api/sessions', () => ({
  getSession: async () => ({ id: 's1', name: 'session', session_key: 'test', history: [] }),
}));
vi.mock('@/api/projects', () => ({ getProject: async () => ({ name: 'harbor' }), shownName: () => 'harbor' }));
vi.mock('@/hooks/useSessionModel', () => ({ useSessionModel: () => '' }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;
function frame(data: BridgeIncoming) { act(() => receive(data)); }
function bubble(text: string) { return Array.from(host.querySelectorAll('p')).filter(p => p.textContent === text); }

beforeEach(async () => {
  ack.mockClear();
  Element.prototype.scrollIntoView ??= vi.fn();
  host = document.createElement('div');
  root = createRoot(host);
  await act(async () => root.render(<MemoryRouter initialEntries={['/sessions/harbor/s1']}>
    <Routes><Route path="/sessions/:project/:id" element={<SessionChat />} /></Routes>
  </MemoryRouter>));
});
afterEach(() => act(() => root.unmount()));

it('keeps addressed previews separate from a queue receipt and edits only the acknowledged handle', () => {
  frame({ type: 'preview_start', ref_id: 'one', content: 'First draft' });
  frame({ type: 'preview_start', ref_id: 'two', content: 'Second draft' });
  const [[, first], [, second]] = ack.mock.calls;
  expect(first).not.toBe(second);
  frame({ type: 'reply', content: 'Queued', format: 'markdown' });
  frame({ type: 'update_message', preview_handle: second, content: 'Second answer' });
  frame({ type: 'reply_stream', preview_handle: first, full_text: 'First answer', done: true });
  frame({ type: 'typing_stop' });
  frame({ type: 'delete_message', preview_handle: 'stale' });
  expect(bubble('First answer')).toHaveLength(1);
  expect(bubble('Second answer')).toHaveLength(1);
  expect(bubble('Queued')).toHaveLength(1);
  frame({ type: 'delete_message', preview_handle: first });
  expect(bubble('First answer')).toHaveLength(0);
  expect(bubble('Second answer')).toHaveLength(1);
});

it('still settles an unaddressed legacy stream with its final text reply', () => {
  frame({ type: 'reply_stream', full_text: 'Draft', done: false });
  frame({ type: 'reply', content: 'Answer', format: 'markdown' });
  expect(bubble('Draft')).toHaveLength(0);
  expect(bubble('Answer')).toHaveLength(1);
});