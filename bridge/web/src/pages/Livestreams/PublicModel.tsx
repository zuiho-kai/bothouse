import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, Plus, Trash2 } from 'lucide-react';
import { type Room, savePublicSettings, testPublicModel } from '@/api/livestreams';
import { Button, Input } from '@/components/ui';

type Header = { name: string; value: string };

function validURL(value: string) {
  try {
    const url = new URL(value);
    return /^https?:\/\/[^/]/i.test(value) && !url.username && !url.password && url.port !== '0'
      && !/[\s#\\]/.test(value) && !value.includes('${');
  } catch {
    return false;
  }
}

export default function PublicModel({ room, onSaved }: { room: Room; onSaved?: () => void }) {
  const { t } = useTranslation();
  const label = (key: string) => t('livestreams.model.' + key);
  const savedURL = room.public_model_url || `http://127.0.0.1:${room.public_model_port || 11434}/v1/chat/completions`;
  const [url, setUrl] = useState(savedURL);
  const [name, setName] = useState(room.public_model);
  const [headers, setHeaders] = useState<Header[]>();
  const [pet, setPet] = useState(room.public_pet || 'main');
  const [stagePort, setStagePort] = useState(room.public_pet_port ? String(room.public_pet_port) : '');
  const [topic, setTopic] = useState(room.public_topic);
  const [busy, setBusy] = useState<'test' | 'save'>();
  const [error, setError] = useState('');
  const [connected, setConnected] = useState(false);
  const [restart, setRestart] = useState(false);
  const stageValid = pet.trim() && /^\d+$/.test(stagePort) && Number(stagePort) > 0 && Number(stagePort) <= 65535;
  const endpoint = url.trim();
  const model = name.trim();
  const sameURL = endpoint === savedURL;
  const keys = headers?.map(h => h.name.trim().toLowerCase()) ?? [];
  const invalidHeader = new Set(keys).size !== keys.length || headers?.some(({ name, value }) =>
    !/^[!#$%&'*+.^_`|~0-9a-z-]+$/i.test(name.trim()) || !value.trim() ||
    /^(host|content-length|transfer-encoding|connection|proxy-authorization|proxy-connection|upgrade|trailer|te|keep-alive)$/i.test(name.trim()));
  const invalid = !validURL(endpoint) ? 'invalidURL' : invalidHeader ? 'invalidHeader'
    : model && /(:\/\/|\$\{|[-:]cloud$)/i.test(model) ? 'invalidName' : '';
  const changed = model !== room.public_model || !sameURL || headers !== undefined ||
    pet !== room.public_pet || topic !== room.public_topic || Number(stagePort) !== room.public_pet_port;

  function edited() {
    setError('');
    setConnected(false);
  }

  async function run(action: 'test' | 'save') {
    setBusy(action);
    edited();
    const settings = {
      name: room.name, public_model: model, public_model_url: endpoint,
      public_model_headers: headers && Object.fromEntries(headers.map(h => [h.name.trim(), h.value.trim()])),
    };
    try {
      if (action === 'test') {
        const { status } = await testPublicModel(settings);
        if (status === 'ready') setConnected(true);
        else setError('testError');
      } else {
        const result = await savePublicSettings({ ...settings, public_pet: pet.trim(),
          public_pet_port: Number(stagePort), public_topic: topic.trim() });
        setHeaders(undefined);
        setRestart(result.restart_required);
        onSaved?.();
      }
    } catch {
      setError(action + 'Error');
    } finally {
      setBusy(undefined);
    }
  }

  return (
    <details open={!room.public_model || restart} className="group col-span-full min-w-0 rounded-control bg-surface-sunken text-sm">
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-2 text-ink">
        <ChevronDown size={16} aria-hidden className="shrink-0 -rotate-90 group-open:rotate-0" />
        <span className="shrink-0 font-medium">{t('livestreams.public')}</span>
        <span className="ml-auto truncate text-ink-soft">{room.public_model || label('unset')}</span>
      </summary>
      <div className="space-y-3 px-3 pb-3">
        <p className="text-xs text-ink-soft">{label('hint')}</p>
        <fieldset disabled={!!busy} onChange={edited} className="min-w-0 space-y-3">
          <div className="grid gap-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
            <Input label={label('url')} aria-label={label('url')} type="url" autoComplete="off" spellCheck={false}
              value={url} onChange={e => setUrl(e.target.value)} aria-invalid={invalid === 'invalidURL'} />
            <Input label={label('name')} aria-label={label('name')} maxLength={256}
              value={name} onChange={e => setName(e.target.value)} />
          </div>
          {room.has_model_headers && headers === undefined && <div className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
            {label(sameURL ? 'savedHeaders' : 'changedURL')}
            {sameURL && <Button size="sm" variant="secondary" onClick={() => { edited(); setHeaders([]); }}>{label('clear')}</Button>}
          </div>}
          {headers?.map((h, i) => (
            <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto] items-end gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)_auto]">
              <div className="col-span-full sm:col-span-1">
                <Input label={label('header')} aria-label={label('header')} placeholder="Authorization" autoComplete="off"
                  value={h.name} onChange={e => setHeaders(headers.map(item => item === h ? { ...h, name: e.target.value } : item))} />
              </div>
              <Input label={label('value')} aria-label={label('value')} type="password" autoComplete="new-password"
                value={h.value} onChange={e => setHeaders(headers.map(item => item === h ? { ...h, value: e.target.value } : item))} />
              <Button variant="secondary" aria-label={label('remove')} onClick={() => { edited(); setHeaders(headers.filter(item => item !== h)); }}>
                <Trash2 size={15} aria-hidden />
              </Button>
            </div>
          ))}
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="secondary" onClick={() => { edited(); setHeaders([...(headers ?? []), { name: '', value: '' }]); }}>
              <Plus size={15} aria-hidden />{label(room.has_model_headers && sameURL && !headers ? 'replace' : 'add')}
            </Button>
            {headers && room.has_model_headers && sameURL && <button type="button" className="underline" onClick={() => { edited(); setHeaders(undefined); }}>{t('common.cancel')}</button>}
            <Button className="ml-auto" variant="secondary" loading={busy === 'test'} disabled={!!busy || !!invalid || !model} onClick={() => run('test')}>{label('test')}</Button>
          </div>
        </fieldset>
        {(invalid || error === 'testError') && <p role="alert" className="text-red-700 dark:text-red-400">{label(invalid || error)}</p>}
        {connected && <p role="status" className="text-ink">{label('connected')}</p>}
        <fieldset disabled={!!busy} className="grid gap-3 sm:grid-cols-2">
          <Input label={t('livestreams.pet')} aria-label={t('livestreams.pet')} value={pet} maxLength={64} onChange={e => setPet(e.target.value)} />
          <Input label={t('livestreams.stagePort')} aria-label={t('livestreams.stagePort')} value={stagePort} inputMode="numeric" onChange={e => setStagePort(e.target.value)} />
          <div className="sm:col-span-2">
            <Input label={t('livestreams.topic')} aria-label={t('livestreams.topic')} maxLength={72} value={topic} onChange={e => setTopic(e.target.value)} />
            <p className="mt-2 text-xs text-ink-soft">{t('livestreams.stageHint')}</p>
          </div>
        </fieldset>
        <div className="flex justify-end">
          <Button loading={busy === 'save'} disabled={!!busy || !!invalid || !model || !stageValid || !changed} onClick={() => run('save')}>{t('livestreams.savePublic')}</Button>
        </div>
        {error === 'saveError' && <p role="alert" className="text-red-700 dark:text-red-400">{label(error)}</p>}
        {restart && <p role="status" className="font-medium text-ink">{t('livestreams.restartRoom')}</p>}
      </div>
    </details>
  );
}
