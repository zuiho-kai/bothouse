import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input } from '@/components/ui';
import { cancelKeyRequest, submitKeyRequest, type KeyRequest } from '@/api/keyRequests';

/**
 * The key prompt itself: which role needs a key for which provider, one password field, save or
 * cancel. The key goes only to the bridge, which writes it into the role's provider (a DSH role: the env
 * variable its model setup reads); nothing here keeps it after the request is sent.
 */
export function KeyRequestForm({ req, onDone }: { req: KeyRequest; onDone: (status: 'saved' | 'cancelled') => void }) {
  const { t } = useTranslation();
  const [key, setKey] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!key.trim()) return;
    setBusy(true);
    setError('');
    try {
      await submitKeyRequest(req.id, key);
      setKey('');
      onDone('saved');
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const cancel = async () => {
    setBusy(true);
    try {
      await cancelKeyRequest(req.id);
    } catch {
      // already finished: nothing left to cancel
    }
    setKey('');
    setBusy(false);
    onDone('cancelled');
  };

  return (
    <form onSubmit={submit} className="space-y-4" data-testid="key-request-form" autoComplete="off">
      <p className="text-sm text-ink-soft">
        {req.env
          ? t('keyRequest.explainDsh', { role: req.role || req.project })
          : t('keyRequest.explain', { role: req.role || req.project, provider: req.provider })}
      </p>
      {(req.base_url || req.model || req.env) && (
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs text-ink-mute">
          {req.base_url && (<><dt>{t('keyRequest.baseUrl')}</dt><dd className="break-all font-mono">{req.base_url}</dd></>)}
          {req.model && (<><dt>{t('keyRequest.model')}</dt><dd className="font-mono">{req.model}</dd></>)}
          {req.env && (<><dt>{t('keyRequest.env')}</dt><dd className="font-mono">{req.env}</dd></>)}
        </dl>
      )}
      <Input
        type="password"
        label={t('keyRequest.label')}
        value={key}
        onChange={e => setKey(e.target.value)}
        autoFocus
        autoComplete="new-password"
        spellCheck={false}
        data-testid="key-request-input"
      />
      <p className="text-xs text-ink-mute">{t('keyRequest.privacy')}</p>
      {error && <p className="text-sm text-danger" role="alert">{error}</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="secondary" onClick={cancel} disabled={busy}>{t('common.cancel')}</Button>
        <Button type="submit" disabled={busy || !key.trim()} data-testid="key-request-save">{t('common.save')}</Button>
      </div>
    </form>
  );
}
