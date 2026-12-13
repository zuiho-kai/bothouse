import { useCallback, useEffect, useState } from 'react';
import { listModels, setModel } from '@/api/providers';
import { errorMessage } from '@/components/DSHNotice';

export interface ProjectModelInfo {
  status: 'loading' | 'ready' | 'error';
  models: string[];
  current: string;
  error: string;
}

/** Runtime model choice for one bridge role. */
export function useProjectModels(project: string | undefined) {
  const [info, setInfo] = useState<ProjectModelInfo>({ status: 'loading', models: [], current: '', error: '' });
  const [choice, setChoice] = useState('');
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    if (!project) return;
    let alive = true;
    setInfo({ status: 'loading', models: [], current: '', error: '' });
    setChoice('');
    setSaveError('');
    setSaved(false);
    listModels(project).then((res) => {
      if (!alive) return;
      const models = res.models || [];
      const current = res.current || '';
      setInfo({ status: 'ready', models, current, error: '' });
      setChoice(current || models[0] || '');
    }).catch((e: unknown) => {
      if (!alive) return;
      setInfo({ status: 'error', models: [], current: '', error: errorMessage(e) });
    });
    return () => { alive = false; };
  }, [project]);

  const choose = useCallback((model: string) => {
    setChoice(model);
    setSaved(false);
  }, []);

  const save = useCallback(async () => {
    if (!project || !choice) return false;
    setSaving(true);
    setSaveError('');
    setSaved(false);
    try {
      const res = await setModel(project, choice);
      const current = res.model || choice;
      setInfo((prev) => ({ ...prev, current }));
      setChoice(current);
      setSaved(true);
      return true;
    } catch (e: unknown) {
      setSaveError(errorMessage(e));
      return false;
    } finally {
      setSaving(false);
    }
  }, [project, choice]);

  return { info, choice, choose, saving, saveError, saved, save };
}

export type ProjectModelsController = ReturnType<typeof useProjectModels>;
