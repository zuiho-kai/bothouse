import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Archive, ArrowRight, ChevronDown, ChevronRight, Inbox, RotateCw, ShieldAlert, X } from 'lucide-react';
import { Badge, Button, EmptyState, LoadingState, PageHeader, Textarea } from '@/components/ui';
import {
  answerInbox,
  listInbox,
  markInboxSeen,
  type InboxDecisionCategory,
  type InboxItem,
  type InboxProgressItem,
} from '@/api/inbox';
import { archiveInbox, switchProjectAccountHome } from '@/api/uxActions';
import { ApiError } from '@/api/client';
import { OpenChannels } from '@/components/OpenChannels';
import { isAbsoluteHttpUrl } from '@/lib/cloudWebFormValidation';
import { cn, formatTime } from '@/lib/utils';
import { inboxTexts, type InboxTexts } from './texts';

/**
 * Needs You decision inbox:
 * - Surfaces only 4 human-decision categories: approval / review / rate_limit / budget.
 * - Running progress stays in a separate single-row in-place strip with automatic stale detection.
 * - Unhandled items cannot be bulk-cleared; each item is handled or archived explicitly inside an
 *   in-place slide-over side drawer without navigating away from the current workspace.
 * - Supports Cmd/Ctrl+Shift+U to jump directly to the next unhandled Needs You item.
 */

export const NEEDS_YOU_CATEGORIES: readonly Exclude<InboxDecisionCategory, 'result'>[] = [
  'approval',
  'review',
  'rate_limit',
  'budget',
] as const;

export function resolveDecisionCategory(item: InboxItem): InboxDecisionCategory {
  if (item.decision_category) return item.decision_category;
  if (item.kind === 'result') return 'result';
  const text = `${item.title} ${item.text}`.toLowerCase();
  if (text.includes('rate limit') || text.includes('429') || text.includes('cooling') || text.includes('限流') || text.includes('冷却')) {
    return 'rate_limit';
  }
  if (text.includes('budget') || text.includes('spend cap') || text.includes('spend limit') || text.includes('预算') || text.includes('额度上限')) {
    return 'budget';
  }
  if (text.includes('review') || text.includes('复审') || text.includes('验收')) {
    return 'review';
  }
  return 'approval';
}

const kindLabel = (T: InboxTexts, kind: InboxItem['kind']) => ({
  ask: T.kindAsk, permission: T.kindPermission, question: T.kindQuestion,
  result: T.kindResult, exception: T.kindException,
})[kind];

const categoryLabel = (T: InboxTexts, cat: InboxDecisionCategory) => ({
  approval: T.catApproval,
  review: T.catReview,
  rate_limit: T.catRateLimit,
  budget: T.catBudget,
  result: T.kindResult,
})[cat];

const isReadOnly = (item: InboxItem) => item.kind === 'result' || item.kind === 'exception';

// Focus suppression: only mark seen / suppress popups when the inbox frame is actually visible and active.
function inboxVisible(): boolean {
  try {
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return false;
    const frame = window.frameElement as HTMLElement | null;
    return !frame || !frame.classList.contains('bhDesktopFrameHidden');
  } catch {
    return true;
  }
}

const kindVariant = (kind: InboxItem['kind']) => kind === 'result' ? 'success' : kind === 'exception' ? 'danger' : kind === 'permission' ? 'warning' : 'info';

const categoryVariant = (cat: InboxDecisionCategory) =>
  cat === 'rate_limit' || cat === 'budget' ? 'danger' : cat === 'review' ? 'info' : cat === 'result' ? 'success' : 'warning';

function taskLink(value?: string): string {
  if (!value) return '';
  try {
    const url = new URL(value, window.location.origin).href;
    return isAbsoluteHttpUrl(url) ? url : '';
  } catch {
    return '';
  }
}

