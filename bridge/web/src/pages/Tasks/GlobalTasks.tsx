import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlarmClock, ChevronDown, Circle, CircleAlert, CircleCheck, Clock, CornerDownRight,
  Cpu, ExternalLink, GitBranch, GitFork, Hash, ListChecks, LoaderCircle, MessagesSquare,
  RefreshCw, RotateCcw, Square, Trash2, UserRound,
} from 'lucide-react';
import { EmptyState, PageHeader } from '@/components/ui';
import { OpenChannels } from '@/components/OpenChannels';
import { listAllBoards, type BoardRow } from '@/api/teamBoard';
import { getStatus, type SystemStatus } from '@/api/status';
import { listModels, setModel } from '@/api/providers';
import { reloadBridgeConfig, resetRoleStuck, stopProjectAtomic } from '@/api/uxActions';
import { deleteTimer, listTimers, type TimerJob } from '@/api/cron';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { cn, formatTime } from '@/lib/utils';
import NextReview from './NextReview';
import CronList from '@/pages/Cron/CronList';
import {
  BOARD_STATES,
  CANONICAL_STATES,
  boardItems,
  canonicalStateOf,
  checkpointOf,
  elapsedSecondsOf,
  formatElapsed,
  type ActiveCanonicalState,
  type BoardItem,
  type Step,
} from './boardItems';

/**
 * The Mac bundle shows Next project work first. Channel boards, scheduled jobs and
 * one-shot timers keep the same controls and routes in every installation.
 */

export { BOARD_STATES, CANONICAL_STATES };

const STATE_TONE: Record<string, string> = {
  stuck: 'bg-red-500/10 text-red-700 ring-red-500/25 dark:text-red-300',
  review: 'bg-violet-500/10 text-violet-700 ring-violet-500/25 dark:text-violet-300',
  paused: 'bg-amber-500/10 text-amber-700 ring-amber-500/25 dark:text-amber-300',
  waiting: 'bg-sky-500/10 text-sky-700 ring-sky-500/25 dark:text-sky-300',
  running: 'bg-accent-wash text-accent-text ring-accent/20',
  release: 'bg-teal-500/10 text-teal-700 ring-teal-500/25 dark:text-teal-300',
  on_hold: 'bg-surface-sunken text-ink-soft ring-hairline',
  done: 'bg-emerald-500/10 text-emerald-700 ring-emerald-500/25 dark:text-emerald-300',
};

const CANONICAL_TONE: Record<ActiveCanonicalState, { pill: string; dot: string }> = {
  needs_you: { pill: 'bg-sky-500/10 text-sky-700 ring-sky-500/25 dark:text-sky-300', dot: 'bg-sky-500' },
  blocked: { pill: 'bg-red-500/10 text-red-700 ring-red-500/25 dark:text-red-300', dot: 'bg-red-500' },
  in_review: { pill: 'bg-violet-500/10 text-violet-700 ring-violet-500/25 dark:text-violet-300', dot: 'bg-violet-500' },
  running: { pill: 'bg-emerald-500/10 text-emerald-700 ring-emerald-500/25 dark:text-emerald-300', dot: 'bg-emerald-500' },
};

/** The link a row jumps back to: its task post, else its task card, else its channel. */
export function rowLink(row: BoardRow): string {
  return row.post || row.card || row.chat_url || '';
}

