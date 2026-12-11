import api from '@/api/client';
import { getChannelPage } from '@/api/channelPage';
import { openDSHWeb } from '@/api/wizard';
import { channelPageUrl } from '@/lib/collabPages';

// Go to the DSH channels page, starting `dsh web` first when it is not running (after a reboot, or
// when its window was closed) — otherwise the page only answers 503. Same wait as the setup
// wizard's 打开 DSH: no deadline while it is still starting. On an error the page itself explains.
export async function goToDsh(url: string, onWait?: (sec: number) => void): Promise<void> {
  try {
    for (let w = await openDSHWeb(); w.starting; w = await openDSHWeb()) {
      onWait?.(w.elapsed_sec ?? 0);
      await new Promise((r) => setTimeout(r, 1000));
    }
  } catch { /* fall through: the /dsh/ page says what is wrong */ }
  window.location.href = url;
}

/**
 * Go to the channels. On a machine that chats on bothouse's own page (no DSH behind the channels) that page is
 * opened and DSH is not started (#2811): in the desktop window its 对话 page, elsewhere the same mount.
 */
export async function goToDshChannels(url: string, onWait?: (sec: number) => void): Promise<void> {
  const page = await getChannelPage().catch(() => null);
  if (!page?.offered || !page.running) return goToDsh(url, onWait);
  if (inDesktopWindow()) {
    window.parent.postMessage({ type: 'bothouse:open-page', page: 'channels' }, window.location.origin);
    return;
  }
  window.location.href = channelPageUrl(undefined, api.getToken());
}

/** This page is a frame of the desktop window (DesktopShell), which switches its own pages. */
function inDesktopWindow(): boolean {
  try {
    return window.parent !== window && /\/desktop\/?$/.test(window.parent.location.pathname);
  } catch {
    return false; // framed by another origin
  }
}
