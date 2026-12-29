import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { applyWizard, beginTwitchSignIn, getTwitchSignIn, type WizardResult } from '@/api/wizard';
import { copyText } from '@/lib/clipboard';
import SetupWizard from './SetupWizard';
import TwitchSetup from './TwitchSetup';
import { wizardTexts } from './texts';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en', changeLanguage: vi.fn() } }),
}));
vi.mock('@/components/library', () => ({
  useLibrary: () => ({ lib: { personas: [] }, reload: vi.fn() }), PersonaLibrary: () => null,
}));
vi.mock('@/lib/clipboard', () => ({ copyText: vi.fn() }));
vi.mock('@/api/wizard', async (original) => ({
  ...await original<object>(),
  getSetupState: async () => ({ projects: ['pet-role'], project_display_names: ['Pet role'], setup: { platform: 'discord' } }),
  getCLIs: async () => ({ clis: [] }),
  getMatrix: async () => ({ vendors: [], matrix: [] }),
  getExistingBots: async () => ({ bots: [] }),
  beginTwitchSignIn: vi.fn(), getTwitchSignIn: vi.fn(), applyWizard: vi.fn(),
}));

it('opens Twitch room setup, confirms the account and checks the selected channel before saving', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.mocked(beginTwitchSignIn).mockReset().mockResolvedValueOnce({
    code: 'pending', oauth_id: 'auth-ref', authorize_url: 'https://id.twitch.tv/oauth2/authorize?fixture=1', message: 'Sign in',
  });
  vi.mocked(getTwitchSignIn).mockReset().mockResolvedValueOnce({ code: 'authorized', account: 'reader', message: 'Signed in' });
  vi.mocked(copyText).mockReset().mockResolvedValueOnce(true);
  vi.mocked(applyWizard).mockReset();
  const tested: WizardResult = {
    ok: true, saved: false, dry_run: true, jev_ok: false, jev_hint: '', steps: [], roles: [], restart_required: false,
    twitch: { code: 'ready', message: 'Twitch accepted the chat subscription.', account: 'reader', channel: 'streamer' },
  };
  vi.mocked(applyWizard).mockResolvedValueOnce(tested).mockResolvedValueOnce({
    ...tested, dry_run: false, saved: true, restart_required: true,
  });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const click = async (button: HTMLButtonElement) => { await act(async () => button.click()); };
  const button = (label: string) => [...host.querySelectorAll('button')].find(el => el.textContent === label)!;
  const type = async (input: HTMLInputElement, value: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
  };

  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/setup?add=1&platform=twitch']}>
        <TwitchSetup lang="en" room="Studio" onBack={vi.fn()} />
      </MemoryRouter>,
    ));
    expect(host.querySelector('select')).toBeNull();
    expect(host.textContent).toContain('Studio');
    expect(host.textContent).toContain('fixed callback URL for every Twitch app');
    expect(host.textContent).toContain('http://localhost:17563/twitch/callback');
    expect(host.textContent).toContain('For a Confidential app, paste its Client Secret, then sign in.');
    expect(host.textContent).toContain('Public replies have no access to role tools');
    expect(host.textContent).toContain('Leave blank for a Public app or to reuse a saved secret.');
    const [clientID, clientSecret, channel, viewers] = Array.from(host.querySelectorAll('input'));
    expect(clientSecret.type).toBe('password');
    expect(viewers.placeholder).toBe('@yourhandle, @cohost');
    await type(clientID, 'fixtureclient');
    await type(clientSecret, 'pasted-twitch-test-secret');
    expect(button('Test connection').disabled).toBe(true);
    await click(button('Sign in with Twitch'));
    expect(beginTwitchSignIn).toHaveBeenCalledWith('fixtureclient', 'Studio', 'pasted-twitch-test-secret');
    expect(host.querySelector('a[href^="https://id.twitch.tv"]')).toBeTruthy();
    await click(button('Copy authorization link'));
    expect(copyText).toHaveBeenCalledWith('https://id.twitch.tv/oauth2/authorize?fixture=1');
    expect(host.textContent).toContain('Authorization link copied.');

    await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
    expect(getTwitchSignIn).toHaveBeenCalledWith('auth-ref');
    expect(host.textContent).toContain('@reader');
    await type(channel, 'https://www.twitch.tv/streamer');
    await type(viewers, ' @streamer, @cohost ');
    const saveLabel = wizardTexts('en').save;
    expect(button(saveLabel).disabled).toBe(true);
    await click(button('Test connection'));
    expect(host.textContent).toContain('Channel @streamer');
    await click(button(saveLabel));
    const request = {
      platform: 'twitch', room: 'Studio', roles: [],
      twitch: {
        client_id: 'fixtureclient', client_secret: 'pasted-twitch-test-secret', oauth_id: 'auth-ref',
        channel: 'https://www.twitch.tv/streamer', allow_from: '@streamer, @cohost',
      },
    };
    expect(applyWizard).toHaveBeenNthCalledWith(1, expect.objectContaining({ ...request, dry_run: true }));
    expect(applyWizard).toHaveBeenNthCalledWith(2, expect.objectContaining({ ...request, dry_run: false }));
    expect(host.textContent).toContain('Connection saved. Check public settings');
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

