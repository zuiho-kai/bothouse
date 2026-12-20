import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Inbox, RotateCw } from 'lucide-react';
import { Badge, Button, EmptyState, LoadingState, Modal, PageHeader, Textarea } from '@/components/ui';
import { answerInbox, listInbox, markInboxSeen, type InboxItem } from '@/api/inbox';
import { ApiError } from '@/api/client';
import { OpenChannels } from '@/components/OpenChannels';
import { isAbsoluteHttpUrl } from '@/lib/cloudWebFormValidation';
import { formatTime } from '@/lib/utils';
import { inboxTexts, type InboxTexts } from './texts';

/**
 * 收件箱: questions passed to the user and permission prompts of running turns, from every role and
 * chat, one row each with its channel. Opening a row shows the whole text; answering or approving
 * goes the same way as in the channel and the row leaves the list.
 */

const kindLabel = (T: InboxTexts, kind: InboxItem['kind']) => ({
  ask: T.kindAsk, permission: T.kindPermission, question: T.kindQuestion,
  result: T.kindResult, exception: T.kindException,
})[kind];

const isReadOnly = (item: InboxItem) => item.kind === 'result' || item.kind === 'exception';

// The desktop rail keeps opened panels mounted but hidden; only mark items read while this page is on screen.
function inboxVisible(): boolean {
  try {
    const frame = window.frameElement as HTMLElement | null;
    return !frame || !frame.classList.contains('bhDesktopFrameHidden');
  } catch {
    return true;
  }
}

const kindVariant = (kind: InboxItem['kind']) => kind === 'result' ? 'success' : kind === 'exception' ? 'danger' : kind === 'permission' ? 'warning' : 'info';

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

export default function InboxPage() {
  const { i18n } = useTranslation();
  const T = inboxTexts(i18n.language);
  const [items, setItems] = useState<InboxItem[] | null>(null);
  const [error, setError] = useState('');
  const [open, setOpen] = useState<InboxItem | null>(null);
  const [answered, setAnswered] = useState('');
  const [showResults, setShowResults] = useState(false);
  const request = useRef(0);
  const pending = open && (items?.find(item => item.id === open.id) ?? (isReadOnly(open) ? open : null));
  const pendingCount = items?.filter(item => !isReadOnly(item)).length ?? 0;
  const actionItems = items?.filter(item => item.kind !== 'result') ?? [];
  const resultItems = items?.filter(item => item.kind === 'result') ?? [];

  const load = useCallback(async () => {
    const sequence = ++request.current;
    try {
      const r = await listInbox();
      if (sequence !== request.current) return;
      const next = r.items ?? [];
      setItems(next);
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

  useEffect(() => {
    load();
    const t = setInterval(load, 10_000);
    const onMessage = (e: MessageEvent) => {
      if (e.origin === window.location.origin && e.data?.type === 'bothouse:page-active') load();
    };
    window.addEventListener('message', onMessage);
    return () => {
      clearInterval(t);
      window.removeEventListener('message', onMessage);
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

  const renderRow = (it: InboxItem) => (
    <li key={it.id}>
      <button
        type="button"
        onClick={() => { setAnswered(''); setOpen(it); }}
        className="flex w-full items-start gap-3 rounded-card bg-surface-raised px-3 py-2.5 text-left ring-1 ring-hairline transition-colors hover:ring-accent-text/50"
        data-testid="inbox-row"
        data-id={it.id}
      >
        <span className="mt-0.5 shrink-0"><Badge variant={kindVariant(it.kind)}>{kindLabel(T, it.kind)}</Badge></span>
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

  return (
    <div className="space-y-5">
      <PageHeader
        title={T.title}
        description={items?.length === 0 && !error ? undefined : T.subtitle}
        icon={Inbox}
        actions={<>{items?.length === 0 && !error && <OpenChannels />}<Button variant="secondary" size="sm" onClick={load}><RotateCw size={14} />{T.refresh}</Button></>}
      />
      {error && <p className="text-sm text-red-700 dark:text-red-400">{T.loadFailed}：{error}</p>}
      {answered && <p className="text-sm text-ink-soft" role="status">{T.answered} · {answered}</p>}
      {!!items?.length && <p className="text-sm text-ink-soft" data-testid="inbox-pending-count">{T.pending(pendingCount)}</p>}
      {items === null ? (
        <LoadingState />
      ) : items.length === 0 ? (
        !error && <div className="flex flex-col items-center pb-16">
          <EmptyState icon={Inbox} message={T.empty} hint={T.subtitle} className="pb-0" />
          {/* Say what kind of thing arrives here and that chat lives elsewhere. */}
          <p className="mt-2 max-w-md text-center text-xs text-ink-mute" data-testid="inbox-empty-vs-chat">{T.emptyVsChat}</p>
        </div>
      ) : (
        <>
          {actionItems.length > 0 && <ul className="space-y-2" data-testid="inbox-list">{actionItems.map(renderRow)}</ul>}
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
      <Modal open={!!open} onClose={() => setOpen(null)} title={open?.title ?? ''}>
        {pending ? <Detail key={JSON.stringify([pending.id, pending.kind, pending.question_index])} item={pending} T={T} onDone={gone => done(pending, gone)} /> : open && (
          <p className="text-sm text-ink-soft" role="status">{open.kind === 'permission' ? T.gone : T.answered}</p>
        )}
      </Modal>
    </div>
  );
}
