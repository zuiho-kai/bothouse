import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Loader2, MessagesSquare } from 'lucide-react';
import { openChannelPage } from '@/api/channelPage';

const TEXTS = {
  zh: {
    title: '在这里直接和你的 AI 聊天',
    line: '不用接聊天软件，点一下就能开始。原来接好的聊天软件照常能用。',
    go: '开始聊天',
    opening: '正在打开聊天页…',
    failed: '聊天页没打开：',
  },
  en: {
    title: 'Chat with your AI right here',
    line: 'No chat app needed: one click and you can start. The chat apps you connected keep working.',
    go: 'Start chatting',
    opening: 'Opening the chat…',
    failed: 'The chat did not open: ',
  },
  ja: {
    title: 'ここで AI と直接チャット',
    line: 'チャットアプリは不要、ワンクリックで始められます。接続済みのチャットアプリもそのまま使えます。',
    go: 'チャットを始める',
    opening: 'チャットを開いています…',
    failed: 'チャットを開けませんでした：',
  },
};

/**
 * #2703: the desktop window's channels page on a machine without DSH whose chat page is not running (an old
 * user who set bothouse up before 直接在这里用). Before, the frame showed the proxy's 「DSH 没有在运行」 text;
 * now one click starts the chat page, and onOpened shows it in the frame.
 */
export function ChannelPageStart({ onOpened }: { onOpened: (url: string) => void }) {
  const { i18n } = useTranslation();
  const lang = i18n?.language || 'zh'; // tests mock useTranslation without i18n
  const T = lang.startsWith('zh') ? TEXTS.zh : lang.startsWith('ja') ? TEXTS.ja : TEXTS.en;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const go = async () => {
    setBusy(true); setError('');
    try {
      const { url } = await openChannelPage();
      onOpened(url);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div data-testid="channel-page-start" className="flex h-full w-full items-center justify-center p-6">
      <div className="flex max-w-md flex-col items-center gap-4 text-center">
        <MessagesSquare size={40} className="text-accent" aria-hidden="true" />
        <h1 className="text-xl font-semibold text-gray-900 dark:text-gray-100">{T.title}</h1>
        <p className="text-sm text-gray-600 dark:text-gray-300">{T.line}</p>
        <button type="button" disabled={busy} onClick={() => void go()} data-testid="channel-page-start-go"
          className="inline-flex items-center gap-2 rounded-lg bg-accent px-5 py-2 font-medium text-white dark:text-black yellow:text-gray-900">
          {busy ? <><Loader2 size={16} className="animate-spin" />{T.opening}</> : T.go}
        </button>
        {error && <p className="text-sm text-red-500" role="alert">{T.failed}{error}</p>}
      </div>
    </div>
  );
}
