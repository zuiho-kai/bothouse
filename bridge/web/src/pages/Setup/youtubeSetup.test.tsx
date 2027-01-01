// @vitest-environment jsdom

import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { applyWizard, type WizardResult } from '@/api/wizard';
import SetupWizard from './SetupWizard';
import YouTubeSetup from './YouTubeSetup';
import { wizardTexts } from './texts';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en', changeLanguage: vi.fn() } }),
}));
vi.mock('@/components/library', () => ({
  useLibrary: () => ({ lib: { personas: [] }, reload: vi.fn() }), PersonaLibrary: () => null,
}));
vi.mock('@/api/wizard', async (original) => ({
  ...await original<object>(),
  getSetupState: async () => ({ youtube_setup: true, projects: ['my-role'], project_display_names: ['My role'], setup: { platform: 'discord' } }),
  getCLIs: async () => ({ clis: [] }),
  getMatrix: async () => ({ vendors: [], matrix: [] }),
  getExistingBots: async () => ({ bots: [] }),
  applyWizard: vi.fn(),
}));

it.each([
  { mode: 'fixed video', target: 'https://youtu.be/dQw4w9WgXcQ', summary: { title: 'Scheduled stream' } },
  { mode: 'channel discovery', target: 'UCcccccccccccccccccccccc', summary: { channel: 'Test channel', channel_id: 'UCcccccccccccccccccccccc' } },
])('checks $mode before saving it to a room', async ({ target, summary }) => {
  const response: WizardResult = {
    ok: true, saved: false, dry_run: true, jev_ok: false, jev_hint: '', roles: [], steps: [], restart_required: false,
    youtube: { code: 'waiting_for_stream', ...summary, message: 'Waiting for stream' },
  };
  vi.mocked(applyWizard).mockReset().mockResolvedValueOnce(response).mockResolvedValueOnce({
    ...response, dry_run: false, saved: true, restart_required: true,
  });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/setup?add=1&platform=youtube']}>
        <YouTubeSetup lang="en" room="Studio" onBack={vi.fn()} />
      </MemoryRouter>,
    ));
    expect(host.querySelector('select')).toBeNull();
    expect(host.textContent).toContain('Studio');
    const broadcast = host.querySelector('input')!;
    const button = (name: string) => [...host.querySelectorAll('button')].find(b => b.textContent === name)!;
    const saveLabel = wizardTexts('en').save;
    expect(button(saveLabel).disabled).toBe(true);

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(broadcast, target);
      broadcast.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => button('Test connection').click());
    expect(host.textContent).toContain('Waiting for stream');
    expect(button(saveLabel).disabled).toBe(false);
    await act(async () => button(saveLabel).click());

    const configuration = {
      platform: 'youtube', room: 'Studio', roles: [],
      youtube: { broadcast: target },
    };
    expect(applyWizard).toHaveBeenNthCalledWith(1, expect.objectContaining({ ...configuration, dry_run: true }));
    expect(applyWizard).toHaveBeenNthCalledWith(2, expect.objectContaining({ ...configuration, dry_run: false }));
    expect(host.textContent).toContain('Connection saved. Check public settings');
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});

it.each([
  { mode: 'fixed video', target: 'https://youtu.be/dQw4w9WgXcQ', summary: { title: 'Scheduled stream' } },
  { mode: 'channel discovery', target: 'UCcccccccccccccccccccccc', summary: { channel: 'Test channel', channel_id: 'UCcccccccccccccccccccccc' } },
])('checks $mode before saving it to an existing role', async ({ target, summary }) => {
  const response: WizardResult = {
    ok: true, saved: false, dry_run: true, jev_ok: false, jev_hint: '', roles: [], steps: [], restart_required: false,
    youtube: { code: 'waiting_for_stream', ...summary, message: 'Waiting for stream' },
  };
  vi.mocked(applyWizard).mockReset().mockResolvedValueOnce(response).mockResolvedValueOnce({
    ...response, dry_run: false, saved: true, restart_required: true,
  });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/setup?add=1&platform=youtube']}>
        <SetupWizard />
      </MemoryRouter>,
    ));
    const card = host.querySelector('[data-testid="platform-youtube"]');
    expect(card?.getAttribute('aria-pressed')).toBe('true');
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="next"]')!.click());
    const broadcast = host.querySelector('input')!;
    const button = (name: string) => [...host.querySelectorAll('button')].find(b => b.textContent === name)!;
    const saveLabel = wizardTexts('en').save;
    expect(button(saveLabel).disabled).toBe(true);

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(broadcast, target);
      broadcast.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => button('Test connection').click());
    expect(host.textContent).toContain('Waiting for stream');
    expect(button(saveLabel).disabled).toBe(false);
    await act(async () => button(saveLabel).click());

    const configuration = {
      platform: 'youtube', roles: [{ reuse_project: 'my-role' }],
      youtube: { broadcast: target },
    };
    expect(applyWizard).toHaveBeenNthCalledWith(1, expect.objectContaining({ ...configuration, dry_run: true }));
    expect(applyWizard).toHaveBeenNthCalledWith(2, expect.objectContaining({ ...configuration, dry_run: false }));
    expect(host.textContent).toContain('Connection saved. Set a local public-chat model and pet stage for this room in config.toml, then restart.');
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});
