import { useEffect, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { KeyRequestForm } from './KeyRequestForm';
import { listKeyRequests, type KeyRequest } from '@/api/keyRequests';

/**
 * /key-request?id=..: the small page the desktop window shows when an AI runs
 * "bothouse provider ask-key". With desktop=1 it goes back to the desktop page when done.
 */
export default function KeyRequestPage() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const id = params.get('id') ?? '';
  const desktop = params.get('desktop') === '1';
  const [req, setReq] = useState<KeyRequest | null>(null);
  const [state, setState] = useState<'loading' | 'open' | 'gone' | 'saved' | 'cancelled'>('loading');

  useEffect(() => {
    let alive = true;
    listKeyRequests()
      .then(({ requests }) => {
        if (!alive) return;
        const found = requests.find(r => r.id === id) ?? null;
        setReq(found);
        setState(found ? 'open' : 'gone');
      })
      .catch(() => alive && setState('gone'));
    return () => { alive = false; };
  }, [id]);

  const done = (status: 'saved' | 'cancelled') => {
    setState(status);
    if (desktop) window.setTimeout(() => navigate('/desktop', { replace: true }), 1200);
  };

  return (
    <div className="flex min-h-screen items-center justify-center bg-canvas p-4 text-ink">
      <div className="w-full max-w-md rounded-panel bg-surface p-6 shadow-ui-3" data-testid="key-request-page">
        <h1 className="mb-4 text-lg font-semibold tracking-tight">{t('keyRequest.title')}</h1>
        {state === 'loading' && <p className="text-sm text-ink-mute">{t('common.loading')}</p>}
        {state === 'open' && req && <KeyRequestForm req={req} onDone={done} />}
        {state === 'gone' && <p className="text-sm text-ink-soft">{t('keyRequest.gone')}</p>}
        {state === 'saved' && <p className="text-sm text-ink-soft" data-testid="key-request-saved">{t('keyRequest.saved', { role: req?.role || req?.project })}</p>}
        {state === 'cancelled' && <p className="text-sm text-ink-soft">{t('keyRequest.cancelled')}</p>}
      </div>
    </div>
  );
}
