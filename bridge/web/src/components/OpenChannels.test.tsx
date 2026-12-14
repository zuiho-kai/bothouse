// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';

const getChannelPage = vi.fn();
const openChannelPage = vi.fn();
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (_k: string, d: string) => d }) }));
vi.mock('@/api/channelPage', () => ({ getChannelPage: () => getChannelPage(), openChannelPage: () => openChannelPage() }));
vi.mock('@/api/dshCookie', () => ({ dshCookieReady: () => Promise.resolve() }));
vi.mock('@/lib/basePath', () => ({ BASE_PATH: '' }));

import { OpenChannels } from './OpenChannels';

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root | null = null;
let el: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  el?.remove();
  vi.unstubAllGlobals();
  getChannelPage.mockReset();
  openChannelPage.mockReset();
});

async function clickOpen() {
  const assign = vi.fn();
  vi.stubGlobal('location', { ...window.location, assign });
  el = document.createElement('div');
  document.body.append(el);
  root = createRoot(el);
  await act(async () => { root!.render(<MemoryRouter><OpenChannels /></MemoryRouter>); });
  const link = el.querySelector('a')!;
  await act(async () => { link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true })); });
  return { link, assign };
}

// #3110: 「对话」 opened the session history (/chat → /sessions?view=role) instead of the chat.
describe('OpenChannels', () => {
  it('opens the channels page, not the session history', async () => {
    getChannelPage.mockResolvedValue({ offered: true, first_run: false, running: true });
    const { link, assign } = await clickOpen();
    expect(link.getAttribute('href')).toBe('/dsh/collab');
    expect(assign).toHaveBeenCalledWith('/dsh/collab');
    expect(openChannelPage).not.toHaveBeenCalled();
  });

  it('starts the chat page first when it is not up', async () => {
    getChannelPage.mockResolvedValue({ offered: true, first_run: false, running: false });
    openChannelPage.mockResolvedValue({ url: 'http://127.0.0.1:5/collab' });
    const { assign } = await clickOpen();
    expect(openChannelPage).toHaveBeenCalled();
    expect(assign).toHaveBeenCalledWith('/dsh/collab');
  });

  it('says why when the chat page cannot start', async () => {
    getChannelPage.mockResolvedValue({ offered: true, first_run: false, running: false });
    openChannelPage.mockRejectedValue(new Error('node missing'));
    const { assign } = await clickOpen();
    expect(assign).not.toHaveBeenCalled();
    expect(el!.querySelector('[role="alert"]')?.textContent).toContain('node missing');
  });
});
