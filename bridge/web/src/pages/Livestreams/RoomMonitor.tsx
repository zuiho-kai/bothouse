import { useState } from 'react';
import { ChevronDown, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { refreshLivestream, type MonitorInput } from '@/api/livestreams';
import type { LivestreamEntry, LivestreamStatus } from '@/api/modules';
import { Badge } from '@/components/ui';

function QueueItem({ entry, position }: { entry: LivestreamEntry; position?: number }) {
  const { t } = useTranslation();
  return (
    <li className="flex flex-wrap items-baseline gap-x-3 gap-y-1 py-2 text-sm">
      <span className="text-xs font-medium tabular-nums text-ink-soft">
        {position ?? t('livestreams.monitor.processing')}
      </span>
      {entry.kind !== 'chat' && <Badge variant="info">{t('livestreams.monitor.' + entry.kind)}</Badge>}
      {entry.viewer && <bdi className="break-all font-medium text-ink">{entry.viewer}</bdi>}
      <bdi className="min-w-0 flex-1 basis-40 break-words text-ink-soft">{entry.text}</bdi>
      {entry.count > 1 && <span className="text-xs tabular-nums text-ink">×{entry.count}</span>}
    </li>
  );
}

function Activity({ status }: { status: LivestreamStatus }) {
  const { t, i18n } = useTranslation();
  const [priorityOnly, setPriorityOnly] = useState(false);
  const pending = status.pending ?? [];
  const last = status.last_event && new Date(status.last_event);
  const show = (entry: LivestreamEntry) => !priorityOnly || entry.kind !== 'chat';
  return (
    <div className="col-span-full min-w-0">
      <dl className="flex flex-wrap gap-x-5 gap-y-2 text-sm tabular-nums">
        {(['received', 'replied', 'failed', 'merged', 'dropped'] as const).map(key => (
          <div key={key} className="flex gap-1.5">
            <dt className="text-ink-soft">{t('livestreams.monitor.' + key)}</dt>
            <dd className={key === 'failed' && status.failed ? 'font-semibold text-red-700 dark:text-red-400' : 'font-medium text-ink'}>
              {status[key].toLocaleString(i18n.language)}
            </dd>
          </div>
        ))}
        <div className="flex flex-wrap gap-x-1.5">
          <dt className="text-ink-soft">{t('livestreams.monitor.last')}</dt>
          <dd className="text-ink">{last ? <time dateTime={last.toISOString()} title={last.toLocaleString(i18n.language)}>{last.toLocaleTimeString(i18n.language)}</time> : '—'}</dd>
        </div>
      </dl>
      {status.last_admission && <p className="mt-1 text-xs text-ink-soft">
        {t('livestreams.outcomes.last')} · {t('livestreams.outcomes.' + status.last_admission)}
      </p>}
      {!!status.deliveries?.length && <details className="group mt-2">
        <summary className="flex min-h-10 cursor-pointer list-none flex-wrap items-center gap-2 text-sm font-medium text-ink hover:text-accent-text [&::-webkit-details-marker]:hidden">
          <ChevronDown size={16} aria-hidden="true" className="group-open:rotate-180" />
          {t('livestreams.outcomes.title')}
          <Badge>{t('livestreams.outcomes.' + status.deliveries[0].state)}</Badge>
        </summary>
        <ol className="max-h-72 divide-y divide-hairline overflow-auto rounded-control bg-surface-sunken px-3">
          {status.deliveries.map(({ id, message, pet, at, state }) => (
            <li key={id} className="flex flex-wrap items-baseline gap-x-3 gap-y-1 py-2 text-sm">
              <time className="text-xs tabular-nums text-ink-soft">{new Date(at).toLocaleTimeString(i18n.language)}</time>
              <bdi className="break-all font-medium">{message.viewer}</bdi>
              <bdi className="min-w-0 flex-1 basis-40 break-words text-ink-soft">{message.text}</bdi>
              {pet && <bdi className="break-all">{pet}</bdi>}
              <Badge variant={state === 'played' ? 'success' : state.endsWith('Error') ? 'danger' : 'default'}>
                {t('livestreams.outcomes.' + state)}
              </Badge>
            </li>
          ))}
        </ol>
      </details>}
      <details className="group mt-2">
        <summary className="flex min-h-10 cursor-pointer list-none flex-wrap items-center gap-2 rounded-control text-sm font-medium text-ink hover:text-accent-text focus-visible:outline-none focus-visible:shadow-ui-ring [&::-webkit-details-marker]:hidden">
          <ChevronDown size={16} aria-hidden="true" className="group-open:rotate-180" />
          {t('livestreams.monitor.queue')}
          <span className="tabular-nums text-ink-soft">{pending.length} / {status.capacity}</span>
          {status.current && <Badge variant="info">{t('livestreams.monitor.processing')}</Badge>}
        </summary>
        <div className="rounded-control bg-surface-sunken px-3 py-2">
          <label className="inline-flex min-h-9 cursor-pointer items-center gap-2 text-sm text-ink-soft">
            <input type="checkbox" checked={priorityOnly} onChange={e => setPriorityOnly(e.target.checked)} />
            {t('livestreams.monitor.priority')}
          </label>
          <ol className="max-h-72 divide-y divide-hairline overflow-auto">
            {status.current && show(status.current) && <QueueItem entry={status.current} />}
            {pending.map((entry, index) => show(entry) && <QueueItem key={index} position={index + 1} entry={entry} />)}
          </ol>
          {!(status.current && show(status.current)) && !pending.some(show) &&
            <p className="py-2 text-sm text-ink-soft">{t('livestreams.monitor.empty')}</p>}
        </div>
      </details>
    </div>
  );
}

export function RoomMonitor({ room, stale, configure }: {
  room: MonitorInput;
  stale: boolean;
  configure?: React.ReactNode;
}) {
  const { t } = useTranslation();
  // Wait for a fresh listener snapshot, even if a fast reconnect ends in the same state.
  const [requested, setRequested] = useState<number>();
  const [error, setError] = useState('');
  const status = room.runtime;
  const busy = requested !== undefined && requested === status?.refreshes;
  const state = stale ? 'stale' : busy ? 'connecting' : status?.state ?? 'disconnected';
  const problem = room.disabled ? 'disabled' : !status ? 'unloaded' : status.problem;
  const canRefresh = status && !['rateLimited', 'model', 'stage'].includes(problem ?? '');
  async function refresh() {
    setRequested(status?.refreshes);
    setError('');
    try {
      await refreshLivestream(room);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('livestreams.monitor.refreshFailed'));
      setRequested(undefined);
    }
  }
  return (
    <>
      <div className="col-span-full flex flex-wrap items-center gap-2 lg:col-span-1 lg:justify-end">
        {room.kind === 'youtube_channel' && status?.broadcast &&
          <a className="break-all text-sm text-accent-text underline" target="_blank" rel="noreferrer"
            href={'https://www.youtube.com/watch?v=' + encodeURIComponent(status.broadcast)}>{status.broadcast}</a>}
        <span role="status" className="max-sm:w-full">
          <Badge variant={state === 'connected' ? 'success' : state === 'connecting' ? 'warning' : state === 'disconnected' && !room.disabled ? 'danger' : 'default'}>
            {t('livestreams.monitor.' + state)}
          </Badge>
        </span>
        <button type="button" disabled={busy || stale || !canRefresh} onClick={refresh}
          className="inline-flex min-h-11 items-center gap-2 rounded-control px-3 text-sm font-medium text-ink shadow-ui-1 enabled:hover:bg-surface-sunken focus-visible:outline-none focus-visible:shadow-ui-ring disabled:opacity-50 md:min-h-9">
          <RefreshCw size={15} aria-hidden="true" className={busy ? 'motion-safe:animate-spin' : ''} />
          {t('livestreams.monitor.refresh')}<span className="sr-only"> {room.login || room.id} {'room' in room ? room.room : room.project}</span>
        </button>
        {configure}
      </div>
      {error && !stale && <p role="alert" className="col-span-full break-words text-sm text-red-700 dark:text-red-400">{error}</p>}
      {problem && !busy && !stale && <p className="col-span-full text-sm text-ink-soft">
        {t(problem === 'disabled' ? 'livestreams.disabled' : 'livestreams.monitor.' + problem)}
      </p>}
      {status && status.capacity > 0 && <Activity status={status} />}
    </>
  );
}
