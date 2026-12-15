import { Gauge } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { RoleQuota, RoleQuotaResult } from '@/api/roles';
import { cn } from '@/lib/utils';
import { LOW, measuredWindows, quotaLeft } from '@dsh-shared/quota';

export function RoleCardQuota({ name, quota, result, loading, failed }: {
  name: string;
  quota?: RoleQuota;
  result?: RoleQuotaResult;
  loading: boolean;
  failed: boolean;
}) {
  const { t } = useTranslation();
  const value = result?.quota ?? quota;
  const windows = measuredWindows(value);
  const balance = value?.balance;
  const reason = failed || result?.failed
    ? t('roles.quotaReadFailed', '暂时无法读取额度')
    : loading
      ? t('common.loading')
      : value?.kind === 'api'
        ? t('roles.balanceUnavailable', '服务商没有返回账户余额')
        : t('roles.quotaUnavailable', '当前接入没有可用的额度数据');

  return <div className="space-y-2" data-testid={`role-quota-${name}`}>
    <p className="flex items-center gap-1.5 text-[11px] text-ink-mute">
      <Gauge size={12} className="shrink-0" />
      <span>{t('roles.quota', '模型额度：')}</span>
      {windows.length > 0 && <span className="ml-auto">{t('roles.quotaRemaining', '剩余')}</span>}
      {balance && <span className="ml-auto font-mono tabular-nums">{balance.currency} {balance.amount.toFixed(2)}</span>}
      {!balance && windows.length === 0 && <span className="text-ink-soft">{reason}</span>}
    </p>
    {windows.length > 0 && <div className="grid gap-x-4 gap-y-2" style={{ gridTemplateColumns: `repeat(${Math.min(windows.length, 2)}, minmax(0, 1fr))` }}>
      {windows.map((window, index) => {
        const remaining = quotaLeft(window);
        const used = Math.max(0, Math.min(100, window.used_percent ?? 100 - remaining));
        return <div key={window.name || index} className="space-y-1" data-testid={`quota-window-${window.label || index}`} title={t('roles.quotaUsed', '已用 {{pct}}%', { pct: used })}>
          <div className="flex items-baseline justify-between gap-2 text-[11px] text-ink-soft">
            <span>{window.label || window.name}</span>
            <span className="font-mono text-[10px] tabular-nums">{t('roles.quotaPercent', '剩 {{remaining}}%', { remaining })}</span>
          </div>
          <div className="h-1 w-full overflow-hidden rounded-full bg-surface-sunken">
            <div className={cn('h-full rounded-full', remaining < LOW ? 'bg-amber-500' : 'bg-accent')} style={{ width: `${remaining}%` }} />
          </div>
        </div>;
      })}
    </div>}
  </div>;
}
