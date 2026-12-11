import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SetupWizard from './SetupWizard';
import { wizardTexts } from './texts';

const channelPage = vi.hoisted(() => ({ offered: true, fresh: false, open: vi.fn() }));
vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => {}, removeItem: () => {} });
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/components/library', () => ({ useLibrary: () => ({ lib: { personas: [] }, reload: vi.fn() }), PersonaLibrary: () => null }));
vi.mock('@/api/channelPage', () => ({
  getChannelPage: async () => ({ offered: channelPage.offered, fresh: channelPage.fresh, first_run: false }),
  openChannelPage: channelPage.open,
  dismissChannelPageNotice: async () => ({ notice: false }),
}));
vi.mock('@/api/wizard', async (original) => ({
  ...await original<object>(),
  getSetupState: async () => ({ projects: ['connect'], project_display_names: ['connect'], setup: {}, gate_enabled: false }),
  getCLIs: async () => ({ clis: [], supported: [] }),
  getMatrix: async () => ({ vendors: [], matrix: [] }),
  getExistingBots: async () => ({ bots: [] }),
}));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
  channelPage.offered = true;
  channelPage.fresh = false;
  channelPage.open.mockReset();
  sessionStorage.clear();
});
const T = wizardTexts('zh');
const mount = async (entry: string) => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<MemoryRouter initialEntries={[entry]}><SetupWizard /></MemoryRouter>));
};
const click = async (selector: string) => {
  const el = container.querySelector<HTMLButtonElement>(selector);
  expect(el).not.toBeNull();
  await act(async () => el!.click());
};

describe('platform choice when adding a role', () => {
  it('offers the local channel page and keeps Next disabled until a platform is picked', async () => {
    await mount('/setup?add=1');
    expect(container.querySelector('[data-testid="platform-here"]')).not.toBeNull();
    for (const platform of ['qq', 'discord', 'feishu', 'dsh']) {
      expect(container.querySelector(`[data-testid="platform-${platform}"]`)?.getAttribute('aria-pressed')).toBe('false');
    }
    expect(container.querySelector<HTMLButtonElement>('[data-testid="next"]')?.disabled).toBe(true);
    expect(container.querySelector('[data-testid="platform-required"]')?.textContent).toBe(T.platformRequired);

    await click('[data-testid="platform-discord"]');
    expect(container.querySelector('[data-testid="platform-discord"]')?.getAttribute('aria-pressed')).toBe('true');
    expect(container.querySelector('[data-testid="platform-required"]')).toBeNull();
    expect(container.querySelector<HTMLButtonElement>('[data-testid="next"]')?.disabled).toBe(false);
  });

  it('keeps an explicit platform deep link selected', async () => {
    await mount('/setup?add=1&platform=qq');
    expect(container.querySelector('[data-testid="platform-qq"]')?.getAttribute('aria-pressed')).toBe('true');
    expect(container.querySelector('[data-testid="platform-required"]')).toBeNull();
    expect(container.querySelector<HTMLButtonElement>('[data-testid="next"]')?.disabled).toBe(false);
  });

  it('keeps an explicit Discord deep link selected', async () => {
    await mount('/setup?add=1&platform=discord');
    expect(container.querySelector('[data-testid="platform-discord"]')?.getAttribute('aria-pressed')).toBe('true');
    expect(container.querySelector('[data-testid="platform-required"]')).toBeNull();
    expect(container.querySelector<HTMLButtonElement>('[data-testid="next"]')?.disabled).toBe(false);
  });
});