function Detail({ item, T, onDone }: { item: InboxItem; T: InboxTexts; onDone: (gone: boolean) => void }) {
  const [answer, setAnswer] = useState('');
  const [busy, setBusy] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [err, setErr] = useState('');
  const readOnly = isReadOnly(item);
  const link = taskLink(item.task_url);
  const cat = resolveDecisionCategory(item);
  const send = async (body: { answer?: string; decision?: 'allow' | 'deny' }) => {
    if (readOnly || busy || conflict) return;
    setBusy(true);
    setErr('');
    try {
      await answerInbox(item.id, { ...body, question_index: item.question_index });
      onDone(true);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setConflict(true);
        setErr(T.gone);
        onDone(false);
      } else setErr(T.failed(e instanceof Error ? e.message : String(e)));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="space-y-4" data-testid="inbox-detail">
      <div className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
        <Badge variant={kindVariant(item.kind)}>{kindLabel(T, item.kind)}</Badge>
        {cat !== 'result' && <Badge variant={categoryVariant(cat)}>{categoryLabel(T, cat)}</Badge>}
        <span className="font-medium text-ink">{item.channel_name}</span>
        <span>{item.project}</span>
        {item.who && <span>{readOnly ? T.owner(item.who) : T.from(item.who)}</span>}
        {item.at && <time dateTime={item.at}>{formatTime(item.at)}</time>}
      </div>
      <pre className="max-h-[50vh] overflow-auto whitespace-pre-wrap break-words rounded-control bg-surface-sunken p-3 text-[13px] leading-6 text-ink">{!readOnly && item.question && !item.question.multiSelect ? item.title : item.text || item.title}</pre>
      {link && <a href={link} target="_blank" rel="noreferrer" className="text-sm text-accent-text hover:underline" data-testid="inbox-task-link">{T.openTask}{item.board_id ? ` #${item.board_id}` : ''}</a>}
      {!readOnly && (item.kind === 'permission' ? (
        <div className="flex gap-2">
          <Button disabled={busy || conflict} onClick={() => send({ decision: 'allow' })} data-testid="inbox-allow">{T.allow}</Button>
          <Button variant="secondary" disabled={busy || conflict} onClick={() => send({ decision: 'deny' })} data-testid="inbox-deny">{T.deny}</Button>
        </div>
      ) : (
        <div className="space-y-2">
          {item.question && !item.question.multiSelect && <div className="flex flex-wrap gap-2">
            {item.question.options?.map((option, i) => (
              <Button key={i} variant="secondary" disabled={busy || conflict} title={option.description}
                onClick={() => send({ answer: `askq:${item.question_index ?? 0}:${i + 1}` })}>{option.label}</Button>
            ))}
          </div>}
          <Textarea label={T.answerLabel} value={answer} placeholder={T.answerPlaceholder} rows={4} disabled={conflict} onChange={(e) => setAnswer(e.target.value)} data-testid="inbox-answer" />
          <Button disabled={busy || conflict || !answer.trim()} onClick={() => send({ answer: answer.trim() })} data-testid="inbox-send">{T.send}</Button>
        </div>
      ))}
      {err && <p className="text-sm text-red-700 dark:text-red-400">{err}</p>}
    </div>
  );
}

/** In-place slide-over side drawer so operators can approve/reply/archive without leaving the workspace. */
function InboxDrawer({
  open,
  title,
  onClose,
  closeLabel,
  footer,
  children,
}: {
  open: boolean;
  title: string;
  onClose: () => void;
  closeLabel: string;
  footer?: React.ReactNode;
  children: React.ReactNode;
}) {
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 flex justify-end" data-testid="inbox-drawer-backdrop">
      <div className="fixed inset-0 bg-ink/35 backdrop-blur-[2px]" onClick={onClose} aria-hidden="true" />
      <aside
        role="dialog"
        aria-modal="true"
        aria-label={title}
        data-testid="inbox-drawer"
        className="relative z-10 flex h-full w-full max-w-lg flex-col border-l border-hairline bg-surface shadow-ui-3"
      >
        <div className="flex items-center justify-between gap-3 border-b border-hairline px-5 py-4">
          <h3 className="min-w-0 truncate text-[15px] font-semibold tracking-tight text-ink">{title}</h3>
          <button
            type="button"
            onClick={onClose}
            aria-label={closeLabel}
            className="grid h-8 w-8 shrink-0 place-items-center rounded-control text-ink-mute transition-colors hover:bg-surface-sunken hover:text-ink"
          >
            <X size={16} />
          </button>
        </div>
        <div className="flex-1 overflow-y-auto px-5 py-4">{children}</div>
        {footer && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline bg-surface-sunken/40 px-5 py-3">
            {footer}
          </div>
        )}
      </aside>
    </div>
  );
}

