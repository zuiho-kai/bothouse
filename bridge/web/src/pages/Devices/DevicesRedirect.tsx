import { useEffect } from 'react';
import { useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { dshCookieReady } from '@/api/dshCookie';
import { BASE_PATH } from '@/lib/basePath';
import { collabPageUrlKeepQuery } from '@/lib/collabPages';

/**
 * #2739: 外接端 lives in one place, the desktop rail's 「设备与外接端」 (dsh/collab/devices.html).
 * The old panel pages /devices (外接端) and /bridge (桥接 · 外接适配器) now land there.
 *   - In the desktop window the frame asks the shell to switch its rail to that page
 *     (DesktopShell listens for bothouse:open-page), and the frame itself also opens it.
 *   - In a plain browser there is no rail: go to the same page through the panel's /dsh/ proxy
 *     (or the DSH origin when the panel itself runs inside the DSH sidebar).
 */
export default function DevicesRedirect() {
  const { t } = useTranslation();
  const { search } = useLocation();
  const target = collabPageUrlKeepQuery('devices', search, BASE_PATH);

  useEffect(() => {
    let active = true;
    const embedded = new URLSearchParams(search).get('embed') === 'desktop';
    if (embedded) {
      try {
        if (window.parent && window.parent !== window) {
          window.parent.postMessage({ type: 'bothouse:open-page', page: 'devices' }, window.location.origin);
        }
      } catch {
        // not framed by the desktop shell
      }
    }
    // #3110: no ?token= in the address; the page opens once the panel's /dsh/ cookie is set.
    void dshCookieReady().then(() => { if (active) window.location.replace(target); });
    return () => { active = false; };
  }, [search, target]);

  return (
    <div className="flex min-h-[40vh] flex-col items-center justify-center gap-3 text-sm text-ink-soft" data-testid="devices-redirect">
      <p>{t('devicesMoved.text', '外接端已并入「设备与外接端」，正在打开…')}</p>
      <a
        href={target}
        className="rounded-control bg-surface-sunken px-3 py-1.5 text-xs font-medium text-ink-soft ring-1 ring-hairline transition-[background-color,color,transform] duration-base ease-ui-standard hover:bg-accent-wash hover:text-ink active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100"
      >
        {t('devicesMoved.open', '打开设备与外接端')}
      </a>
    </div>
  );
}
