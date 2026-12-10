import { useEffect, useState, useCallback } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, FileCode, RefreshCw, RotateCcw, ChevronDown, ChevronRight, Settings2 } from 'lucide-react';
import { Card, Button, Badge, PageHeader, LoadingState } from '@/components/ui';
import { getStatus, restartSystem, reloadConfig } from '@/api/status';
import { getUpdate, type UpdateInfo } from '@/api/update';
import { listRoles } from '@/api/roles';
import { shownName } from '@/api/projects';
import api from '@/api/client';
import GlobalSettings from './GlobalSettings';

export default function SystemConfig() {
  const { t } = useTranslation();
  const [content, setContent] = useState('');
  const [format, setFormat] = useState<'toml' | 'json'>('toml');
  const [loading, setLoading] = useState(true);
  const [actionMsg, setActionMsg] = useState('');
  const [showRaw, setShowRaw] = useState(false);
  const [alerts, setAlerts] = useState<{ role: string; platform: string; notice: string }[]>([]);
  const [version, setVersion] = useState('');
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null);
  const [params] = useSearchParams();
  const isEmbed = params.get('embed') === 'desktop';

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
      .then((s) => setVersion(s?.version || ''))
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
    window.addEventListener('cc:refresh', handler);
    return () => window.removeEventListener('cc:refresh', handler);
  }, [fetchConfig]);

  const handleRestart = async () => {
    if (!confirm(t('system.restartConfirm'))) return;
    try {
      await restartSystem();
      setActionMsg(t('common.success'));
    } catch (e: any) {
      setActionMsg(e.message);
    }
  };

  const handleReload = async () => {
    if (!confirm(t('system.reloadConfirm'))) return;
    try {
      await reloadConfig();
      setActionMsg(t('common.success'));
      fetchConfig();
    } catch (e: any) {
      setActionMsg(e.message);
    }
  };

  const shownVersion = updateInfo?.current || version;
  const versionText = shownVersion ? (shownVersion.startsWith('v') || shownVersion === 'dev' ? shownVersion : `v${shownVersion}`) : 'bothouse';
  let versionBadgeVariant: 'outline' | 'info' | 'warning' | 'success' = 'outline';
  let versionBadgeText = t('system.versionChecking');
  if (updateInfo?.dev) {
    versionBadgeText = t('system.versionDev');
  } else if (updateInfo?.has_update) {
    const latest = updateInfo.latest ? (updateInfo.latest.startsWith('v') ? updateInfo.latest : `v${updateInfo.latest}`) : '';
    versionBadgeVariant = 'info';
    versionBadgeText = t('system.versionUpdate', { version: latest });
  } else if (updateInfo?.error) {
    versionBadgeVariant = 'warning';
    versionBadgeText = t('system.versionCheckFailed');
  } else if (updateInfo) {
    versionBadgeVariant = 'success';
    versionBadgeText = t('system.versionLatest');
  }

  return (
    <div className="space-y-6 animate-fade-in">
      <PageHeader
        icon={Settings2}
        title={t('system.title')}
        description={t('system.pageDesc')}
        actions={
          <>
            <Button variant="secondary" onClick={handleReload}>
              <RefreshCw size={16} /> {t('system.reload')}
            </Button>
            <Button variant="danger" onClick={handleRestart}>
              <RotateCcw size={16} /> {t('system.restart')}
            </Button>
          </>
        }
      />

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

      {/* 版本号单一归宿（去掉每页页脚常驻版本号噪音；外观主题由下方 GlobalSettings 唯一「外观」卡片统一控制） */}
      <Card className="px-5 py-3.5" data-testid="settings-version-home">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="text-[13.5px] font-semibold text-ink">
              {t('system.currentVersion')} {versionText}
            </div>
            <div className="mt-0.5 text-xs text-ink-mute">{t('system.versionHint')}</div>
          </div>
          <Badge variant={versionBadgeVariant}>{versionBadgeText}</Badge>
        </div>
      </Card>

      {actionMsg && (
        <div className="rounded-card bg-accent-wash px-4 py-2 text-sm text-accent-text ring-1 ring-accent/20">
          {actionMsg}
        </div>
      )}

      {/* Settings body keeps its own cards; the page title already names the section. */}
      <GlobalSettings hideHeader />

      {/* Raw config stays collapsed by default: it is a diagnostic view, not a daily action. */}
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
          <h3 className="text-sm font-semibold text-ink">{t('system.rawConfig', 'Raw Config')}</h3>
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
    </div>
  );
}
