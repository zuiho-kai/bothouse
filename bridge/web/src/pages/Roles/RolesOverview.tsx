import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { AlertTriangle, ArrowUpRight, CheckCircle2, FolderKanban, Radio, Sparkles, WifiOff } from 'lucide-react';
import { Bars, RoleAvatar, StatePill, roleState } from '@/components/ui';
import type { RoleInfo } from '@/api/roles';
import type { SystemStatus } from '@/api/status';
import { shownName, type ProjectSummary } from '@/api/projects';
import { connectedSources, dshStatus, type DSHSummary } from '@/api/dsh';
import { platformMeta } from '@/lib/platformMeta';
import { dshChannelsUrl } from '@/lib/collabPages';
import { goToDshChannels } from '@/lib/openDsh';
import { getDSHStatus, openDSHDesktop } from '@/api/wizard';
import { dshIsSetUp } from '@/api/modules';
import { dshOnlyRows } from '@/lib/dshMerge';
import api from '@/api/client';
import { cn, formatTime, formatUptime } from '@/lib/utils';
import { ChannelPageNotice } from '@/components/ChannelPageNotice';

const MAX_CHANNELS = 4;

export interface RolesOverviewProps {
  /** roles as the cards show them (DSH duplicates of bridge projects already dropped) */
  roles: RoleInfo[];
  projects: ProjectSummary[];
  /** false while the project list could not be read: the 「no bridge projects」 line stays away then */
  projectsKnown: boolean;
  status: SystemStatus | null;
  /** a refresh of /status failed after it had loaded once */
  statusError: string;
  summary: DSHSummary | null;
  summaryError: string;
  /** DSH plugin installed, from /setup/dsh/status; undefined = not known */
  pluginInstalled: boolean | undefined;
  /** a load error of the project admin part (project list, install detection) */
  adminError: string;
}

/**
 * What the old 概览 page (#579/#610) showed above the role list, now at the top of /roles (#2739):
 * health, version, the numbers, things that need a look, DSH channels, sessions per project, the
 * DSH members the role list does not have, and the Wiki 星河 entry. The role list below already says
 * who is busy on what, so the overview no longer repeats it.
 */
