import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Cpu, MessageSquare, Users, SlidersHorizontal, ArrowUpRight } from 'lucide-react';

/**
 * Business-configuration shortcuts (models/providers, roles, chat platforms, feature toggles),
 * kept in their own settings category so they do not sit on top of desktop app settings such as
 * start-at-login, theme, and interface language.
 */
export default function SettingsHomeCards({ isEmbed }: { isEmbed: boolean }) {
  const { t } = useTranslation();
  const q = isEmbed ? '?embed=desktop' : '';
  const entryCls = 'flex min-w-0 items-start gap-3 rounded-card bg-surface px-4 py-3.5 text-left [overflow-wrap:anywhere] ring-1 ring-hairline transition-colors hover:ring-accent/50';

  return (
    <div className="space-y-4">
      <p className="text-xs text-ink-mute leading-relaxed">{t('settings.connectionsHint')}</p>
      <nav aria-label={t('settings.home.entriesLabel')} className="grid grid-cols-1 sm:grid-cols-2 gap-3" data-testid="settings-home-entries">
        <Link to={`/providers${q}`} className={entryCls} data-testid="settings-entry-models">
          <Cpu size={18} className="shrink-0 mt-0.5 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.models')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="mt-0.5 text-xs text-ink-mute">{t('settings.home.modelsDesc')}</p>
          </div>
        </Link>
        <Link to={`/roles${q}`} className={entryCls} data-testid="settings-entry-roles">
          <Users size={18} className="shrink-0 mt-0.5 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.roles')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="mt-0.5 text-xs text-ink-mute">{t('settings.rolesEntryDesc')}</p>
          </div>
        </Link>
        <Link to={`/apps${q}`} className={entryCls} data-testid="settings-entry-apps">
          <MessageSquare size={18} className="shrink-0 mt-0.5 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.apps')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="mt-0.5 text-xs text-ink-mute">{t('settings.home.appsDesc')}</p>
          </div>
        </Link>
        <Link to={`/features${q}`} className={entryCls} data-testid="settings-entry-features">
          <SlidersHorizontal size={18} className="shrink-0 mt-0.5 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.features')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="mt-0.5 text-xs text-ink-mute">{t('settings.featuresEntryDesc')}</p>
          </div>
        </Link>
      </nav>
    </div>
  );
}
