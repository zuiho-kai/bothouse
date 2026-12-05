import { useCallback, useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { getSession, type SessionDetail } from '@/api/sessions';
import type { BridgeIncoming } from '@/hooks/useBridgeSocket';

export function useSessionTarget(project: string | undefined, session?: Pick<SessionDetail, 'id' | 'session_key' | 'active' | 'active_session_id'> | null) {
  const id = session?.id;
  const key = session?.session_key;
  const [observed, setObserved] = useState<{ project: string; id: string; activeId: string }>();
  const revision = useRef(0);
  const latest = observed?.project === project && observed?.id === id ? observed : undefined;
  const activeId = latest?.activeId ?? session?.active_session_id ?? '';
  const readOnly = !!id && (latest ? activeId !== id : session?.active === false);

  useEffect(() => {
    if (!project || !id) return;
    let live = true;
    const refresh = async () => {
      const request = ++revision.current;
      try {
        const detail = await getSession(project, id, 1);
        if (live && revision.current === request) setObserved({ project, id, activeId: detail.active ? id : detail.active_session_id || '' });
      } catch { /* Bridge checks the target again on send. */ }
    };
    window.addEventListener('focus', refresh);
    return () => { live = false; window.removeEventListener('focus', refresh); };
  }, [project, id]);

  const reject = useCallback((frame: BridgeIncoming) => {
    if (frame.type !== 'session_changed' || !project || !id || frame.project !== project ||
        frame.expected_session_id !== id || frame.session_key !== key) return false;
    ++revision.current;
    setObserved({ project, id, activeId: frame.active_session_id || '' });
    return true;
  }, [project, id, key]);
  return { activeId, readOnly, reject };
}

export function HistoricalSessionNotice({ draft, href }: { draft: string; href?: string }) {
  const { t } = useTranslation();
  return (
    <div className="space-y-2 rounded-xl bg-surface-sunken px-4 py-3 text-sm text-ink">
      <p role="status">{t('sessions.historyReadOnly')}</p>
      {draft && <label className="block text-ink-mute">{t('sessions.unsentDraft')}
        <textarea readOnly value={draft} className="mt-1 block w-full rounded-lg bg-surface p-2 text-ink" />
      </label>}
      {href && <Link className="text-accent-text underline" to={href} target="_blank" rel="noopener noreferrer">
        {t('sessions.openActiveSession')}
      </Link>}
    </div>
  );
}
