import { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { getChannelPage, openChannelPage } from '@/api/channelPage';
import { dshCookieReady } from '@/api/dshCookie';
import { channelsPageUrl } from '@/lib/collabPages';

/**
 * 「对话」: opens the channels (chat) page. #3110: it used to link to the old /chat route, which became the
 * session history (/sessions?view=role) — the user asked for the chat and got the records. In a browser it
 * now goes to the same page the desktop window shows for 频道, starting the chat page first when this
 * machine chats there and it is not up; a failure is said here instead of landing somewhere else.
 */
export function OpenChannels() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const className = 'mt-3 inline-flex rounded-control bg-accent-wash px-3 py-1.5 text-sm font-medium text-accent-text hover:bg-accent/15 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2';
  const label = t('desktop.channels', '对话');
  if (params.get('embed') === 'desktop' && window.parent !== window) {
    return <button type="button" className={className} onClick={() => window.parent.postMessage({ type: 'bothouse:open-page', page: 'channels' }, window.location.origin)}>{label}</button>;
  }
  const open = async () => {
    setBusy(true); setError('');
    try {
      const offer = await getChannelPage().catch(() => null);
      if (offer?.offered && offer.running === false) await openChannelPage();
      await dshCookieReady();
      window.location.assign(channelsPageUrl());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };
  return (
    <>
      <a href={channelsPageUrl()} className={className} aria-busy={busy}
        onClick={(e) => { e.preventDefault(); if (!busy) void open(); }}>{label}</a>
      {error && <p role="alert" className="mt-2 text-sm text-red-600">{t('desktop.channelsFailed', '对话页没打开：')}{error}</p>}
    </>
  );
}
