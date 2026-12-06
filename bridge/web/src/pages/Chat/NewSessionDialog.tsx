import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Button, Modal } from '@/components/ui';
import { readResetTarget, type ResetTarget } from '@/api/sessionReset';

interface Props {
  project: string;
  sessionKey: string;
  viewedId: string;
  send: (target: ResetTarget) => Promise<string | null>;
  onCreated: (id: string) => void;
  onClose: () => void;
}

export default function NewSessionDialog({ project, sessionKey, viewedId, send, onCreated, onClose }: Props) {
  const { t } = useTranslation();
  const [preview, setPreview] = useState<{ target: ResetTarget; label: string }>();
  const [notice, setNotice] = useState('');
  const [sending, setSending] = useState(false);
  const live = useRef(false);
  const submitted = useRef(false);

  useEffect(() => {
    live.current = true;
    let cancelled = false;
    readResetTarget(project, sessionKey).then(({ sessions, reset_target: target }) => {
      if (cancelled) return;
      if (!target?.revision || target.session_key !== sessionKey) {
        setNotice('chat.newUnavailable');
        return;
      }
      const label = sessions.find(s => s.id === target.session_id)?.name;
      setPreview({ target, label: label ? `${label} (${target.session_id})` : target.session_id });
    }).catch(() => { if (!cancelled) setNotice('chat.newUnavailable'); });
    return () => { cancelled = true; live.current = false; };
  }, [project, sessionKey]);

  async function confirm() {
    if (!preview || preview.target.session_id !== viewedId || submitted.current) return;
    submitted.current = true;
    setSending(true);
    try {
      const id = await send(preview.target);
      if (!live.current) return;
      if (id) { onCreated(id); return; }
      setNotice('chat.newChanged');
    } catch {
      if (live.current) setNotice('chat.newUnconfirmed');
    } finally {
      if (live.current) setSending(false);
    }
  }

  const different = preview && preview.target.session_id !== viewedId;
  return <Modal open onClose={onClose} title={t('cmd.new')}>
    <div className="space-y-3 text-sm text-ink-soft" role="status">
      {notice ? <p>{t(notice)}</p> : preview ? <>
        <p>{preview.label ? t('chat.newImpact', { session: preview.label }) : t('chat.newEmpty')}</p>
        {different && <p>{t('chat.newOther')}</p>}
      </> : <p>{t('common.loading')}</p>}
    </div>
    <div className="mt-5 flex flex-wrap items-center justify-end gap-2">
      <Button variant="secondary" onClick={onClose}>{t(sending ? 'common.close' : 'common.cancel')}</Button>
      {!notice && different && preview.target.session_id &&
        <Link className="text-sm text-accent-text underline" target="_blank" rel="noopener noreferrer"
          to={`/chat/${encodeURIComponent(project)}?session=${encodeURIComponent(preview.target.session_id)}`}>{t('chat.newOpenActive')}</Link>}
      {!notice && preview && !different &&
        <Button variant="danger" loading={sending} onClick={confirm}>{t('chat.newConfirm')}</Button>}
    </div>
  </Modal>;
}
