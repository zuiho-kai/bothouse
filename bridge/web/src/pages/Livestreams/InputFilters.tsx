import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown } from 'lucide-react';
import { saveFilters, type Filters, type Room } from '@/api/livestreams';
import { Button, Input, Textarea } from '@/components/ui';

export default function InputFilters({ name, input, filters, stale, reload }: {
  name: string;
  input: Room['inputs'][number];
  filters: Filters;
  stale: boolean;
  reload: () => void;
}) {
  const { t } = useTranslation();
  const label = (key: string) => t('livestreams.filters.' + key);
  const [draft, setDraft] = useState({ ...filters, blocked_terms: filters.blocked_terms.join('\n') });
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const field = (key: keyof Filters) => ({
    label: label(key), 'aria-label': label(key), value: draft[key],
    onChange: (event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
      const value = event.target.value;
      setDraft({ ...draft, [key]: value });
      setFailed(false);
    },
  });
  async function save() {
    setBusy(true);
    try {
      await saveFilters(name, input, {
        ...draft, queue_capacity: Number(draft.queue_capacity),
        blocked_terms: draft.blocked_terms.split('\n').map(term => term.trim()).filter(Boolean),
      });
      reload();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <details className="group col-span-full min-w-0">
      <summary className="flex min-h-10 cursor-pointer list-none items-center gap-2 text-sm font-medium text-ink hover:text-accent-text [&::-webkit-details-marker]:hidden">
        <ChevronDown size={16} aria-hidden="true" className="group-open:rotate-180" />
        {label('title')}
      </summary>
      <form onSubmit={event => { event.preventDefault(); void save(); }}>
        <fieldset disabled={busy || stale} className="grid gap-3 rounded-control bg-surface-sunken p-3 sm:grid-cols-3">
          <div className="space-y-1 sm:col-span-full">
            <Input {...field('allow_from')} required />
            <p className="text-xs text-ink-soft">{label(input.type)}</p>
          </div>
          <div className="sm:col-span-full"><Textarea {...field('blocked_terms')} rows={3} /></div>
          <Input {...field('viewer_cooldown')} required placeholder="5s" />
          <Input {...field('duplicate_window')} required placeholder="2s" />
          <Input {...field('queue_capacity')} type="number" required min={1} step={1} />
          <div className="flex flex-wrap items-center justify-between gap-2 sm:col-span-full">
            <p className="text-xs text-ink-soft">{label('hint')}</p>
            <Button size="sm" type="submit" loading={busy}>{label('save')}</Button>
          </div>
          {failed && <p role="alert" className="text-sm text-red-700 sm:col-span-full dark:text-red-400">{label('error')}</p>}
        </fieldset>
      </form>
    </details>
  );
}
