import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, Download, Loader2, PawPrint } from 'lucide-react';
import { Badge, Button, Card } from '@/components/ui';
import { cn } from '@/lib/utils';
import type { ExtendedRoleInfo } from '../pluginInterface';
import { getRoleKey } from '../roleAggregation';
import type { RoleBindings } from '@/api/roleBindings';
import type { InstalledPetPack, PetControlStatus, PetShowcasePack } from '@/api/pets';
import { BUILTIN_PET_SKINS, DEFAULT_PET_SKIN, isBuiltinPetSkin } from './petSkins';
import { PET_ADAPTER_ID } from './dshPetPlugin';
import { downloadProgressText, useShowcasePackDownload } from './useShowcasePackDownload';
import { PetPackDownloadDialog } from './PetPackDownloadDialog';

/** 显示大小滑杆范围（px 画框宽）：新桌宠默认 260（pet_packs.go petDefaultSize），右键「大小」写的也是这个值。 */
const SIZE_MIN = 160;
const SIZE_MAX = 600;
const SIZE_STEP = 20;
const SIZE_DEFAULT = 260;

export interface PetControlPanelProps {
  /** 已按 bridge/DSH 去重的成员列表，同一成员只出现一次 */
  roles: ExtendedRoleInfo[];
  bindings: RoleBindings;
  status: PetControlStatus;
  petPacks: InstalledPetPack[];
  petShowcase: PetShowcasePack[];
  /** 绑定未读出来或未登录时为 true，所有写操作禁用 */
  disabled: boolean;
  /** 保存绑定；成功 true。面板在成功后按需直接开桌宠（点一个就开）。 */
  onBindingChange: (roleKey: string, pluginId: string, changes: { enabled: boolean; avatar_pack?: string } | null) => Promise<boolean>;
  onStart: () => void;
  onStop: () => void;
  onSize: (roleKey: string, size: number) => void;
  onPacksChanged: () => void;
}

/**
 * 桌宠的简单控制卡（#3091）：开/关、给哪个成员、换形象（内置形象缩略图点选）、显示大小。
 * 角色表、事件模拟、形象包目录那些都在下面「高级」里，这里只有常用项。
 */
