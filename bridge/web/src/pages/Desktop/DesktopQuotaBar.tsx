import { useState, useEffect } from 'react';
import type { RoleInfo, RoleQuotaWindow } from '@/api/roles';
import { shownName } from '@/api/projects';
import { resolveRoleAvatar, useAvatarStyle } from '@/lib/avatarMap';
import { cn } from '@/lib/utils';

const LOW_PCT = 20;
const MID_PCT = 50;
const MAX_INLINE = 5;

function quotaLeft(w: RoleQuotaWindow): number {
  return Math.max(0, Math.min(100, Math.round(w.remaining_percent ?? 100 - (w.used_percent ?? 0))));
}

function tightestWindow(role: RoleInfo): RoleQuotaWindow | undefined {
  const ws = role.quota?.windows ?? [];
  if (ws.length === 0) return undefined;
  return ws.reduce((a, b) => (quotaLeft(b) < quotaLeft(a) ? b : a));
}

function fmtShortReset(sec?: number): string {
  if (!sec || sec <= 0) return '';
  if (sec < 3600) return `${Math.max(1, Math.ceil(sec / 60))}m重置`;
  if (sec < 86400) return `${Math.max(1, Math.round(sec / 3600))}h重置`;
  return `${Math.max(1, Math.round(sec / 86400))}d重置`;
}

function fmtLongReset(sec?: number): string {
  if (!sec || sec <= 0) return '';
  if (sec < 3600) return `${Math.max(1, Math.ceil(sec / 60))} 分钟后重置`;
  if (sec < 86400) {
    const h = Math.floor(sec / 3600);
    const m = Math.round((sec % 3600) / 60);
    return m > 0 ? `${h} 小时 ${m} 分后重置` : `${h} 小时后重置`;
  }
  const d = Math.floor(sec / 86400);
  const h = Math.round((sec % 86400) / 3600);
  return h > 0 ? `${d} 天 ${h} 小时后重置` : `${d} 天后重置`;
}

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

/**
 * #2461: Persistent bottom quota micro-bar in DesktopShell — State A ONLY per user decision ("状态a就行"):
 * - Single 28px line flush in the Warm Stone / Obsidian window rim.
 * - Default expanded inline percentages + hover dual-window detail popover; NO collapse button / micro-capsule.
 * - Excludes connection status, busy/idle labels, and repeated lead model suffix.
 */
