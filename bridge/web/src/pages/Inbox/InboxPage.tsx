import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Inbox, RotateCw } from 'lucide-react';
import { Badge, Button, EmptyState, LoadingState, Modal, PageHeader, Textarea } from '@/components/ui';
import { answerInbox, listInbox, type InboxItem } from '@/api/inbox';
import { ApiError } from '@/api/client';
import { OpenChannels } from '@/components/OpenChannels';
import { inboxTexts, type InboxTexts } from './texts';

/**
 * 收件箱: questions passed to the user and permission prompts of running turns, from every role and
 * chat, one row each with its channel. Opening a row shows the whole text; answering or approving
 * goes the same way as in the channel and the row leaves the list.
 */

const kindLabel = (T: InboxTexts, k: InboxItem['kind']) => (k === 'ask' ? T.kindAsk : k === 'permission' ? T.kindPermission : T.kindQuestion);

function Detail({ item, T, onDone }: { item: InboxItem; T: InboxTexts; onDone: (gone: boolean) => void }) {
  const [answer, setAnswer] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const send = async (body: { answer?: string; decision?: 'allow' | 'deny' }) => {
    setBusy(true);
    setErr('');
    try {
      await answerInbox(item.id, body);
      onDone(true);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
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
        <Badge variant={item.kind === 'permission' ? 'warning' : 'info'}>{kindLabel(T, item.kind)}</Badge>
        <span className="font-medium text-ink">{item.channel_name}</span>
        <span>{item.project}</span>
        {item.who && <span>{T.from(item.who)}</span>}
      </div>
      <pre className="max-h-[50vh] overflow-auto whitespace-pre-wrap break-words rounded-control bg-surface-sunken p-3 text-[13px] leading-6 text-ink">{item.question && !item.question.multiSelect ? item.title : item.text || item.title}</pre>
      {item.kind === 'permission' ? (
        <div className="flex gap-2">
          <Button disabled={busy} onClick={() => send({ decision: 'allow' })} data-testid="inbox-allow">{T.allow}</Button>
          <Button variant="secondary" disabled={busy} onClick={() => send({ decision: 'deny' })} data-testid="inbox-deny">{T.deny}</Button>
        </div>
      ) : (
        <div className="space-y-2">
          {item.question && !item.question.multiSelect && <div className="flex flex-wrap gap-2">
            {item.question.options?.map((option, i) => (
              <Button key={i} variant="secondary" disabled={busy} title={option.description}
                onClick={() => send({ answer: `askq:${item.question_index ?? 0}:${i + 1}` })}>{option.label}</Button>
            ))}
          </div>}
          <Textarea label={T.answerLabel} value={answer} placeholder={T.answerPlaceholder} rows={4} onChange={(e) => setAnswer(e.target.value)} data-testid="inbox-answer" />
          <Button disabled={busy || !answer.trim()} onClick={() => send({ answer: answer.trim() })} data-testid="inbox-send">{T.send}</Button>
        </div>
      )}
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

  const load = useCallback(async () => {
    try {
      const r = await listInbox();
      setItems(r.items ?? []);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setItems((prev) => prev ?? []);
    }
  }, []);

  useEffect(() => {
    load();
    const t = setInterval(load, 10_000);
    return () => clearInterval(t);
  }, [load]);

  const done = (gone: boolean) => {
    if (open && gone) {
      setItems((prev) => (prev ?? []).filter((x) => x.id !== open.id));
      if (open.kind !== 'permission') setAnswered(open.title);
    }
    if (gone) setOpen(null);
    load();
  };

  return (
    <div className="space-y-5">
      <PageHeader
        title={T.title}
        description={items?.length === 0 && !error ? undefined : T.subtitle}
        icon={Inbox}
        actions={<Button variant="secondary" size="sm" onClick={load}><RotateCw size={14} />{T.refresh}</Button>}
      />
      {error && <p className="text-sm text-red-700 dark:text-red-400">{T.loadFailed}：{error}</p>}
      {answered && <p className="text-sm text-ink-soft" role="status">{T.answered} · {answered}</p>}
      {items === null ? (
        <LoadingState />
      ) : items.length === 0 ? (
        !error && <div className="flex flex-col items-center pb-16">
          <EmptyState icon={Inbox} message={T.empty} hint={T.subtitle} className="pb-0" />
          <OpenChannels />
        </div>
      ) : (
        <ul className="space-y-2" data-testid="inbox-list">
          {items.map((it) => (
            <li key={it.id}>
              <button
                type="button"
                onClick={() => { setAnswered(''); setOpen(it); }}
                className="flex w-full items-start gap-3 rounded-card bg-surface-raised px-3 py-2.5 text-left ring-1 ring-hairline transition-colors hover:ring-accent-text/50"
                data-testid="inbox-row"
                data-id={it.id}
              >
                <span className="mt-0.5 shrink-0"><Badge variant={it.kind === 'permission' ? 'warning' : 'info'}>{kindLabel(T, it.kind)}</Badge></span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium text-ink">{it.title}</span>
                  <span className="mt-0.5 block truncate text-xs text-ink-soft">
                    <span className="font-medium text-ink">{it.channel_name}</span>
                    {' · '}{it.project}{it.who ? ` · ${T.from(it.who)}` : ''}
                  </span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <Modal open={!!open} onClose={() => setOpen(null)} title={open?.title ?? ''}>
        {open && <Detail key={open.id} item={open} T={T} onDone={done} />}
      </Modal>
    </div>
  );
}
