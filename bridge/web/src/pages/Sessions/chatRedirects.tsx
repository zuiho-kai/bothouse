import { useEffect, useState } from 'react';
import { Navigate, useLocation, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { listSessions } from '@/api/sessions';
import { roleChatPath } from './sessionListModel';

/**
 * 旧「对话」页 /chat 并进了会话页：跳到 /sessions 的「按角色」视图，其余查询参数（?embed=desktop 等）照带。
 */
export function ChatListRedirect() {
  const { search } = useLocation();
  const params = new URLSearchParams(search);
  params.set('view', 'role');
  return <Navigate to={{ pathname: '/sessions', search: `?${params.toString()}` }} replace />;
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