export function DesktopQuotaBar({ roles }: { roles: RoleInfo[] }) {
  const avatarStyle = useAvatarStyle();
  const [activeKey, setActiveKey] = useState<string | null>(null);
  const [overflowOpen, setOverflowOpen] = useState(false);

  useEffect(() => {
    if (!activeKey && !overflowOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setActiveKey(null);
        setOverflowOpen(false);
      }
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [activeKey, overflowOpen]);

  if (roles.length === 0) return null;

  const entries = roles
    .map((role) => {
      const w = tightestWindow(role);
      const left = w ? quotaLeft(w) : undefined;
      return { role, label: shownName(role), tightest: w, left };
    })
    .sort((a, b) => (a.left ?? 101) - (b.left ?? 101));

  const shouldGroup = entries.length > MAX_INLINE;
  const inlineEntries = shouldGroup ? entries.slice(0, 4) : entries;
  const overflowEntries = shouldGroup ? entries.slice(4) : [];
  const activeEntry = entries.find((e) => e.role.name === activeKey);

  return (
    <footer
      data-testid="desktop-quota-bar"
      aria-label="各角色实时剩余额度"
      onMouseLeave={() => {
        setActiveKey(null);
        setOverflowOpen(false);
      }}
      className="relative mt-1 flex h-[28px] shrink-0 select-none items-center justify-between gap-2 px-1.5 text-[11.5px] tabular-nums"
    >
      <div className="flex min-w-0 flex-nowrap items-center gap-1.5 overflow-hidden">
        <span className="inline-flex shrink-0 items-center gap-1 px-1 text-[11px] font-semibold text-[#78767E] dark:text-[#8C90A0]">
          <svg className="h-3 w-3 stroke-current" viewBox="0 0 24 24" fill="none" strokeWidth="1.8">
            <rect x="3" y="5" width="18" height="14" rx="4" />
            <line x1="7" y1="12" x2="14" y2="12" />
          </svg>
          额度
        </span>

        {inlineEntries.map(({ role, label, tightest, left }) => {
          const isLow = left !== undefined && left < LOW_PCT;
          const isMid = left !== undefined && !isLow && left < MID_PCT;
          const resetShort = isLow ? fmtShortReset(tightest?.reset_after_seconds) : '';

          return (
            <button
              key={role.name}
              type="button"
              data-testid={`desktop-quota-chip-${role.name}`}
              data-low={isLow || undefined}
              onMouseEnter={() => {
                setOverflowOpen(false);
                setActiveKey(role.name);
              }}
              onFocus={() => {
                setOverflowOpen(false);
                setActiveKey(role.name);
              }}
              onClick={() => setActiveKey((cur) => (cur === role.name ? null : role.name))}
              className={cn(
                'inline-flex h-[22px] shrink-0 items-center gap-1.5 rounded-full border pl-1 pr-2 text-[11.5px] shadow-[0_1px_1.5px_rgba(24,22,18,0.03)] transition-all',
                isLow
                  ? 'border-[#E07A2F]/45 bg-[#FFF3E6] text-[#B85614] dark:border-[#E07A2F]/45 dark:bg-[#E07A2F]/15 dark:text-[#FDBA74]'
                  : isMid
                    ? 'border-amber-500/30 bg-white/80 text-[#4A4950] dark:bg-[#1A1D26] dark:text-[#D8DAE3]'
                    : 'border-black/[0.08] bg-white/80 text-[#4A4950] dark:border-white/[0.08] dark:bg-[#1A1D26] dark:text-[#D8DAE3]',
                activeKey === role.name && 'ring-2 ring-[#E07A2F]/25',
              )}
            >
              <RoleQuotaAvatar role={role} label={label} avatarStyle={avatarStyle} sizeClass="h-[15px] w-[15px]" />
              <span className={cn('whitespace-nowrap font-medium text-[#161618] dark:text-[#ECECEF]', isLow && 'font-semibold text-[#7C2D12] dark:text-[#FED7AA]')}>
                {label}
              </span>
              {left !== undefined && (
                <span className={cn('h-1 w-[30px] shrink-0 overflow-hidden rounded-full', isLow ? 'bg-[#E07A2F]/20' : 'bg-[#E5E2D9] dark:bg-white/15')}>
                  <i
                    className={cn('block h-full rounded-full', isLow ? 'bg-[#E07A2F]' : isMid ? 'bg-amber-500' : 'bg-[#27272A] dark:bg-[#D8DAE3]')}
                    style={{ width: `${left}%` }}
                  />
                </span>
              )}
              <span className={cn('whitespace-nowrap font-semibold text-[#161618] dark:text-[#ECECEF]', isLow && 'font-bold text-[#B85614] dark:text-[#FDBA74]')}>
                {left !== undefined ? `${left}%` : '充足'}
              </span>
              {resetShort && <span className="whitespace-nowrap text-[10.5px] opacity-90">· {resetShort}</span>}
            </button>
          );
        })}

        {overflowEntries.length > 0 && (
          <button
            type="button"
            onMouseEnter={() => {
              setActiveKey(null);
              setOverflowOpen(true);
            }}
            onClick={() => setOverflowOpen((v) => !v)}
            className="inline-flex h-[22px] shrink-0 items-center gap-1 rounded-full border border-black/10 bg-[#E8E5DD] px-2.5 text-[11px] font-semibold text-[#161618] dark:border-white/10 dark:bg-[#222530] dark:text-[#ECECEF]"
          >
            +{overflowEntries.length} 充足
          </button>
        )}
      </div>

      <div className="hidden shrink-0 items-center sm:flex">
        <span className="text-[11px] text-[#9E9B95] dark:text-[#6E7282]">悬停看双窗明细</span>
      </div>

      {activeEntry && (
        <section
          role="dialog"
          data-testid="desktop-quota-popover"
          aria-label={`${activeEntry.label} 的额度`}
          className="absolute bottom-[33px] left-9 z-50 flex w-[296px] max-w-[calc(100vw-32px)] flex-col gap-2 rounded-[12px] border border-black/10 bg-white/98 p-3 text-[11.5px] text-[#161618] shadow-[0_14px_32px_-8px_rgba(24,22,18,0.22),0_4px_10px_-2px_rgba(24,22,18,0.08)] dark:border-white/10 dark:bg-[#1B1E27] dark:text-[#ECECEF]"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 font-semibold">
              <RoleQuotaAvatar role={activeEntry.role} label={activeEntry.label} avatarStyle={avatarStyle} sizeClass="h-4 w-4" />
              {activeEntry.label}
            </span>
            {(activeEntry.role.conversation_model || activeEntry.role.model) && (
              <span className="truncate font-mono text-[10.5px] text-[#78767E] dark:text-[#8C90A0]">
                {activeEntry.role.conversation_model || activeEntry.role.model}
              </span>
            )}
          </div>

          {(activeEntry.role.quota?.windows?.length ?? 0) === 0 ? (
            <div className="text-[11.5px] text-[#78767E] dark:text-[#8C90A0]">暂无配额窗口快照，按量或充足待命</div>
          ) : (
            <div className="flex flex-col gap-2">
              {activeEntry.role.quota!.windows!.map((w, idx) => {
                const left = quotaLeft(w);
                const low = left < LOW_PCT;
                const mid = !low && left < MID_PCT;
                const reset = fmtLongReset(w.reset_after_seconds);
                return (
                  <div key={w.name || idx} className="flex flex-col gap-1">
                    <div className="flex items-center justify-between gap-2 whitespace-nowrap text-[11px]">
                      <span className="text-[#78767E] dark:text-[#8C90A0]">{w.label || w.name || '额度窗口'}</span>
                      <b className={cn('font-semibold', low && 'text-[#B85614] dark:text-[#FDBA74]')}>
                        剩 {left}%{reset ? ` · ${reset}` : ''}
                      </b>
                    </div>
                    <div className="h-[5px] overflow-hidden rounded-full bg-[#ECEAE3] dark:bg-white/10">
                      <div
                        className={cn('h-full rounded-full', low ? 'bg-[#E07A2F]' : mid ? 'bg-amber-500' : 'bg-[#27272A] dark:bg-[#D8DAE3]')}
                        style={{ width: `${left}%` }}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>
      )}

      {overflowOpen && overflowEntries.length > 0 && (
        <section
          role="dialog"
          aria-label="更多充足角色"
          className="absolute bottom-[33px] left-9 z-50 flex w-[250px] flex-col gap-1.5 rounded-[12px] border border-black/10 bg-white/98 p-3 text-[11.5px] text-[#161618] shadow-lg dark:border-white/10 dark:bg-[#1B1E27] dark:text-[#ECECEF]"
        >
          {overflowEntries.map(({ role, label, left }) => (
            <div key={role.name} className="flex items-center justify-between">
              <span className="font-medium">{label}</span>
              <b className="font-semibold">{left !== undefined ? `${left}%` : '充足'}</b>
            </div>
          ))}
        </section>
      )}
    </footer>
  );
}
