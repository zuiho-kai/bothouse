import { useEffect, useState } from 'react';
import { cancelShowcasePack, fetchShowcasePack, type PetFetchStatus, type PetShowcasePack } from '@/api/pets';

/**
 * 开源形象包下载的共用逻辑（#3091）：点了先弹确认框，确认后才从作者仓库下载，下载进行中每 2 秒刷新一次列表
 * （2 秒：与桌宠读角色绑定的轮询一致，pet.go pollBindings）。高级里的形象包目录和
 * 桌宠卡的「自定义形象」都用这一份。
 */
export function useShowcasePackDownload(showcase: PetShowcasePack[], onChanged?: () => void) {
  const downloading = showcase.some(p => p.fetch?.state === 'downloading');
  useEffect(() => {
    if (!downloading || !onChanged) return;
    const t = setInterval(onChanged, 2000);
    return () => clearInterval(t);
  }, [downloading, onChanged]);

  const [errors, setErrors] = useState<Record<string, string>>({});
  const setError = (id: string, err: unknown) =>
    setErrors(e => ({ ...e, [id]: err instanceof Error ? err.message : String(err) }));

  /** 等用户确认的那个包；确认框读它的大小、来源和许可。 */
  const [asking, setAsking] = useState<PetShowcasePack | null>(null);
  const ask = (id: string) => setAsking(showcase.find(p => p.id === id) || null);
  const closeAsk = () => setAsking(null);

  /** 触发下载；成功发起 true（失败原因进 errors，用于行内展示）。 */
  const download = async (id: string): Promise<boolean> => {
    setErrors(e => ({ ...e, [id]: '' }));
    try {
      await fetchShowcasePack(id);
    } catch (err) {
      setError(id, err);
      onChanged?.();
      return false;
    }
    onChanged?.();
    return true;
  };

  const cancel = async (id: string) => {
    try {
      await cancelShowcasePack(id);
    } catch (err) {
      setError(id, err);
    }
    onChanged?.();
  };

  return { downloading, errors, download, cancel, asking, ask, closeAsk };
}

const mb = (bytes = 0) => Math.round(bytes / 1e6);

/** 进度写成「已下 / 总共 MB（百分比）」，不用文件数。 */
export function downloadProgressText(f?: PetFetchStatus, packBytes = 0): string {
  const total = f?.totalBytes || packBytes;
  const got = Math.min(f?.bytes ?? 0, total);
  const pct = total ? Math.floor((got / total) * 100) : 0;
  return `下载中 ${mb(got)} / ${mb(total)} MB（${pct}%）`;
}
