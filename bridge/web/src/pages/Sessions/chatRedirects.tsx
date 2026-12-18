import { useEffect, useState } from 'react';
import { Navigate, useLocation, useParams, useSearchParams } from 'react-router-dom';
import { goToChannels, inDesktopFrame, openDesktopChannels } from '@/components/OpenChannels';
import { useTranslation } from 'react-i18next';
import { listSessions } from '@/api/sessions';
import { roleChatPath } from './sessionListModel';

/**
 * 旧「对话」页 /chat：「对话」是频道页，不是会话记录。#3440 只改了面板上的「对话」按钮，这条旧路由还跳
 * /sessions?view=role，书签、旧链接和手输 /chat 的人仍落到会话记录。现在和按钮走同一条路进频道页；
 * 桌面窗口里交给窗口自己的频道页。频道页起不来就在这里说原因，不落到别的页。
 */
export function ChatListRedirect() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const desktop = inDesktopFrame(params);

  useEffect(() => {
    if (desktop) {
      openDesktopChannels();
      return;
    }
    let cancelled = false;
    setError('');
    goToChannels(true).catch((e) => {
      if (!cancelled) setError(e instanceof Error ? e.message : String(e));
    });
    return () => { cancelled = true; };
  }, [desktop, attempt]);

  if (error) {
    return (
      <div className="flex h-64 flex-col items-center justify-center gap-2 text-sm" role="alert">
        <p className="text-red-600">{t('desktop.channelsFailed', '对话页没打开：')}{error}</p>
        <button type="button" className="rounded-control px-3 py-1.5 text-accent-text ring-1 ring-hairline hover:bg-accent-wash" onClick={() => setAttempt((n) => n + 1)}>
          {t('bridge.retry', '重试')}
        </button>
      </div>
    );
  }
  return <div className="flex h-64 items-center justify-center text-sm text-ink-mute" role="status">{t('common.loading')}</div>;
}

/**
 * 旧 /chat/:name：跳到该角色的会话。带 ?session=<id> 的进那一条；否则进最新一条；
 * 一条会话都没有就进该角色的 Web 会话 /sessions/:name，能直接发第一句。其余查询参数照带。
 */
export function ChatRoleRedirect() {
  const { t } = useTranslation();
  const { name = '' } = useParams<{ name: string }>();
  const { search } = useLocation();
  const params = new URLSearchParams(search);
  const picked = params.get('session');
  params.delete('session');
  const rest = params.toString() ? `?${params.toString()}` : '';
  const [found, setFound] = useState<{ key: string; path: string } | null>(null);
  const key = `${name}${search}`;

  useEffect(() => {
    if (picked) return;
    let cancelled = false;
    listSessions(name)
      .then(({ sessions }) => {
        const latest = [...(sessions || [])].sort(
          (a, b) => (b.updated_at || b.created_at || '').localeCompare(a.updated_at || a.created_at || ''),
        )[0];
        if (!cancelled) setFound({ key, path: roleChatPath(name, latest) });
      })
      .catch(() => {
        if (!cancelled) setFound({ key, path: roleChatPath(name, null) });
      });
    return () => { cancelled = true; };
  }, [name, picked, key]);

  const target = picked
    ? `${roleChatPath(name, { id: picked })}${rest}`
    : found && found.key === key ? `${found.path}${rest}` : null;
  if (target) return <Navigate to={target} replace />;
  return <div className="flex h-64 items-center justify-center text-sm text-ink-mute" role="status">{t('common.loading')}</div>;
}
