import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { listModels, setModel } from '@/api/providers';
import { Button } from '@/components/ui';

export function ProjectModelPicker({ project, onSaved }: { project: string; onSaved?: () => void }) {
  const { t } = useTranslation();
  const [catalog, setCatalog] = useState<{ models: string[]; current: string }>();
  const [selected, setSelected] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    let active = true;
    listModels(project).then(result => {
      if (!active) return;
      setCatalog(result);
      setSelected(result.current);
    }).catch(err => { if (active) setError(String(err.message ?? err)); });
    return () => { active = false; };
  }, [project]);

  async function save() {
    setSaving(true);
    setError('');
    try {
      const { model } = await setModel(project, selected);
      setSelected(model);
      setCatalog(current => current && { ...current, current: model });
      onSaved?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  const models = catalog ? [...new Set([catalog.current, ...catalog.models].filter(Boolean))] : [];
  return <div className="space-y-2">
    <div className="flex flex-wrap items-end gap-2">
      <label className="grid gap-1 text-sm font-medium text-ink">
        {t('providers.model')}
        <select className="rounded-control border border-hairline bg-surface px-3 py-2 text-ink" value={selected}
          disabled={saving || models.length === 0} onChange={event => setSelected(event.target.value)}>
          {!selected && <option value="">{t('dshManage.chooseModel')}</option>}
          {models.map(model => <option key={model} value={model}>{model}</option>)}
        </select>
      </label>
      <Button size="sm" disabled={!selected || selected === catalog?.current} loading={saving} onClick={save}>{t('common.save')}</Button>
    </div>
    {error && <p role="alert" className="text-sm text-red-600">{error}</p>}
    {!error && !catalog && <p role="status" className="text-sm text-ink-soft">{t('common.loading')}</p>}
    {catalog && models.length === 0 && <p className="text-sm text-ink-soft">{t('projects.noModels', 'This engine has not reported any selectable models.')}</p>}
  </div>;
}
