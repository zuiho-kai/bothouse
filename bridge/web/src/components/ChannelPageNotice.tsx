import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Loader2, MessagesSquare, X } from 'lucide-react';
import { dismissChannelPageNotice, getChannelPage, openChannelPage } from '@/api/channelPage';

const TEXTS = {
  zh: { line: '新功能：不接聊天软件，也能直接在这里聊', go: '试试看', opening: '正在打开聊天页…', close: '关闭', failed: '聊天页没打开：' },
  en: { line: 'New: chat right here, no chat app needed', go: 'Try it', opening: 'Opening the chat…', close: 'Close', failed: 'The chat did not open: ' },
  ja: { line: '新機能：チャットアプリなしで、ここで直接チャットできます', go: '試してみる', opening: 'チャットを開いています…', close: '閉じる', failed: 'チャットを開けませんでした：' },
};

/**
 * The 新功能 notice of 直接在这里用 for users who set bothouse up before it existed: shown until they try it
 * or close it (the bridge remembers, so it is not shown again). onOpened gets the page's address once it runs.
 */
export function ChannelPageNotice({ onOpened, className = '' }: { onOpened: (url: string) => void; className?: string }) {
  const { i18n } = useTranslation();
  const lang = i18n?.language || 'zh'; // tests mock useTranslation without i18n
  const T = lang.startsWith('zh') ? TEXTS.zh : lang.startsWith('ja') ? TEXTS.ja : TEXTS.en;
  const [shown, setShown] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => { getChannelPage().then((r) => setShown(!!r?.notice)).catch(() => {}); }, []);
  if (!shown) return null;
  const close = () => { setShown(false); void dismissChannelPageNotice().catch(() => {}); };
  const go = async () => {
    setBusy(true); setError('');
    try {
      const { url } = await openChannelPage();
      setShown(false);
      onOpened(url);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div role="status" data-testid="channel-page-notice"
      className={`flex flex-wrap items-center gap-3 rounded-xl border border-accent/40 bg-accent/10 px-4 py-2.5 text-sm text-gray-800 dark:text-gray-100 ${className}`}>
      <MessagesSquare size={16} className="shrink-0 text-accent" aria-hidden="true" />
      <span className="min-w-0 flex-1">{T.line}{error && <span className="ml-2 text-red-500" role="alert">{T.failed}{error}</span>}</span>
      <button type="button" disabled={busy} onClick={() => void go()} data-testid="channel-page-notice-go"
        className="inline-flex items-center gap-1.5 rounded-lg bg-accent px-3 py-1 font-medium text-white dark:text-black yellow:text-gray-900">
        {busy ? <><Loader2 size={14} className="animate-spin" />{T.opening}</> : T.go}
      </button>
      <button type="button" onClick={close} aria-label={T.close} title={T.close} data-testid="channel-page-notice-close"
        className="rounded p-1 text-gray-500 hover:text-gray-900 dark:hover:text-white">
        <X size={14} />
      </button>
    </div>
  );
}
