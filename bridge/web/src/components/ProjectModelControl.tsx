import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui';
import { withBase } from '@/lib/basePath';
import type { ProjectModelsController } from '@/lib/useProjectModels';

const selectClass = 'w-full px-3 py-2 text-sm rounded-lg border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-accent/50 disabled:opacity-60';

/** Select-and-save control for the runtime model of one bridge role. */
export function ProjectModelControl({ controller, onSaved }: {
  controller: ProjectModelsController;
  onSaved?: () => void;
}) {
  const { t } = useTranslation();
  const { info, choice, choose, saving, saveError, saved, save } = controller;

  if (info.status === 'loading') {
    return <p className="text-sm text-gray-500 dark:text-gray-400">{t('common.loading', 'Loading...')}</p>;
  }
  if (info.status === 'error' || info.models.length === 0) {
    return (
      <div>
        <p className="text-sm text-ink-soft">{info.status === 'error' ? t('projects.modelUnavailable') : t('projects.modelListEmpty')}</p>
        {info.status === 'error' ? <p className="mt-1 text-xs text-ink-mute break-all">{info.error}</p> : info.current && <p>{t('projects.modelNow')}: {info.current}</p>}
        <a className="mt-2 inline-block text-sm text-accent-text underline" href={withBase('/providers')}>{t('globalProviders.add')}</a>
      </div>
    );
  }

  const unchanged = choice === info.current;
  return (
    <div className="space-y-3">
      <div>
        <label className="block text-xs font-medium text-gray-600 dark:text-gray-400 mb-1">{t('projects.model', '模型')}</label>
        <select
          aria-label={t('projects.model', '模型')}
          value={choice}
          onChange={(e) => choose(e.target.value)}
          className={selectClass}
        >
          {info.current && !info.models.includes(info.current) && <option value={info.current}>{info.current}</option>}
          {info.models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
        <p className="mt-1 text-[11px] text-gray-400 dark:text-gray-500">{t('projects.modelNow', '当前')}: <span className="font-mono">{info.current || t('projects.modelDefault', '引擎默认模型')}</span></p>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button size="sm" loading={saving} disabled={!choice || unchanged} onClick={async () => { if (await save()) onSaved?.(); }}>{t('projects.saveModel', '保存模型')}</Button>
        {saved && <span role="status" className="text-sm text-green-600 dark:text-green-400">{t('projects.modelSaved', '模型已保存')}</span>}
        {saveError && <span role="alert" className="text-sm text-red-600 dark:text-red-400">{saveError}</span>}
      </div>
    </div>
  );
}
