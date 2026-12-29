import { useEffect, useState, useCallback } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  FileCode,
  RefreshCw,
  RotateCcw,
  ChevronDown,
  ChevronRight,
  Settings2,
  Power,
  Palette,
  Cpu,
  SlidersHorizontal,
  Wrench,
} from 'lucide-react';
import { Card, Button, Badge, PageHeader, LoadingState } from '@/components/ui';
import { getStatus, restartSystem, reloadConfig } from '@/api/status';
import { getUpdate, type UpdateInfo } from '@/api/update';
import { listRoles } from '@/api/roles';
import { shownName } from '@/api/projects';
import { buildInfoTitle, versionTag } from '@/lib/utils';
import api from '@/api/client';
import GlobalSettings from './GlobalSettings';
import SettingsHomeCards from './SettingsHomeCards';
import AutostartSettingCard from '@/components/Autostart/AutostartSettingCard';
import ThemeSettingCard from '@/components/Theme/ThemeSettingCard';
import AvatarStyleSettingCard from '@/components/Avatar/AvatarStyleSettingCard';
import { LanguageSettingsCard, NotificationsSettingsCard } from './PreferenceCards';
import { cn } from '@/lib/utils';

type SettingsTab = 'general' | 'appearance' | 'connections' | 'behavior' | 'system';
const TABS: { id: SettingsTab; labelKey: string; icon: typeof Power }[] = [
  { id: 'general', labelKey: 'settings.tabGeneral', icon: Power },
  { id: 'appearance', labelKey: 'settings.tabAppearance', icon: Palette },
  { id: 'connections', labelKey: 'settings.tabConnections', icon: Cpu },
  { id: 'behavior', labelKey: 'settings.tabBehavior', icon: SlidersHorizontal },
  { id: 'system', labelKey: 'settings.tabSystem', icon: Wrench },
];
const TAB_IDS = new Set<string>(TABS.map((t) => t.id));

