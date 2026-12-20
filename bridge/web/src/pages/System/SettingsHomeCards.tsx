import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Bell, Cpu, Globe, MessageSquare, Palette, ArrowUpRight, Power, SlidersHorizontal, FileCode } from 'lucide-react';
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

const NOTIFICATION_KEYS = [
  'cron.silent',
  'instant_reply.enabled',
  'proactive.enabled',
  'proactive.min_gap',
  'proactive.progress',
] as const;

const COPY = {
  zh: {
    instantGroup: '头像与开机启动',
    batchGroup: '回复、限流与日志',
    rawGroup: '原始配置',
    entriesLabel: '设置常用入口',
    appearance: '外观',
    language: '语言',
    notifications: '通知',
    models: '模型',
    modelsDesc: '服务商与模型配置',
    apps: '聊天平台',
    appsDesc: 'Discord / QQ / 飞书等',
    panelLangTitle: '界面语言',
    panelLangHint: '立即切换整个设置与管理界面的显示语言。',
    botLangLink: '机器人聊天提示语言在下方「通用」中设置 ↗',
    notifyTitle: '通知',
    notifyHint: '控制定时任务开始通知、收到先回一句与主动消息频率。',
    notifyLoading: '正在读取通知开关…',
    notifyAll: '全部开关',
    notifySaved: '已保存',
    notifyRestart: '已保存，重启后生效',
    cronNotifyName: '定时任务开始时发通知',
    cronNotifyDesc: '开启后，定时任务开跑时会在频道发「开始执行」提醒。',
  },
  en: {
    instantGroup: 'Avatars and startup',
    batchGroup: 'Replies, limits and logs',
    rawGroup: 'Raw config',
    entriesLabel: 'Settings shortcuts',
    appearance: 'Appearance',
    language: 'Language',
    notifications: 'Notifications',
    models: 'Models',
    modelsDesc: 'Providers and models',
    apps: 'Chat platforms',
    appsDesc: 'Discord / QQ / Feishu',
    panelLangTitle: 'Interface language',
    panelLangHint: 'Applies immediately across the settings and management UI.',
    botLangLink: 'Bot chat notice language is in General below ↗',
    notifyTitle: 'Notifications',
    notifyHint: 'Controls scheduled-task start notices, instant replies, and proactive messages.',
    notifyLoading: 'Loading notification switches…',
    notifyAll: 'All switches',
    notifySaved: 'Saved',
    notifyRestart: 'Saved, takes effect after restart',
    cronNotifyName: 'Notify when scheduled tasks start',
    cronNotifyDesc: 'Send a start notice in chat when a scheduled task begins.',
  },
  ja: {
    instantGroup: 'アバターと自動起動',
    batchGroup: '返信・制限・ログ',
    rawGroup: '生の設定',
    entriesLabel: '設定ショートカット',
    appearance: '外観',
    language: '言語',
    notifications: '通知',
    models: 'モデル',
    modelsDesc: 'プロバイダーとモデル',
    apps: 'チャット連携',
    appsDesc: 'Discord / QQ / Feishu',
    panelLangTitle: '表示言語',
    panelLangHint: '設定・管理画面の表示言語をすぐに切り替えます。',
    botLangLink: 'ボットのチャット通知言語は下の「一般」にあります ↗',
    notifyTitle: '通知',
    notifyHint: '定期タスク開始通知や即時返信、能動メッセージを制御します。',
    notifyLoading: '通知スイッチを読み込み中…',
    notifyAll: 'すべて表示',
    notifySaved: '保存しました',
    notifyRestart: '保存しました（再起動後に反映）',
    cronNotifyName: '定期タスク開始時に通知する',
    cronNotifyDesc: '定期タスクの実行開始時にチャンネルへ通知を送ります。',
  },
} as const;

function copyFor(lang: string) {
  const base = (lang || '').toLowerCase();
  if (base.startsWith('zh')) return COPY.zh;
  if (base.startsWith('ja')) return COPY.ja;
  return COPY.en;
}

/**
 * First-class Settings Home shortcuts and top-level Appearance, Language, and Notification cards (#3112).
 */
