import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { addGlobalProvider, listGlobalProviders, removeGlobalProvider } from '@/api/providers';
import { INTERACTION_EXIT_MS } from '@/components/ui';
import ProviderList from './ProviderList';

vi.mock('@/api/providers', () => ({
  addGlobalProvider: vi.fn(),
  listGlobalProviders: vi.fn(),
  removeGlobalProvider: vi.fn(),
}));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.resetAllMocks();
});

const dialog = (title: string) => document.querySelector(`[role="dialog"][aria-label="${title}"]`);

// The modal stays mounted for its exit transition; close assertions wait it out.
const flushModalExit = async () => { await act(async () => { await new Promise((resolve) => { setTimeout(resolve, INTERACTION_EXIT_MS + 40); }); }); };
async function clickButton(scope: ParentNode, label: string) {
  const button = [...scope.querySelectorAll('button')].find(b =>
    (b.getAttribute('aria-label') ?? b.textContent?.trim()) === label,
  );
  expect(button, label).toBeDefined();
  await act(async () => button!.click());
}

async function setInput(input: Element, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

it('shows the save error and clears it when retrying', async () => {
  const message = 'global provider "a" already exists';
  vi.mocked(listGlobalProviders).mockResolvedValue({ providers: [] });
  vi.mocked(addGlobalProvider).mockRejectedValueOnce(new Error(message));
  await act(async () => root.render(<ProviderList />));
  await clickButton(host, 'globalProviders.add');
  const form = dialog('globalProviders.add')!;
  await setInput(form.querySelector('input[placeholder="e.g. minimaxi"]')!, 'a');
  await setInput(form.querySelector('input[type="password"]')!, 'sk-test');
  await clickButton(form, 'common.save');
  expect(addGlobalProvider).toHaveBeenCalledWith({ name: 'a', api_key: 'sk-test' });
  expect(dialog('globalProviders.add')?.textContent).toContain(message);

  let finishSave!: () => void;
  vi.mocked(addGlobalProvider).mockImplementationOnce(() => new Promise(resolve => {
    finishSave = () => resolve({ name: 'a', message: 'ok' });
  }));
  await clickButton(form, 'common.save');
  expect(form.textContent).not.toContain(message);
  await act(async () => finishSave());
  expect(dialog('globalProviders.add')).toBeNull();
});

it('rejects a name-only provider before saving and marks incomplete providers', async () => {
  vi.mocked(listGlobalProviders).mockResolvedValue({
    providers: [{ name: 'legacy-empty', incomplete: true, missing: ['api_key', 'base_url', 'model'] }],
  });
  await act(async () => root.render(<ProviderList />));
  expect(host.textContent).toContain('providers.incomplete');
  expect(host.textContent).toContain('providers.missingFields');

  await clickButton(host, 'globalProviders.add');
  const form = dialog('globalProviders.add')!;
  await setInput(form.querySelector('input[placeholder="e.g. minimaxi"]')!, 'empty');
  await clickButton(form, 'common.save');
  expect(addGlobalProvider).not.toHaveBeenCalled();
  expect(form.textContent).toContain('providers.incompleteError');
  const address = form.querySelector<HTMLInputElement>('input[placeholder="https://api.example.com/v1"]')!;
  await setInput(address, 'https://example.test');
  expect(form.textContent).not.toContain('providers.incompleteError');
  await setInput(address, '');
  expect(form.textContent).toContain('providers.incompleteError');
});

it('keeps the delete confirmation open and shows the delete error', async () => {
  const message = 'provider is in use';
  vi.mocked(listGlobalProviders).mockResolvedValue({ providers: [{ name: 'a' }] });
  vi.mocked(removeGlobalProvider).mockRejectedValueOnce(new Error(message));
  await act(async () => root.render(<ProviderList />));
  await clickButton(host, 'common.delete a');
  await clickButton(dialog('common.confirmDelete')!, 'common.delete');
  expect(removeGlobalProvider).toHaveBeenCalledWith('a');
  expect(dialog('common.confirmDelete')).not.toBeNull();
  expect(dialog('common.confirmDelete')?.textContent).toContain(message);

  vi.mocked(removeGlobalProvider).mockResolvedValueOnce({ message: 'ok' });
  await clickButton(dialog('common.confirmDelete')!, 'common.delete');
  expect(dialog('common.confirmDelete')?.getAttribute('data-state')).toBe('closing');
  await flushModalExit();
  expect(dialog('common.confirmDelete')).toBeNull();
});

it.each(['failure', 'success'])('ignores a late delete %s after opening another confirmation', async (result) => {
  const message = 'delete a failed';
  let finishDelete!: () => void;
  vi.mocked(listGlobalProviders).mockResolvedValue({ providers: [{ name: 'a' }, { name: 'b' }] });
  vi.mocked(removeGlobalProvider).mockImplementationOnce(() => new Promise((resolve, reject) => {
    finishDelete = () => result === 'failure' ? reject(new Error(message)) : resolve({ message: 'ok' });
  }));
  await act(async () => root.render(<ProviderList />));
  await clickButton(host, 'common.delete a');
  await clickButton(dialog('common.confirmDelete')!, 'common.delete');
  expect(removeGlobalProvider).toHaveBeenCalledWith('a');
  await clickButton(dialog('common.confirmDelete')!, 'common.cancel');
  await clickButton(host, 'common.delete b');
  await act(async () => finishDelete());
  expect(dialog('common.confirmDelete')).not.toBeNull();
  expect(dialog('common.confirmDelete')?.textContent).not.toContain(message);
});

it('closes a confirmation reopened for the provider that was just deleted', async () => {
  let finishDelete!: () => void;
  vi.mocked(listGlobalProviders).mockResolvedValue({ providers: [{ name: 'a' }] });
  vi.mocked(removeGlobalProvider).mockImplementationOnce(() => new Promise(resolve => {
    finishDelete = () => resolve({ message: 'ok' });
  }));
  await act(async () => root.render(<ProviderList />));
  await clickButton(host, 'common.delete a');
  await clickButton(dialog('common.confirmDelete')!, 'common.delete');
  await clickButton(dialog('common.confirmDelete')!, 'common.cancel');
  await clickButton(host, 'common.delete a');
  await act(async () => finishDelete());
  await flushModalExit();
  expect(dialog('common.confirmDelete')).toBeNull();
});
