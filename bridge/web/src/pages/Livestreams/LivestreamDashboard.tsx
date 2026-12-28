import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronRight, Plus, Radio, Twitch, Youtube } from 'lucide-react';
import type { LivestreamRoom } from '@/api/modules';
import { createRoom, getLivestreams, type Room } from '@/api/livestreams';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { RoomMonitor } from './RoomMonitor';
import { Button, Card, Input, LoadingState, PageHeader } from '@/components/ui';
import TwitchSetup from '../Setup/TwitchSetup';
import YouTubeSetup from '../Setup/YouTubeSetup';
import InputFilters from './InputFilters';
import PublicModel from './PublicModel';

const platforms = [
  { name: 'twitch', label: 'Twitch', icon: Twitch, color: 'text-violet-600 dark:text-violet-400' },
  { name: 'youtube', label: 'YouTube Live', icon: Youtube, color: 'text-red-600 dark:text-red-400' },
] as const;

function RoomPanel({ room, reload, stale }: { room: Room; stale: boolean; reload: () => void }) {
  const { t, i18n } = useTranslation();
  const [filtersSaved, setFiltersSaved] = useState('');
  const [editing, setEditing] = useState<'youtube' | 'twitch'>();
  const props = { lang: i18n.language, room: room.name, onBack: () => { setEditing(undefined); reload(); } };
  const panel = (
    <Card className={editing ? 'hidden' : 'min-w-0 space-y-4'}>
      <h2 className="break-words text-lg font-semibold text-ink">{room.name}</h2>
      <div className="divide-y divide-hairline">
        {platforms.map(({ name, label, color, icon: Icon }) => {
          const input = room.inputs.find(entry => entry.type === name);
          return (
            <div key={name} className="grid min-w-0 items-center gap-2 py-3 lg:grid-cols-[1fr_auto]">
              <button type="button" onClick={() => setEditing(name)}
                className="flex min-h-11 min-w-0 items-center gap-3 rounded-control px-2 text-left hover:bg-surface-sunken focus-visible:shadow-ui-ring">
                <Icon className={color} size={21} aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="block text-sm font-medium text-ink">{label}</span>
                  {input && <span className="block break-all text-xs text-ink-soft">{t('livestreams.roomKind.' + input.kind)} · {input.id}</span>}
                </span>
                <span className="text-sm font-medium text-accent-text">{t(input ? 'livestreams.configure' : 'livestreams.connect')}</span>
                <ChevronRight size={16} aria-hidden />
              </button>
              {input && <RoomMonitor key={input.kind + ':' + input.id} room={{ ...input, room: room.name }} stale={stale} />}
              {input?.filters && <InputFilters key={JSON.stringify([input.kind, input.id, input.filters])}
                name={room.name} input={input} filters={input.filters} stale={stale} reload={() => { setFiltersSaved(name); reload(); }} />}
              {filtersSaved === name && <p role="status" className="col-span-full text-sm">{t('livestreams.restartRoom')}</p>}
            </div>
          );
        })}
      </div>
      <PublicModel room={room} onSaved={reload} />
    </Card>
  );
  return (
    <>
      {editing === 'twitch' && <TwitchSetup {...props} />}
      {editing === 'youtube' && <YouTubeSetup {...props} target={room.inputs.find(entry => entry.type === 'youtube')?.id} />}
      {panel}
    </>
  );
}

export default function LivestreamDashboard() {
  const { t } = useTranslation();
  const [rooms, setRooms] = useState<Room[]>();
  const [legacy, setLegacy] = useState<LivestreamRoom[]>([]);
  const [source, setSource] = useState<LivestreamRoom>();
  const [selected, setSelected] = useState('');
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  const [moved, setMoved] = useState(false);

  const [stale, setStale] = useState(false);
  const loading = useRef(false);

  async function reload() {
    if (loading.current) return;
    loading.current = true;
    try {
      const snapshot = await getLivestreams();
      setRooms(snapshot.rooms);
      setLegacy(snapshot.legacy);
      setStale(false);
    } catch {
      setStale(true);
    } finally {
      loading.current = false;
    }
  }
  usePageRefresh(reload, 2000);

  async function create() {
    setBusy(true);
    setError(false);
    try {
      const target = name.trim();
      await createRoom(target, source);
      setSelected(target);
      if (source) setMoved(true);
      setName('');
      setSource(undefined);
      await reload();
    } catch { setError(true); }
    finally { setBusy(false); }
  }

  const active = rooms?.find(room => room.name === selected) ?? rooms?.[0];
  return (
    <div className="mx-auto w-full max-w-4xl space-y-5" data-testid="livestream-dashboard">
      <PageHeader title={t('nav.livestreams')} icon={Radio} description={t('livestreams.subtitle')} />
      {legacy.length > 0 && <Card className="space-y-3">
        <h2 className="font-semibold text-ink">{t('livestreams.legacy')}</h2>
        <p className="text-sm text-ink-soft">{t('livestreams.moveHint')}</p>
        {legacy.map(item => <div key={JSON.stringify([item.project, item.kind, item.id])}
          className="grid min-w-0 items-center gap-2 border-t border-hairline pt-3 lg:grid-cols-[1fr_auto]">
          <span className="break-all text-sm">{item.project} · {t('livestreams.roomKind.' + item.kind)} · {item.login || item.id}</span>
          <RoomMonitor room={item} stale={stale} configure={
            <Button size="sm" variant="secondary" disabled={!item.id || busy || stale ||
              (source?.project === item.project && source.kind === item.kind && source.id === item.id)}
              onClick={() => { setSource(item); setName(item.project + '-' + item.kind.split('_')[0]); }}>{t('livestreams.move')}</Button>
          } />
        </div>)}
      </Card>}
      {source && <p className="break-words text-sm">{t('livestreams.move')} · {source.project} · {source.id}</p>}
      <form className="flex flex-wrap items-end gap-2" onSubmit={event => { event.preventDefault(); if (name.trim() && !busy) void create(); }}>
        <div className="min-w-0 flex-1">
          <Input aria-label={t('livestreams.room')} placeholder={t('livestreams.room')} maxLength={64} value={name}
            onChange={event => setName(event.target.value)} disabled={busy} />
        </div>
        <Button type="submit" loading={busy} disabled={!name.trim() || busy}><Plus size={16} aria-hidden />{t(source ? 'livestreams.move' : 'livestreams.create')}</Button>
        {source && <Button type="button" variant="secondary" onClick={() => { setSource(undefined); setName(''); }}>{t('common.cancel')}</Button>}
      </form>
      {error && <p role="alert" className="text-sm text-red-600">{t('livestreams.roomError')}</p>}
      {moved && <p role="status" className="text-sm">{t('livestreams.restartRoom')}</p>}
      {stale && <p role="status" className="text-sm text-ink-soft">{t('livestreams.reconnecting')} <button className="underline" onClick={reload}>{t('common.refresh')}</button></p>}
      {!rooms && !stale && <LoadingState label={t('common.loading')} />}
      {rooms?.length === 0 && <p className="text-sm text-ink-soft">{t('livestreams.empty')}</p>}
      {rooms && rooms.length > 1 && <div className="flex flex-wrap gap-2">
        {rooms.map(room => <Button key={room.name} size="sm" aria-pressed={active === room}
          variant={active === room ? 'primary' : 'secondary'} onClick={() => setSelected(room.name)}>{room.name}</Button>)}
      </div>}
      {active && <RoomPanel key={active.name} room={active} reload={reload} stale={stale} />}
    </div>
  );
}
