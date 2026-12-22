import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, RefreshCw } from 'lucide-react';
import { type Room, savePublicSettings, listPublicModels, savePublicModel, testPublicModel } from '@/api/livestreams';
import type { LivestreamRoom } from '@/api/modules';
import { Button, Input } from '@/components/ui';

type Action = 'catalog' | 'test' | 'save';

export default function PublicModel({ room, onSaved }: { room: LivestreamRoom | Room; onSaved?: () => void }) {
  const { t } = useTranslation();
  const label = (key: string) => t('livestreams.model.' + key);
  const native = 'name' in room ? room : undefined;
  const [pet, setPet] = useState(native?.public_pet || 'main');
  const [stagePort, setStagePort] = useState(native?.public_pet_port ? String(native.public_pet_port) : '');
  const [topic, setTopic] = useState(native?.public_topic ?? '');
  const stageValid = !native || (pet.trim() && /^\d+$/.test(stagePort) && Number(stagePort) > 0 && Number(stagePort) <= 65535);
  const [draft, setDraft] = useState<{ name: string; port: string }>();
  const [models, setModels] = useState<string[]>();
  const [busy, setBusy] = useState<Action>();
  const [error, setError] = useState('');
  const [reply, setReply] = useState('');
  const [restart, setRestart] = useState(false);
  const { name, port } = draft ?? { name: room.public_model ?? '', port: String(room.public_model_port || 11434) };
  const validPort = /^\d+$/.test(port) && Number(port) >= 1 && Number(port) <= 65535;
  const model = name.trim();
  const valid = validPort && !!model && !/(:\/\/|\$\{|[-:]cloud$)/i.test(model);
  const changed = model !== room.public_model || Number(port) !== room.public_model_port ||
    (native && (pet !== native.public_pet || topic !== native.public_topic || Number(stagePort) !== native.public_pet_port));

  function edit(nextName: string, nextPort = port) {
    if (nextPort !== port) setModels(undefined);
    setDraft({ name: nextName, port: nextPort });
    setError('');
    setReply('');
  }

  async function run(action: Action) {
    setBusy(action);
    setError('');
    setReply('');
    try {
      if (action === 'catalog') {
        setModels(undefined);
        setModels((await listPublicModels(Number(port))).models);
      } else if (action === 'test') {
        setReply((await testPublicModel(model, Number(port))).reply);
      } else {
        const result = 'name' in room
          ? await savePublicSettings({ name: room.name, public_model: model, public_model_port: Number(port),
              public_pet: pet.trim(), public_pet_port: Number(stagePort), public_topic: topic.trim() })
          : await savePublicModel(room, model, Number(port));
        onSaved?.();
        setRestart(result.restart_required);
        setDraft({ name: model, port: String(Number(port)) });
      }
    } catch {
      setError(action + 'Error');
    } finally {
      setBusy(undefined);
    }
  }

  return (
    <details open={native && (!native.public_model || restart)} className="group col-span-full min-w-0 rounded-control bg-surface-sunken text-sm">
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-2 text-ink">
        <ChevronDown size={16} aria-hidden className="shrink-0 -rotate-90 group-open:rotate-0" />
        <span className="shrink-0 font-medium">{native ? t('livestreams.public') : label('title')}</span>
        <span className="ml-auto truncate text-ink-soft">{room.public_model || label('unset')}</span>
      </summary>
      <div className="space-y-3 px-3 pb-3">
        <p className="text-xs text-ink-soft">{label('hint')}</p>
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-0 space-y-1">
            <span className="text-xs font-medium text-ink-soft">{label('port')}</span>
            <div className="flex items-center gap-1 font-mono">
              127.0.0.1:
              <Input className="w-24" inputMode="numeric" aria-label={label('port')} value={port}
                disabled={!!busy} onChange={e => edit(name, e.target.value)} aria-invalid={!validPort} />
            </div>
          </div>
          <Button variant="secondary" loading={busy === 'catalog'} disabled={!!busy || !validPort} onClick={() => run('catalog')}>
            <RefreshCw size={14} aria-hidden />{label('catalog')}
          </Button>
        </div>
        {models && <div role="status" className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
          {label(models.length ? 'installed' : 'empty')}
          {models.map(item => (
            <Button key={item} size="sm" variant="secondary" className="max-w-full" disabled={!!busy}
              aria-pressed={model === item} onClick={() => edit(item)}>
              <span className="truncate">{item}</span>
            </Button>
          ))}
        </div>}
        {native && <fieldset disabled={!!busy} className="grid gap-3 sm:grid-cols-2">
          <Input label={t('livestreams.pet')} aria-label={t('livestreams.pet')} value={pet} maxLength={64} onChange={e => setPet(e.target.value)} />
          <Input label={t('livestreams.stagePort')} aria-label={t('livestreams.stagePort')} value={stagePort} inputMode="numeric" onChange={e => setStagePort(e.target.value)} />
          <div className="sm:col-span-2">
            <Input label={t('livestreams.topic')} aria-label={t('livestreams.topic')} maxLength={72} value={topic} onChange={e => setTopic(e.target.value)} />
            <p className="mt-2 text-xs text-ink-soft">{t('livestreams.stageHint')}</p>
          </div>
        </fieldset>}
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-0 flex-[1_1_14rem]">
            <Input label={label('name')} aria-label={label('name')} placeholder="qwen2.5:1.5b" maxLength={256}
              value={name} disabled={!!busy} onChange={e => edit(e.target.value)} />
          </div>
          <Button variant="secondary" loading={busy === 'test'} disabled={!!busy || !valid} onClick={() => run('test')}>{label('test')}</Button>
          <Button loading={busy === 'save'} disabled={!!busy || !valid || !stageValid || !changed} onClick={() => run('save')}>{native ? t('livestreams.savePublic') : label('save')}</Button>
        </div>
        {(!validPort || (model && !valid) || error) && <p role="alert" className="text-red-700 dark:text-red-400">
          {label(!validPort ? 'invalidPort' : error || 'invalidName')}
        </p>}
        {reply && <p role="status" className="break-words text-ink">{label('sample')} {reply}</p>}
        {restart && <p role="status" className="font-medium text-ink">{native ? t('livestreams.restartRoom') : label('restart')}</p>}
      </div>
    </details>
  );
}
