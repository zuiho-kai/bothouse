import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import AppList from './AppList';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ i18n: { language: 'en' }, t: (key: string) => key }) }));
vi.mock('@/api/modules', () => ({
  listModules: async () => ({
    configured: 2,
    modules: [
      { name: 'twitch', label: 'Twitch', state: 'disabled', disabled: ['pet'], add_path: '/setup?add=1&platform=twitch' },
      { name: 'discord', label: 'Discord', state: 'disabled', disabled: ['other'], add_path: '/setup?add=1&platform=discord' },
    ],
  }),
}));
vi.mock('@/api/projects', () => ({ listProjects: async () => ({ projects: [] }), shownNames: () => (name: string) => name }));
vi.mock('./ConnectedPlatforms', () => ({ default: () => null }));

it('offers Twitch configuration and the resume command while disabled', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(<MemoryRouter><AppList /></MemoryRouter>));
    expect(host.querySelector('a[href="/livestreams"]')?.textContent).toBe('nav.livestreams');
    const twitch = host.querySelector('[data-testid="app-twitch"]');
    expect(twitch?.textContent).toContain('bothouse module add twitch');
    const action = twitch?.querySelector('a');
    expect(action?.textContent).toBe('Configure');
    expect(action?.getAttribute('href')).toBe('/setup?add=1&platform=twitch');
    expect(host.querySelector('[data-testid="app-discord"] a')).toBeNull();
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  }
});
