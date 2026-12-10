import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Modal } from '@/components/ui';
import { KeyRequestForm } from './KeyRequestForm';
import { listKeyRequests, type KeyRequest } from '@/api/keyRequests';

const POLL_MS = 3000;

/**
 * Shows a pending "provider ask-key" request as a dialog on every panel page, so the web panel
 * and a paired phone (which opens the panel through the collab proxy) can fill it in too.
 * Closing the dialog only hides it here; 取消 cancels the request.
 */
export function KeyRequestPrompt() {
  const { t } = useTranslation();
  const [pending, setPending] = useState<KeyRequest[]>([]);
  const [hidden, setHidden] = useState<string[]>([]);

  useEffect(() => {
    let alive = true;
    const poll = () =>
      listKeyRequests()
        .then(({ requests }) => alive && setPending(requests ?? []))
        .catch(() => undefined);
    void poll();
    const timer = window.setInterval(poll, POLL_MS);
    return () => { alive = false; window.clearInterval(timer); };
  }, []);

  const req = pending.find(r => !hidden.includes(r.id));
  if (!req) return null;
  const close = () => setHidden(h => [...h, req.id]);
  return (
    <Modal open onClose={close} title={t(req.kind === 'secret' ? 'keyRequest.secretTitle' : 'keyRequest.title')} className="max-w-md">
      <KeyRequestForm
        key={req.id}
        req={req}
        onDone={() => { close(); setPending(p => p.filter(r => r.id !== req.id)); }}
      />
    </Modal>
  );
}