function taskLabel(row: BoardRow) {
  return `#${row.id} ${row.name}`;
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

function StateBadge({ row }: { row: BoardRow }) {
  const { t } = useTranslation();
  return (
    <span className={cn('inline-flex shrink-0 items-center rounded-md px-2 py-0.5 text-xs font-medium ring-1 ring-inset', STATE_TONE[row.state] ?? STATE_TONE.on_hold)}>
      {t(`globalTasks.states.${row.state}`, row.state)}
    </span>
  );
}

function CanonicalPill({ row }: { row: BoardRow }) {
  const { t } = useTranslation();
  const cs = canonicalStateOf(row);
  if (cs === 'done') return null;
  const tone = CANONICAL_TONE[cs];
  return (
    <span
      data-testid={`canonical-state-${row.id}`}
      data-canonical-state={cs}
      className={cn('inline-flex shrink-0 items-center gap-1.5 rounded-md px-2 py-0.5 text-[11px] font-semibold ring-1 ring-inset', tone.pill)}
    >
      <span className={cn('h-1.5 w-1.5 rounded-full', tone.dot)} aria-hidden="true" />
      {t(`globalTasks.canonical.${cs}`)}
    </span>
  );
}

function ConfigDriftBanner({ status, onReloaded }: { status: SystemStatus | null; onReloaded: () => void }) {
  const { t } = useTranslation();
  const [reloading, setReloading] = useState(false);
  const [msg, setMsg] = useState('');
  if (!status) return null;
  const applied = status.appliedConfigHash ?? status.applied_config_hash ?? '';
  const saved = status.savedConfigHash ?? status.saved_config_hash ?? '';
  const drift = Boolean(status.configDrift ?? status.config_drift ?? (applied && saved && applied !== saved));
  if (!drift && !applied && !saved) return null;

  const handleReload = async () => {
    setReloading(true);
    setMsg('');
    try {
      await reloadBridgeConfig();
      setMsg(t('globalTasks.configReloaded'));
      onReloaded();
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    } finally {
      setReloading(false);
    }
  };

  if (!drift) {
    return (
      <div
        role="status"
        data-testid="config-sync-pill"
        className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-hairline bg-surface-sunken/40 px-4 py-2 text-xs text-ink-soft"
      >
        <span className="flex items-center gap-2">
          <span className="h-2 w-2 rounded-full bg-emerald-500" aria-hidden="true" />
          {t('globalTasks.configInSync')}
        </span>
        <span className="font-mono text-[11px] text-ink-mute">
          {applied.slice(0, 8)}
        </span>
      </div>
    );
  }

  return (
    <div
      role="status"
      data-testid="config-drift-banner"
      className="flex flex-wrap items-center justify-between gap-3 rounded-card border border-amber-500/35 bg-amber-500/10 px-4 py-3 text-xs text-amber-900 dark:text-amber-200"
    >
      <div className="min-w-0 flex-1 space-y-0.5">
        <p className="font-semibold">{t('globalTasks.configDriftTitle')}</p>
        <p className="text-[11px] opacity-85">
          {t('globalTasks.configDriftDetail', {
            saved: saved ? saved.slice(0, 8) : '—',
            applied: applied ? applied.slice(0, 8) : '—',
          })}
          {msg ? ` · ${msg}` : ''}
        </p>
      </div>
      <button
        type="button"
        disabled={reloading}
        onClick={handleReload}
        data-testid="config-drift-reload"
        className={cn(
          'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-control bg-amber-600 px-3 text-xs font-semibold text-white hover:bg-amber-700 disabled:opacity-60',
          pressable,
        )}
      >
        <RefreshCw size={12} className={cn(reloading && 'animate-spin')} />
        {t('globalTasks.configApplyNow')}
      </button>
    </div>
  );
}

function BoardLink({ row }: { row: BoardRow }) {
  const { t } = useTranslation();
  const link = rowLink(row);
  const style = cn('inline-flex min-h-8 items-center gap-1 rounded-control px-2 text-xs font-medium text-accent-text hover:bg-accent-wash', pressable);
  if (link) return (
    <a href={link} target="_blank" rel="noreferrer" data-testid={`board-link-${row.id}`} className={style}>
      {t(row.post ? 'globalTasks.openPost' : row.card ? 'globalTasks.openCard' : 'globalTasks.openChannel')}<ExternalLink size={12} />
    </a>
  );
  return row.chat?.startsWith('dsh:') ? (
    <button type="button" onClick={openDesktopChannels} className={style}>
      {t('globalTasks.openChannel')}<MessagesSquare size={12} />
    </button>
  ) : null;
}

function Owner({ row }: { row: BoardRow }) {
  const { t } = useTranslation();
  return (
    <span className="inline-flex min-w-0 items-center gap-1">
      <UserRound size={13} className="shrink-0" aria-hidden="true" />
      <span>{t('globalTasks.colWho')} {row.goal_owner || row.who || t('globalTasks.unassigned')}</span>
    </span>
  );
}

function Dependencies({ row, byID }: { row: BoardRow; byID: Map<number, BoardRow> }) {
  const { t } = useTranslation();
  // Group dependencies repeat its own child list. Those edges are already drawn below it.
  const deps = row.depends_on?.filter((id) => !row.goal_steps?.includes(id));
  if (!deps?.length) return null;
  return (
    <span className="flex items-start gap-1 text-xs text-ink-soft">
      <CornerDownRight size={13} className="mt-0.5 shrink-0" aria-hidden="true" />
      {t('globalTasks.dependsOn', { ids: deps.map((id) => byID.get(id)?.name || `#${id}`).join(', ') })}
    </span>
  );
}

function StepFlow({ tree, selected, onSelect, byID }: {
  tree: Step; selected: number; onSelect: (id: number) => void; byID: Map<number, BoardRow>;
}) {
  const { t } = useTranslation();
  // Only call siblings parallel branches if they share the same prerequisites.
  // This describes the plan, not whether the scheduler has started them.
  const branches = new Map<string, Step[]>();
  for (const child of tree.children) {
    const deps = child.row.depends_on ?? [];
    // Archiving a prerequisite clears depends_on but leaves the step on hold.
    const separate = child.row.goal || ['on_hold', 'paused', 'waiting', 'stuck'].includes(child.row.state);
    const key = separate ? `step-${child.row.id}` : [...deps].sort().join(',');
    const branch = branches.get(key) ?? [];
    branch.push(child);
    branches.set(key, branch);
  }
  return (
    <ul className="ml-3 border-l border-hairline-strong pl-3">
      {[...branches.values()].map((branch) => (
        <li key={branch[0].row.id}>
          {branch.length > 1 && (
            <div className="flex items-center gap-1.5 py-1.5 text-xs font-medium text-ink-soft">
              <GitFork size={14} aria-hidden="true" />{t('globalTasks.parallel')}
            </div>
          )}
          {branch.map(({ row, children, reference }) => {
            const Icon = reference ? CornerDownRight : row.state === 'done' ? CircleCheck : row.state === 'stuck' ? CircleAlert : row.goal ? GitBranch : Circle;
            return (
              <div key={row.id} data-testid={`${reference ? 'step-ref' : row.goal ? 'goal' : 'board-row'}-${row.id}`} className="relative py-0.5">
                <span aria-hidden="true" className="absolute -left-3 top-5 w-3 border-t border-hairline-strong" />
                <button type="button" aria-pressed={row.id === selected} onClick={() => onSelect(row.id)}
                  className={cn('flex w-full items-start gap-2 rounded-control p-2 text-left text-[13px] text-ink hover:bg-hairline/60', pressable, selected === row.id && 'bg-hairline')}>
                  <Icon size={15} className={cn('mt-0.5 shrink-0', row.state === 'stuck' ? 'text-red-600' : 'text-ink-soft')} aria-hidden="true" />
                  <span className="min-w-0 space-y-1">
                    <span className="block font-medium">{taskLabel(row)}</span>
                    <span className="flex flex-wrap items-center gap-1.5 text-xs text-ink-mute">
                      <StateBadge row={row} />{row.chat !== tree.row.chat && channelLabel(row)}
                    </span>
                    {!reference && <Dependencies row={row} byID={byID} />}
                  </span>
                </button>
                {children.length > 0 && <StepFlow tree={{ row, children }} selected={selected} onSelect={onSelect} byID={byID} />}
              </div>
            );
          })}
        </li>
      ))}
    </ul>
  );
}

function hasEvidence(row: BoardRow) {
  return row.evidence?.length || row.remaining || row.review_rejected || row.review_accepted_at || row.pr_url;
}

function StepEvidence({ row }: { row: BoardRow }) {
  const { t } = useTranslation();
  return (
    <section className="space-y-1 border-t border-hairline pt-3">
      <h5 className="font-medium text-ink">{t('globalTasks.evidence')}</h5>
      {!hasEvidence(row) && <p className="text-ink-mute">{t('globalTasks.noEvidence')}</p>}
      {row.evidence?.map(({ name, proof }, index) => (
        <p key={index} className="whitespace-pre-wrap"><strong>{name}</strong> · {proof}</p>
      ))}
      {row.remaining && <p className="whitespace-pre-wrap">{t('globalTasks.remaining')} · {row.remaining}</p>}
      {row.review_rejected && <p className="whitespace-pre-wrap">{t('globalTasks.rejected')} · {row.review_rejected}</p>}
      {row.review_accepted_at && <p>{t('globalTasks.acceptedAt')} · {formatTime(row.review_accepted_at)}</p>}
      {row.pr_url && (
        <p>{t('globalTasks.pr')} · <a className="text-accent-text underline" href={row.pr_url} target="_blank" rel="noreferrer">{row.pr_url}</a></p>
      )}
    </section>
  );
}

function ItemActions({ row, onMutated }: { row: BoardRow; onMutated: () => void }) {
  const { t } = useTranslation();
  const targetRole = row.dispatcher || row.who || '';
  const [busy, setBusy] = useState<'stop' | 'reset' | 'model' | null>(null);
  const [feedback, setFeedback] = useState('');
  const [modelOpen, setModelOpen] = useState(false);
  const [models, setModels] = useState<string[]>([]);
  const [currentModel, setCurrentModel] = useState('');

  if (!targetRole || row.state === 'done') return null;

  const handleStop = async () => {
    setBusy('stop');
    setFeedback('');
    try {
      await stopProjectAtomic(targetRole, { pause_watch: true });
      setFeedback(t('globalTasks.stoppedWithWatchPaused', { project: targetRole }));
      onMutated();
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  };

  const handleReset = async () => {
    setBusy('reset');
    setFeedback('');
    try {
      await resetRoleStuck(targetRole);
      setFeedback(t('globalTasks.resetStuckDone', { project: targetRole }));
      onMutated();
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  };

  const handleToggleModel = async () => {
    if (modelOpen) {
      setModelOpen(false);
      return;
    }
    setModelOpen(true);
    setBusy('model');
    try {
      const res = await listModels(targetRole);
      setModels(res.models ?? []);
      setCurrentModel(res.current ?? '');
    } catch {
      setModels([]);
    } finally {
      setBusy(null);
    }
  };

  const handlePickModel = async (chosen: string) => {
    if (!chosen || chosen === currentModel) {
      setModelOpen(false);
      return;
    }
    setBusy('model');
    setFeedback('');
    try {
      await setModel(targetRole, chosen);
      setCurrentModel(chosen);
      setModelOpen(false);
      setFeedback(t('globalTasks.modelSwitched', { project: targetRole, model: chosen }));
      onMutated();
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  };

  const btnStyle = cn(
    'inline-flex h-7 items-center gap-1 rounded-control px-2 text-[11px] font-medium ring-1 ring-inset ring-hairline text-ink-soft hover:bg-surface-sunken hover:text-ink disabled:opacity-50',
    pressable,
  );

  return (
    <div className="flex flex-wrap items-center gap-1.5" data-testid={`task-actions-${row.id}`}>
      <button
        type="button"
        disabled={busy !== null}
        onClick={handleStop}
        data-testid={`action-stop-${row.id}`}
        className={cn(btnStyle, 'hover:text-red-600 hover:ring-red-500/40')}
        title={t('globalTasks.actionStopHint')}
      >
        <Square size={11} />
        {t('globalTasks.actionStop')}
      </button>
      <div className="relative">
        <button
          type="button"
          disabled={busy !== null}
          onClick={handleToggleModel}
          data-testid={`action-model-${row.id}`}
          className={btnStyle}
        >
          <Cpu size={11} />
          {t('globalTasks.actionSwitchModel')}
        </button>
        {modelOpen && (
          <div
            data-testid={`action-model-menu-${row.id}`}
            className="absolute right-0 top-full z-20 mt-1 min-w-44 rounded-control border border-hairline bg-surface p-1.5 shadow-ui-2"
          >
            {models.length === 0 ? (
              <p className="px-2 py-1 text-[11px] text-ink-mute">{t('globalTasks.noModelsAvailable')}</p>
            ) : (
              models.map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => handlePickModel(m)}
                  className={cn(
                    'flex w-full items-center justify-between rounded px-2 py-1 text-left text-xs hover:bg-surface-sunken',
                    m === currentModel ? 'font-semibold text-accent-text' : 'text-ink',
                  )}
                >
                  <span className="truncate">{m}</span>
                </button>
              ))
            )}
          </div>
        )}
      </div>
      <button
        type="button"
        disabled={busy !== null}
        onClick={handleReset}
        data-testid={`action-reset-${row.id}`}
        className={btnStyle}
        title={t('globalTasks.actionResetStuckHint')}
      >
        <RotateCcw size={11} />
        {t('globalTasks.actionResetStuck')}
      </button>
      {feedback && (
        <span className="text-[11px] text-accent-text" role="status" data-testid={`action-feedback-${row.id}`}>
          {feedback}
        </span>
      )}
    </div>
  );
}

function Item({ item, byID, onMutated }: { item: BoardItem; byID: Map<number, BoardRow>; onMutated: () => void }) {
  const { t } = useTranslation();
  const { tree, members, summary, complete, total, missing } = item;
  const { row } = tree;
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState<number>();
  const attention = summary.state === 'waiting' || summary.state === 'stuck';
  const detail = members.find((member) => member.id === selected) ?? (summary.state === 'running' ? row : summary);
  // Waiting carries the user's question in note. Stuck and running often carry
  // just an age there, while status contains the actual blocker or update.
  const text = summary.state === 'waiting' ? summary.note || summary.status : summary.status || summary.note;
  const checkpoint = checkpointOf(summary);
  const elapsedLabel = formatElapsed(elapsedSecondsOf(summary) ?? elapsedSecondsOf(row));
  const hasPricedCost = typeof row.cost_usd === 'number' && !row.unpriced;
  const costLabel = hasPricedCost ? `$${(row.cost_usd as number).toFixed(2)}` : t('globalTasks.unpriced');
  const hasFlow = tree.children.length > 0;

  return (
    <article className="py-4 [overflow-wrap:anywhere]" data-testid={`${row.goal ? 'goal' : 'board-row'}-${row.id}`}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="min-w-0 flex-1 basis-72 space-y-1.5">
          <div className="flex flex-wrap items-start gap-2">
            <CanonicalPill row={summary} />
            <StateBadge row={summary} />
            <h3 className="min-w-0 flex-1 text-[15px] font-semibold leading-5 text-ink">{taskLabel(row)}</h3>
          </div>
          {(summary !== row || (text && text !== row.name) || (checkpoint && checkpoint !== row.name)) && (
            <p
              data-testid={`checkpoint-${row.id}`}
              className={cn('truncate text-sm leading-5', attention ? 'text-ink' : 'text-ink-soft')}
            >
              {summary !== row && <span className="font-medium">{taskLabel(summary)} </span>}
              {summary.checkpoint || (text && text !== summary.name ? text : checkpoint !== summary.name ? checkpoint : '')}
            </p>
          )}
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-ink-soft">
            <Owner row={row} />
            {row.chat && <span className="text-ink-mute">{channelLabel(row)}</span>}
            {elapsedLabel && (
              <span className="inline-flex items-center gap-1 tabular-nums text-ink-mute" data-testid={`elapsed-${row.id}`}>
                <Clock size={12} aria-hidden="true" />
                {elapsedLabel}
              </span>
            )}
            <span
              data-testid={`cost-${row.id}`}
              className={cn(
                'inline-flex items-center rounded px-1.5 py-0.5 text-[11px] font-medium tabular-nums',
                hasPricedCost
                  ? 'bg-surface-sunken text-ink'
                  : 'bg-surface-sunken text-ink-mute ring-1 ring-inset ring-hairline',
              )}
            >
              {costLabel}
            </span>
            {row.goal && total > 0 && (
              <span className="inline-flex items-center gap-2 tabular-nums">
                <span aria-hidden="true" className="h-1.5 w-14 overflow-hidden rounded-full bg-hairline">
                  <span className="block h-full bg-accent-text" style={{ width: `${complete / total * 100}%` }} />
                </span>
                {t('globalTasks.goalProgress', { complete, total })}
              </span>
            )}
            {missing > 0 && <span>{t('globalTasks.unavailable', { count: missing })}</span>}
          </div>
          <Dependencies row={row} byID={byID} />
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <ItemActions row={row} onMutated={onMutated} />
          <BoardLink row={row} />
          {(hasFlow || (row.what && row.what !== row.name) || row.status || row.note || hasEvidence(row)) && (
            <button type="button" data-testid={`flow-toggle-${row.id}`} onClick={() => setOpen(!open)} aria-expanded={open}
              className={cn('inline-flex h-8 items-center gap-1 rounded-control px-2 text-xs font-medium text-ink-soft hover:bg-surface-sunken', pressable)}>
              {t(hasFlow ? 'globalTasks.flow' : 'globalTasks.detail')}
              <ChevronDown size={14} className={cn('transition-transform', open && 'rotate-180')} />
            </button>
          )}
        </div>
      </div>
      {open && (
        <div className={cn('mt-3 grid overflow-hidden rounded-card border border-hairline', hasFlow && 'md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]')}>
          {hasFlow && (
            <div className="max-h-72 overflow-auto bg-surface-sunken p-3 md:max-h-[28rem]">
              <button type="button" aria-pressed={detail === row} onClick={() => setSelected(row.id)}
                className={cn('flex w-full items-center gap-2 rounded-control p-2 text-left text-sm font-semibold text-ink hover:bg-hairline/60', pressable, detail === row && 'bg-hairline')}>
                <ListChecks size={15} />{t('globalTasks.summary')}
              </button>
              <StepFlow tree={tree} selected={detail.id} onSelect={setSelected} byID={byID} />
            </div>
          )}
          <div className="min-w-0 space-y-3 p-4 text-sm leading-6 text-ink-soft md:p-5" data-testid={`detail-${row.id}`}>
            <h4 className="font-semibold text-ink">{taskLabel(detail)}</h4>
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <CanonicalPill row={detail === row ? summary : detail} />
              <StateBadge row={detail === row ? summary : detail} /><Owner row={detail} />
              {detail !== row && <BoardLink row={detail} />}
            </div>
            {detail.what && detail.what !== detail.name && <p className="whitespace-pre-wrap">{detail.what}</p>}
            {detail.status && detail.status !== detail.name && detail.status !== detail.review_rejected && <p className="whitespace-pre-wrap font-medium text-ink">{detail.status}</p>}
            {detail.note && detail.note !== detail.status && !(detail.review_rejected && detail.note.includes(detail.review_rejected)) && <p className="whitespace-pre-wrap">{detail.note}</p>}
            {detail !== row && <Dependencies row={detail} byID={byID} />}
            <StepEvidence row={detail} />
          </div>
        </div>
      )}
    </article>
  );
}

export default function GlobalTasks() {
  const { t } = useTranslation();
  const [rows, setRows] = useState<BoardRow[]>([]);
  const [timers, setTimers] = useState<TimerJob[]>([]);
  const [sysStatus, setSysStatus] = useState<SystemStatus | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [channel, setChannel] = useState('all');
  const [state, setState] = useState('all');
  const [canonicalFilter, setCanonicalFilter] = useState<'all' | ActiveCanonicalState>('all');
  const [removing, setRemoving] = useState<string>();
  const inFlight = useRef(false);

  const loadConfigStatus = useCallback(() => {
    void getStatus()
      .then((s) => setSysStatus(s && typeof s === 'object' ? s : null))
      .catch(() => {});
  }, []);

  useEffect(() => {
    loadConfigStatus();
  }, [loadConfigStatus]);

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

  const { items, byID } = useMemo(() => boardItems(rows), [rows]);
  const byChannel = items.filter((item) => channel === 'all' || item.members.some((row) => row.chat === channel));
  // Use the same state for the badge, count and filter. A finished step
  // must never put a blocked item in the completed filter.
  const counts: Record<string, number> = {};
  const canonicalCounts: Record<ActiveCanonicalState, number> = {
    needs_you: 0,
    blocked: 0,
    in_review: 0,
    running: 0,
  };
  for (const { summary } of byChannel) {
    counts[summary.state] = (counts[summary.state] ?? 0) + 1;
    const cs = canonicalStateOf(summary);
    if (cs !== 'done') canonicalCounts[cs] += 1;
  }
  const shown = byChannel.filter((item) => {
    if (canonicalFilter !== 'all' && canonicalStateOf(item.summary) !== canonicalFilter) return false;
    if (state !== 'all' && item.summary.state !== state) return false;
    return true;
  });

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

  const stateChips = ['all', ...BOARD_STATES.filter((s) => counts[s] || state === s)];

  return (
    <div className="space-y-6 animate-fade-in">
      <PageHeader
        icon={ListChecks}
        title={t('globalTasks.title')}
        description={t('globalTasks.subtitle')}
        actions={
          <button type="button" onClick={() => window.dispatchEvent(new Event('cc:refresh'))} disabled={refreshing}
            className={cn('inline-flex h-9 items-center gap-2 rounded-control bg-surface px-3 text-sm font-medium text-ink-soft shadow-ui-1 hover:bg-surface-sunken hover:text-ink disabled:opacity-60', pressable)}>
            <RefreshCw size={14} className={cn(refreshing && 'animate-spin motion-reduce:animate-none')} />{failed ? t('common.retry') : t('common.refresh', '刷新')}
          </button>
        }
      />

      <ConfigDriftBanner status={sysStatus} onReloaded={loadConfigStatus} />

      <NextReview />

      <section aria-labelledby="global-board-title" className="rounded-card bg-surface p-5 shadow-ui-1">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 id="global-board-title" className="flex items-center gap-2 text-[15px] font-semibold text-ink">
              <ListChecks size={16} className="text-accent-text" />{t('globalTasks.boardTitle')}
              <span className="text-xs font-normal tabular-nums text-ink-mute">{byChannel.length}</span>
            </h2>
            <p className="mt-0.5 text-xs text-ink-mute">{t('globalTasks.boardHint')}</p>
          </div>
          <label className="flex max-w-full items-center gap-2 text-xs text-ink-soft">
            <Hash size={13} aria-hidden="true" />
            <span className="sr-only">{t('globalTasks.channel')}</span>
            <select value={channel} onChange={(e) => setChannel(e.target.value)} data-testid="board-channel-filter"
              className={cn('h-8 min-w-0 rounded-control bg-surface-sunken px-2 text-xs text-ink ring-1 ring-hairline hover:ring-hairline-strong', pressable, 'active:scale-100')}>
              <option value="all">{t('globalTasks.allChannels')}</option>
              {channels.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            </select>
          </label>
        </div>

        {/* 4-State Canonical Overview Strip */}
        <div className="mb-3 grid grid-cols-2 gap-2 sm:grid-cols-4" data-testid="board-4state-bar">
          {CANONICAL_STATES.map((cs) => {
            const active = canonicalFilter === cs;
            const tone = CANONICAL_TONE[cs];
            return (
              <button
                key={cs}
                type="button"
                aria-pressed={active}
                data-testid={`board-4state-${cs}`}
                onClick={() => {
                  setCanonicalFilter((prev) => (prev === cs ? 'all' : cs));
                  setState('all');
                }}
                className={cn(
                  'flex items-center justify-between rounded-control px-3 py-2 text-left text-xs font-medium ring-1 ring-inset transition-colors',
                  pressable,
                  active
                    ? 'bg-ink text-canvas ring-ink'
                    : 'bg-surface-sunken/70 text-ink-soft ring-hairline hover:bg-surface-sunken hover:text-ink',
                )}
              >
                <span className="flex items-center gap-1.5">
                  <span className={cn('h-2 w-2 rounded-full', active ? 'bg-canvas' : tone.dot)} aria-hidden="true" />
                  <span>{t(`globalTasks.canonical.${cs}`)}</span>
                </span>
                <span className="text-sm font-semibold tabular-nums">{canonicalCounts[cs]}</span>
              </button>
            );
          })}
        </div>

        <div className="-mx-1 mb-3 flex gap-1 overflow-x-auto px-1 pb-1" role="tablist" aria-label={t('globalTasks.state')}>
          {stateChips.map((key) => (
            <button key={key} type="button" role="tab" aria-selected={state === key && canonicalFilter === 'all'} onClick={() => { setState(key); setCanonicalFilter('all'); }} data-testid={`board-state-${key}`}
              className={cn('flex h-8 shrink-0 items-center gap-1.5 rounded-pill px-3 text-[12px] font-medium', pressable,
                state === key && canonicalFilter === 'all' ? 'bg-ink text-canvas shadow-ui-1' : 'bg-surface-sunken text-ink-soft hover:bg-hairline hover:text-ink')}>
              {key === 'all' ? t('globalTasks.allStates') : t(`globalTasks.states.${key}`, key)}
              <span className={cn('tabular-nums', state === key && canonicalFilter === 'all' ? 'opacity-70' : 'text-ink-mute')}>{key === 'all' ? byChannel.length : counts[key] ?? 0}</span>
            </button>
          ))}
        </div>

        {failed && rows.length > 0 && <p role="alert" className="pb-3 text-sm text-red-600">{t('globalTasks.loadError')}</p>}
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
          <div className="divide-y divide-hairline border-t border-hairline" data-testid="global-board">
            {shown.map((item) => <Item key={item.tree.row.id} item={item} byID={byID} onMutated={refresh} />)}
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
