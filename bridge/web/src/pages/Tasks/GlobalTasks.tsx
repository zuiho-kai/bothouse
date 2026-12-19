import { useCallback, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlarmClock, ExternalLink, Hash, ListChecks, LoaderCircle, MessagesSquare, RefreshCw, Trash2 } from 'lucide-react';
import { EmptyState, PageHeader } from '@/components/ui';
import { OpenChannels } from '@/components/OpenChannels';
import { listAllBoards, type BoardRow } from '@/api/teamBoard';
import { deleteTimer, listTimers, type TimerJob } from '@/api/cron';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { cn, formatTime } from '@/lib/utils';
import NextReview from './NextReview';
import CronList from '@/pages/Cron/CronList';

/**
 * 全局任务与定时 (#2739): every channel's task board in one table on top (the same board.jsonl
 * `board list --all` reads), the cron jobs and one-shot timers below. The activity map that used
 * to live here moved into 团队与角色 → 像素办公室 → 地图.
 */

// Board states in the order a person scans them: what needs a hand first.
export const BOARD_STATES = ['stuck', 'review', 'paused', 'waiting', 'running', 'release', 'on_hold', 'done'] as const;

const STATE_TONE: Record<string, string> = {
  stuck: 'bg-red-500/10 text-red-700 ring-red-500/25 dark:text-red-300',
  review: 'bg-violet-500/10 text-violet-700 ring-violet-500/25 dark:text-violet-300',
  paused: 'bg-amber-500/10 text-amber-700 ring-amber-500/25 dark:text-amber-300',
  waiting: 'bg-sky-500/10 text-sky-700 ring-sky-500/25 dark:text-sky-300',
  running: 'bg-emerald-500/10 text-emerald-700 ring-emerald-500/25 dark:text-emerald-300',
  release: 'bg-teal-500/10 text-teal-700 ring-teal-500/25 dark:text-teal-300',
  on_hold: 'bg-surface-sunken text-ink-soft ring-hairline',
  done: 'bg-surface-sunken text-ink-mute ring-hairline',
};

/** The link a row jumps back to: its task post, else its task card, else its channel. */
export function rowLink(row: BoardRow): string {
  return row.post || row.card || row.chat_url || '';
}

function channelLabel(row: BoardRow): string {
  if (row.chat_name) return row.chat_name;
  if (!row.chat) return '';
  const [plat, id] = row.chat.split(':');
  return plat === 'dsh' ? `DSH · ${id}` : row.chat;
}

/** In the desktop window a DSH channel opens on the window's own channels page. */
function openDesktopChannels() {
  try {
    window.parent?.postMessage({ type: 'bothouse:open-page', page: 'channels' }, window.location.origin);
  } catch {
    // not embedded
  }
}

// Shared interaction feedback (#3087): hover tint, pressed scale, visible focus ring.
const pressable = 'transition-[background-color,color,box-shadow,transform] duration-base ease-ui-standard active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100';

