import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, Layers, Plug, RefreshCw } from 'lucide-react';
import { Badge, Button, EmptyState, LoadingState, Section } from '@/components/ui';
import { getStatus, type SystemStatus } from '@/api/status';
import { connectedSources, dshStatus, getDSHSummary, type DSHSummary } from '@/api/dsh';
import { DSHNotice, errorMessage } from '@/components/DSHNotice';
import { platformDisplayName } from '@/lib/platformMeta';

/**
 * 已连接平台 (#2739): what the roles are connected to right now, from /status plus a running DSH.
 *
 * This used to sit on /bridge next to the external adapters. The adapters moved to the DSH page
 * 「设备与外接端」; this list is about apps, so it lives on the apps page. The app cards above it
 * say what is configured; this says what is live. `refreshKey` lets the page's refresh button and
 * cc:refresh reload this section too.
 */
export default function ConnectedPlatforms({ refreshKey = 0 }: { refreshKey?: number }) {
  const { t } = useTranslation();
  const [status, setStatus] = useState<SystemStatus | null>(null);
  // A failed read is not an empty list: say "could not be loaded, retry" (#1026).
  const [statusError, setStatusError] = useState('');
  const [dsh, setDsh] = useState<DSHSummary | null>(null);
  const [dshError, setDshError] = useState('');
  const [loading, setLoading] = useState(true);

  const fetchData = useCallback(async () => {
    setLoading(true);
    try {
      const [statusResult, dshResult] = await Promise.allSettled([getStatus(), getDSHSummary()]);
      setStatus(statusResult.status === 'fulfilled' ? statusResult.value : null);
      setStatusError(statusResult.status === 'rejected' ? errorMessage(statusResult.reason) : '');
      setDsh(dshResult.status === 'fulfilled' ? dshResult.value : null);
      setDshError(dshResult.status === 'rejected' ? errorMessage(dshResult.reason) : '');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchData();
  }, [fetchData, refreshKey]);

  const statusReadFailed = statusError !== '';
  const platforms = connectedSources(status?.connected_platforms || [], dsh);

  return (
    <div className="space-y-4" data-testid="connected-platforms">
      <DSHNotice status={dshError ? 'error' : dsh ? dshStatus(dsh) : undefined} error={dshError || dsh?.error} />
      <Section
        title={t('bridge.connectedPlatforms')}
        description={t('bridge.platform')}
        actions={
          <Badge variant="outline">
            {statusReadFailed ? '-' : `${platforms.length} ${t('bridge.platform')}`}
          </Badge>
        }
      >
        {loading && !status && !statusReadFailed ? (
          <LoadingState label={t('common.loading')} />
        ) : statusReadFailed ? (
          <ReadFailure
            message={t('bridge.platformsReadFailed')}
            detail={statusError}
            retryLabel={t('bridge.retry')}
            retrying={loading}
            onRetry={fetchData}
          />
        ) : platforms.length === 0 ? (
          <EmptyState message={t('bridge.noPlatforms')} hint={t('bridge.noPlatformsHint')} icon={Layers} />
        ) : (
          <div className="flex flex-wrap gap-2">
            {platforms.map((p) => (
              <span
                key={p}
                className="inline-flex items-center gap-2 rounded-control bg-surface-sunken px-3 py-1.5 text-sm text-ink ring-1 ring-hairline"
              >
                <Plug size={14} strokeWidth={1.6} className="text-ink-mute" />
                {platformDisplayName(p, t)}
              </span>
            ))}
          </div>
        )}
      </Section>
    </div>
  );
}

// An unreachable bridge and a bridge with nothing connected must not look the same (#1026).
function ReadFailure({ message, detail, retryLabel, retrying, onRetry }: {
  message: string;
  detail: string;
  retryLabel: string;
  retrying: boolean;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div role="alert" className="rounded-card bg-amber-500/10 p-4 ring-1 ring-amber-500/25">
      <div className="flex items-start gap-3">
        <AlertTriangle size={18} strokeWidth={1.6} className="mt-0.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium text-ink">{message}</p>
          {detail && <p className="mt-1 break-words text-xs text-ink-soft">{detail}</p>}
          <p className="mt-1 text-xs text-ink-soft">{t('bridge.readFailedHint')}</p>
        </div>
        <Button size="sm" variant="secondary" onClick={onRetry} loading={retrying} data-testid="bridge-read-retry">
          <RefreshCw size={14} /> {retryLabel}
        </Button>
      </div>
    </div>
  );
}