export default function InboxPage() {
  const { i18n } = useTranslation();
  const T = inboxTexts(i18n.language);
  const [items, setItems] = useState<InboxItem[] | null>(null);
  const [progress, setProgress] = useState<InboxProgressItem[]>([]);
  const [error, setError] = useState('');
  const [open, setOpen] = useState<InboxItem | null>(null);
  const [answered, setAnswered] = useState('');
  const [showResults, setShowResults] = useState(false);
  const [categoryFilter, setCategoryFilter] = useState<'all' | Exclude<InboxDecisionCategory, 'result'>>('all');
  const [actionBusy, setActionBusy] = useState(false);
  const [actionMsg, setActionMsg] = useState('');
  const request = useRef(0);

  const pending = open && (items?.find(item => item.id === open.id) ?? (isReadOnly(open) ? open : null));
  const pendingCount = items?.filter(item => !isReadOnly(item)).length ?? 0;
  const actionItems = useMemo(() => items?.filter(item => item.kind !== 'result') ?? [], [items]);
  const resultItems = useMemo(() => items?.filter(item => item.kind === 'result') ?? [], [items]);

  const categoryCounts = useMemo(() => {
    const map: Record<Exclude<InboxDecisionCategory, 'result'>, number> = {
      approval: 0,
      review: 0,
      rate_limit: 0,
      budget: 0,
    };
    for (const item of actionItems) {
      const cat = resolveDecisionCategory(item);
      if (cat !== 'result') map[cat] += 1;
    }
    return map;
  }, [actionItems]);

  const filteredActionItems = useMemo(() => {
    if (categoryFilter === 'all') return actionItems;
    return actionItems.filter(item => resolveDecisionCategory(item) === categoryFilter);
  }, [actionItems, categoryFilter]);

  const openNextNeedsYou = useCallback(() => {
    if (actionItems.length === 0) return;
    setAnswered('');
    setActionMsg('');
    if (!open) {
      setOpen(actionItems[0]);
      return;
    }
    const idx = actionItems.findIndex(item => item.id === open.id);
    const next = actionItems[(idx + 1) % actionItems.length];
    if (next) setOpen(next);
  }, [actionItems, open]);

  const load = useCallback(async () => {
    const sequence = ++request.current;
    try {
      const r = await listInbox();
      if (sequence !== request.current) return;
      const next = r.items ?? [];
      setItems(next);
      setProgress(r.progress ?? []);
      setOpen(previous => previous && (next.find(item => item.id === previous.id) ?? previous));
      setError('');
      if (typeof r.badge_count === 'number' && r.badge_count > 0 && inboxVisible() && typeof markInboxSeen === 'function') {
        try {
          await markInboxSeen();
          window.parent?.postMessage({ type: 'bothouse:inbox-seen' }, window.location.origin);
        } catch {
          // next poll retries; the item stays in the list even when the mark could not be saved
        }
      }
    } catch (e) {
      if (sequence !== request.current) return;
      setError(e instanceof Error ? e.message : String(e));
      setItems((prev) => prev ?? []);
    }
  }, []);

  const openNextRef = useRef(openNextNeedsYou);
  openNextRef.current = openNextNeedsYou;

  useEffect(() => {
    load();
    const t = setInterval(load, 10_000);
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== window.location.origin) return;
      if (e.data?.type === 'bothouse:page-active') load();
      if (e.data?.type === 'bothouse:jump-next-needs-you') openNextRef.current();
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 'u') {
        e.preventDefault();
        openNextRef.current();
      }
    };
    window.addEventListener('message', onMessage);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      clearInterval(t);
      window.removeEventListener('message', onMessage);
      window.removeEventListener('keydown', onKeyDown);
      request.current += 1;
    };
  }, [load]);

  const done = (item: InboxItem, gone: boolean) => {
    if (gone) {
      const matches = (current: InboxItem) => current.id === item.id && current.question_index === item.question_index;
      setItems(previous => previous?.filter(current => !matches(current)) ?? []);
      if (item.kind !== 'permission') setAnswered(item.title);
      setOpen(previous => previous && matches(previous) ? null : previous);
    }
    load();
  };

  const handleArchiveItem = async (item: InboxItem) => {
    if (actionBusy || typeof archiveInbox !== 'function') return;
    setActionBusy(true);
    setActionMsg('');
    try {
      await archiveInbox(item.id);
      setItems(prev => prev?.filter(cur => cur.id !== item.id) ?? []);
      setOpen(prev => prev?.id === item.id ? null : prev);
      setAnswered(`${T.archived} · ${item.title}`);
    } catch (e) {
      setActionMsg(T.failed(e instanceof Error ? e.message : String(e)));
    } finally {
      setActionBusy(false);
    }
  };

  const handleSwitchBackup = async (item: InboxItem, home: string) => {
    if (actionBusy || typeof switchProjectAccountHome !== 'function') return;
    setActionBusy(true);
    setActionMsg('');
    try {
      await switchProjectAccountHome(item.project, home);
      setActionMsg(T.switchBackupDone);
      load();
    } catch (e) {
      setActionMsg(T.failed(e instanceof Error ? e.message : String(e)));
    } finally {
      setActionBusy(false);
    }
  };

  const renderRow = (it: InboxItem) => {
    const cat = resolveDecisionCategory(it);
    return (
      <li key={it.id}>
        <button
          type="button"
          onClick={() => { setAnswered(''); setActionMsg(''); setOpen(it); }}
          className={cn(
            'flex w-full items-start gap-3 rounded-card bg-surface-raised px-3 py-2.5 text-left ring-1 transition-colors hover:ring-accent-text/50',
            open?.id === it.id ? 'ring-accent-text' : 'ring-hairline',
          )}
          data-testid="inbox-row"
          data-id={it.id}
          data-category={cat}
        >
          <span className="mt-0.5 flex shrink-0 items-center gap-1.5">
            <Badge variant={kindVariant(it.kind)}>{kindLabel(T, it.kind)}</Badge>
            {cat !== 'result' && <Badge variant={categoryVariant(cat)}>{categoryLabel(T, cat)}</Badge>}
          </span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium text-ink">{it.title}</span>
            <span className="mt-0.5 block truncate text-xs text-ink-soft">
              <span className="font-medium text-ink">{it.channel_name}</span>
              {' · '}{it.project}{it.who ? ` · ${isReadOnly(it) ? T.owner(it.who) : T.from(it.who)}` : ''}
              {it.at && <> · <time dateTime={it.at}>{formatTime(it.at)}</time></>}
            </span>
          </span>
        </button>
      </li>
    );
  };

  const drawerFooter = pending ? (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {resolveDecisionCategory(pending) === 'rate_limit' && pending.backup_homes && pending.backup_homes.length > 0 && (
          <Button
            size="sm"
            disabled={actionBusy}
            onClick={() => handleSwitchBackup(pending, pending.backup_homes![0])}
            data-testid="inbox-switch-backup-btn"
          >
            {T.switchBackup}
          </Button>
        )}
        {actionMsg && <span className="text-xs text-ink-soft" role="status">{actionMsg}</span>}
      </div>
      {typeof archiveInbox === 'function' && (
        <Button
          size="sm"
          variant="secondary"
          disabled={actionBusy}
          onClick={() => handleArchiveItem(pending)}
          data-testid="inbox-archive-btn"
        >
          <Archive size={13} />{T.archive}
        </Button>
      )}
    </>
  ) : undefined;

  return (
    <div className="space-y-5">
      <PageHeader
        title={T.title}
        description={items?.length === 0 && !error ? undefined : T.subtitle}
        icon={Inbox}
        actions={
          <>
            {items?.length === 0 && !error && <OpenChannels />}
            {actionItems.length > 0 && (
              <Button
                variant="secondary"
                size="sm"
                onClick={openNextNeedsYou}
                title={T.shortcutHint}
                data-testid="inbox-next-btn"
              >
                <ArrowRight size={14} />{T.nextNeedsYou}
                <kbd className="ml-1 hidden rounded bg-surface-sunken px-1 py-0.5 text-[10px] font-mono text-ink-mute sm:inline">⌘⇧U</kbd>
              </Button>
            )}
            <Button variant="secondary" size="sm" onClick={load}><RotateCw size={14} />{T.refresh}</Button>
          </>
        }
      />

      {error && <p className="text-sm text-red-700 dark:text-red-400">{T.loadFailed}：{error}</p>}
      {answered && <p className="text-sm text-ink-soft" role="status">{answered.startsWith(T.archived) ? answered : `${T.answered} · ${answered}`}</p>}

      {progress.length > 0 && (
        <section
          aria-label={T.progressHeading}
          data-testid="inbox-progress-strip"
          className="rounded-card border border-hairline bg-surface-sunken/50 px-3.5 py-2.5 space-y-1.5"
        >
          <div className="text-[11px] font-medium text-ink-mute">{T.progressHeading}</div>
          <ul className="space-y-1">
            {progress.map((p) => (
              <li key={p.id} className="flex items-center gap-2 text-xs text-ink-soft" data-testid={`inbox-progress-${p.id}`}>
                <span className={cn('h-2 w-2 shrink-0 rounded-full', p.stale ? 'bg-amber-500' : 'bg-emerald-500')} aria-hidden="true" />
                <span className="shrink-0 font-medium text-ink">{p.title}</span>
                <span className="min-w-0 flex-1 truncate">{p.summary}</span>
                {p.stale && (
                  <span data-testid="inbox-progress-stale" className="shrink-0 rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 dark:text-amber-300">
                    {T.staleTag}
                  </span>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}

      {!!items?.length && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-sm text-ink-soft" data-testid="inbox-pending-count">{T.pending(pendingCount)}</p>
          {actionItems.length > 0 && (
            <p className="flex items-center gap-1.5 text-xs text-ink-mute" data-testid="inbox-no-clear-hint">
              <ShieldAlert size={13} aria-hidden="true" />
              {T.noBulkClearHint}
            </p>
          )}
        </div>
      )}

      {actionItems.length > 0 && (
        <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Needs You categories" data-testid="inbox-category-tabs">
          <button
            type="button"
            role="tab"
            aria-selected={categoryFilter === 'all'}
            data-testid="inbox-cat-all"
            onClick={() => setCategoryFilter('all')}
            className={cn(
              'inline-flex h-8 items-center gap-1.5 rounded-pill px-3 text-xs font-medium transition-colors',
              categoryFilter === 'all' ? 'bg-ink text-canvas' : 'bg-surface-sunken text-ink-soft hover:bg-hairline hover:text-ink',
            )}
          >
            {T.catAll}
            <span className="tabular-nums opacity-75">{actionItems.length}</span>
          </button>
          {NEEDS_YOU_CATEGORIES.map((cat) => (
            <button
              key={cat}
              type="button"
              role="tab"
              aria-selected={categoryFilter === cat}
              data-testid={`inbox-cat-${cat}`}
              onClick={() => setCategoryFilter(cat)}
              className={cn(
                'inline-flex h-8 items-center gap-1.5 rounded-pill px-3 text-xs font-medium transition-colors',
                categoryFilter === cat ? 'bg-ink text-canvas' : 'bg-surface-sunken text-ink-soft hover:bg-hairline hover:text-ink',
              )}
            >
              {categoryLabel(T, cat)}
              <span className="tabular-nums opacity-75">{categoryCounts[cat]}</span>
            </button>
          ))}
        </div>
      )}

      {items === null ? (
        <LoadingState />
      ) : items.length === 0 ? (
        !error && <div className="flex flex-col items-center pb-16">
          <EmptyState icon={Inbox} message={T.empty} hint={T.subtitle} className="pb-0" />
        </div>
      ) : (
        <>
          {filteredActionItems.length > 0 && <ul className="space-y-2" data-testid="inbox-list">{filteredActionItems.map(renderRow)}</ul>}
          {resultItems.length > 0 && (
            <section className="space-y-2" data-testid="inbox-results">
              <button
                type="button"
                onClick={() => setShowResults(visible => !visible)}
                aria-expanded={showResults}
                className="flex w-full items-center justify-between rounded-card bg-surface-raised px-3 py-2.5 text-left text-sm font-medium text-ink ring-1 ring-hairline transition-colors hover:ring-accent-text/50"
                data-testid="inbox-results-toggle"
              >
                <span>{T.resultsGroup(resultItems.length)}</span>
                <span className="flex items-center gap-1 text-xs text-ink-soft">
                  {showResults ? T.hideResults : T.showResults}
                  {showResults ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                </span>
              </button>
              {showResults && <ul className="space-y-2" data-testid="inbox-results-list">{resultItems.map(renderRow)}</ul>}
            </section>
          )}
        </>
      )}

      <InboxDrawer
        open={!!open}
        onClose={() => setOpen(null)}
        title={open?.title ?? ''}
        closeLabel={T.closeDrawer}
        footer={drawerFooter}
      >
        {pending ? <Detail key={JSON.stringify([pending.id, pending.kind, pending.question_index])} item={pending} T={T} onDone={gone => done(pending, gone)} /> : open && (
          <p className="text-sm text-ink-soft" role="status">{open.kind === 'permission' ? T.gone : T.answered}</p>
        )}
      </InboxDrawer>
    </div>
  );
}
