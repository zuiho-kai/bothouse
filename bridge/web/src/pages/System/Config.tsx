import { useEffect, useState, useCallback } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, FileCode, RefreshCw, RotateCcw, ChevronDown, ChevronRight, Settings2 } from 'lucide-react';
import { Card, Button, PageHeader, LoadingState } from '@/components/ui';
import { getStatus, restartSystem, reloadConfig } from '@/api/status';
import { listRoles } from '@/api/roles';
import { shownName } from '@/api/projects';
import { useThemeStore, type Theme } from '@/store/theme';
import { cn } from '@/lib/utils';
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
  const [params] = useSearchParams();
  const isEmbed = params.get('embed') === 'desktop';
  const theme = useThemeStore((s) => s.theme);
  const setTheme = useThemeStore((s) => s.setTheme);

  const pickWindowTheme = (next: Theme) => {
    setTheme(next);
    try {
      if (window.parent && window.parent !== window) {
        window.parent.postMessage({ type: 'bothouse:set-theme', theme: next }, window.location.origin);
      }
    } catch {
      // ignore cross-frame errors
    }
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
      .then((s) => setVersion(s?.version || ''))
      .catch(() => {});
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

  return (
    <div className="space-y-6 animate-fade-in">
      <PageHeader
        icon={Settings2}
        title={t('system.title')}
        description={t('system.config')}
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

      {/* 全局窗口主题与版本单一归宿（去掉各子页重复的明暗切换按钮与底部常驻版本号噪音） */}
      <Card className="divide-y divide-hairline p-0">
        <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5" data-testid="settings-window-theme">
          <div>
            <div className="text-[13.5px] font-semibold text-ink">全局窗口主题</div>
            <div className="mt-0.5 text-xs text-ink-mute">全窗统一同步，去掉各子页重复的明暗按钮</div>
          </div>
          <div className="inline-flex rounded-[9px] bg-[#EFECE6] p-0.5 dark:bg-[#222530]">
            {(
              [
                { key: 'yellow' as Theme, active: theme === 'yellow' || theme === 'light', label: '暖石浅色' },
                { key: 'dark' as Theme, active: theme === 'dark', label: '曜石深色' },
                { key: 'system' as Theme, active: theme === 'system', label: '随系统' },
              ] as const
            ).map((opt) => (
              <button
                key={opt.key}
                type="button"
                onClick={() => pickWindowTheme(opt.key)}
                aria-pressed={opt.active}
                className={cn(
                  'rounded-[7px] px-3 py-1 text-xs font-semibold transition-colors',
                  opt.active
                    ? 'bg-white text-[#161618] shadow-sm dark:bg-[#15171E] dark:text-[#ECECEF]'
                    : 'text-[#78767E] hover:text-[#161618] dark:text-[#8C90A0] dark:hover:text-[#ECECEF]',
                )}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5" data-testid="settings-version-home">
          <div>
            <div className="text-[13.5px] font-semibold text-ink">
              当前版本 {version ? (version.startsWith('v') ? version : `v${version}`) : 'bothouse'}
            </div>
            <div className="mt-0.5 text-xs text-ink-mute">去掉每页页脚版本号，新版提醒集中在此查看</div>
          </div>
          <span className="inline-flex items-center rounded-full bg-emerald-500/12 px-2.5 py-0.5 text-[11.5px] font-semibold text-emerald-700 dark:text-emerald-400">
            已是最新
          </span>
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