export function RolesOverview({ roles, projects, projectsKnown, status, statusError, summary, summaryError, pluginInstalled, adminError }: RolesOverviewProps) {
  const { t, i18n } = useTranslation();
  const dshUrl = dshChannelsUrl(undefined, api.getToken());
  const [dshWait, setDshWait] = useState<number | null>(null);
  // 打开 DSH only where DSH is set up: elsewhere 「DSH 未运行」 needs no button
  const [dshSetUp, setDshSetUp] = useState<boolean | undefined>(undefined);
  useEffect(() => { void dshIsSetUp().then(setDshSetUp); }, []);
  // the channels are in DeepSeek Harness Desktop too (setup wizard's default route): open it there first
  const [dshDesktop, setDshDesktop] = useState(false);
  useEffect(() => { if (dshSetUp) getDSHStatus().then((s) => setDshDesktop(!!s.desktop_app && !!s.desktop_plugin_installed)).catch(() => {}); }, [dshSetUp]);
  const openDsh = (e?: { preventDefault: () => void }) => { e?.preventDefault(); setDshWait(0); void goToDshChannels(dshUrl, setDshWait).finally(() => setDshWait(null)); };
  const openDesktop = () => { setDshWait(0); void openDSHDesktop(i18n?.language ?? 'zh').catch(() => openDsh()).finally(() => setDshWait(null)); };
  const btn = 'shrink-0 rounded-control bg-surface px-3 py-1.5 text-xs font-medium text-ink ring-1 ring-hairline transition-[background-color,transform] duration-base hover:bg-surface-sunken active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 disabled:opacity-60';
  const openDshButton = dshDesktop ? (
    <span className="inline-flex shrink-0 gap-1.5">
      <button type="button" onClick={openDesktop} disabled={dshWait !== null} data-testid="dashboard-open-dsh-desktop" className={btn}>
        {t('dshManage.openDshDesktop', '在桌面版打开')}</button>
      <button type="button" onClick={() => openDsh()} disabled={dshWait !== null} data-testid="dashboard-open-dsh" className={btn}>
        {dshWait === null ? t('dshManage.openDshWeb', '网页版') : `${t('dshManage.openDshWeb', '网页版')}… ${dshWait}s`}</button>
    </span>
  ) : (
    <button type="button" onClick={() => openDsh()} disabled={dshWait !== null} data-testid="dashboard-open-dsh" className={btn}>
      {dshWait === null ? t('dshManage.openDsh', '打开 DSH') : `${t('dshManage.openDsh', '打开 DSH')}… ${dshWait}s`}</button>
  );

  const platformNames = connectedSources(status?.connected_platforms ?? [], summary);
  const sessionsTotal = projects.reduce((n, p) => n + (p.sessions_count ?? 0), 0);
  const heartbeatCount = projects.filter((p) => p.heartbeat_enabled).length;
  const projectRows = projects.map((p) => ({ label: shownName(p), value: p.sessions_count ?? 0, display: String(p.sessions_count ?? 0) }));

  // DSH members that registered into DSH but that /roles did not list: the cards below miss them.
  const dshMembers = dshOnlyRows(summary?.members ?? [], projects.map((p) => p.name))
    .filter((m) => !roles.some((r) => (shownName(r) || r.name) === (m.display_name || m.name)));

  const dshChannels = summary?.channels ?? [];
  const recentChannels = [...dshChannels]
    .sort((a, b) => new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime())
    .slice(0, MAX_CHANNELS);
  const failedChannels = recentChannels.filter((ch) => ch.error).length;
  const ago = (iso: string) => {
    const mins = Math.floor((Date.now() - new Date(iso).getTime()) / 60000);
    if (!(mins >= 0)) return '';
    if (mins < 1) return t('sessions.justNow');
    if (mins < 60) return `${mins}m`;
    if (mins < 1440) return `${Math.floor(mins / 60)}h`;
    return `${Math.floor(mins / 1440)}d`;
  };

  // Things that need a look, gathered from what the page already read; nothing is inferred.
  type Issue = { key: string; text: string; tone: 'warn' | 'mute'; action?: React.ReactNode };
  const issues: Issue[] = [];
  if (statusError && status) issues.push({ key: 'err', text: statusError, tone: 'warn' });
  const dshState = summaryError ? 'error' : summary ? dshStatus(summary) : undefined;
  if (dshState === 'error') issues.push({ key: 'dsh', text: `${t('dsh.readError', 'DSH 读取失败')}${summaryError || summary?.error ? `: ${summaryError || summary?.error}` : ''}`, tone: 'warn' });
  if (dshState === 'stopped' && dshSetUp !== false) issues.push({ key: 'dsh', text: t('dsh.stopped', 'DSH 未运行'), tone: 'mute', action: dshSetUp ? openDshButton : undefined });
  for (const r of roles) {
    for (const p of r.platforms ?? []) if (p.notice) issues.push({ key: `n-${r.name}-${p.name}`, text: `${shownName(r) || r.name} · ${p.name}: ${p.notice}`, tone: 'warn' });
  }
  // #2113: an offline role is something to fix, not a footnote under 「一切正常」
  for (const r of roles) if (roleState(r) === 'offline') issues.push({ key: `off-r-${r.name}`, text: `${shownName(r) || r.name} ${t('dashboard.isOffline', '不在线')}`, tone: 'warn' });
  for (const m of dshMembers) if (roleState(m) === 'offline') issues.push({ key: `off-d-${m.name}`, text: `${m.display_name || m.name} ${t('dashboard.isOffline', '不在线')}`, tone: 'warn' });
  const warnCount = issues.filter((i) => i.tone === 'warn').length;

  const dshLine = summary && !adminError && (dshStatus(summary) === 'running' || pluginInstalled);
  const metric = (label: string, value: number, to?: string, title?: string) => {
    const body = <><span className="text-ink-mute">{label}</span><span className="font-semibold tabular-nums text-ink">{value}</span></>;
    const cls = 'inline-flex items-center gap-1.5 rounded-pill bg-surface px-3 py-1 text-xs shadow-ui-1';
    return to
      ? <Link key={label} to={to} title={title} className={cn(cls, 'transition-[box-shadow,transform] duration-base hover:shadow-ui-2 active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50')}>{body}</Link>
      : <span key={label} title={title} className={cls}>{body}</span>;
  };
  const cardHead = (title: string, extra?: React.ReactNode) => (
    <div className="mb-2 flex items-center justify-between gap-2 px-1">
      <h2 className="text-[12px] font-semibold uppercase tracking-wider text-ink-mute">{title}</h2>
      {extra}
    </div>
  );

  return (
    <section className="space-y-3" data-testid="roles-overview" aria-label={t('dashboard.title', '概览')}>
      {/* an old user learns of 直接在这里用 once (#2701) */}
      <ChannelPageNotice onOpened={(url) => { window.location.href = url; }} />

      {/* health, version and the numbers in one line */}
      <div className="flex flex-wrap items-center gap-2">
        <span className={cn('inline-flex items-center gap-1.5 rounded-pill px-3 py-1 text-xs font-medium',
          warnCount > 0 ? 'bg-amber-500/10 text-amber-800 dark:text-amber-300 yellow:text-amber-900' : 'bg-emerald-500/10 text-emerald-800 dark:text-emerald-300')}
          data-testid="roles-health">
          {warnCount > 0 ? <AlertTriangle size={13} /> : <CheckCircle2 size={13} />}
          {warnCount > 0 ? t('dashboard.needsLook', { count: warnCount, defaultValue: '{{count}} 件事需要看一下' }) : t('dashboard.allGood', '一切正常')}
        </span>
        {metric(t('dashboard.platforms'), platformNames.length, '/apps',
          platformNames.map((n) => t(`platformName.${n.toLowerCase()}`, platformMeta[n.toLowerCase()]?.label ?? n)).join(' · ') || undefined)}
        {metric(t('dashboard.projects'), status?.projects_count ?? projects.length)}
        {metric(t('nav.sessions'), sessionsTotal, '/sessions')}
        {heartbeatCount > 0 && metric(t('projects.heartbeat', '心跳'), heartbeatCount)}
        <span className="ml-auto flex flex-wrap items-center gap-x-2 text-[11px] text-ink-mute">
          <span className="tabular-nums">{t('dashboard.version')} {status?.version || '-'}</span><span aria-hidden>·</span>
          <span className="tabular-nums">{t('dashboard.uptime')} {status ? formatUptime(status.uptime_seconds) : '-'}</span>
        </span>
      </div>

      {adminError && <p role="alert" className="rounded-control bg-red-500/10 px-3 py-2 text-xs text-red-700 dark:text-red-400">{adminError}</p>}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-1 text-xs text-ink-soft">
        <span className="text-ink-mute">{t('dshManage.projectScope')}</span>
        {dshLine && <>
          <span>{dshStatus(summary!) === 'running' ? t('dsh.connected', 'DSH 已接入') : t('dsh.installed', 'DSH 已安装')}</span>
          <a className="text-accent-text hover:underline" href={dshUrl} data-testid="roles-manage-dsh">{t('dsh.manageChannels', '管理 DSH 频道和成员')}</a>
        </>}
        {projectsKnown && !adminError && projects.length === 0 && (
          <span className="inline-flex items-center gap-1 text-ink-mute" data-testid="roles-no-bridge-projects">
            <FolderKanban size={12} /><span>{t('dsh.noBridgeProjects', '暂无桥接项目')}</span><span aria-hidden>·</span><span>{t('dsh.addBridgeProjectHint', '可使用右上角按钮添加桥接项目。')}</span>
          </span>
        )}
      </div>

      {(issues.length > 0 || recentChannels.length > 0 || projectRows.length > 0 || dshMembers.length > 0) && (
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
          {issues.length > 0 && (
            <section>
              {cardHead(t('dashboard.attention', '需要注意'))}
              <ul className="max-h-48 divide-y divide-hairline overflow-y-auto rounded-card bg-surface shadow-ui-1" role="list">
                {issues.map((i) => (
                  <li key={i.key} className="flex items-start gap-2.5 px-3 py-2 text-xs" role={i.tone === 'warn' ? 'alert' : undefined}>
                    <span className={cn('mt-px grid h-5 w-5 shrink-0 place-items-center rounded-full', i.tone === 'warn' ? 'bg-amber-500/15 text-amber-700 dark:text-amber-400' : 'bg-surface-sunken text-ink-mute')}>
                      {i.tone === 'warn' ? <AlertTriangle size={11} /> : <WifiOff size={11} />}
                    </span>
                    <span className="min-w-0 flex-1 break-words leading-5 text-ink-soft">{i.text}</span>
                    {i.action && <span className="shrink-0">{i.action}</span>}
                  </li>
                ))}
              </ul>
            </section>
          )}

          {dshMembers.length > 0 && (
            <section>
              {cardHead(t('dashboard.dshMembers', 'DSH 成员'), dshSetUp ? openDshButton : undefined)}
              <ul className="divide-y divide-hairline overflow-hidden rounded-card bg-surface shadow-ui-1" role="list">
                {dshMembers.map((m) => {
                  const state = roleState(m);
                  const name = m.display_name || m.name;
                  return (
                    <li key={m.name}>
                      <a href={dshUrl} onClick={openDsh} className="flex items-center gap-2.5 px-3 py-2 transition-colors duration-base hover:bg-surface-sunken/60">
                        <RoleAvatar name={name} state={state} size={28} model={m.model || ''} agentType={m.agent_type || 'dsh'} />
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-sm font-medium text-ink">{name}</span>
                          <span className="block truncate text-[11px] text-ink-mute">{state === 'busy' ? (m.current_task || t('dashboard.working', '正在处理')) : 'DSH'}</span>
                        </span>
                        <StatePill state={state} />
                      </a>
                    </li>
                  );
                })}
              </ul>
            </section>
          )}

          {recentChannels.length > 0 && (
            <section>
              {cardHead(t('dsh.channels', '频道'), dshMembers.length === 0 && dshSetUp ? openDshButton : undefined)}
              <ul className="divide-y divide-hairline overflow-hidden rounded-card bg-surface shadow-ui-1" role="list">
                {recentChannels.map((ch) => {
                  const preview = ch.last_message ? `${ch.last_message.name}：${ch.last_message.content.slice(0, 80)}` : ch.error ? '' : t('dsh.noMessages', '还没有消息');
                  return (
                    <li key={`dsh-${ch.id}`}>
                      <a href={dshUrl} onClick={openDsh} className="flex items-center gap-2.5 px-3 py-2 transition-colors duration-base hover:bg-surface-sunken/60">
                        <span className="grid h-7 w-7 shrink-0 place-items-center rounded-[8px] bg-sky-500/10 text-sky-700 dark:text-sky-300"><Radio size={13} /></span>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2">
                            <span className="truncate text-sm font-medium text-ink">#{ch.name}</span>
                            <span className="ml-auto shrink-0 text-[11px] tabular-nums text-ink-mute" title={formatTime(ch.updated_at)}>{ago(ch.updated_at)}</span>
                          </div>
                          {preview && <p className="truncate text-[11px] text-ink-mute">{preview}</p>}
                        </div>
                      </a>
                    </li>
                  );
                })}
              </ul>
              {failedChannels > 0 && (
                <p className="mt-1.5 px-1 text-[11px] text-ink-mute" data-testid="dashboard-dsh-read-error">
                  {t('dsh.messagesErrorCount', { count: failedChannels, defaultValue: '{{count}} 个频道的消息暂时读不到' })}
                </p>
              )}
            </section>
          )}

          {projectRows.length > 0 && (
            <section>
              {cardHead(t('dashboard.projectSessions', '各项目会话数'))}
              <div className="rounded-card bg-surface p-3 shadow-ui-1">
                <Bars data={projectRows.slice(0, 6)} labelWidth={96} />
              </div>
            </section>
          )}
        </div>
      )}

      <Link
        to="/wiki-galaxy"
        // base colour under the gradient: the light end of the gradient is only the fill accent at
        // 90%, so the card keeps a solid accent backdrop and the gradient rides on top of it (#591)
        className="group relative flex items-center gap-3 overflow-hidden rounded-card bg-accent bg-gradient-to-br from-accent/90 to-accent-dim px-3 py-2 text-white shadow-ui-1 transition-transform duration-base hover:-translate-y-0.5 active:scale-[0.97] dark:text-black yellow:text-gray-900 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-text"
      >
        <span className="grid h-7 w-7 shrink-0 place-items-center rounded-[9px] bg-white/20"><Sparkles size={14} /></span>
        <div className="flex min-w-0 flex-1 items-baseline gap-2">
          <p className="shrink-0 text-sm font-semibold">{t('wikiGalaxy.title')}</p>
          <p className="truncate text-xs">{t('wikiGalaxy.subtitle')}</p>
        </div>
        <ArrowUpRight size={14} className="shrink-0 opacity-80 transition-transform duration-base group-hover:translate-x-0.5" />
      </Link>
    </section>
  );
}
