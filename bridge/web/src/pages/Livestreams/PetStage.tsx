import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ExternalLink, MonitorPlay, Play, Square } from 'lucide-react';
import { controlStage, saveStage, type Room } from '@/api/livestreams';
import { Badge, Button, Input } from '@/components/ui';

const modes = ['managed', 'port', 'url'] as const;

function petServer(value: string) {
  try {
    const url = new URL(value);
    if (!/^https?:\/\//i.test(value) || url.port === '0' ||
      /[\s#\\]/.test(value) || value.includes('${') || !/^\/(live\/?)?$/.test(url.pathname)) return;
    if (url.username || url.password) return;
    if (url.search && (url.pathname === '/' || [...url.searchParams.keys()].some(k => k !== 'pet' && k !== 'pets'))) return;
    return url;
  } catch { return; }
}

export default function PetStage({ room, stale, reload }: { room: Room; stale: boolean; reload: () => Promise<void> }) {
  const { t } = useTranslation();
  const label = (key: string) => t('livestreams.stage.' + key);
  const saved = room.public_pet_url ? 'url' : room.public_pet_port ? 'port' : 'managed';
  const [mode, setMode] = useState<typeof modes[number]>(saved);
  const [port, setPort] = useState(room.public_pet_port ? String(room.public_pet_port) : '');
  const [url, setUrl] = useState(room.public_pet_url || '');
  const [pet, setPet] = useState(room.public_pet || 'main');
  const [token, setToken] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const stage = room.stage;
  const state = stale ? 'unknown' : stage?.state ?? 'stopped';
  const player = stage?.player_url && new URL(stage.player_url);
  // Keep local links same-site without rewriting the hostname of a hosted player.
  if (player && player.hostname === '127.0.0.1' && window.location.hostname === 'localhost') player.hostname = 'localhost';
  const running = Boolean(stage?.port);
  const server = petServer(url.trim());
  const sameServer = !!server && server.origin === room.public_pet_url;
  const changed = mode !== saved || pet.trim() !== (room.public_pet || 'main') ||
    (mode === 'port' && Number(port) !== room.public_pet_port) ||
    (mode === 'url' && (!sameServer || token !== undefined));
  const valid = pet.trim() && !/[\s/\\:,]/.test(pet.trim()) &&
    (mode !== 'port' || (/^\d+$/.test(port) && Number(port) > 0 && Number(port) <= 65535)) &&
    (mode !== 'url' || !!server);

  async function run(save: boolean) {
    setBusy(true);
    setFailed(false);
    try {
      if (save) {
        await saveStage({
          name: room.name, public_pet: pet.trim(), public_pet_port: mode === 'port' ? Number(port) : 0,
          public_pet_url: mode === 'url' ? server!.origin : '',
          ...(mode === 'url' && token !== undefined ? { public_pet_token: token.trim() } : {}),
        });
        setToken(undefined);
      } else {
        await controlStage(room.name, running ? 'stop-stage' : 'start-stage');
      }
      await reload();
    } catch { setFailed(true); }
    finally { setBusy(false); }
  }

  return (
    <section className="space-y-3 rounded-control bg-surface-sunken p-3 text-sm" aria-label={label('title')}>
      <div className="flex flex-wrap items-center gap-3">
        <MonitorPlay className="shrink-0 text-ink-soft" size={20} aria-hidden />
        <div className="min-w-0 flex-1 basis-48 space-y-1">
          <h3 className="font-medium text-ink">{label('title')}</h3>
          <div role="status" className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
            <Badge variant={state === 'ready' || state === 'connected' ? 'success' : state === 'waiting' || state === 'starting' ? 'info'
              : state === 'stopped' ? 'default' : 'warning'}>{label(state)}</Badge>
            {!stale && running && <span className="tabular-nums">{t('livestreams.stagePort')} {stage?.port}</span>}
            {saved === 'url' && <span className="break-all">{room.public_pet_url}</span>}
          </div>
        </div>
        {!stale && player && <a className="inline-flex items-center gap-1 text-accent-text hover:underline"
          href={player.href} target="_blank" rel="noreferrer">{label('open')} <ExternalLink size={14} aria-hidden /></a>}
        {saved === 'managed' && (running || !changed) &&
          <Button size="sm" variant={running ? 'secondary' : 'primary'} loading={state === 'starting'}
            disabled={busy || stale || state === 'starting'} onClick={() => run(false)}>
            {running ? <Square size={14} aria-hidden /> : <Play size={14} aria-hidden />}
            {label(running ? 'stop' : 'launch')}
          </Button>}
      </div>
      <fieldset className="space-y-3" disabled={busy || stale || state === 'starting'} onChange={() => setFailed(false)}>
        <div className="flex flex-wrap gap-1">
          {modes.map(key => <Button key={key} size="sm" variant={mode === key ? 'primary' : 'secondary'}
            aria-pressed={mode === key} onClick={() => { setMode(key); setFailed(false); }}>{label(key)}</Button>)}
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Input label={t('livestreams.pet')} aria-label={t('livestreams.pet')} maxLength={64} value={pet} onChange={e => setPet(e.target.value)} />
          {mode === 'port' && <Input label={t('livestreams.stagePort')} aria-label={t('livestreams.stagePort')} inputMode="numeric" placeholder="3080"
            value={port} onChange={e => setPort(e.target.value)} />}
          {mode === 'url' && <Input label={label('endpoint')} aria-label={label('endpoint')} placeholder="https://pet.example.com/live"
            value={url} type="url" autoComplete="off" aria-invalid={!!url && !server} onChange={e => {
              const value = e.target.value;
              setUrl(value);
              setToken(undefined);
              const query = petServer(value.trim())?.searchParams;
              const id = query?.get('pet') || query?.get('pets')?.split(',')[0];
              if (id) setPet(id);
            }} />}
        </div>
        {mode === 'url' && <>
          <p className="text-xs text-ink-soft">{label('urlHint')}</p>
          <Input label={label('token')} aria-label={label('token')} type="password" autoComplete="new-password"
            placeholder={room.has_pet_token && sameServer ? label('savedToken') : ''} value={token ?? ''} onChange={e => setToken(e.target.value || undefined)} />
          {room.has_pet_token && sameServer && token === undefined &&
            <button type="button" className="text-xs underline" onClick={() => setToken('')}>{label('clearToken')}</button>}
        </>}
        {changed && <div className="flex justify-end">
          <Button size="sm" loading={busy} disabled={!valid || busy || stale} onClick={() => run(true)}>{label('save')}</Button>
        </div>}
      </fieldset>
      {failed && <p role="alert" className="text-red-700 dark:text-red-400">{label('error')}</p>}
    </section>
  );
}
