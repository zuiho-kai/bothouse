import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown } from 'lucide-react';
import { saveFilters, type Filters, type MessageRule, type Room } from '@/api/livestreams';
import { Button, Input, Switch, Textarea } from '@/components/ui';

const kinds = ['chat', 'paid', 'gift'] as const;

export default function InputFilters({ name, input, filters, stale, reload }: {
  name: string;
  input: Room['inputs'][number];
  filters: Filters;
  stale: boolean;
  reload: () => void;
}) {
  const { t } = useTranslation();
  const label = (key: string) => t('livestreams.filters.' + key);
  const initial = { ...filters, blocked_terms: filters.blocked_terms.join('\n') };
  const [edited, setEdited] = useState<typeof initial>();
  const draft = edited ?? initial;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const [saved, setSaved] = useState(false);

  function update(values: Partial<typeof draft>) {
    setEdited({ ...draft, ...values });
    setFailed(false);
    setSaved(false);
  }

  async function save() {
    setBusy(true);
    setFailed(false);
    setSaved(false);
    try {
      await saveFilters(name, input, {
        ...draft,
        blocked_terms: draft.blocked_terms.split('\n').map(term => term.trim()).filter(Boolean),
      });
      setSaved(true);
      await reload();
      setEdited(undefined);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <details className="group col-span-full min-w-0">
      <summary className="flex min-h-10 cursor-pointer items-center gap-2 text-sm font-medium text-ink hover:text-accent-text [&::-webkit-details-marker]:hidden">
        <ChevronDown size={16} aria-hidden className="group-open:rotate-180" />
        {label('title')}
      </summary>
      <form onSubmit={event => { event.preventDefault(); void save(); }}>
        <fieldset disabled={busy || stale} className="min-w-0 space-y-3 rounded-control bg-surface-sunken p-3">
          <div className="hidden gap-3 text-sm font-medium text-ink-soft sm:grid sm:grid-cols-[1.4fr_1fr_1fr]" aria-hidden>
            <span>{label('respond')}</span>
            <span>{label('priority')}</span>
            <span>{label('viewer_cooldown')}</span>
          </div>
          <div className="divide-y divide-hairline">
            {kinds.map(kind => {
              if (kind === 'gift' && input.type === 'youtube') return null;
              const rule = draft[kind];
              const message = kind === 'chat' ? label('chat') : t('livestreams.monitor.' + kind);
              const change = (patch: Partial<MessageRule>) => update({ [kind]: { ...rule, ...patch } });
              return (
                <div key={kind} className="grid min-w-0 grid-cols-2 items-end gap-3 py-3 sm:grid-cols-[1.4fr_1fr_1fr]">
                  <div className="col-span-2 flex min-h-10 items-center gap-2 text-sm font-medium sm:col-span-1">
                    <Switch size="sm" label={label('respond') + ' ' + message} on={!rule.disabled}
                      onClick={() => change({ disabled: !rule.disabled, cooldown: rule.cooldown || filters[kind].cooldown })} />
                    {message}
                  </div>
                  <label className="block space-y-1.5 text-sm font-medium text-ink-soft">
                    <span className="sm:hidden">{label('priority')}</span>
                    <select className="block h-10 w-full rounded-control border border-hairline bg-surface px-2 text-ink disabled:opacity-60"
                      aria-label={message + ' ' + label('priority')} value={rule.priority} disabled={rule.disabled}
                      onChange={e => change({ priority: e.target.value as MessageRule['priority'] })}>
                      {['high', 'normal', 'low'].map(level => <option key={level} value={level}>{label(level)}</option>)}
                    </select>
                  </label>
                  <Input label={<span className="sm:hidden">{label('viewer_cooldown')}</span>} aria-label={message + ' ' + label('viewer_cooldown')}
                    value={rule.cooldown} disabled={rule.disabled} required onChange={e => change({ cooldown: e.target.value })} />
                </div>
              );
            })}
          </div>
          <p className="text-xs text-ink-soft">{label('hint')}</p>
          <Textarea label={label('blocked_terms')} aria-label={label('blocked_terms')} rows={2}
            value={draft.blocked_terms} onChange={e => update({ blocked_terms: e.target.value })} />
          <div className="grid gap-3 sm:grid-cols-2">
            <Input label={label('duplicate_window')} aria-label={label('duplicate_window')} required
              value={draft.duplicate_window} onChange={e => update({ duplicate_window: e.target.value })} />
            <Input label={label('queue_capacity')} aria-label={label('queue_capacity')} type="number" required min={1} step={1}
              value={draft.queue_capacity || ''} onChange={e => update({ queue_capacity: Number(e.target.value) })} />
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <Button size="sm" type="submit" loading={busy}>{label('save')}</Button>
            {saved && <span role="status" className="text-sm text-ink-soft">{label('saved')}</span>}
            {failed && <p role="alert" className="text-sm text-red-700 dark:text-red-400">{label('error')}</p>}
          </div>
        </fieldset>
      </form>
    </details>
  );
}
