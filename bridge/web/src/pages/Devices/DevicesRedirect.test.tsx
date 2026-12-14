// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'zh' } }) }));
vi.mock('@/api/dshCookie', () => ({ dshCookieReady: () => Promise.resolve() }));
vi.mock('@/lib/basePath', () => ({ BASE_PATH: '' }));

import DevicesRedirect from './DevicesRedirect';

let root: Root | null = null;
let el: HTMLDivElement | null = null;

afterEach(() => {
  act(() => root?.unmount());
  el?.remove();
  root = null;
  el = null;
  vi.restoreAllMocks();
});

async function render(path: string) {
  el = document.createElement('div');
  document.body.append(el);
  root = createRoot(el);
  await act(async () => {
    root!.render(<MemoryRouter initialEntries={[path]}><DevicesRedirect /></MemoryRouter>);
  });
  return el;
}

describe('DevicesRedirect (#2739)', () => {
  it('points the old page at the DSH devices page and keeps the query', async () => {
    const page = await render('/devices?embed=desktop&scheme=dark');
    const link = page.querySelector('[data-testid="devices-redirect"] a') as HTMLAnchorElement;
    // #3110: no panel token in the address; the signed API calls set the /dsh/ cookie.
    expect(link.getAttribute('href')).toBe('/dsh/collab/devices?embed=desktop&scheme=dark');
    expect(page.textContent).toContain('devicesMoved.text');
  });

  it('asks the desktop shell to switch only when embedded', async () => {
    const parent = { postMessage: vi.fn() };
    vi.spyOn(window, 'parent', 'get').mockReturnValue(parent as unknown as Window);
    await render('/bridge?embed=desktop');
    expect(parent.postMessage).toHaveBeenCalledWith({ type: 'bothouse:open-page', page: 'devices' }, window.location.origin);
    act(() => root?.unmount());
    el?.remove();
    parent.postMessage.mockClear();
    await render('/bridge');
    expect(parent.postMessage).not.toHaveBeenCalled();
  });
});