export default function GlobalTasks() {
  const { t } = useTranslation();
  const [rows, setRows] = useState<BoardRow[]>([]);
  const [timers, setTimers] = useState<TimerJob[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [channel, setChannel] = useState('all');
  const [state, setState] = useState('all');
  const [removing, setRemoving] = useState<string>();
  const inFlight = useRef(false);

  const refresh = useCallback(async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setRefreshing(true);
    try {
      const [board, tm] = await Promise.all([listAllBoards(), listTimers().catch(() => ({ timers: [] as TimerJob[] }))]);
      setRows(board.items ?? []);
      setTimers(tm.timers ?? []);
      setFailed(false);
    } catch {
      setFailed(true);
    } finally {
      inFlight.current = false;
      setLoaded(true);
      setRefreshing(false);
    }
  }, []);
  usePageRefresh(refresh, 15000);

  const channels = useMemo(() => {
    const seen = new Map<string, string>();
    for (const row of rows) if (row.chat && !seen.has(row.chat)) seen.set(row.chat, channelLabel(row));
    return [...seen.entries()].sort((a, b) => a[1].localeCompare(b[1]));
  }, [rows]);

  const byChannel = useMemo(() => rows.filter((r) => channel === 'all' || r.chat === channel), [rows, channel]);
  const counts = useMemo(() => {
    const c: Record<string, number> = {};
    for (const r of byChannel) c[r.state] = (c[r.state] ?? 0) + 1;
    return c;
  }, [byChannel]);
  const shown = useMemo(() => {
    const list = byChannel.filter((r) => state === 'all' || r.state === state);
    const rank = (s: string) => { const i = (BOARD_STATES as readonly string[]).indexOf(s); return i < 0 ? 99 : i; };
    return [...list].sort((a, b) => rank(a.state) - rank(b.state) || b.id - a.id);
  }, [byChannel, state]);

  const removeTimer = async (job: TimerJob) => {
    if (!confirm(t('globalTasks.timerDeleteConfirm', { name: job.description || job.id }))) return;
    setRemoving(job.id);
    try {
      await deleteTimer(job.id);
      setTimers((prev) => prev.filter((j) => j.id !== job.id));
    } catch (e: any) {
      alert(e?.message ?? String(e));
    } finally {
      setRemoving(undefined);
    }
  };

  const stateChips = ['all', ...BOARD_STATES.filter((s) => counts[s])];

  return (
    <div className="space-y-6 animate-fade-in">
      <PageHeader
        icon={ListChecks}
        title={t('globalTasks.title')}
        description={t('globalTasks.subtitle')}
        actions={<>
          <NextReview />
          <button type="button" onClick={refresh} disabled={refreshing}
            className={cn('inline-flex h-9 items-center gap-2 rounded-control bg-surface px-3 text-sm font-medium text-ink-soft shadow-ui-1 hover:bg-surface-sunken hover:text-ink disabled:opacity-60', pressable)}>
            <RefreshCw size={14} className={cn(refreshing && 'animate-spin motion-reduce:animate-none')} />{t('common.refresh', '刷新')}
          </button>
        </>}
      />

      <section aria-labelledby="global-board-title" className="rounded-card bg-surface p-5 shadow-ui-1">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 id="global-board-title" className="flex items-center gap-2 text-[15px] font-semibold text-ink">
              <ListChecks size={16} className="text-accent-text" />{t('globalTasks.boardTitle')}
              <span className="text-xs font-normal tabular-nums text-ink-mute">{rows.length}</span>
            </h2>
            <p className="mt-0.5 text-xs text-ink-mute">{t('globalTasks.boardHint')}</p>
          </div>
          <label className="flex items-center gap-2 text-xs text-ink-soft">
            <Hash size={13} aria-hidden="true" />
            <span className="sr-only">{t('globalTasks.channel')}</span>
            <select value={channel} onChange={(e) => setChannel(e.target.value)} data-testid="board-channel-filter"
              className={cn('h-8 rounded-control bg-surface-sunken px-2 text-xs text-ink ring-1 ring-hairline hover:ring-hairline-strong', pressable, 'active:scale-100')}>
              <option value="all">{t('globalTasks.allChannels')}</option>
              {channels.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            </select>
          </label>
        </div>

        <div className="-mx-1 mb-3 flex gap-1 overflow-x-auto px-1 pb-1" role="tablist" aria-label={t('globalTasks.state')}>
          {stateChips.map((key) => (
            <button key={key} type="button" role="tab" aria-selected={state === key} onClick={() => setState(key)} data-testid={`board-state-${key}`}
              className={cn('flex h-8 shrink-0 items-center gap-1.5 rounded-pill px-3 text-[12px] font-medium', pressable,
                state === key ? 'bg-ink text-canvas shadow-ui-1' : 'bg-surface-sunken text-ink-soft hover:bg-hairline hover:text-ink')}>
              {key === 'all' ? t('globalTasks.allStates') : t(`globalTasks.states.${key}`, key)}
              <span className={cn('tabular-nums', state === key ? 'opacity-70' : 'text-ink-mute')}>{key === 'all' ? byChannel.length : counts[key]}</span>
            </button>
          ))}
        </div>

        {!loaded ? (
          <div className="flex items-center gap-2 py-8 text-sm text-ink-mute" role="status"><LoaderCircle size={16} className="animate-spin" />{t('common.loading')}</div>
        ) : failed && rows.length === 0 ? (
          <p role="alert" className="py-6 text-sm text-red-600">{t('globalTasks.loadError')}</p>
        ) : shown.length === 0 ? (
          <div className="text-center">
            <EmptyState icon={ListChecks} message={t(rows.length ? 'globalTasks.noMatch' : 'globalTasks.empty')} />
            {rows.length === 0 && <><p className="text-sm text-ink-soft">{t('tracker.emptyHint')}</p><OpenChannels /></>}
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[560px] text-left text-sm" data-testid="global-board">
              <thead>
                <tr className="border-b border-hairline text-[11px] uppercase tracking-wide text-ink-mute">
                  <th className="py-2 pr-3 font-medium">{t('globalTasks.colName')}</th>
                  <th className="py-2 pr-3 font-medium">{t('globalTasks.colState')}</th>
                  <th className="py-2 pr-3 font-medium">{t('globalTasks.colChannel')}</th>
                  <th className="py-2 pr-3 font-medium">{t('globalTasks.colWho')}</th>
                  <th className="py-2 font-medium"><span className="sr-only">{t('globalTasks.colLink')}</span></th>
                </tr>
              </thead>
              <tbody>
                {shown.map((row) => {
                  const link = rowLink(row);
                  const dsh = !link && row.chat?.startsWith('dsh:');
                  return (
                    <tr key={row.id} className="group border-b border-hairline/60 transition-colors duration-base last:border-0 hover:bg-surface-sunken/70">
                      <td className="max-w-[340px] py-2.5 pr-3">
                        <div className="flex items-baseline gap-1.5" title={row.what}>
                          <span className="shrink-0 font-mono text-[11px] text-ink-mute">#{row.id}</span>
                          <span className="min-w-0 [overflow-wrap:anywhere] font-medium text-ink">{row.name}</span>
                        </div>
                        {row.status && row.status !== row.name && <p className="mt-0.5 [overflow-wrap:anywhere] text-xs text-ink-mute" title={row.status}>{row.status}</p>}
                      </td>
                      <td className="py-2.5 pr-3">
                        <span className={cn('inline-flex items-center rounded-pill px-2 py-0.5 text-[11px] font-medium ring-1', STATE_TONE[row.state] ?? STATE_TONE.on_hold)} title={row.note || undefined}>
                          {t(`globalTasks.states.${row.state}`, row.state)}
                        </span>
                      </td>
                      <td className="max-w-[180px] truncate py-2.5 pr-3 text-ink-soft">{channelLabel(row) || '-'}</td>
                      <td className="max-w-[140px] truncate py-2.5 pr-3 text-ink-soft">{row.who || '-'}</td>
                      <td className="py-2.5 text-right">
                        {link ? (
                          <a href={link} target="_blank" rel="noreferrer" data-testid={`board-link-${row.id}`}
                            className={cn('inline-flex h-8 items-center gap-1 rounded-control px-2 text-xs font-medium text-accent-text hover:bg-accent-wash', pressable)}>
                            {row.post ? t('globalTasks.openPost') : t('globalTasks.openChannel')}<ExternalLink size={12} />
                          </a>
                        ) : dsh ? (
                          <button type="button" onClick={openDesktopChannels}
                            className={cn('inline-flex h-8 items-center gap-1 rounded-control px-2 text-xs font-medium text-accent-text hover:bg-accent-wash', pressable)}>
                            {t('globalTasks.openChannel')}<MessagesSquare size={12} />
                          </button>
                        ) : null}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section aria-labelledby="global-schedule-title" className="space-y-5 rounded-card bg-surface p-5 shadow-ui-1">
        <h2 id="global-schedule-title" className="sr-only">{t('globalTasks.scheduleTitle')}</h2>
        <CronList embedded />

        <div className="space-y-3 border-t border-hairline pt-5">
          <div>
            <h2 className="flex items-center gap-2 text-[15px] font-semibold text-ink">
              <AlarmClock size={16} className="text-accent-text" />{t('globalTasks.timersTitle')}
              <span className="text-xs font-normal tabular-nums text-ink-mute">{timers.length}</span>
            </h2>
            <p className="mt-0.5 text-xs text-ink-mute">{t('globalTasks.timersHint')}</p>
          </div>
          {timers.length === 0 ? (
            <p className="py-3 text-sm text-ink-mute">{t('globalTasks.noTimers')}</p>
          ) : (
            <ul className="divide-y divide-hairline/60" data-testid="global-timers">
              {timers.map((job) => (
                <li key={job.id} className="group flex items-center gap-3 rounded-control px-1 py-2.5 transition-colors duration-base hover:bg-surface-sunken/70">
                  <span className="w-28 shrink-0 font-mono text-[12px] tabular-nums text-accent-text">{formatTime(job.scheduled_at)}</span>
                  <div className="min-w-0 flex-1">
                    <p className="[overflow-wrap:anywhere] text-sm font-medium text-ink">{job.description || job.prompt || job.exec || job.id}</p>
                    <p className="truncate text-xs text-ink-mute">{job.project}{job.exec ? ` · ${job.exec}` : ''}</p>
                  </div>
                  <button type="button" onClick={() => removeTimer(job)} disabled={removing === job.id}
                    aria-label={t('globalTasks.timerDelete', { name: job.description || job.id })} title={t('common.delete', '删除')}
                    className={cn('grid h-8 w-8 shrink-0 place-items-center rounded-control text-ink-mute hover:bg-red-500/10 hover:text-red-600 disabled:opacity-50 md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100', pressable)}>
                    {removing === job.id ? <LoaderCircle size={14} className="animate-spin" /> : <Trash2 size={14} />}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </section>
    </div>
  );
}
