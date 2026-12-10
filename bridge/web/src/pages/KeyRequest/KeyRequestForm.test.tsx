import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { KeyRequestForm } from './KeyRequestForm';

const mocks = vi.hoisted(() => ({ submit: vi.fn(), cancel: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/api/keyRequests', () => ({ submitKeyRequest: mocks.submit, cancelKeyRequest: mocks.cancel }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const req = { id: 'r1', project: 'demo', role: '小橘', provider: 'relay', base_url: 'https://relay.example/v1', model: 'm1', expires_at: '' };
let root: ReturnType<typeof createRoot>;
let host: HTMLDivElement;
beforeEach(() => {
  mocks.submit.mockReset().mockResolvedValue({});
  mocks.cancel.mockReset().mockResolvedValue({});
  host = document.createElement('div'); document.body.append(host); root = createRoot(host);
});
afterEach(() => { act(() => root.unmount()); host.remove(); });

it('sends the typed key from a password field and reports saved', async () => {
  const onDone = vi.fn();
  await act(async () => root.render(<KeyRequestForm req={req} onDone={onDone} />));
  const input = host.querySelector<HTMLInputElement>('[data-testid="key-request-input"]')!;
  expect(input.type).toBe('password');
  expect(host.textContent).toContain('https://relay.example/v1');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'sk-typed');
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="key-request-save"]')!.click());
  expect(mocks.submit).toHaveBeenCalledWith('r1', 'sk-typed');
  expect(onDone).toHaveBeenCalledWith('saved');
});

it('cancels the request without sending a key', async () => {
  const onDone = vi.fn();
  await act(async () => root.render(<KeyRequestForm req={req} onDone={onDone} />));
  const cancel = [...host.querySelectorAll('button')].find(b => b.textContent === 'common.cancel')!;
  await act(async () => cancel.click());
  expect(mocks.cancel).toHaveBeenCalledWith('r1');
  expect(mocks.submit).not.toHaveBeenCalled();
  expect(onDone).toHaveBeenCalledWith('cancelled');
});

it('shows a DSH role\'s endpoint, model and env variable instead of a provider', async () => {
  const dsh = { id: 'r2', project: 'jingyu', role: '鲸鱼', provider: '', agent: 'dsh', env: 'RELAY_API_KEY', base_url: 'http://127.0.0.1:3425', model: 'deepseek-v4.1-flash', expires_at: '' };
  await act(async () => root.render(<KeyRequestForm req={dsh} onDone={vi.fn()} />));
  expect(host.textContent).toContain('keyRequest.explainDsh');
  for (const want of ['http://127.0.0.1:3425', 'deepseek-v4.1-flash', 'RELAY_API_KEY']) expect(host.textContent).toContain(want);
});

it('shows a secret request\'s description, name and env target, then submits through the same endpoint', async () => {
  const onDone = vi.fn();
  const sec = { id: 'r3', kind: 'secret', name: 'feishu_app_secret', desc: '飞书应用 App Secret，给飞书平台接入用', project: 'demo', role: '小橘', provider: '', env: 'FEISHU_APP_SECRET', base_url: '', model: '', expires_at: '' };
  await act(async () => root.render(<KeyRequestForm req={sec} onDone={onDone} />));
  expect(host.querySelector('[data-testid="key-request-desc"]')!.textContent).toContain('飞书应用 App Secret');
  expect(host.textContent).toContain('keyRequest.secretStore');
  expect(host.textContent).toContain('keyRequest.secretEnv');
  expect(host.textContent).not.toContain('keyRequest.explainDsh');
  const input = host.querySelector<HTMLInputElement>('[data-testid="key-request-input"]')!;
  expect(input.type).toBe('password');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'typed-secret');
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="key-request-save"]')!.click());
  expect(mocks.submit).toHaveBeenCalledWith('r3', 'typed-secret');
  expect(onDone).toHaveBeenCalledWith('saved');
});
