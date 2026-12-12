import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Activity, ArrowRight, CircleAlert, Crown, GitFork, Hash, Layers, LoaderCircle, RefreshCw, Workflow } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { getActivity, type ActivitySnapshot } from '@/api/activity';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { OpenChannels } from '@/components/OpenChannels';
import { activityMap } from './activityMap';
import { RelayTracks } from './RelayTracks';
import { channelTitle, TrackerDetails } from './TrackerDetails';
import { channelColor, TrackerMascot } from './TrackerMascot';
import './tracker.css';

const platforms: Record<string, string> = { dsh: 'DSH', discord: 'Discord', feishu: 'Feishu', qq: 'QQ', qqbot: 'QQ', cloud_web: 'Cloud Web', telegram: 'Telegram', slack: 'Slack' };
const empty = activityMap({ projects: [], dsh_channels: [], dsh: { status: 'stopped' } });

/**
 * The activity map: channels, their sessions and the hand-offs between them. Since #2739 it is
 * the 地图 view of 团队与角色 → 像素办公室 (embedded: no page title, the office header names it).
 */
export default function TaskTracker({ embedded = false }: { embedded?: boolean } = {}) {
  const { t, i18n } = useTranslation();
  const [snapshot, setSnapshot] = useState<ActivitySnapshot>();
  const [updatedAt, setUpdatedAt] = useState<Date>();
  const [failed, setFailed] = useState(false);
  const [refreshing, setRefreshing] = useState(true);
  const [selectedKey, setSelectedKey] = useState<string>();
  const stage = useRef<HTMLDivElement>(null);
  const mounted = useRef(false);
  const inFlight = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const refresh = useCallback(async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setRefreshing(true);
    try {
      const next = await getActivity();
      if (mounted.current) {
        setSnapshot(next);
        setUpdatedAt(new Date());
        setFailed(false);
      }
    } catch {
      if (mounted.current) setFailed(true);
    } finally {
      inFlight.current = false;
      if (mounted.current) setRefreshing(false);
    }
  }, []);
  usePageRefresh(refresh, 5000);

  const { channels, connections, relays } = useMemo(() => snapshot ? activityMap(snapshot) : empty, [snapshot]);
  const selected = channels.find(({ key }) => key === selectedKey);
  const activeSessions = channels.reduce((count, channel) => count + channel.sessions.length, 0);

  useEffect(() => {
    if (!selectedKey) return;
    const details = document.getElementById('tracker-details');
    details?.focus({ preventScroll: true });
    details?.scrollIntoView?.({ block: window.innerWidth <= 760 ? 'start' : 'nearest' });
  }, [selectedKey]);

  useEffect(() => {
    if (selectedKey && !selected) setSelectedKey(undefined);
  }, [selectedKey, selected]);

  function closeDetails() {
    setSelectedKey(undefined);
    const buttons = stage.current?.querySelectorAll<HTMLButtonElement>('[data-channel-key]');
    Array.from(buttons ?? []).find((button) => button.dataset.channelKey === selectedKey)?.focus();
  }

  return (
    <div className="task-tracker" data-embedded={embedded || undefined} onKeyDown={(event) => { if (selected && event.key === 'Escape') closeDetails(); }}>
      <header className="tracker-page-heading">
        {!embedded && <div className="tracker-title-wrap">
          <span className="tracker-title-icon" aria-hidden="true"><Workflow size={25} strokeWidth={1.65} /></span>
          <div>
            <h1>{t('nav.taskTracker')}</h1>
            <p>{t('tracker.subtitle')}</p>
          </div>
        </div>}
        {embedded && <p className="tracker-embedded-hint">{t('tracker.subtitle')}</p>}
        <div className="tracker-tools">
          {snapshot && <span className="tracker-live" data-stale={failed}><i />{t(failed ? 'tracker.stale' : 'tracker.live')}</span>}
          <button className="tracker-refresh" type="button" onClick={refresh} disabled={refreshing}>
            <RefreshCw size={15} className={refreshing ? 'tracker-spinning' : ''} />{t('tracker.refresh')}
          </button>
        </div>
      </header>

      {((failed && snapshot) || snapshot?.dsh.status === 'error') && (
        <p className="tracker-notice" role="status"><CircleAlert size={17} aria-hidden="true" />{t(failed ? 'tracker.refreshError' : 'tracker.dshError')}</p>
      )}

      {snapshot && (
        <dl className="tracker-stats">
          <div><span className="tracker-stat-icon" data-tone="0" aria-hidden="true"><Hash size={19} /></span><dt>{t('tracker.channelCount')}</dt><dd>{channels.length}</dd></div>
          <div><span className="tracker-stat-icon" data-tone="1" aria-hidden="true"><Layers size={19} /></span><dt>{t('tracker.sessionCount')}</dt><dd>{activeSessions}</dd></div>
          <div><span className="tracker-stat-icon" data-tone="2" aria-hidden="true"><GitFork size={19} /></span><dt>{t('tracker.relayCount')}</dt><dd>{relays.length}</dd></div>
        </dl>
      )}

      <div className="tracker-board" data-has-channels={channels.length > 0}>
        <section className="tracker-map" aria-labelledby="tracker-map-title">
          <div className="tracker-panel-heading">
            <span className="tracker-panel-icon" aria-hidden="true"><Activity size={18} /></span>
            <h2 id="tracker-map-title">{t('tracker.channelMap')}</h2>
          </div>

          <div className="tracker-stage" ref={stage}>
            {channels.length ? (
              <>
                <RelayTracks stage={stage} connections={connections} />
                <ul className="tracker-grid">
                  {channels.map((channel) => {
                    const title = channelTitle(channel, t('tracker.unnamedChannel'));
                    const state = channel.sessions.some(({ kind }) => kind === 'working') ? 'working' : channel.sessions.length ? 'relaying' : 'sending';
                    const color = channelColor(channel.lead?.name || channel.name || channel.key);
                    return (
                      <li key={channel.key}>
                        <button type="button" data-channel-key={channel.key} data-tone={color} className="tracker-channel"
                          aria-expanded={channel === selected} aria-controls="tracker-details"
                          onClick={() => selected === channel ? closeDetails() : setSelectedKey(channel.key)}>
                          <span className="tracker-channel-meta">
                            <span className="tracker-platform">{platforms[channel.platform] ?? (channel.platform || t('tracker.bridge'))}</span>
                            {channel.lead && (
                              <span className="tracker-lead" title={t('tracker.channelLead', { name: channel.lead.name })}>
                                <Crown size={13} aria-hidden="true" /><span>{channel.lead.name}</span>
                              </span>
                            )}
                          </span>
                          <TrackerMascot lead={channel.lead} />
                          <strong><Hash size={15} aria-hidden="true" />{title}</strong>
                          <span className="tracker-channel-state" data-kind={state}><i />{t(`tracker.${state}`)}</span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </>
            ) : (
              <div className="tracker-empty" role="status">
                {snapshot ? <TrackerMascot resting /> : failed ? <CircleAlert size={32} /> : <LoaderCircle size={30} className="tracker-spinning" />}
                <strong>{t(snapshot ? 'tracker.emptyTitle' : failed ? 'tracker.loadError' : 'tracker.loading')}</strong>
                {snapshot && <><p>{t('tracker.emptyHint')}</p><OpenChannels /></>}
              </div>
            )}
          </div>

          <div className="tracker-map-footer">
            <span><ArrowRight size={17} aria-hidden="true" />{t('tracker.lineLegend')}</span>
            {updatedAt && <time dateTime={updatedAt.toISOString()}>{t('tracker.updated', { time: updatedAt.toLocaleTimeString(i18n.language) })}</time>}
          </div>
        </section>
        {channels.length > 0 && (
          <TrackerDetails channel={selected} connections={connections} relays={relays} onSelect={setSelectedKey} onClose={closeDetails} />
        )}
      </div>
    </div>
  );
}