it('opens Twitch setup from the wizard, confirms the account and checks the selected channel before saving to a role', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.mocked(beginTwitchSignIn).mockReset().mockResolvedValueOnce({
    code: 'pending', oauth_id: 'auth-ref', authorize_url: 'https://id.twitch.tv/oauth2/authorize?fixture=1', message: 'Sign in',
  });
  vi.mocked(getTwitchSignIn).mockReset().mockResolvedValueOnce({ code: 'authorized', account: 'reader', message: 'Signed in' });
  vi.mocked(copyText).mockReset().mockResolvedValueOnce(true);
  vi.mocked(applyWizard).mockReset();
  const tested: WizardResult = {
    ok: true, saved: false, dry_run: true, jev_ok: false, jev_hint: '', steps: [], roles: [], restart_required: false,
    twitch: { code: 'ready', message: 'Twitch accepted the chat subscription.', account: 'reader', channel: 'streamer' },
  };
  vi.mocked(applyWizard).mockResolvedValueOnce(tested).mockResolvedValueOnce({
    ...tested, dry_run: false, saved: true, restart_required: true,
  });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const click = async (button: HTMLButtonElement) => { await act(async () => button.click()); };
  const button = (label: string) => [...host.querySelectorAll('button')].find(el => el.textContent === label)!;
  const type = async (input: HTMLInputElement, value: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
  };

  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/setup?add=1&platform=twitch']}>
        <SetupWizard />
      </MemoryRouter>,
    ));
    expect(host.querySelector('[data-testid="platform-twitch"]')?.getAttribute('aria-pressed')).toBe('true');
    await click(host.querySelector<HTMLButtonElement>('[data-testid="next"]')!);
    expect(host.textContent).toContain('fixed callback URL for every Twitch app');
    expect(host.textContent).toContain('http://localhost:17563/twitch/callback');
    expect(host.textContent).toContain('For a Confidential app, paste its Client Secret, then sign in.');
    expect(host.textContent).toContain('Public replies have no access to role tools');
    expect(host.textContent).toContain('Leave blank for a Public app or to reuse a saved secret.');
    const [clientID, clientSecret, channel, viewers] = Array.from(host.querySelectorAll('input'));
    expect(clientSecret.type).toBe('password');
    expect(viewers.placeholder).toBe('@yourhandle, @cohost');
    await type(clientID, 'fixtureclient');
    await type(clientSecret, 'pasted-twitch-test-secret');
    expect(button('Test connection').disabled).toBe(true);
    await click(button('Sign in with Twitch'));
    expect(beginTwitchSignIn).toHaveBeenCalledWith('fixtureclient', 'pet-role', 'pasted-twitch-test-secret', 'role');
    expect(host.querySelector('a[href^="https://id.twitch.tv"]')).toBeTruthy();
    await click(button('Copy authorization link'));
    expect(copyText).toHaveBeenCalledWith('https://id.twitch.tv/oauth2/authorize?fixture=1');
    expect(host.textContent).toContain('Authorization link copied.');

    await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
    expect(getTwitchSignIn).toHaveBeenCalledWith('auth-ref');
    expect(host.textContent).toContain('@reader');
    await type(channel, 'https://www.twitch.tv/streamer');
    await type(viewers, ' @streamer, @cohost ');
    const saveLabel = wizardTexts('en').save;
    expect(button(saveLabel).disabled).toBe(true);
    await click(button('Test connection'));
    expect(host.textContent).toContain('Channel @streamer');
    await click(button(saveLabel));
    const request = {
      platform: 'twitch', roles: [{ reuse_project: 'pet-role' }],
      twitch: {
        client_id: 'fixtureclient', client_secret: 'pasted-twitch-test-secret', oauth_id: 'auth-ref',
        channel: 'https://www.twitch.tv/streamer', allow_from: '@streamer, @cohost',
      },
    };
    expect(applyWizard).toHaveBeenNthCalledWith(1, expect.objectContaining({ ...request, dry_run: true }));
    expect(applyWizard).toHaveBeenNthCalledWith(2, expect.objectContaining({ ...request, dry_run: false }));
    expect(host.textContent).toContain('Connection saved. Set a local public-chat model and pet stage for this room in config.toml, then restart.');
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});