export function PetControlPanel({
  roles,
  bindings,
  status,
  petPacks,
  petShowcase,
  disabled,
  onBindingChange,
  onStart,
  onStop,
  onSize,
  onPacksChanged,
}: PetControlPanelProps) {
  // ── 成员选择：默认主角色（lead），其次已绑定的，再其次第一个 ──
  const fallbackKey = (() => {
    const lead = roles.find(r => r.lead);
    if (lead) return getRoleKey(lead);
    const bound = roles.find(r => bindings[getRoleKey(r)]?.some(b => b.plugin_id === PET_ADAPTER_ID && b.enabled));
    if (bound) return getRoleKey(bound);
    return roles.length ? getRoleKey(roles[0]) : '';
  })();
  const [pickedKey, setPickedKey] = useState('');
  const memberKey = roles.some(r => getRoleKey(r) === pickedKey) ? pickedKey : fallbackKey;
  const member = roles.find(r => getRoleKey(r) === memberKey);
  const memberName = member?.display_name || member?.name || '';

  const binding = bindings[memberKey]?.find(b => b.plugin_id === PET_ADAPTER_ID);
  const configured = !!binding?.enabled;
  /** 当前穿的内置形象 id；绑的是形象包或没绑时为 ''（空 avatar_pack = 默认形象） */
  const currentSkin = configured && isBuiltinPetSkin(binding?.avatar_pack || DEFAULT_PET_SKIN)
    ? binding?.avatar_pack || DEFAULT_PET_SKIN
    : '';
  const currentPackId = configured && binding?.avatar_pack && !isBuiltinPetSkin(binding.avatar_pack)
    ? binding.avatar_pack
    : '';

  // ── 开启桌宠：没配形象时先请用户点一个（「点一个就开」）──
  const [pickHint, setPickHint] = useState(false);
  const [acting, setActing] = useState(false);

  const pickLook = async (avatarPack: string) => {
    if (disabled || acting || !memberKey) return;
    setActing(true);
    try {
      const ok = await onBindingChange(memberKey, PET_ADAPTER_ID, { enabled: true, avatar_pack: avatarPack });
      if (ok) {
        setPickHint(false);
        if (status.state === 'stopped') onStart();
      }
    } finally {
      setActing(false);
    }
  };

  const toggle = () => {
    if (status.state === 'running') {
      onStop();
      return;
    }
    if (status.state === 'starting') return;
    if (!configured) {
      setPickHint(true);
      return;
    }
    onStart();
  };

  // ── 显示大小：拖动时本地先动，停 400ms 再写给运行中的桌宠 ──
  const liveSize = status.sizes?.[memberKey] ?? SIZE_DEFAULT;
  const [sizeDraft, setSizeDraft] = useState<number | null>(null);
  const sizeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    setSizeDraft(null);
  }, [memberKey]);
  useEffect(() => {
    if (sizeDraft != null && liveSize === sizeDraft) setSizeDraft(null);
  }, [liveSize, sizeDraft]);
  useEffect(() => () => {
    if (sizeTimer.current) clearTimeout(sizeTimer.current);
  }, []);
  const sizeShown = sizeDraft ?? liveSize;
  const sizeEnabled = status.state === 'running' && configured && !disabled;
  const changeSize = (px: number) => {
    setSizeDraft(px);
    if (sizeTimer.current) clearTimeout(sizeTimer.current);
    sizeTimer.current = setTimeout(() => onSize(memberKey, px), 400);
  };

  // ── 自定义形象：已装的点了就用，没下载的点了先下载、装好自动用 ──
  const [customOpen, setCustomOpen] = useState(false);
  const [pendingUse, setPendingUse] = useState('');
  const { errors: packErrors, download, cancel, asking, ask, closeAsk } = useShowcasePackDownload(petShowcase, onPacksChanged);
  useEffect(() => {
    if (!pendingUse) return;
    const failed = petShowcase.some(p => p.id === pendingUse && (p.fetch?.state === 'failed' || p.fetch?.state === 'canceled'));
    if (failed) {
      setPendingUse('');
      return;
    }
    if (!petPacks.some(p => p.id === pendingUse && !p.error)) return;
    const id = pendingUse;
    setPendingUse('');
    void pickLook(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [petPacks, petShowcase, pendingUse]);

  const downloadAndUse = async (packId: string) => {
    if (await download(packId)) setPendingUse(packId);
  };

  const { t } = useTranslation();
  const running = status.state === 'running';
  const starting = status.state === 'starting';
  // 没配形象时先只露出「开启桌宠」；点开后才列出内置形象（#3091 补充期望）。
  const showSkinGrid = configured || pickHint || running || starting;

  return (
    <Card className="border p-5 bg-surface">
      <div data-testid="pet-panel">
      {/* 标题 + 大开关：一眼看到「开启桌宠」 */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-2.5">
          <span className="flex h-9 w-9 items-center justify-center rounded-xl bg-accent-wash text-accent">
            <PawPrint size={19} />
          </span>
          <div>
            <div className="flex items-center gap-2">
              <h2 className="text-base font-bold text-ink">桌宠</h2>
              <span data-testid="pet-status-badge">
                <Badge
                  variant={running ? 'success' : starting ? 'warning' : 'outline'}
                  className="text-[11px]"
                >
                  {running ? '已开启' : starting ? '正在启动…' : '已关闭'}
                </Badge>
              </span>
            </div>
            <p className="mt-0.5 text-xs text-ink-soft">成员在桌面上陪你干活，忙闲、说话都有小动作。</p>
          </div>
        </div>
        <div className="flex flex-col gap-1 sm:items-end">
        <Button
          variant={running ? 'secondary' : 'primary'}
          size="md"
          onClick={toggle}
          disabled={starting || acting || (!running && disabled)}
          data-testid="pet-toggle-btn"
          className="shrink-0"
        >
          {starting && <Loader2 size={14} className="animate-spin" />}
          <span>{running ? '关闭桌宠' : starting ? '正在启动…' : '开启桌宠'}</span>
        </Button>
        {!running && !starting && (
          <p className="text-[11px] text-ink-soft" data-testid="pet-download-note">{t('plugins.petDownloadNote')}</p>
        )}
        </div>
      </div>

      {starting && (
        <p className="mt-2 text-xs text-ink-soft" data-testid="pet-starting-hint">
          第一次启动要下载桌宠组件，可能等几分钟；启动好后成员就会出现在桌面上。
        </p>
      )}
      {status.error && !starting && (
        <p className="mt-2 text-xs text-red-600" role="alert" data-testid="pet-error">
          {status.error}
        </p>
      )}

      {/* 成员 + 显示大小 */}
      <div className="mt-4 flex flex-col gap-4 border-t border-hairline pt-4 sm:flex-row sm:items-end sm:gap-8">
        <div className="flex items-center gap-2">
          <label htmlFor="pet-member-select" className="text-xs font-medium text-ink shrink-0">成员</label>
          <select
            id="pet-member-select"
            data-testid="pet-member-select"
            value={memberKey}
            onChange={e => setPickedKey(e.target.value)}
            className="h-8 rounded-md border border-hairline bg-surface px-2.5 text-xs font-medium text-ink shadow-xs focus:border-accent focus:outline-none"
          >
            {roles.map(r => {
              const k = getRoleKey(r);
              return (
                <option key={k} value={k}>
                  {r.display_name || r.name}{r.lead ? '（主角色）' : ''}
                </option>
              );
            })}
          </select>
        </div>
        <div className="flex items-center gap-2 flex-1 min-w-0">
          <label htmlFor="pet-size-slider" className="text-xs font-medium text-ink shrink-0">显示大小</label>
          <input
            id="pet-size-slider"
            type="range"
            min={SIZE_MIN}
            max={SIZE_MAX}
            step={SIZE_STEP}
            value={sizeShown}
            disabled={!sizeEnabled}
            data-testid="pet-size-slider"
            onChange={e => changeSize(Number(e.target.value))}
            className="w-40 accent-accent disabled:opacity-40"
          />
          <span className="text-xs text-ink-soft tabular-nums" data-testid="pet-size-value">{sizeShown} px</span>
          {!sizeEnabled && (
            <span className="text-[11px] text-ink-mute">{running ? '这个成员还没开桌宠' : '桌宠开着时可调'}</span>
          )}
        </div>
      </div>

      {/* 换形象：内置形象缩略图，点一个就换；桌宠关着时点一个就开 */}
      <div className="mt-4">
        <div className="flex items-baseline gap-2">
          <span className="text-xs font-medium text-ink">形象</span>
          <span className="text-[11px] text-ink-mute">
            {showSkinGrid ? `点一个就换${running ? '' : '；桌宠关着时点一个就开'}` : '点「开启桌宠」后先挑一个'}
          </span>
        </div>
        {pickHint && (
          <p className="mt-1.5 rounded-lg border border-accent/30 bg-accent-wash/20 px-2.5 py-1.5 text-xs text-ink" data-testid="pet-pick-hint">
            先给{memberName ? ` ${memberName} ` : '这个成员'}挑一个形象：点下面任意一个，桌宠就会出现在桌面上。
          </p>
        )}
        {showSkinGrid && (['自家角色', '模型'] as const).map(group => (
          <div key={group} className="mt-2.5">
            <p className="text-[11px] text-ink-mute mb-1.5">{group}</p>
            <div className="grid grid-cols-4 gap-2 sm:grid-cols-6">
              {BUILTIN_PET_SKINS.filter(s => s.group === group).map(skin => {
                const current = skin.id === currentSkin;
                return (
                  <button
                    key={skin.id}
                    type="button"
                    data-testid={`pet-skin-${skin.id}`}
                    disabled={disabled || acting}
                    onClick={() => void pickLook(skin.id)}
                    title={skin.name}
                    className={cn(
                      'flex flex-col items-center gap-1 rounded-xl border p-1.5 transition-colors disabled:opacity-60',
                      current
                        ? 'border-accent bg-accent-wash/20 ring-1 ring-accent'
                        : 'border-hairline bg-surface hover:border-hairline-strong hover:bg-surface-sunken/60'
                    )}
                  >
                    <img src={skin.thumb} alt={skin.name} loading="lazy" className="h-12 w-12 object-contain" />
                    <span className={cn('text-[11px] leading-none', current ? 'font-semibold text-ink' : 'text-ink-soft')}>
                      {skin.name}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>
        ))}

        {/* 自定义形象：单独入口；没下载的点了先下载，装好自动用 */}
        <div className="mt-3">
          <button
            type="button"
            data-testid="pet-custom-toggle"
            onClick={() => setCustomOpen(v => !v)}
            className="inline-flex items-center gap-1 text-xs font-medium text-ink-soft hover:text-ink transition-colors"
          >
            <ChevronDown size={13} className={cn('transition-transform', customOpen && 'rotate-180')} />
            <span>自定义形象</span>
            {currentPackId && <Badge variant="success" className="text-[10px]">正在用：{petPacks.find(p => p.id === currentPackId)?.name || currentPackId}</Badge>}
          </button>
          {customOpen && (
            <div className="mt-2 space-y-1.5" data-testid="pet-custom-section">
              {petPacks.length === 0 && petShowcase.length === 0 && (
                <p className="text-[11px] text-ink-mute">还没有可用的自定义形象包。</p>
              )}
              {petPacks.map(pack => (
                <div key={pack.id} className="flex items-center justify-between gap-2 rounded-lg border border-hairline bg-surface-sunken/40 px-2.5 py-1.5">
                  <div className="min-w-0">
                    <span className="text-xs font-medium text-ink">{pack.name}</span>
                    <span className="ml-2 text-[10px] text-ink-mute">{pack.error ? '包异常' : `${pack.actionCount} 个动作`}</span>
                  </div>
                  <button
                    type="button"
                    data-testid={`pet-custom-use-${pack.id}`}
                    disabled={disabled || acting || !!pack.error}
                    onClick={() => void pickLook(pack.id)}
                    className="shrink-0 rounded-md border border-hairline bg-surface px-2 py-1 text-[11px] font-medium text-ink hover:text-accent transition-colors disabled:opacity-60"
                  >
                    {currentPackId === pack.id ? '✓ 正在用' : '用这个'}
                  </button>
                </div>
              ))}
              {petShowcase.filter(p => !petPacks.some(inst => inst.id === p.id)).map(pack => {
                const f = pack.fetch;
                const down = f?.state === 'downloading';
                const err = packErrors[pack.id] || (f?.state === 'failed' ? f.error : '');
                return (
                  <div key={pack.id} className="rounded-lg border border-hairline bg-surface-sunken/40 px-2.5 py-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <div className="min-w-0">
                        <span className="text-xs font-medium text-ink">{pack.name}</span>
                        <span className="ml-2 text-[10px] text-ink-mute">约 {Math.round(pack.bytes / 1e6)} MB · {pack.license}</span>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <button
                          type="button"
                          data-testid={`pet-custom-download-${pack.id}`}
                          disabled={disabled || down}
                          onClick={() => ask(pack.id)}
                          className="inline-flex items-center gap-1 rounded-md border border-hairline bg-surface px-2 py-1 text-[11px] font-medium text-ink hover:text-accent transition-colors disabled:opacity-60"
                        >
                          {down ? <Loader2 size={11} className="animate-spin" /> : <Download size={11} />}
                          <span>{down ? downloadProgressText(f, pack.bytes) : '先下载'}</span>
                        </button>
                        {down && (
                          <button
                            type="button"
                            data-testid={`pet-custom-cancel-${pack.id}`}
                            onClick={() => void cancel(pack.id)}
                            className="rounded-md px-1.5 py-1 text-[11px] font-medium text-ink-soft hover:text-red-600 transition-colors"
                          >
                            取消
                          </button>
                        )}
                      </div>
                    </div>
                    {err && (
                      <p className="mt-1 text-[11px] text-red-600" data-testid={`pet-custom-error-${pack.id}`}>
                        {err}。默认形象不受影响。
                      </p>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
      </div>
      <PetPackDownloadDialog
        pack={asking}
        onClose={closeAsk}
        onConfirm={id => { closeAsk(); void downloadAndUse(id); }}
      />
    </Card>
  );
}