export default function SystemConfig() {
  const { t } = useTranslation();
  const [content, setContent] = useState('');
  const [format, setFormat] = useState<'toml' | 'json'>('toml');
  const [loading, setLoading] = useState(true);
  const [actionMsg, setActionMsg] = useState('');
  const [actionFailed, setActionFailed] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [showRaw, setShowRaw] = useState(false);
  const [alerts, setAlerts] = useState<{ role: string; platform: string; notice: string }[]>([]);
  const [version, setVersion] = useState('');
  const [build, setBuild] = useState<{ commit?: string; build_time?: string }>({});
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null);
  const [params, setParams] = useSearchParams();
  const isEmbed = params.get('embed') === 'desktop';
  const rawTab = params.get('tab') || 'general';
  const activeTab: SettingsTab = (TAB_IDS.has(rawTab) ? rawTab : 'general') as SettingsTab;

  const selectTab = (id: SettingsTab) => {
    const next = new URLSearchParams(params);
    if (id === 'general') next.delete('tab');
    else next.set('tab', id);
    setParams(next, { replace: true });
  };

  const fetchConfig = useCallback(async () => {
    setLoading(true);
    try {
      const text = await api.raw('/config');
      const trimmed = text.trim();
      if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
        try {
          const obj = JSON.parse(trimmed);
          setContent(JSON.stringify(obj, null, 2));
          setFormat('json');
        } catch {
          setContent(text);
          setFormat('toml');
        }
      } else {
        setContent(text);
        setFormat('toml');
      }
    } catch {
      setContent('');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchConfig();
    getStatus()
      .then((s) => { setVersion(s?.version || ''); setBuild({ commit: s?.commit, build_time: s?.build_time }); })
      .catch(() => {});
    getUpdate()
      .then(setUpdateInfo)
      .catch(() => setUpdateInfo({ current: '', latest: '', has_update: false, dev: false, download_url: '', error: 'unavailable' }));
    const loadAlerts = () => {
      listRoles()
        .then((res) => {
          const items: { role: string; platform: string; notice: string }[] = [];
          for (const r of res.roles ?? []) {
            for (const p of r.platforms ?? []) {
              if (p.notice) items.push({ role: shownName(r), platform: p.name, notice: p.notice });
            }
          }
          setAlerts(items);
        })
        .catch(() => {});
    };
    loadAlerts();
    const handler = () => {
      fetchConfig();
      loadAlerts();
    };
    window.addEventListener('focus', handler);
    return () => window.removeEventListener('focus', handler);
  }, [fetchConfig]);

  const handleReload = async () => {
    if (!window.confirm(t('system.reloadConfirm', '确定重载配置文件吗？'))) return;
    setReloading(true);
    setActionMsg('');
    setActionFailed(false);
    try {
      const r = await reloadConfig();
      const ts = new Date().toLocaleTimeString();
      const failed = r.projects_failed ?? {};
      const failedKeys = Object.keys(failed);
      if (failedKeys.length > 0) {
        setActionFailed(true);
        setActionMsg(t('system.reloadPartial', { time: ts, detail: failedKeys.map((k) => `${k}: ${failed[k]}`).join('; ') }));
      } else {
        setActionMsg(t('system.reloadDone', { time: ts }));
      }
      fetchConfig();
    } catch (e: any) {
      setActionFailed(true);
      setActionMsg(e.message || String(e));
    } finally {
      setReloading(false);
    }
  };

  const handleRestart = async () => {
    if (!window.confirm(t('system.restartConfirm', '确定重启服务吗？正在运行的任务会中断。'))) return;
    try {
      await restartSystem();
      setActionFailed(false);
      setActionMsg(t('system.restart'));
    } catch (e: any) {
      setActionFailed(true);
      setActionMsg(e.message || String(e));
    }
  };

  const versionText = version || t('system.versionChecking');
  const versionBadgeText = updateInfo?.dev
    ? t('system.versionDev')
    : updateInfo?.has_update
      ? t('system.versionUpdate', { version: versionTag(updateInfo.latest) })
      : updateInfo?.error
        ? t('system.versionCheckFailed')
        : t('system.versionLatest');
  const versionBadgeVariant: 'warning' | 'default' | 'success' = updateInfo?.has_update ? 'warning' : updateInfo?.dev ? 'default' : 'success';
  const badgeColor = versionBadgeVariant === 'warning'
    ? 'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300'
    : versionBadgeVariant === 'default'
      ? 'border-hairline bg-surface-sunken text-ink-mute'
      : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300';

  const jumpToBehaviorField = () => {
    selectTab('behavior');
    setTimeout(() => {
      document.getElementById('settings-bot-language')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }, 50);
  };

  return (
    <div className="space-y-5 animate-fade-in">
      <PageHeader
        icon={Settings2}
        title={t('settings.title')}
        description={t('system.pageDesc')}
        actions={
          <>
            <Button variant="secondary" onClick={handleReload} loading={reloading}>
              <RefreshCw size={16} /> {t('system.reload')}
            </Button>
            <Button variant="danger" onClick={handleRestart}>
              <RotateCcw size={16} /> {t('system.restart')}
            </Button>
          </>
        }
      />

      {actionMsg && (
        <div
          role={actionFailed ? 'alert' : 'status'}
          data-testid="system-action-msg"
          className={actionFailed
            ? 'rounded-card bg-red-50 px-4 py-2 text-sm text-red-600 ring-1 ring-red-500/20 dark:bg-red-900/20 dark:text-red-400'
            : 'rounded-card bg-accent-wash px-4 py-2 text-sm text-accent-text ring-1 ring-accent/20'}
        >
          {actionMsg}
        </div>
      )}

      {alerts.length > 0 && (
        <div
          data-testid="settings-alerts-home"
          className="space-y-2 rounded-card border border-[#E9DEC9] bg-[#FAF6F0] px-4 py-3 text-xs text-[#574B3A] dark:border-amber-500/25 dark:bg-amber-500/10 dark:text-amber-200"
        >
          {alerts.map((a, idx) => (
            <div key={idx} className="flex flex-wrap items-center justify-between gap-2">
              <span className="flex items-center gap-2">
                <AlertTriangle size={14} className="shrink-0 text-amber-600 dark:text-amber-400" />
                <span>
                  <b>需要注意：</b>
                  {a.role}（{a.platform}）— {a.notice}
                </span>
              </span>
              <Link
                to={isEmbed ? '/apps?embed=desktop' : '/apps'}
                className="shrink-0 rounded-md border border-[#D8C9AE] bg-white px-2.5 py-1 font-semibold text-[#3B3124] hover:bg-amber-50 dark:border-amber-500/30 dark:bg-transparent dark:text-amber-200"
              >
                去处理 ↗
              </Link>
            </div>
          ))}
        </div>
      )}

      {/* Windows-style settings shell: category rail on the left (compact horizontal strip on narrow screens), active category only on the right. */}
      <div className="flex flex-col gap-5 md:flex-row md:items-start" data-testid="settings-shell">
        <aside className="shrink-0 md:w-[196px]">
          <nav
            aria-label={t('settings.categoriesLabel')}
            className="flex gap-1.5 overflow-x-auto rounded-card bg-surface p-2 ring-1 ring-hairline md:flex-col md:overflow-visible"
            data-testid="settings-category-nav"
          >
            {TABS.map((item) => {
              const Icon = item.icon;
              const active = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => selectTab(item.id)}
                  aria-current={active ? 'page' : undefined}
                  data-testid={`settings-tab-${item.id}`}
                  className={cn(
                    'flex shrink-0 items-center gap-2.5 whitespace-nowrap rounded-lg px-3 py-2.5 text-left text-sm font-medium transition-colors',
                    active
                      ? 'bg-accent/10 text-accent-text ring-1 ring-accent/20'
                      : 'text-ink-soft hover:bg-ink/[0.04] dark:hover:bg-white/[0.06]',
                  )}
                >
                  <Icon size={16} className={active ? 'text-accent' : 'text-ink-mute'} />
                  <span>{t(item.labelKey)}</span>
                </button>
              );
            })}
          </nav>

          <div className="mt-3 hidden rounded-card bg-surface px-3.5 py-3 ring-1 ring-hairline md:block" data-testid="settings-version-home">
            <div className="text-xs font-semibold text-ink" title={buildInfoTitle(updateInfo?.commit || build.commit, updateInfo?.build_time || build.build_time)}>
              {t('system.currentVersion')} {versionText}
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
              <span className={cn('inline-flex items-center rounded-md border px-1.5 py-0.5 text-[11px] font-medium', badgeColor)}>
                {versionBadgeText}
              </span>
            </div>
            <p className="mt-1.5 text-[11px] leading-snug text-ink-mute">{t('system.versionHint')}</p>
          </div>
        </aside>

        <div className="min-w-0 flex-1">
          {/* Keep all categories mounted (hidden when inactive) so switching tabs never loses unsaved batch form drafts. */}
          <section hidden={activeTab !== 'general'} aria-label={t('settings.tabGeneral')} data-testid="settings-panel-general" className="space-y-4">
            <div>
              <h2 className="text-base font-semibold text-ink">{t('settings.tabGeneral')}</h2>
              <p className="mt-0.5 text-xs text-ink-mute">{t('settings.generalDesc')}</p>
            </div>
            <AutostartSettingCard />
            <LanguageSettingsCard onJumpBotLanguage={jumpToBehaviorField} />
            <NotificationsSettingsCard isEmbed={isEmbed} />
          </section>

          <section hidden={activeTab !== 'appearance'} aria-label={t('settings.tabAppearance')} data-testid="settings-panel-appearance" className="space-y-4">
            <div>
              <h2 className="text-base font-semibold text-ink">{t('settings.tabAppearance')}</h2>
              <p className="mt-0.5 text-xs text-ink-mute">{t('settings.appearanceDesc')}</p>
            </div>
            <div id="settings-appearance">
              <ThemeSettingCard />
            </div>
            <AvatarStyleSettingCard />
          </section>

          <section hidden={activeTab !== 'connections'} aria-label={t('settings.tabConnections')} data-testid="settings-panel-connections" className="space-y-4">
            <div>
              <h2 className="text-base font-semibold text-ink">{t('settings.tabConnections')}</h2>
              <p className="mt-0.5 text-xs text-ink-mute">{t('settings.connectionsDesc')}</p>
            </div>
            <SettingsHomeCards isEmbed={isEmbed} />
          </section>

          <section hidden={activeTab !== 'behavior'} aria-label={t('settings.tabBehavior')} data-testid="settings-panel-behavior" className="space-y-4">
            <div>
              <h2 className="text-base font-semibold text-ink">{t('settings.tabBehavior')}</h2>
              <p className="mt-0.5 text-xs text-ink-mute">{t('settings.behaviorDesc')}</p>
            </div>
            <GlobalSettings hideHeader hideAppearance variant="batch" />
          </section>

          <section hidden={activeTab !== 'system'} aria-label={t('settings.tabSystem')} data-testid="settings-panel-system" className="space-y-4">
            <div>
              <h2 className="text-base font-semibold text-ink">{t('settings.tabSystem')}</h2>
              <p className="mt-0.5 text-xs text-ink-mute">{t('settings.systemDesc')}</p>
            </div>
            <Card className="px-5 py-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <div className="text-sm font-semibold text-ink">{t('system.currentVersion')} {versionText}</div>
                  <p className="mt-1 text-xs text-ink-mute">{t('system.versionHint')}</p>
                </div>
                <Badge variant={versionBadgeVariant}>{versionBadgeText}</Badge>
              </div>
            </Card>
            <Card>
              <button
                type="button"
                onClick={() => setShowRaw(!showRaw)}
                aria-expanded={showRaw}
                className="flex w-full items-center gap-2 text-left"
              >
                {showRaw ? (
                  <ChevronDown size={16} className="text-ink-mute" />
                ) : (
                  <ChevronRight size={16} className="text-ink-mute" />
                )}
                <FileCode size={16} className="text-ink-mute" />
                <h3 className="text-sm font-semibold text-ink">{t('system.rawConfig', '原始配置文件')}</h3>
                <span className="rounded bg-surface-sunken px-1.5 py-0.5 font-mono text-[10px] uppercase text-ink-mute ring-1 ring-hairline">
                  {format}
                </span>
              </button>
              {showRaw && (
                <div className="mt-3">
                  {loading ? (
                    <LoadingState label={t('common.loading')} />
                  ) : (
                    <pre className="max-h-[65vh] overflow-auto whitespace-pre rounded-control bg-surface-sunken p-4 font-mono text-xs leading-relaxed text-ink-soft ring-1 ring-hairline">
                      {content || t('common.noData')}
                    </pre>
                  )}
                </div>
              )}
            </Card>
          </section>
        </div>
      </div>
    </div>
  );
}
