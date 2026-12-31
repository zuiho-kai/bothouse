import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { listModels, setModel } from '@/api/providers';
import { errorMessage } from '@/components/DSHNotice';
import { normalizeModelShortlist, readModelShortlist, writeModelShortlist } from './roleModelShortlist';

export interface ProjectModelInfo {
  status: 'loading' | 'ready' | 'error';
  models: string[];
  current: string;
  error: string;
}

export interface PendingModelChange {
  from: string;
  to: string;
  candidates: string[];
  /** The exact catalog the user reviewed; a write needs it unchanged on the server. */
  models: string[];
}

export type ModelSaveKind = '' | 'default' | 'candidates';

function uniqueModels(models: string[] | undefined): string[] {
  return [...new Set((models || []).filter(model => typeof model === 'string' && model.trim() !== ''))];
}

function sameModels(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every(model => b.includes(model));
}

/**
 * Runtime model choice for one bridge role.
 *
 * The candidate checklist is a local browser preference keyed by project (see roleModelShortlist);
 * the default model remains the bridge's. A default change is first shown to the caller as a
 * pending confirmation, then rechecked once before one POST and read back with a fresh GET.
 */
export function useProjectModels(project: string | undefined) {
  const { t } = useTranslation();
  const [info, setInfo] = useState<ProjectModelInfo>({ status: 'loading', models: [], current: '', error: '' });
  const [choice, setChoice] = useState('');
  const [enabled, setEnabledState] = useState<string[]>([]);
  const [savedEnabled, setSavedEnabled] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [saved, setSaved] = useState<ModelSaveKind>('');
  const [pending, setPending] = useState<PendingModelChange | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshNotice, setRefreshNotice] = useState<{ ok: boolean; text: string; count?: number } | null>(null);
  const projectRef = useRef(project);
  const busyRef = useRef(false);
  const loadRef = useRef(0);
  projectRef.current = project;

  const applyLoaded = useCallback((name: string, result: { models?: string[]; current?: string }) => {
    const models = uniqueModels(result.models);
    const current = result.current || '';
    const baseline = normalizeModelShortlist(models, current, readModelShortlist(name));
    setInfo({ status: 'ready', models, current, error: '' });
    setEnabledState(baseline);
    setSavedEnabled(baseline);
    // The Agent's list wins. A retired current default requires an explicit new choice; with no
    // current default at all, keep the old panel behaviour of proposing the first candidate.
    setChoice(current ? (models.includes(current) ? current : '') : baseline[0] || '');
    setPending(null);
  }, []);

  useEffect(() => {
    setPending(null);
    setSaveError('');
    setSaved('');
    setChoice('');
    setEnabledState([]);
    setSavedEnabled([]);
    setInfo({ status: 'loading', models: [], current: '', error: '' });
    if (!project) return;
    const request = ++loadRef.current;
    listModels(project).then(result => {
      if (request !== loadRef.current) return;
      applyLoaded(project, result);
    }).catch((e: unknown) => {
      if (request !== loadRef.current) return;
      setInfo({ status: 'error', models: [], current: '', error: errorMessage(e) });
    });
    return () => { loadRef.current += 1; };
  }, [project, applyLoaded]);

  // Re-ask the agent for its current catalog without dropping the list first, so a slow
  // handshake does not blank the picker and a failed probe can say so instead of leaving the
  // old list in place without a word. The initial load stays on the cheap cached path.
  const refresh = useCallback(async () => {
    if (!project || busyRef.current) return;
    const p = project;
    busyRef.current = true;
    setRefreshing(true);
    setRefreshNotice(null);
    try {
      const result = await listModels(p, { refresh: true });
      if (projectRef.current !== p) return;
      applyLoaded(p, result);
      setSaveError('');
      setSaved('');
      setRefreshNotice({ ok: true, text: '', count: uniqueModels(result.models).length });
    } catch (e: unknown) {
      if (projectRef.current !== p) return;
      setRefreshNotice({ ok: false, text: errorMessage(e) });
    } finally {
      busyRef.current = false;
      setRefreshing(false);
    }
  }, [project, applyLoaded]);

  const choose = useCallback((model: string) => {
    setChoice(model);
    setSaved('');
    setSaveError('');
    setPending(null);
  }, []);

  const setCandidates = useCallback((models: string[]) => {
    setEnabledState(models);
    setSaved('');
    setSaveError('');
    setPending(null);
  }, []);

  const requestSave = useCallback(async (): Promise<boolean> => {
    if (!project || busyRef.current || info.status !== 'ready') return false;
    if (!choice || !enabled.includes(choice)) {
      setSaveError(t('projects.modelPickDefault', '请从已勾选的候选中指定一个默认模型。'));
      return false;
    }
    setSaveError('');
    setSaved('');
    const p = project;
    const candidates = info.models.filter(model => enabled.includes(model));

    // Only the local shortlist changed: no default request, no service call.
    if (choice === info.current) {
      try {
        writeModelShortlist(p, candidates);
      } catch {
        setSaveError(t('projects.modelCandidatesSaveFailed', '无法保存本机候选，请检查浏览器是否允许本站点使用本地存储。'));
        return false;
      }
      setEnabledState(candidates);
      setSavedEnabled(candidates);
      setPending(null);
      setSaved('candidates');
      return true;
    }

    busyRef.current = true;
    setSaving(true);
    try {
      const latest = await listModels(p);
      if (projectRef.current !== p) return false;
      const latestModels = uniqueModels(latest.models);
      const latestCurrent = latest.current || '';
      if (!sameModels(latestModels, info.models) || latestCurrent !== info.current
          || !latestModels.includes(choice) || !enabled.includes(choice)) {
        applyLoaded(p, latest);
        setSaveError(t('projects.modelStale', '候选模型或默认值已变化，已重新读取，请核对后再保存。'));
        return false;
      }
      setPending({ from: latestCurrent, to: choice, candidates, models: latestModels });
      return true;
    } catch (e: unknown) {
      if (projectRef.current === p) setSaveError(errorMessage(e));
      return false;
    } finally {
      busyRef.current = false;
      setSaving(false);
    }
  }, [project, info.status, info.models, info.current, choice, enabled, applyLoaded, t]);

  const confirmChange = useCallback(async (): Promise<boolean> => {
    if (!project || busyRef.current || !pending) return false;
    const p = project;
    const review = pending;
    busyRef.current = true;
    setSaving(true);
    setSaveError('');
    setSaved('');
    try {
      let latest: { models?: string[]; current?: string };
      try {
        latest = await listModels(p);
      } catch (e: unknown) {
        if (projectRef.current === p) setSaveError(errorMessage(e));
        return false;
      }
      if (projectRef.current !== p) return false;
      const latestModels = uniqueModels(latest.models);
      const latestCurrent = latest.current || '';
      if (!sameModels(latestModels, review.models) || latestCurrent !== review.from
          || !latestModels.includes(review.to) || !review.candidates.every(model => latestModels.includes(model))) {
        applyLoaded(p, latest);
        setSaveError(t('projects.modelStale', '候选模型或默认值已变化，已重新读取，请核对后再保存。'));
        return false;
      }
      setPending(null);
      try {
        const response = await setModel(p, review.to);
        if (projectRef.current !== p) return false;
        if (response && response.model && response.model !== review.to) throw new Error('unexpected model');
        const readback = await listModels(p);
        if (projectRef.current !== p) return false;
        const readModels = uniqueModels(readback.models);
        const readCurrent = readback.current || '';
        if (readCurrent !== review.to || !review.candidates.every(model => readModels.includes(model))) {
          throw new Error('unconfirmed default');
        }
        let candidatesSaved = true;
        try {
          writeModelShortlist(p, review.candidates);
        } catch {
          candidatesSaved = false;
        }
        setInfo({ status: 'ready', models: readModels, current: readCurrent, error: '' });
        setChoice(readCurrent);
        setEnabledState(review.candidates);
        if (candidatesSaved) {
          setSavedEnabled(review.candidates);
          setSaved('default');
        } else {
          setSaveError(t('projects.modelDefaultChangedLocalFailed', 'Bothouse 已确认新默认，但本机候选未能保存。请重新读取后再保存候选。'));
        }
        return true;
      } catch {
        if (projectRef.current === p) {
          setSaveError(t('projects.modelChangeUnconfirmed', '未能确认默认模型是否已更改。请先重新读取核对，避免重复提交。'));
        }
        return false;
      }
    } finally {
      busyRef.current = false;
      setSaving(false);
    }
  }, [project, pending, applyLoaded, t]);

  const cancelChange = useCallback(() => {
    setPending(null);
    setSaved('');
    setSaveError('');
  }, []);

  const candidatesDirty = !sameModels(enabled, savedEnabled);
  const dirty = candidatesDirty || choice !== info.current;

  return {
    info, choice, choose, enabled, setCandidates, saving, saveError, saved, pending, dirty,
    requestSave, confirmChange, cancelChange, refreshing, refreshNotice, refresh,
  };
}

export type ProjectModelsController = ReturnType<typeof useProjectModels>;
