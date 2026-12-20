import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Header from '@/components/Layout/Header';
import { useThemeStore } from '@/store/theme';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'zh', changeLanguage: vi.fn() } }),
}));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
beforeEach(() => {
  localStorage.clear();
  document.documentElement.className = '';
  vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })));
  useThemeStore.getState().setTheme('light');
});
afterEach(() => { act(() => root?.unmount()); container?.remove(); vi.resetAllMocks(); });

async function renderHeader(path: string) {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<MemoryRouter initialEntries={[path]}><Header /></MemoryRouter>));
  return container;
}

// The roles page keeps its own add menu and refresh next to the list, so the top bar's copies
// are gone there and stay everywhere else.
const addLink = (c: HTMLElement) => c.querySelector('a[href="/setup?add=1"][title="nav.addRole"]');
const refresh = (c: HTMLElement) => c.querySelector('header > button[aria-label="common.refresh"]');

describe('top bar page tools', () => {
  it.each([
    ['/setup?add=1&platform=qq', '添加平台'],
    ['/setup?add=1&pick=platform', '添加平台'],
    ['/setup?add=1', 'nav.addRole'],
  ])('names the entry used to open %s', async (path, title) => {
    const header = await renderHeader(path);
    expect(header.textContent).toContain(title);
  });

  it('shows the labelled primary navigation and launcher from the tablet breakpoint (N7: no icon-only form)', async () => {
    const header = await renderHeader('/sessions');
    expect(header.querySelector('nav')?.classList.contains('md:flex')).toBe(true);
    expect(header.querySelector('[data-testid=launcher-button]')?.parentElement?.classList.contains('md:block')).toBe(true);
    expect(header.querySelector('[data-testid=header-page-title]')?.classList.contains('md:hidden')).toBe(true);
  });

  it('drops the add shortcut and refresh icon on the roles page', async () => {
    const c = await renderHeader('/roles');
    expect(addLink(c)).toBeNull();
    expect(refresh(c)).toBeNull();
  });

  // The wizard replaces its left side with the page title, so /setup has no add shortcut either.
  it.each(['/inbox', '/usage', '/projects'])('keeps both on %s', async (path) => {
    const c = await renderHeader(path);
    expect(refresh(c)).toBeTruthy();
    expect(addLink(c)).toBeTruthy();
  });

  it('keeps the refresh icon on the wizard', async () => {
    const c = await renderHeader('/setup');
    expect(refresh(c)).toBeTruthy();
  });
});