export default function SettingsHomeCards({ isEmbed }: { isEmbed: boolean }) {
  const { i18n } = useTranslation();
  const lang = i18n.language || 'en';
  const zh = lang.toLowerCase().startsWith('zh');
  const C = copyFor(lang);
  const q = isEmbed ? '?embed=desktop' : '';

  const [features, setFeatures] = useState<FeatureState[] | null>(null);
  const [notifyBusy, setNotifyBusy] = useState('');
  const [notifyMsg, setNotifyMsg] = useState('');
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
    (f) => f.scope === 'global' && !f.unconfigured && NOTIFICATION_KEYS.includes(f.key as (typeof NOTIFICATION_KEYS)[number]),
  );

  const toggleNotify = async (f: FeatureState) => {
    setNotifyBusy(f.key);
    setNotifyMsg('');
    setNotifyErr('');
    try {
      const r = await setFeature({ key: f.key, on: !f.on });
      setFeatures(r.features ?? []);
      setNotifyMsg(r.restart_required ? C.notifyRestart : C.notifySaved);
    } catch (e) {
      setNotifyErr(e instanceof Error ? e.message : String(e));
    } finally {
      setNotifyBusy('');
    }
  };

  const changeUiLang = (code: string) => {
    void i18n.changeLanguage(code);
    try {
      localStorage.setItem('cc_lang', code);
    } catch {
      // ignore
    }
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
      <nav aria-label={C.entriesLabel} className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2.5" data-testid="settings-home-entries">
        <button type="button" onClick={() => jumpTo('settings-appearance')} className={entryCls} data-testid="settings-entry-appearance">
          <Palette size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.appearance}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-language')} className={entryCls} data-testid="settings-entry-language">
          <Globe size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.language}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-notifications')} className={entryCls} data-testid="settings-entry-notifications">
          <Bell size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.notifications}</span>
        </button>
        {/* 页面下半部分（折叠组和原始配置）也能从这里跳到（ux13）。 */}
        <button type="button" onClick={() => jumpTo('settings-instant')} className={entryCls} data-testid="settings-entry-instant">
          <Power size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.instantGroup}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-batch')} className={entryCls} data-testid="settings-entry-batch">
          <SlidersHorizontal size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.batchGroup}</span>
        </button>
        <button type="button" onClick={() => jumpTo('settings-raw')} className={entryCls} data-testid="settings-entry-raw">
          <FileCode size={16} className="shrink-0 text-accent" />
          <span className="text-sm font-medium text-ink">{C.rawGroup}</span>
        </button>
        <Link to={`/providers${q}`} className={entryCls} data-testid="settings-entry-models">
          <Cpu size={16} className="shrink-0 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{C.models}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="text-[11px] text-ink-mute">{C.modelsDesc}</p>
          </div>
        </Link>
        <Link to={`/apps${q}`} className={entryCls} data-testid="settings-entry-apps">
          <MessageSquare size={16} className="shrink-0 text-accent" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1 text-sm font-medium text-ink">
              <span>{C.apps}</span>
              <ArrowUpRight size={13} className="shrink-0 text-ink-mute" />
            </div>
            <p className="text-[11px] text-ink-mute">{C.appsDesc}</p>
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
              <h3 className="text-sm font-semibold text-ink">{C.panelLangTitle}</h3>
              <p className="text-[11px] text-ink-mute mt-0.5">{C.panelLangHint}</p>
            </div>
            <button type="button" onClick={() => jumpTo('settings-bot-language')} className="text-xs text-accent hover:underline">
              {C.botLangLink}
            </button>
          </div>
          <div className="flex flex-wrap gap-2" role="radiogroup" aria-label={C.panelLangTitle}>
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
              <h3 className="text-sm font-semibold text-ink">{C.notifyTitle}</h3>
              <p className="text-[11px] text-ink-mute mt-0.5">{C.notifyHint}</p>
            </div>
            <Link to={`/features${q}`} className="text-xs text-accent hover:underline inline-flex items-center gap-0.5" data-testid="settings-notifications-more">
              {C.notifyAll}
              <ArrowUpRight size={12} />
            </Link>
          </div>
          {notifyMsg && <p className="mb-2 text-xs text-emerald-600" data-testid="settings-notifications-saved">{notifyMsg}</p>}
          {notifyErr && <p className="mb-2 text-xs text-red-500" role="alert">{notifyErr}</p>}
          {features === null ? (
            <p className="text-xs text-ink-mute">{C.notifyLoading}</p>
          ) : (
            <ul className="divide-y divide-hairline">
              {notifyItems.map((f) => {
                // cron.silent means "do NOT notify when cron starts"; surface it positively as "notify on start".
                const isCronSilent = f.key === 'cron.silent';
                const checked = isCronSilent ? !f.on : f.on;
                const title = isCronSilent ? C.cronNotifyName : (zh ? f.name : f.name_en);
                const desc = isCronSilent ? C.cronNotifyDesc : (zh ? f.desc : f.desc_en);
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
