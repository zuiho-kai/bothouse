import { useEffect, useState } from 'react';
import { fetchShowcasePack, type PetShowcasePack } from '@/api/pets';

/**
 * 开源形象包下载的共用逻辑（#3091）：点了才从作者仓库下载，下载进行中每 2 秒刷新一次列表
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
  /** 触发下载；成功发起 true（失败原因进 errors，用于行内展示）。 */
  const download = async (id: string): Promise<boolean> => {
    setErrors(e => ({ ...e, [id]: '' }));
    try {
      await fetchShowcasePack(id);
    } catch (err) {
      setErrors(e => ({ ...e, [id]: err instanceof Error ? err.message : String(err) }));
      onChanged?.();
      return false;
    }
    onChanged?.();
    return true;
  };
  return { downloading, errors, download };
}
