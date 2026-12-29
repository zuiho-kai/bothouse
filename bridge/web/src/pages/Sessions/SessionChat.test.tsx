import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { BridgeIncoming, UseBridgeSocketOptions } from '@/hooks/useBridgeSocket';
import SessionChat from './SessionChat';

let receive: (frame: BridgeIncoming) => void;
let socketOptions: UseBridgeSocketOptions;
const ack = vi.fn();
const send = vi.fn((_content: string) => 'web-1' as string | undefined);
const cardAction = vi.fn();
vi.mock('@/hooks/useBridgeSocket', () => ({
  fetchBridgeConfig: async () => ({ port: 1, path: '/bridge/ws', token: 'fixture' }),
  useBridgeSocket: (options: UseBridgeSocketOptions) => {
    receive = options.onMessage;
    socketOptions = options;
    return { status: 'connected', sendPreviewAck: ack, sendMessage: send, sendCardAction: cardAction };
  },
}));
vi.mock('@/api/sessions', () => ({
  getSession: async () => ({ id: 's1', name: 'session', session_key: 'test', history: [] }),
  listSessions: async () => ({
    sessions: [
      { id: 's1', name: 'session', session_key: 'test', active: true, live: false, history_count: 0, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
      { id: 's2', name: 'other', session_key: 'discord:1', active: true, live: false, history_count: 0, created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' },
    ],
    active_keys: {},
  }),
}));
vi.mock('@/api/projects', () => ({ getProject: async () => ({ name: 'harbor' }), shownName: () => 'harbor' }));
vi.mock('@/hooks/useSessionModel', () => ({ useSessionModel: () => '' }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;
function frame(data: BridgeIncoming) { act(() => receive(data)); }
function bubble(text: string) { return Array.from(host.querySelectorAll('p')).filter(p => p.textContent === text); }

async function mount(path: string) {
  host = document.createElement('div');
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root.render(<MemoryRouter initialEntries={[path]}>
    <Routes>
      <Route path="/sessions/:project" element={<SessionChat />} />
      <Route path="/sessions/:project/:id" element={<SessionChat />} />
    </Routes>
  </MemoryRouter>));
}

beforeEach(async () => {
  ack.mockClear();
  send.mockClear();
  cardAction.mockClear();
  Element.prototype.scrollIntoView ??= vi.fn();
  await mount('/sessions/harbor/s1');
});
afterEach(() => { host.remove(); });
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
function typeAndSend(text: string) {
  const input = host.querySelector('input') as HTMLInputElement;
  act(() => {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
    setter.call(input, text);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  act(() => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
}

it('sends on the session key with the project so the bridge can route it', () => {
  expect(socketOptions.sessionKey).toBe('test');
  expect(socketOptions.projectName).toBe('harbor');
  typeAndSend('hello');
  expect(send).toHaveBeenCalledWith('hello');
  expect(host.textContent).toContain('hello');
});

it('resets the send spinner at 300 ms and cancels the reset when leaving chat', () => {
  vi.useFakeTimers();
  try {
    const input = host.querySelector('input')!;
    typeAndSend('first');
    act(() => { vi.advanceTimersByTime(299); });
    expect(input.disabled).toBe(true);
    act(() => { vi.advanceTimersByTime(1); });
    expect(input.disabled).toBe(false);
    send.mockReturnValueOnce('web-2');
    typeAndSend('second');
    act(() => root.render(null));
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});

it('ignores frames addressed to another session key', () => {
  frame({ type: 'reply', session_key: 'someone-else', content: 'Not mine', format: 'markdown' } as BridgeIncoming);
  expect(bubble('Not mine')).toHaveLength(0);
  frame({ type: 'reply', session_key: 'test', content: 'Mine', format: 'markdown' } as BridgeIncoming);
  expect(bubble('Mine')).toHaveLength(1);
});

it('opens the slash command palette from the button and from "/" on an empty input', () => {
  const btn = host.querySelector('button[aria-label="chat.commands"]') as HTMLButtonElement;
  expect(btn).toBeTruthy();
  expect(btn.getAttribute('aria-expanded')).toBe('false');
  act(() => btn.click());
  expect(btn.getAttribute('aria-expanded')).toBe('true');
  act(() => btn.click());
  const input = host.querySelector('input') as HTMLInputElement;
  act(() => { input.dispatchEvent(new KeyboardEvent('keydown', { key: '/', bubbles: true })); });
  expect(btn.getAttribute('aria-expanded')).toBe('true');
});

it('routes a non-chat slash command reply to the result panel, not the stream', () => {
  typeAndSend('/status');
  expect(send).toHaveBeenCalledWith('/status');
  frame({ type: 'reply', content: 'All good', format: 'markdown' });
  // The panel renders the reply; the stream has no user bubble for the command and no reply bubble.
  expect(Array.from(host.querySelectorAll('.whitespace-pre-wrap')).some(n => n.textContent === '/status')).toBe(false);
  expect(document.body.textContent).toContain('All good');
  frame({ type: 'reply', content: 'Next normal reply', format: 'markdown' });
  expect(bubble('Next normal reply')).toHaveLength(1);
});

it('keeps chat commands like /new in the stream', () => {
  typeAndSend('/new');
  expect(send).toHaveBeenCalledWith('/new');
  expect(Array.from(host.querySelectorAll('.whitespace-pre-wrap')).some(n => n.textContent === '/new')).toBe(true);
});

it('opens the same-role session drawer and lists the role sessions', () => {
  const title = Array.from(host.querySelectorAll('button')).find(b => b.getAttribute('title') === 'chat.sessions')!;
  act(() => title.click());
  expect(document.body.textContent).toContain('other');
  expect(document.body.textContent).toContain('chat.defaultSession');
});

it('chats in the role Web session on /sessions/:project with no session yet', async () => {
  act(() => root.unmount());
  host.remove();
  await mount('/sessions/harbor');
  expect(socketOptions.sessionKey).toBe('bridge:web-admin:harbor');
  expect(socketOptions.projectName).toBe('harbor');
  expect(host.textContent).toContain('chat.emptyHint');
  typeAndSend('hi');
  expect(send).toHaveBeenCalledWith('hi');
});
