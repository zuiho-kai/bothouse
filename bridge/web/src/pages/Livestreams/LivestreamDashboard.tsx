import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { ExternalLink, Plus, Radio, Twitch, Youtube } from 'lucide-react';
import type { LivestreamRoom, PlatformModule } from '@/api/modules';
import { getLivestreams } from '@/api/livestreams';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { RoomMonitor } from './RoomMonitor';
import { LoadingState, PageHeader } from '@/components/ui';

const platforms = [
  { name: 'youtube', label: 'YouTube', icon: Youtube, color: 'bg-red-500/10 text-red-700 dark:text-red-400' },
  { name: 'twitch', label: 'Twitch', icon: Twitch, color: 'bg-violet-500/10 text-violet-700 dark:text-violet-400' },
] as const;

const action = 'inline-flex min-h-11 items-center justify-center gap-2 rounded-control px-3 text-sm font-medium text-ink shadow-ui-1 transition-colors hover:bg-surface-sunken focus-visible:outline-none focus-visible:shadow-ui-ring md:min-h-9';
const textLink = 'rounded-sm underline-offset-4 hover:text-accent-text hover:underline focus-visible:outline-none focus-visible:shadow-ui-ring';

function setupPath(module: PlatformModule, project?: string) {
  const search = new URLSearchParams(module.add_path.split('?')[1]);
  search.set('from', 'livestreams');
  if (project) search.set('project', project);
  return { pathname: '/setup', search: search.toString() };
}

function roomLink(room: LivestreamRoom) {
  const id = encodeURIComponent(room.id);
  if (room.kind === 'youtube_video') return 'https://www.youtube.com/watch?v=' + id;
  if (room.kind === 'youtube_channel') return 'https://www.youtube.com/channel/' + id + '/live';
  return room.login ? 'https://www.twitch.tv/' + encodeURIComponent(room.login) : undefined;
}

export default function LivestreamDashboard() {
  const { t } = useTranslation();
  const [modules, setModules] = useState<PlatformModule[]>();
  const [reconnecting, setReconnecting] = useState(false);

  const inFlight = useRef(false);
  usePageRefresh(async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    try {
      setModules(await getLivestreams());
      setReconnecting(false);
    } catch {
      setReconnecting(true);
    } finally {
      inFlight.current = false;
    }
  }, 2000);

  return (
    <div className="mx-auto w-full max-w-5xl space-y-5" data-testid="livestream-dashboard">
      <PageHeader
        title={t('nav.livestreams')}
        icon={Radio}
        description={t('livestreams.subtitle')}
      />
      {reconnecting && <p role="status" className="rounded-card bg-surface-sunken p-4 text-sm text-ink">{t('livestreams.reconnecting')}</p>}
      {!reconnecting && !modules && <LoadingState label={t('common.loading')} />}
      {modules && platforms.map(({ name, label, icon: Icon, color }) => {
        const module = modules.find((entry) => entry.name === name);
        const rooms = module?.livestream_rooms ?? [];

        return (
          <section key={name} aria-labelledby={name + '-heading'} className="overflow-hidden rounded-card bg-surface shadow-ui-1">
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3 px-4 py-4 sm:px-5">
              <div className="flex items-center gap-3">
                <span className={'grid h-10 w-10 place-items-center rounded-control ' + color}>
                  <Icon size={21} aria-hidden="true" />
                </span>
                <h2 id={name + '-heading'} className="text-base font-semibold text-ink">{label}</h2>
              </div>
              {module && <Link to={setupPath(module)} className={action}>
                <Plus size={16} aria-hidden="true" />{t('livestreams.connectRoom')}<span className="sr-only"> {label}</span>
              </Link>}
            </div>
            {rooms.length ? (
              <ul className="divide-y divide-hairline border-t border-hairline">
                {rooms.map((room, index) => {
                  const href = room.id ? roomLink(room) : undefined;
                  const label = room.login || room.id;
                  return (
                    <li key={[room.project, room.kind, room.id, index].join(':')} className="grid grid-cols-2 gap-3 px-4 py-4 sm:px-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)_minmax(0,2.4fr)] lg:items-center">
                      <div className="min-w-0">
                        <p className="text-xs text-ink-mute">{t('livestreams.agent')}</p>
                        <p className="break-words text-sm font-semibold text-ink">{room.display_name || room.project}</p>
                        <p className="break-words text-xs text-ink-soft">{room.agent}</p>
                      </div>
                      <div className="min-w-0">
                        <p className="text-xs text-ink-mute">{t('livestreams.room')}</p>
                        {href ? <a href={href} target="_blank" rel="noreferrer" className={'inline-flex max-w-full items-baseline gap-1.5 text-sm font-medium text-ink ' + textLink}>
                          <span className="min-w-0 break-all">{label}</span><ExternalLink size={12} className="shrink-0" aria-hidden="true" />
                        </a> : <p className="break-all text-sm font-medium text-ink">{label || t('livestreams.roomMissing')}</p>}
                        <p className="text-xs text-ink-soft">{t('livestreams.roomKind.' + room.kind)}
                          {room.kind === 'youtube_channel' && room.runtime?.broadcast && <a className={'ml-2 break-all ' + textLink} href={'https://www.youtube.com/watch?v=' + encodeURIComponent(room.runtime.broadcast)} target="_blank" rel="noreferrer">{room.runtime.broadcast}</a>}
                        </p>
                      </div>
                      <RoomMonitor room={room} stale={reconnecting} configure={
                        module && <Link to={setupPath(module, room.project)} className={action}>{t('livestreams.configure')}<span className="sr-only"> {room.display_name || room.project}</span></Link>
                      } />
                    </li>
                  );
                })}
              </ul>
            ) : (
              <p className="border-t border-hairline px-4 py-5 text-sm text-ink-soft sm:px-5">
                {module ? t('livestreams.empty') : t('livestreams.unavailable')}
              </p>
            )}
          </section>
        );
      })}
    </div>
  );
}
