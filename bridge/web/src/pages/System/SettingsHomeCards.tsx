import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { saveInterfaceLanguage } from '../../../../../shared/interfaceLanguage';
import { Bell, Cpu, Globe, MessageSquare, Palette, ArrowUpRight } from 'lucide-react';
import { Card, Switch } from '@/components/ui';
import ThemeSettingCard from '@/components/Theme/ThemeSettingCard';
import { getFeatures, setFeature, type FeatureState } from '@/api/features';
import { cn } from '@/lib/utils';

const UI_LANGUAGES = [
  { code: 'zh', label: '简体中文' },
  { code: 'zh-TW', label: '繁體中文' },
  { code: 'en', label: 'English' },
  { code: 'ja', label: '日本語' },
  { code: 'ko', label: '한국어' },
  { code: 'es', label: 'Español' },
  { code: 'ru', label: 'Русский' },
] as const;

const NOTIFICATION_COPY = new Map([
  ['cron.silent', 'cron'],
  ['instant_reply.enabled', 'instantReply'],
  ['proactive.enabled', 'proactive'],
  ['proactive.min_gap', 'minGap'],
  ['proactive.progress', 'progress'],
]);

/**
 * First-class Settings Home shortcuts and top-level Appearance, Language, and Notification cards (#3112).
 */
