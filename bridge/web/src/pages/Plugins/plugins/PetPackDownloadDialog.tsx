import { ExternalLink } from 'lucide-react';
import { Button, Modal } from '@/components/ui';
import type { PetShowcasePack } from '@/api/pets';

/** 下载开源形象包前的确认：写明大小、来源和许可，确认了才开始下。 */
export function PetPackDownloadDialog({
  pack,
  onConfirm,
  onClose,
}: {
  pack: PetShowcasePack | null;
  onConfirm: (id: string) => void;
  onClose: () => void;
}) {
  return (
    <Modal open={!!pack} onClose={onClose} title={pack ? `下载形象包「${pack.name}」？` : ''}>
      {pack && (
        <div className="space-y-3 text-sm text-ink" data-testid="pet-download-confirm">
          <dl className="space-y-1.5 text-xs">
            <div className="flex gap-2"><dt className="w-10 shrink-0 text-ink-mute">大小</dt><dd>约 {Math.round(pack.bytes / 1e6)} MB</dd></div>
            <div className="flex gap-2">
              <dt className="w-10 shrink-0 text-ink-mute">来源</dt>
              <dd>
                <a href={pack.source} target="_blank" rel="noreferrer" className="inline-flex items-center gap-0.5 break-all hover:text-accent">
                  {pack.source.replace('https://github.com/', '')}
                  <ExternalLink size={11} className="shrink-0" />
                </a>
              </dd>
            </div>
            <div className="flex gap-2"><dt className="w-10 shrink-0 text-ink-mute">许可</dt><dd>{pack.license}</dd></div>
          </dl>
          <p className="text-xs text-ink-soft">从作者的仓库直接下到本机，下载中可以随时取消。</p>
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="secondary" size="sm" onClick={onClose} data-testid="pet-download-confirm-cancel">先不下</Button>
            <Button size="sm" onClick={() => onConfirm(pack.id)} data-testid="pet-download-confirm-ok">开始下载</Button>
          </div>
        </div>
      )}
    </Modal>
  );
}
