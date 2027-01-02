import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, Clock, Cpu, RefreshCw, Send, Trash2 } from 'lucide-react';
import { listModels, setModel } from '@/api/providers';
import { switchProjectAccountHome } from '@/api/uxActions';

export interface QueuedPrompt {
  id: string;
  content: string;
  createdAt: number;
}

export interface RateLimitCardProps {
  project: string;
  vendor?: string;
  currentModel?: string;
  accountHome?: string;
  backupAccountHomes?: string[];
  coolingUntilMs: number;
  queuedPrompts: QueuedPrompt[];
  defaultSummary: string;
  onBackupSwitched: (newHome: string) => void;
  onModelSwitchedWithSummary: (model: string, summary: string) => void;
  onFlushQueuedNow: () => void;
  onRemoveQueued: (id: string) => void;
  onCooldownExpired: () => void;
}

function formatCountdown(remainingSec: number): string {
  const s = Math.max(0, Math.ceil(remainingSec));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(m).padStart(2, '0')}:${String(rem).padStart(2, '0')}`;
}

export function RateLimitCard({
  project,
  vendor,
  currentModel,
  accountHome,
  backupAccountHomes = [],
  coolingUntilMs,
  queuedPrompts,
  defaultSummary,
  onBackupSwitched,
  onModelSwitchedWithSummary,
  onFlushQueuedNow,
  onRemoveQueued,
  onCooldownExpired,
}: RateLimitCardProps) {
  const { t } = useTranslation();
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [selectedBackup, setSelectedBackup] = useState(backupAccountHomes[0] ?? '');
  const [switchingBackup, setSwitchingBackup] = useState(false);
  const [modelPanelOpen, setModelPanelOpen] = useState(false);
  const [models, setModels] = useState<string[]>([]);
  const [selectedModel, setSelectedModel] = useState('');
  const [loadingModels, setLoadingModels] = useState(false);
  const [switchingModel, setSwitchingModel] = useState(false);
  const [summaryDraft, setSummaryDraft] = useState(defaultSummary);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');

  useEffect(() => {
    if (backupAccountHomes.length > 0 && !backupAccountHomes.includes(selectedBackup)) {
      setSelectedBackup(backupAccountHomes[0]);
    }
  }, [backupAccountHomes, selectedBackup]);

  useEffect(() => {
    if (!modelPanelOpen) setSummaryDraft(defaultSummary);
  }, [defaultSummary, modelPanelOpen]);

  const remainingMs = Math.max(0, coolingUntilMs - nowMs);
  const isCooling = remainingMs > 0;

  useEffect(() => {
    if (coolingUntilMs <= Date.now()) return;
    const timer = window.setInterval(() => {
      const current = Date.now();
      setNowMs(current);
      if (current >= coolingUntilMs) {
        window.clearInterval(timer);
        onCooldownExpired();
      }
    }, 1000);
    return () => { window.clearInterval(timer); };
  }, [coolingUntilMs, onCooldownExpired]);

  if (!isCooling && queuedPrompts.length === 0) return null;

  const handleSwitchBackup = async () => {
    const target = selectedBackup || backupAccountHomes[0];
    if (!target || switchingBackup) return;
    setSwitchingBackup(true);
    setError('');
    setNotice('');
    try {
      await switchProjectAccountHome(project, target);
      setNotice(t('chat.rateLimitBackupSwitched', { home: target }));
      onBackupSwitched(target);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.error'));
    } finally {
      setSwitchingBackup(false);
    }
  };

  const handleToggleModelPanel = async () => {
    if (modelPanelOpen) {
      setModelPanelOpen(false);
      return;
    }
    setModelPanelOpen(true);
    setError('');
    if (models.length > 0) return;
    setLoadingModels(true);
    try {
      const res = await listModels(project);
      const list = res.models ?? [];
      setModels(list);
      const next = list.find(m => m !== currentModel) ?? list[0] ?? '';
      setSelectedModel(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.error'));
    } finally {
      setLoadingModels(false);
    }
  };

  const handleConfirmSwitchModel = async () => {
    if (!selectedModel || switchingModel) return;
    setSwitchingModel(true);
    setError('');
    setNotice('');
    try {
      await setModel(project, selectedModel);
      setModelPanelOpen(false);
      setNotice(t('chat.rateLimitModelSwitched', { model: selectedModel }));
      onModelSwitchedWithSummary(selectedModel, summaryDraft.trim());
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.error'));
    } finally {
      setSwitchingModel(false);
    }
  };

  const countdown = formatCountdown(remainingMs / 1000);

  return (
    <div className="mb-2.5 space-y-2" data-testid="ratelimit-container">
      {isCooling && (
        <div
          data-testid="ratelimit-blocker-card"
          role="status"
          className="rounded-xl border border-amber-500/35 bg-amber-50/90 px-3.5 py-2.5 text-xs text-amber-950 dark:bg-amber-950/35 dark:text-amber-100"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 items-center gap-2">
              <AlertTriangle size={14} className="shrink-0 text-amber-600 dark:text-amber-400" />
              <span className="font-semibold">{t('chat.rateLimitTitle')}</span>
              {vendor && (
                <span className="rounded bg-amber-500/15 px-1.5 py-0.5 font-mono text-[10px] uppercase">
                  {vendor}
                </span>
              )}
              <span
                data-testid="ratelimit-countdown"
                className="inline-flex items-center gap-1 rounded bg-white/80 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-amber-800 dark:bg-amber-900/50 dark:text-amber-200"
              >
                <Clock size={11} />
                {countdown}
              </span>
              {accountHome && (
                <span className="truncate font-mono text-[10px] opacity-75" title={accountHome}>
                  {accountHome}
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {backupAccountHomes.length > 0 && (
                <div className="flex items-center gap-1.5">
                  {backupAccountHomes.length > 1 && (
                    <select
                      aria-label={t('chat.rateLimitBackupSelect')}
                      value={selectedBackup}
                      onChange={e => setSelectedBackup(e.target.value)}
                      className="rounded-lg border border-amber-500/35 bg-white px-2 py-1 text-[11px] text-gray-900 dark:bg-gray-900 dark:text-gray-100"
                    >
                      {backupAccountHomes.map(home => (
                        <option key={home} value={home}>{home}</option>
                      ))}
                    </select>
                  )}
                  <button
                    type="button"
                    data-testid="ratelimit-switch-backup"
                    disabled={switchingBackup}
                    onClick={() => { void handleSwitchBackup(); }}
                    className="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-amber-700 disabled:opacity-50"
                  >
                    <RefreshCw size={11} className={switchingBackup ? 'animate-spin' : ''} />
                    {t('chat.rateLimitSwitchBackup')}
                  </button>
                </div>
              )}

              <button
                type="button"
                data-testid="ratelimit-switch-model-toggle"
                onClick={() => { void handleToggleModelPanel(); }}
                className="inline-flex items-center gap-1 rounded-lg border border-amber-600/35 bg-white/80 px-2.5 py-1 text-[11px] font-medium text-amber-900 hover:bg-white dark:bg-amber-900/40 dark:text-amber-100 dark:hover:bg-amber-900/60"
              >
                <Cpu size={11} />
                {t('chat.rateLimitSwitchModel')}
              </button>
            </div>
          </div>

          <p className="mt-1 text-[11px] text-amber-900/80 dark:text-amber-200/85">
            {backupAccountHomes.length > 0
              ? t('chat.rateLimitHasBackupHint')
              : t('chat.rateLimitNoBackupHint')}
          </p>

          {modelPanelOpen && (
            <div
              data-testid="ratelimit-switch-model-panel"
              className="mt-2.5 space-y-2 rounded-lg border border-amber-500/25 bg-white/90 p-2.5 dark:bg-gray-900/80"
            >
              <p className="text-[11px] font-medium text-gray-700 dark:text-gray-200">
                {t('chat.rateLimitExplicitModelNote')}
              </p>
              {loadingModels ? (
                <p className="text-[11px] text-gray-400">{t('common.loading')}</p>
              ) : models.length === 0 ? (
                <p className="text-[11px] text-gray-400">{t('globalTasks.noModelsAvailable')}</p>
              ) : (
                <>
                  <div className="flex flex-wrap items-center gap-2">
                    <select
                      data-testid="ratelimit-model-select"
                      value={selectedModel}
                      onChange={e => setSelectedModel(e.target.value)}
                      className="min-w-[180px] rounded-lg border border-gray-300 bg-white px-2.5 py-1 text-xs text-gray-900 dark:border-gray-700 dark:bg-gray-800 dark:text-white"
                    >
                      {models.map(m => (
                        <option key={m} value={m}>{m}</option>
                      ))}
                    </select>
                    <button
                      type="button"
                      data-testid="ratelimit-switch-model-confirm"
                      disabled={!selectedModel || switchingModel}
                      onClick={() => { void handleConfirmSwitchModel(); }}
                      className="inline-flex items-center gap-1 rounded-lg bg-accent px-2.5 py-1 text-xs font-medium text-white hover:bg-accent-dim disabled:opacity-50 dark:text-black"
                    >
                      {t('chat.rateLimitConfirmSwitchModel')}
                    </button>
                  </div>
                  <textarea
                    data-testid="ratelimit-summary-textarea"
                    rows={2}
                    value={summaryDraft}
                    onChange={e => setSummaryDraft(e.target.value)}
                    placeholder={t('chat.rateLimitSummaryPlaceholder')}
                    className="w-full rounded-lg border border-gray-300 bg-white px-2.5 py-1.5 text-xs text-gray-900 dark:border-gray-700 dark:bg-gray-800 dark:text-white"
                  />
                </>
              )}
            </div>
          )}

          {notice && <p className="mt-1.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">{notice}</p>}
          {error && <p className="mt-1.5 text-[11px] font-medium text-red-700 dark:text-red-300">{error}</p>}
        </div>
      )}

      {queuedPrompts.length > 0 && (
        <div
          data-testid="ratelimit-countdown-queue"
          className="rounded-xl border border-gray-200 bg-gray-50/90 px-3 py-2 text-xs dark:border-gray-700/80 dark:bg-gray-900/70"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="font-medium text-gray-700 dark:text-gray-200">
              {t('chat.rateLimitQueueTitle', { count: queuedPrompts.length })}
              {isCooling ? ` · ${countdown}` : ''}
            </span>
            <button
              type="button"
              data-testid="ratelimit-queue-send-now"
              onClick={onFlushQueuedNow}
              className="inline-flex items-center gap-1 rounded-md border border-gray-300 bg-white px-2 py-0.5 text-[11px] font-medium text-gray-700 hover:bg-gray-100 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700"
            >
              <Send size={10} />
              {t('chat.rateLimitQueueSendNow')}
            </button>
          </div>
          <ul className="mt-1.5 space-y-1">
            {queuedPrompts.map(item => (
              <li
                key={item.id}
                data-testid={`ratelimit-queued-item-${item.id}`}
                className="flex items-center justify-between gap-2 rounded-md bg-white px-2 py-1 text-[11px] text-gray-700 dark:bg-gray-800 dark:text-gray-200"
              >
                <span className="truncate">{item.content}</span>
                <button
                  type="button"
                  aria-label={t('common.delete')}
                  onClick={() => onRemoveQueued(item.id)}
                  className="shrink-0 text-gray-400 hover:text-red-500"
                >
                  <Trash2 size={11} />
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
