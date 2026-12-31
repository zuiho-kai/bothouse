import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui';
import { withBase } from '@/lib/basePath';
import type { ProjectModelsController } from '@/lib/useProjectModels';

const searchClass = 'min-w-[10rem] flex-1 rounded-control border border-hairline bg-surface px-3 py-1.5 text-sm text-ink focus:outline-none focus:ring-2 focus:ring-accent/50 disabled:opacity-60';

/**
 * Select-and-save control for the default model of one bridge role.
 * The candidate checklist is a browser-local shortlist; only a default change calls the server,
 * and only after the user confirms the exact old/new pair shown here.
 */
export function ProjectModelControl({ controller, onSaved, roleName, sessionModel }: {
  controller: ProjectModelsController;
  onSaved?: () => void;
  roleName?: string;
  /** Model the role currently reports for its conversation, when one is known. */
  sessionModel?: string;
}) {
  const { t } = useTranslation();
  const radioName = useId();
  const [query, setQuery] = useState('');
  const [onlyShortlist, setOnlyShortlist] = useState(false);
  const [notice, setNotice] = useState('');
  const {
    info, choice, choose, enabled, setCandidates, saving, saveError, saved, pending, dirty,
    requestSave, confirmChange, cancelChange, refreshing, refreshNotice, refresh,
  } = controller;

  if (info.status === 'loading') {
    return <p role="status" className="text-sm text-gray-500 dark:text-gray-400">{t('common.loading', 'Loading...')}</p>;
  }
  if (info.status === 'error' || info.models.length === 0) {
    return (
      <div className="space-y-2">
        <p className="text-sm text-ink-soft">{info.status === 'error' ? t('projects.modelUnavailable') : t('projects.modelListEmpty')}</p>
        {info.status === 'error' ? <p className="mt-1 text-xs text-ink-mute break-all">{info.error}</p> : info.current && <p>{t('projects.modelNow')}: {info.current}</p>}
        {refreshNotice && !refreshNotice.ok && <p role="alert" className="mt-1 text-sm text-red-600 dark:text-red-400">{t('projects.modelReloadFailed', '重新读取模型失败：')}{refreshNotice.text}</p>}
        <div className="flex flex-wrap gap-3">
          <Button size="sm" variant="secondary" loading={refreshing} onClick={() => refresh()}>{t('projects.modelReload', '重新读取模型')}</Button>
          <a className="mt-1 inline-block text-sm text-accent-text underline" href={withBase('/providers')}>{t('globalProviders.add')}</a>
        </div>
      </div>
    );
  }

  const locked = saving || pending !== null || refreshing;
  const term = query.trim().toLowerCase();
  const visible = info.models.filter(model =>
    (!onlyShortlist || enabled.includes(model)) && (!term || model.toLowerCase().includes(term)));
  const retired = info.current !== '' && !info.models.includes(info.current);
  const defaultChanged = choice !== '' && choice !== info.current;

  const toggleCandidate = (model: string, include: boolean) => {
    if (locked) return;
    if (!include && model === choice) {
      setNotice(t('projects.modelLockDefault', '请先选择另一个默认模型，再取消勾选这一项。'));
      return;
    }
    const next = include ? [...enabled, model] : enabled.filter(item => item !== model);
    setCandidates(info.models.filter(item => next.includes(item)));
    setNotice('');
  };

  const handleSave = async () => {
    setNotice('');
    await requestSave();
  };

  const handleConfirm = async () => {
    if (await confirmChange()) onSaved?.();
  };

  const handleCancel = () => {
    cancelChange();
    setNotice(t('projects.modelChangeCancelled', '已取消更换，仍保留草稿'));
  };

  return (
    <div className="space-y-3" data-testid="project-model-control">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 text-xs text-ink-soft">
        <span>
          {t('projects.modelDefaultNow', '当前默认')}: <strong className="font-mono text-ink">{info.current || t('projects.modelDefault', '引擎默认模型')}</strong>
        </span>
        {sessionModel && (
          <span>
            {t('projects.modelSessionNow', '会话报告的模型')}: <span className="font-mono text-ink">{sessionModel}</span>
          </span>
        )}
        <Button size="sm" variant="ghost" className="-mr-1 h-7 px-2" loading={refreshing} disabled={locked} onClick={() => { setQuery(''); setOnlyShortlist(false); setNotice(''); refresh(); }}>
          {refreshing ? t('projects.modelReloading', '正在重新读取…') : t('projects.modelReload', '重新读取模型')}
        </Button>
      </div>

      {refreshNotice && (
        <p role={refreshNotice.ok ? 'status' : 'alert'} className={refreshNotice.ok ? 'text-xs text-ink-soft' : 'text-sm text-red-600 dark:text-red-400'}>
          {refreshNotice.ok
            ? t('projects.modelReloaded', '已从引擎重新读取模型（共 {{n}} 个）', { n: refreshNotice.count })
            : `${t('projects.modelReloadFailed', '重新读取模型失败：')}${refreshNotice.text}`}
        </p>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <input
          type="search"
          aria-label={t('projects.modelSearchPlaceholder', '搜索模型名称')}
          placeholder={t('projects.modelSearchPlaceholder', '搜索模型名称')}
          value={query}
          disabled={locked}
          onChange={event => setQuery(event.target.value)}
          className={searchClass}
        />
        <button
          type="button"
          aria-pressed={onlyShortlist}
          disabled={locked}
          onClick={() => setOnlyShortlist(value => !value)}
          className={`rounded-control border border-hairline bg-surface px-2.5 py-1.5 text-xs hover:bg-surface-sunken disabled:opacity-50 ${onlyShortlist ? 'text-ink ring-1 ring-accent/40' : 'text-ink-soft'}`}
        >
          {t('projects.modelShortlist', '我的候选')}
        </button>
        <span className="text-xs text-ink-mute">
          {t('projects.modelChecked', '已勾选')} {enabled.length} / {info.models.length}
        </span>
      </div>

      <p className="text-xs leading-5 text-ink-mute">{t('projects.modelCandidatesLocalHint', '「我的候选」只保存在这台浏览器，不改变服务端权限；其他设备、聊天命令和自动任务仍可使用 Agent 提供的全部模型。')}</p>

      {retired && (
        <p className="text-xs text-amber-700 dark:text-amber-400" role="status">
          {t('projects.modelRetiredDefault', '当前默认不在 Agent 返回的清单中，请从候选中重新指定默认模型。')}
        </p>
      )}

      <div className="overflow-hidden rounded-control border border-hairline">
        <div className="grid grid-cols-[minmax(0,1fr)_5rem] items-center gap-2 border-b border-hairline bg-surface-sunken px-3 py-1.5 text-xs text-ink-mute">
          <span>{t('projects.model', '模型')}</span>
          <span className="text-center">{t('projects.modelSetDefault', '设默认')}</span>
        </div>
        <div role="group" aria-label={t('projects.model', '模型')} className="max-h-72 overflow-y-auto bg-surface">
          {visible.map(model => {
            const checked = enabled.includes(model);
            const isDefault = choice === model;
            return (
              <div key={model} data-model={model} data-checked={checked} data-default={isDefault}
                className={`grid grid-cols-[minmax(0,1fr)_5rem] items-center gap-2 border-b border-hairline px-3 last:border-b-0 ${isDefault ? 'bg-surface-sunken' : ''}`}>
                <label className="flex min-h-10 min-w-0 cursor-pointer items-center gap-2.5 py-1.5">
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={locked}
                    aria-label={`${t('projects.modelCandidate', '候选模型')} ${model}`}
                    onChange={event => toggleCandidate(model, event.target.checked)}
                  />
                  <code className="break-all font-mono text-[13px] text-ink">{model}</code>
                  {model === info.current && (
                    <span className="shrink-0 rounded border border-hairline px-1.5 py-0.5 text-[11px] text-ink-mute">{t('projects.modelDefaultNow', '当前默认')}</span>
                  )}
                </label>
                <label className="flex min-h-10 cursor-pointer items-center justify-center">
                  <input
                    type="radio"
                    name={radioName}
                    checked={isDefault}
                    disabled={locked || !checked}
                    aria-label={`${t('projects.modelSetDefault', '设默认')} ${model}`}
                    onChange={() => { choose(model); setNotice(''); }}
                  />
                </label>
              </div>
            );
          })}
          {visible.length === 0 && (
            <p className="px-3 py-5 text-sm text-ink-soft">{t('projects.modelNoMatch', '没有匹配的模型。可清空搜索或关闭「我的候选」。')}</p>
          )}
        </div>
      </div>

      {notice && <p role="status" className="text-xs text-ink-soft">{notice}</p>}
      {saveError && <p role="alert" className="text-sm text-red-600 dark:text-red-400">{saveError}</p>}

      {pending ? (
        <div role="alertdialog" aria-label={t('projects.modelConfirmTitle', '确认更改默认模型')} className="space-y-3 rounded-control border border-accent/40 bg-surface-sunken p-3">
          <h3 className="text-sm font-semibold text-ink">{t('projects.modelConfirmTitle', '确认更改默认模型')}</h3>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
            {roleName && <><dt className="text-ink-mute">{t('projects.modelConfirmRole', '角色')}</dt><dd className="break-all text-ink">{roleName}</dd></>}
            <dt className="text-ink-mute">{t('projects.modelConfirmOldDefault', '原默认')}</dt>
            <dd className="break-all font-mono text-ink">{pending.from || t('projects.modelDefault', '引擎默认模型')}</dd>
            <dt className="text-ink-mute">{t('projects.modelConfirmNewDefault', '新默认')}</dt>
            <dd className="break-all font-mono font-semibold text-ink">{pending.to}</dd>
            <dt className="text-ink-mute">{t('projects.modelConfirmCandidates', '本机候选')}</dt>
            <dd className="text-ink">{pending.candidates.length}</dd>
          </dl>
          <p className="text-xs leading-5 text-ink-soft">{t('projects.modelConfirmEffect', '确认后，此角色之后新开的会话将使用新默认；已有会话保持原设置，其他设备也可能受影响。')}</p>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" loading={saving} onClick={handleConfirm}>{t('projects.modelConfirmButton', '确认更换')}</Button>
            <Button size="sm" variant="secondary" disabled={saving} onClick={handleCancel}>{t('common.cancel', '取消')}</Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" loading={saving} disabled={locked || !dirty || !choice || !enabled.includes(choice)} onClick={handleSave}>
            {defaultChanged ? t('projects.modelSaveDefault', '保存并更换默认') : t('projects.modelSaveCandidates', '保存候选')}
          </Button>
          <Button size="sm" variant="ghost" disabled={locked || enabled.length === info.models.length} onClick={() => { setCandidates([...info.models]); setNotice(''); }}>
            {t('projects.modelSelectAll', '全部勾选')}
          </Button>
          {saved === 'default' && <span role="status" className="text-sm text-green-600 dark:text-green-400">{t('projects.modelSavedVerified', '已从 Bothouse 读回并确认新默认')}</span>}
          {saved === 'candidates' && <span role="status" className="text-sm text-green-600 dark:text-green-400">{t('projects.modelCandidatesSaved', '已保存本机候选，默认模型未变')}</span>}
        </div>
      )}
    </div>
  );
}
