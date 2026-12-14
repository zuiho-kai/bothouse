import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import KeyRequestPage from './KeyRequestPage';

const mocks = vi.hoisted(() => ({ list: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/api/keyRequests', () => ({ listKeyRequests: mocks.list, submitKeyRequest: vi.fn(), cancelKeyRequest: vi.fn() }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const req = { id: 'r1', project: 'demo', role: '小橘', kind: 'secret', name: 'notion_token', desc: 'Notion token', expires_at: '' };
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;
beforeEach(() => {
  vi.useFakeTimers();
  mocks.list.mockReset();
  host = document.createElement('div'); document.body.append(host); root = createRoot(host);
});
afterEach(() => { act(() => root.unmount()); host.remove(); vi.useRealTimers(); });

it('replaces the form with "ended" once the request stops waiting (timeout or answered elsewhere)', async () => {
  mocks.list.mockResolvedValueOnce({ requests: [req] }).mockResolvedValue({ requests: [] });
  await act(async () => root.render(<MemoryRouter initialEntries={['/key-request?id=r1']}><KeyRequestPage /></MemoryRouter>));
  expect(host.querySelector('[data-testid="key-request-input"]')).not.toBeNull();
  await act(async () => { await vi.advanceTimersByTimeAsync(3100); });
  expect(host.querySelector('[data-testid="key-request-input"]')).toBeNull();
  expect(host.textContent).toContain('keyRequest.gone');
});
