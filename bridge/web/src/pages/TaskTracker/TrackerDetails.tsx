import { ArrowDownRight, ArrowLeftRight, ArrowRight, ArrowUpRight, GitFork, Hash, Radio, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import type { ChannelConnection, TrackerChannel, TrackerRelay } from './activityMap';
import { channelColor, TrackerMascot } from './TrackerMascot';

export const channelTitle = (channel: TrackerChannel, fallback: string) => channel.name || fallback;

export function TrackerDetails({ channel, connections, relays, onSelect, onClose }: {
  channel: TrackerChannel | undefined;
  connections: ChannelConnection[];
  relays: TrackerRelay[];
  onSelect: (key: string) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const nameOf = (item: TrackerChannel) => channelTitle(item, t('tracker.unnamedChannel'));
  const related = channel ? relays.filter(({ from, to }) => from === channel || to === channel) : [];
  const label = channel ? nameOf(channel) : t('tracker.channelGuide');

  return (
    <aside id="tracker-details" className="tracker-details" aria-labelledby="tracker-details-title" tabIndex={-1}>
      <div className="tracker-panel-heading">
        <span className="tracker-panel-icon" aria-hidden="true">{channel ? <Hash size={18} /> : <GitFork size={18} />}</span>
        <h2 id="tracker-details-title">{label}</h2>
        {channel && (
          <button className="tracker-icon-button" type="button" onClick={onClose} aria-label={t('tracker.close')}>
            <X size={19} />
          </button>
        )}
      </div>

      {channel ? (
        <div className="tracker-details-body">
          <section aria-labelledby="tracker-sessions">
            <h3 id="tracker-sessions">{t('tracker.sessions')} <span>{channel.sessions.length}</span></h3>
            {channel.sessions.length ? (
              <ul className="tracker-sessions">
                {channel.sessions.map((session) => (
                  <li key={session.key}>
                    <span className="tracker-role-avatar" data-tone={channelColor(session.title)} aria-hidden="true">
                      {Array.from(session.title)[0]?.toUpperCase() || '·'}
                    </span>
                    <span className="tracker-session-text">
                      <strong>{session.title}</strong>
                      <span>{session.name || t(session.kind === 'relay' ? 'tracker.relaySession' : 'tracker.activeSession')}</span>
                    </span>
                    <span className="tracker-session-state" data-kind={session.kind}>
                      {t(session.kind === 'relay' ? 'tracker.relaying' : 'tracker.working')}
                    </span>
                    {session.href && (
                      <Link to={session.href} className="tracker-icon-button tracker-session-link" aria-label={t('tracker.openSession', { role: session.title })}>
                        <ArrowUpRight size={16} />
                      </Link>
                    )}
                  </li>
                ))}
              </ul>
            ) : <p className="tracker-hint">{t('tracker.noLocalSessions')}</p>}
          </section>
          <section aria-labelledby="tracker-activity">
            <h3 id="tracker-activity">{t('tracker.relayActivity')} <span>{related.length}</span></h3>
            {related.length ? (
              <ul className="tracker-relays">
                {related.map(({ from, to, sender, recipient }) => {
                  const other = from === channel ? to : from;
                  return (
                    <li key={recipient.key}>
                      <span className="tracker-relay-icon" aria-hidden="true"><ArrowDownRight size={16} /></span>
                      <div>
                        <p className="tracker-relay-people">
                          <strong>{sender}</strong><ArrowRight size={13} aria-label={t('tracker.to')} /><strong>{recipient.role}</strong>
                        </p>
                        <p className="tracker-hint">{t(from === to ? 'tracker.inChannel' : from === channel ? 'tracker.outbound' : 'tracker.inbound')}</p>
                        {other !== channel && (
                          <button className="tracker-text-button" type="button" onClick={() => onSelect(other.key)}>
                            {nameOf(other)} <ArrowUpRight size={13} />
                          </button>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            ) : <p className="tracker-hint">{t('tracker.noRelays')}</p>}
          </section>
        </div>
      ) : (
        <div className="tracker-details-body">
          <div className="tracker-guide">
            <TrackerMascot resting />
            <strong>{t('tracker.pickChannel')}</strong>
            <p>{t('tracker.pickChannelHint')}</p>
          </div>
          <section aria-labelledby="tracker-activity">
            <h3 id="tracker-activity">{t('tracker.betweenChannels')}</h3>
            {connections.length ? (
              <ul className="tracker-channel-relays">
                {connections.map(({ from, to, bothWays }) => (
                  <li key={JSON.stringify([from.key, to.key])}>
                    <button type="button" className="tracker-text-button" onClick={() => onSelect(from.key)}>{nameOf(from)}</button>
                    {bothWays ? <ArrowLeftRight size={15} aria-label={t('tracker.bothWays')} /> : <ArrowRight size={15} aria-label={t('tracker.to')} />}
                    <button type="button" className="tracker-text-button" onClick={() => onSelect(to.key)}>{nameOf(to)}</button>
                  </li>
                ))}
              </ul>
            ) : <p className="tracker-hint"><Radio size={14} aria-hidden="true" /> {t('tracker.noCrossChannelRelays')}</p>}
          </section>
        </div>
      )}
    </aside>
  );
}
