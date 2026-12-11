import { useEffect, useState } from 'react';
import { Gauge } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { getDSHMemberQuota } from '@/api/dsh';
import { getRoleBalance, type RoleInfo, type RoleQuota } from '@/api/roles';
import { cn } from '@/lib/utils';
import { LOW, measuredWindows, quotaLeft } from '../../../../../dsh/packages/client-ui-discord/src/shared/quota';

export function RoleCardQuota({ name, memberId, quota, roles }: {
  name: string;
  memberId?: string;
  quota?: RoleQuota;
  roles: RoleInfo[];
}) {
  const { t } = useTranslation();
  const source = memberId ? 'dsh' : quota?.kind === 'api' && !quota.balance ? 'api' : undefined;
  const [result, setResult] = useState<{ quota: RoleQuota | null; failed: boolean }>();

  useEffect(() => {
    if (!source) return;
    let current = true;
    async function load() {
      try {
        const value = source === 'dsh' ? await getDSHMemberQuota(memberId!) : await getRoleBalance(name);
        if (current) setResult({ quota: value, failed: false });
      } catch {
        if (current) setResult({ quota: null, failed: true });
      }
    }
    void load();
    return () => { current = false; };
  }, [memberId, name, roles, source]);

  const value = (source ? result?.quota : undefined) ?? quota;
  const windows = measuredWindows(value);
  const balance = value?.balance;
  const reason = source && result?.failed
    ? t('roles.quotaReadFailed', '暂时无法读取额度')
    : source && !result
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
        return <div key={window.name || index} className="space-y-1" data-testid={`quota-window-${window.label || index}`}>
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
