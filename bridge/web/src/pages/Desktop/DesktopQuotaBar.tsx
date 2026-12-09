import { useEffect, useState } from 'react';
import { getRoleBalance, type RoleInfo, type RoleQuota } from '@/api/roles';
import { shownName } from '@/api/projects';
import { resolveRoleAvatar, useAvatarStyle } from '@/lib/avatarMap';
import { cn } from '@/lib/utils';
import { QuotaBar } from '../../../../../dsh/packages/client-ui-discord/src/shared/QuotaBar.tsx';
import { quotaLeft, tightestWindow } from '../../../../../dsh/packages/client-ui-discord/src/shared/quota.ts';
import { zh, type ChannelsKey } from '../../../../../dsh/packages/client-ui-discord/src/client/locales.ts';

function avatarTone(name: string, agentType: string): string {
  const key = `${name} ${agentType}`.toLowerCase();
  if (key.includes('橘') || key.includes('claude')) return 'from-[#EA7B33] to-[#C95319]';
  if (key.includes('龙') || key.includes('codex') || key.includes('gpt')) return 'from-[#3B82F6] to-[#1D4ED8]';
  if (key.includes('鲸') || key.includes('dsh') || key.includes('deepseek')) return 'from-[#0EA5E9] to-[#0369A1]';
  if (key.includes('猫') || key.includes('gemini') || key.includes('agy') || key.includes('antigravity')) return 'from-[#EC4899] via-[#8B5CF6] to-[#F59E0B]';
  return 'from-[#27272A] to-[#09090B]';
}

function RoleQuotaAvatar({ role, label, avatarStyle, sizeClass }: {
  role: RoleInfo;
  label: string;
  avatarStyle: ReturnType<typeof useAvatarStyle>;
  sizeClass: string;
}) {
  const [brokenUrl, setBrokenUrl] = useState('');
  const src = resolveRoleAvatar({
    agentType: role.agent_type,
    model: role.conversation_model || role.model,
    name: label,
  }, avatarStyle);
  const showImg = !!src && brokenUrl !== src;
  return (
    <span
      className={cn(
        'relative inline-flex shrink-0 items-center justify-center overflow-hidden rounded-full bg-gradient-to-br text-[9px] font-bold text-white',
        sizeClass,
        avatarTone(label, role.agent_type),
      )}
    >
      {Array.from(label)[0] ?? 'A'}
      {showImg && (
        <img
          src={src}
          alt=""
          className="absolute inset-0 h-full w-full object-cover"
          onError={() => setBrokenUrl(src)}
        />
      )}
    </span>
  );
}

function translate(key: ChannelsKey, values?: Record<string, unknown>): string {
  return Object.entries(values ?? {}).reduce((text, [name, value]) => text.split('{' + name + '}').join(String(value)), String(zh[key]));
}

export function DesktopQuotaBar({ roles }: { roles: RoleInfo[] }) {
  const avatarStyle = useAvatarStyle();
  const [balances, setBalances] = useState<{ source: RoleInfo[]; quotas: Record<string, RoleQuota> }>({ source: roles, quotas: {} });
  useEffect(() => {
    let cancelled = false;
    setBalances({ source: roles, quotas: {} });
    for (const role of roles.filter(role => role.quota?.kind === 'api')) {
      void getRoleBalance(role.name).then(quota => {
        if (!cancelled) setBalances(current => ({ source: roles, quotas: { ...current.quotas, [role.name]: quota } }));
      }).catch(() => { /* The roles response already displays balance unknown. */ });
    }
    return () => { cancelled = true; };
  }, [roles]);
  return <QuotaBar t={translate} testId="desktop-quota-bar" entries={roles.map(role => {
    const label = shownName(role);
    const quota = (balances.source === roles && balances.quotas[role.name]) || role.quota;
    const tightest = tightestWindow(quota);
    return { id: role.name, name: label, model: role.conversation_model || role.model,
      quota, tightest, left: tightest ? quotaLeft(tightest) : undefined,
      avatar: <RoleQuotaAvatar role={role} label={label} avatarStyle={avatarStyle} sizeClass="h-[15px] w-[15px]" /> };
  })} />;
}
