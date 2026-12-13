import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { ChevronRight, MessageSquare } from 'lucide-react';
import { EmptyState } from '@/components/ui';
import { LibraryAvatar } from '@/components/library/LibraryAvatar';
import { resolveRoleAvatar, useAvatarStyle } from '@/lib/avatarMap';
import { backendLabel } from '@/lib/roleIdentity';
import { shownName } from '@/api/projects';
import { relativeTime, roleChatPath, type RoleEntry } from './sessionListModel';

/**
 * 会话页的「按角色」视图：原「对话」页（/chat）的列表搬到这里。
 * 每个角色一行：头像、名字、后端、最后一句、会话数、平台；没有会话的角色也在，点进去直接开聊。
 */
export function RoleRows({ entries }: { entries: RoleEntry[] }) {
  const { t } = useTranslation();
  const avatarStyle = useAvatarStyle();

  if (entries.length === 0) {
    return <EmptyState message={t('chat.noChats')} icon={MessageSquare} />;
  }

  return (
    <ul className="divide-y divide-hairline overflow-hidden rounded-card bg-surface shadow-ui-1" role="list" data-testid="session-role-list">
      {entries.map(({ project, latest }) => {
        const lastMsg = latest?.last_message;
        const ts = latest?.updated_at || latest?.created_at || '';
        const name = shownName(project);
        return (
          <li key={project.name}>
            <Link
              to={roleChatPath(project.name, latest)}
              className="group flex min-h-[72px] min-w-0 items-center gap-3.5 px-4 py-3.5 transition-[background-color,transform] duration-base hover:bg-surface-sunken/60 active:scale-[0.99] focus-visible:bg-surface-sunken focus-visible:outline-none focus-visible:shadow-ui-ring sm:px-5"
            >
              <span className="relative shrink-0">
                <LibraryAvatar url={resolveRoleAvatar({ name, agentType: project.agent_type }, avatarStyle)} name={name} size={48} />
                {latest?.live && <span className="absolute -bottom-0.5 -right-0.5 rounded-full bg-surface p-[2px]"><span className="block h-2.5 w-2.5 rounded-full bg-emerald-500" /></span>}
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex min-w-0 items-baseline gap-2">
                  <h3 className="truncate text-[15px] font-semibold text-ink">{name}</h3>
                  <span className="hidden shrink-0 text-xs text-ink-mute sm:inline">{backendLabel(project.agent_type)}</span>
                  <span className="ml-auto shrink-0 text-xs tabular-nums text-ink-mute">{ts ? relativeTime(ts, t('sessions.justNow')) : ''}</span>
                </div>
                {lastMsg ? (
                  <p className="mt-0.5 truncate text-sm text-ink-soft">
                    <span className="text-ink-mute">{lastMsg.role === 'user' ? t('chat.you', '你') : name}：</span>
                    {lastMsg.content.replace(/\n/g, ' ').slice(0, 160)}
                  </p>
                ) : (
                  <p className="mt-0.5 truncate text-sm text-ink-mute">{t('chat.empty', t('chat.noMessages'))}</p>
                )}
                <p className="mt-1 flex min-w-0 items-center gap-1.5 overflow-hidden whitespace-nowrap text-[11px] text-ink-mute">
                  <span className="shrink-0 sm:hidden">{backendLabel(project.agent_type)}</span>
                  <span className="shrink-0 sm:hidden" aria-hidden>·</span>
                  <span className="shrink-0 tabular-nums">{t('chat.sessionCount', { count: project.sessions_count, defaultValue: `${project.sessions_count}` })}</span>
                  {(project.platforms?.length ?? 0) > 0 && <><span aria-hidden>·</span><span className="truncate">{project.platforms!.join(' / ')}</span></>}
                </p>
              </div>
              <ChevronRight size={16} className="shrink-0 text-ink-mute opacity-0 transition-opacity duration-base group-hover:opacity-100" />
            </Link>
          </li>
        );
      })}
    </ul>
  );
}
