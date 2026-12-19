import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import WikiGalaxyPage from './WikiGalaxyPage';

// #3110: the frame waits for the panel's signed call that sets the /dsh/ cookie.
let cookieReady: Promise<void> = Promise.resolve();
vi.mock('@/api/dshCookie', () => ({ dshCookieReady: () => cookieReady }));

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
const roots: ReturnType<typeof createRoot>[] = [];
afterEach(() => {
  act(() => roots.splice(0).forEach((root) => root.unmount()));
  containers.splice(0).forEach((container) => container.remove());
  vi.unstubAllGlobals();
});

function renderPage() {
  const container = document.createElement('div');
  document.body.append(container);
  containers.push(container);
  const root = createRoot(container);
  roots.push(root);
  act(() => root.render(<MemoryRouter><WikiGalaxyPage /></MemoryRouter>));
  return container;
}

// #145: the page shows the collab host's own galaxy rather than a second copy of the canvas.
describe('Wiki galaxy sub-page', () => {
  it('does not create another frame when embedded and DSH is unavailable', async () => {
    vi.stubGlobal('self', {});
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false, status: 503 }));
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    expect(c.querySelector('iframe')).toBeNull();
    expect(c.textContent).toContain('dsh.stopped');
    expect(c.textContent).toContain('dshManage.openDsh');
  });

  it('keeps the normal DSH embedded galaxy when its page is reachable', async () => {
    vi.stubGlobal('self', {});
    const fetchPage = vi.fn().mockResolvedValue({ ok: true, status: 200 });
    vi.stubGlobal('fetch', fetchPage);
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    expect(fetchPage).toHaveBeenCalled();
    expect(c.querySelector('iframe')).not.toBeNull();
    expect(c.textContent).not.toContain('nav.dashboard');
    expect(c.textContent).not.toContain('wikiGalaxy.open');
  });

  it('keeps the frame absent until the availability check finishes', () => {
    vi.stubGlobal('self', {});
    vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
    expect(renderPage().querySelector('iframe')).toBeNull();
  });

  it('shows a read error without creating a frame when the check fails', async () => {
    vi.stubGlobal('self', {});
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('network unavailable')));
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    expect(c.querySelector('iframe')).toBeNull();
    expect(c.textContent).toContain('dsh.readError');
  });

  it('waits for the /dsh/ cookie before creating the frame (#3110)', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, status: 200 }));
    let done!: () => void;
    cookieReady = new Promise<void>((resolve) => { done = resolve; });
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    expect(c.querySelector('iframe')).toBeNull();
    await act(async () => { done(); await cookieReady; });
    expect(c.querySelector('iframe')).not.toBeNull();
    cookieReady = Promise.resolve();
  });

  it('shows DSH 未运行 with 打开 DSH instead of a broken frame when opened from the panel', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false, status: 503 }));
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    expect(c.querySelector('iframe')).toBeNull();
    expect(c.textContent).toContain('dsh.stopped');
    expect(c.textContent).toContain('dshManage.openDsh');
  });

  it('frames the collab galaxy page through the panel mount path', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, status: 200 }));
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    const frame = c.querySelector<HTMLIFrameElement>('[data-testid="wiki-galaxy-frame"]')!;
    expect(frame).not.toBeNull();
    // jsdom serves index.html at the root, i.e. the panel opened directly on the management
    // server, where DSH pages come through the /dsh/ proxy. Inside the DSH sidebar entry the
    // mount is /collab/panel and the frame is /collab/wiki-galaxy (lib/collabPages.test.ts).
    expect(new URL(frame.src).pathname).toBe('/dsh/collab/wiki-galaxy');
    expect(frame.src).not.toContain('token');
  });

  it('remounts the frame on refresh so the galaxy is fetched again', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, status: 200 }));
    let c!: HTMLDivElement;
    await act(async () => { c = renderPage(); });
    const before = c.querySelector('[data-testid="wiki-galaxy-frame"]');
    expect(before).not.toBeNull();
    const refresh = [...c.querySelectorAll('button')].find((b) => b.textContent?.includes('common.refresh'))!;
    await act(async () => { refresh.dispatchEvent(new MouseEvent('click', { bubbles: true })); });
    const after = c.querySelector('[data-testid="wiki-galaxy-frame"]');
    expect(after).not.toBe(before);
  });
});