export default function SettingsHomeCards({ isEmbed }: { isEmbed: boolean }) {
  const { t, i18n } = useTranslation();
  const q = isEmbed ? '?embed=desktop' : '';

  const [features, setFeatures] = useState<FeatureState[] | null>(null);
  const [notifyBusy, setNotifyBusy] = useState('');
  const [notifyMsg, setNotifyMsg] = useState<'settings.home.notifyRestart' | 'common.saved' | ''>('');
  const [notifyErr, setNotifyErr] = useState('');

  const loadFeatures = useCallback(() => {
    getFeatures()
      .then((r) => setFeatures(r.features ?? []))
      .catch((e) => setNotifyErr(e instanceof Error ? e.message : String(e)));
  }, []);

  useEffect(() => {
    loadFeatures();
  }, [loadFeatures]);

  const notifyItems = (features ?? []).filter(
    (f) => f.scope === 'global' && !f.unconfigured && NOTIFICATION_COPY.has(f.key),
  );

  const toggleNotify = async (f: FeatureState) => {
    setNotifyBusy(f.key);
    setNotifyMsg('');
    setNotifyErr('');
    try {
      const r = await setFeature({ key: f.key, on: !f.on });
      setFeatures(r.features ?? []);
      setNotifyMsg(r.restart_required ? 'settings.home.notifyRestart' : 'common.saved');
    } catch (e) {
      setNotifyErr(e instanceof Error ? e.message : String(e));
    } finally {
      setNotifyBusy('');
    }
  };

  const changeUiLang = (code: string) => {
    void i18n.changeLanguage(code);
    saveInterfaceLanguage(code);
  };

  const jumpTo = (id: string) => {
    const target = document.getElementById(id);
    const group = target?.closest('details');
    if (group) group.open = true;
    target?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };

  const entryCls = 'flex min-w-0 items-center gap-2.5 rounded-card bg-surface px-3.5 py-2.5 text-left [overflow-wrap:anywhere] ring-1 ring-hairline transition-colors hover:ring-accent/50';

  return (
    <div className="space-y-4">
      <nav aria-label={t('settings.home.entriesLabel')} className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-2.5" data-testid="settings-home-entries">
        <button type="button" onClick={() => jumpTo('settings-appearance')} className={entryCls} data-testid="settings-entry-appearance">
          <Palette size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{t('settings.appearance')}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-language')} className={entryCls} data-testid="settings-entry-language">
          <Globe size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{t('settings.home.language')}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-notifications')} className={entryCls} data-testid="settings-entry-notifications">
          <Bell size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{t('settings.home.notifications')}</span>
        </button>
        <Link to={`/providers${q}`} className={entryCls} data-testid="settings-entry-models">
          <Cpu size={16} className="shrink-0 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.models')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="text-[11px] text-ink-mute">{t('settings.home.modelsDesc')}</p>
          </div>
        </Link>
        <Link to={`/apps${q}`} className={entryCls} data-testid="settings-entry-apps">
          <MessageSquare size={16} className="shrink-0 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{t('nav.apps')}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="text-[11px] text-ink-mute">{t('settings.home.appsDesc')}</p>
          </div>
        </Link>
      </nav>

      <div id="settings-appearance">
        <ThemeSettingCard />
      </div>

      <div id="settings-language" data-testid="settings-language-card">
        <Card>
          <div className="flex flex-wrap items-start justify-between gap-2 mb-3">
            <div>
              <h3 className="text-sm font-semibold text-ink">{t('settings.home.panelLangTitle')}</h3>
              <p className="text-[11px] text-ink-mute mt-0.5">{t('settings.home.panelLangHint')}</p>
            </div>
            <button type="button" onClick={() => jumpTo('settings-bot-language')} className="text-xs text-accent hover:underline">
              {t('settings.home.botLangLink')}
            </button>
          </div>
          <div className="flex flex-wrap gap-2" role="radiogroup" aria-label={t('settings.home.panelLangTitle')}>
            {UI_LANGUAGES.map((l) => {
              const active = i18n.language === l.code;
              return (
                <button
                  key={l.code}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  onClick={() => changeUiLang(l.code)}
                  data-testid={`ui-lang-${l.code}`}
                  className={cn(
                    'px-3 py-1.5 rounded-lg border text-xs font-medium transition-colors',
                    active
                      ? 'border-accent bg-accent/10 text-accent'
                      : 'border-gray-200 dark:border-gray-700 text-ink-soft hover:bg-ink/[0.04] dark:hover:bg-white/[0.06]',
                  )}
                >
                  {l.label}
                </button>
              );
            })}
          </div>
        </Card>
      </div>

      <div id="settings-notifications" data-testid="settings-notifications-card">
        <Card>
          <div className="flex flex-wrap items-start justify-between gap-2 mb-3">
            <div>
              <h3 className="text-sm font-semibold text-ink">{t('settings.home.notifications')}</h3>
              <p className="text-[11px] text-ink-mute mt-0.5">{t('settings.home.notifyHint')}</p>
            </div>
            <Link to={`/features${q}`} className="text-xs text-accent hover:underline inline-flex items-center gap-0.5" data-testid="settings-notifications-more">
              {t('settings.home.notifyAll')}
              <ArrowUpRight size={12} />
            </Link>
          </div>
          {notifyMsg && <p className="mb-2 text-xs text-emerald-600" data-testid="settings-notifications-saved">{t(notifyMsg)}</p>}
          {notifyErr && <p className="mb-2 text-xs text-red-500" role="alert">{notifyErr}</p>}
          {features === null ? (
            <p className="text-xs text-ink-mute">{t('settings.home.notifyLoading')}</p>
          ) : (
            <ul className="divide-y divide-hairline">
              {notifyItems.map((f) => {
                // cron.silent means "do NOT notify when cron starts"; surface it positively as "notify on start".
                const isCronSilent = f.key === 'cron.silent';
                const checked = isCronSilent ? !f.on : f.on;
                const copy = NOTIFICATION_COPY.get(f.key);
                const title = t('settings.home.features.' + copy + '.title');
                const desc = t('settings.home.features.' + copy + '.description');
                return (
                  <li key={f.key} className="flex items-center justify-between gap-4 py-2.5" data-testid={`notify-row-${f.key}`}>
                    <div className="min-w-0">
                      <div className="text-sm font-medium text-ink">{title}</div>
                      <div className="text-xs text-ink-mute">{desc}</div>
                    </div>
                    <Switch on={checked} busy={notifyBusy === f.key} label={title} onClick={() => toggleNotify(f)} />
                  </li>
                );
              })}
            </ul>
          )}
        </Card>
      </div>
    </div>
  );
}
