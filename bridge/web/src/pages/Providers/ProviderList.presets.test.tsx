import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {
  addGlobalProvider,
  fetchBuiltinProviderPresets,
  fetchProviderPresets,
  listGlobalProviders,
} from '@/api/providers';
import ProviderList, { currentPreset } from './ProviderList';

vi.mock('@/api/providers', () => ({
  addGlobalProvider: vi.fn(),
  updateGlobalProvider: vi.fn(),
  removeGlobalProvider: vi.fn(),
  listGlobalProviders: vi.fn(),
  fetchProviderPresets: vi.fn(),
  fetchBuiltinProviderPresets: vi.fn(),
  listCCSwitchProviders: vi.fn(),
  importCCSwitchProviders: vi.fn(),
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
  vi.mocked(listGlobalProviders).mockResolvedValue({ providers: [] });
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.resetAllMocks();
});

async function clickButton(scope: ParentNode, label: string) {
  const button = [...scope.querySelectorAll('button')].find(b =>
    (b.getAttribute('aria-label') ?? b.textContent?.trim()) === label,
  );
  expect(button, label).toBeDefined();
  await act(async () => button!.click());
}

const preset = (name: string) => ({
  name,
  display_name: `${name} Provider`,
  tier: 1,
  agents: { claudecode: { base_url: 'https://example.test', model: 'model' } },
});

it.each(['kimi', 'kimi-cn'])('corrects legacy Kimi model IDs in %s presets only', name => {
  const config = { base_url: 'https://example.test', model: 'kimi-k2-7-code', models: ['kimi-k2-7-code', 'kimi-k2-7', 'kimi-k2-6'] };
  const source = { ...preset(name), agents: { codex: config } };
  expect(currentPreset(source).agents.codex).toEqual({ ...config, model: 'kimi-k2.7-code', models: ['kimi-k2.7-code', 'kimi-k2.6'] });
  expect(currentPreset({ ...source, name: 'custom' }).agents.codex).toEqual(config);
});

it('uses only advertised alternatives when a preset default has retired', () => {
  const retired = 'claude-sonnet-4-20250514';
  const config = { base_url: 'https://example.test', model: retired, models: [retired, 'claude-sonnet-4-6'] };
  const result = currentPreset({ ...preset('remote'), agents: { claudecode: config, opencode: { ...config, models: [retired] } } });
  expect(result.agents.claudecode.model).toBe('claude-sonnet-4-6');
  expect(result.agents.opencode.model).toBe('');
  expect(config.model).toBe(retired);
});

it('renders builtin presets while the remote update is pending and retries a failed update', async () => {
  vi.mocked(fetchBuiltinProviderPresets).mockResolvedValue({ version: 2, providers: [preset('builtin')] });
  let rejectRemote!: (error: Error) => void;
  vi.mocked(fetchProviderPresets).mockImplementationOnce(() => new Promise((_, reject) => {
    rejectRemote = reject;
  }));

  await act(async () => root.render(<ProviderList />));
  await clickButton(host, 'globalProviders.tab.presets');
  await act(async () => {
    await vi.waitFor(() => expect(host.textContent).toContain('builtin Provider'));
  });

  expect(fetchProviderPresets).toHaveBeenCalledTimes(1);
  expect(host.textContent).not.toContain('common.loading');

  await act(async () => rejectRemote(new Error('network down')));
  await act(async () => {
    await vi.waitFor(() => expect(host.textContent).toContain('network down'));
  });
  expect(host.textContent).toContain('builtin Provider');

  vi.mocked(fetchProviderPresets).mockResolvedValueOnce({ version: 3, providers: [preset('remote')] });
  await clickButton(host, 'bridge.retry');
  await act(async () => {
    await vi.waitFor(() => expect(host.textContent).toContain('remote Provider'));
  });
  expect(host.textContent).not.toContain('network down');
  expect(host.textContent).not.toContain('builtin Provider');

  await clickButton(host, 'globalProviders.addPreset');
  const dialog = document.querySelector('[role="dialog"][aria-label="globalProviders.add"]');
  expect(dialog).not.toBeNull();
  const name = dialog!.querySelector<HTMLInputElement>('input');
  expect(name?.value).toBe('remote');
  expect(name?.disabled).toBe(false);
  await clickButton(dialog!, 'common.save');
  expect(addGlobalProvider).toHaveBeenCalledWith(expect.objectContaining({ name: 'remote', model: 'model' }));
});
