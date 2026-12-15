import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Boxes,
  RotateCw,
  Coffee,
  Flame,
  HelpCircle,
  PartyPopper,
  AlertTriangle,
  MessageSquare,
  ChevronDown,
  Sliders,
} from 'lucide-react';
import { Badge, Button } from '@/components/ui';
import { listRoles } from '@/api/roles';
import type { DSHPluginsState } from '@/api/plugins';
import PluginList from './PluginList';
import type { ExtendedRoleInfo, RoleEvent, RoleEventType } from './pluginInterface';
import { getRoleKey, STATE_LABELS } from './roleAggregation';
import { dshPetPlugin, PET_ADAPTER_ID } from './plugins/dshPetPlugin';
import { PetControlPanel } from './plugins/PetControlPanel';
import { builtinPetSkin, isBuiltinPetSkin } from './plugins/petSkins';
import { getRoleBindings, saveRoleBindings, type RoleBindings, type RolePluginBinding } from '@/api/roleBindings';
import {
  getPetControl,
  listInstalledPetPacks,
  petControlAction,
  setPetSize,
  type InstalledPetPack,
  type PetControlStatus,
  type PetShowcasePack,
} from '@/api/pets';
import { subscribeRoleEvents, type RoleState } from '@/api/roleEvents';
import { dshOnlyRows } from '@/lib/dshMerge';
import api from '@/api/client';

const STREAM_RETRY_MS = 5000;
// 刚打开页面还在连时不算断线；这么久还没收到第一份状态才提示（#13）。
const STREAM_SLOW_MS = 8000;

function streamRole(state: RoleState, previous?: ExtendedRoleInfo): ExtendedRoleInfo {
  return {
    agent_type: '', model: '', current_task: '', paused: false, platforms: [],
    ...previous, ...state, busy: state.busy_count > 0, sessions_count: state.sessions.length,
    active_sessions: state.sessions.map(session => ({
      sessionId: session.session_key, type: session.status, timestamp: '',
    })),
  };
}

export default function PluginHubPage() {
  const [roles, setRoles] = useState<ExtendedRoleInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [apiError, setApiError] = useState(false);

  // The installed list is read once by the embedded PluginList section; the per-role table
  // reads the same list through onState instead of fetching it a second time (#2739).
  const [dshPluginsState, setDshPluginsState] = useState<DSHPluginsState | null>(null);
  const [pluginListReload, setPluginListReload] = useState(0);

  const [roleBindings, setRoleBindings] = useState<RoleBindings>({});
  const [bindingsReady, setBindingsReady] = useState(false);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const [bindingsError, setBindingsError] = useState('');
  const [petPacks, setPetPacks] = useState<InstalledPetPack[]>([]);
  const [petShowcase, setPetShowcase] = useState<PetShowcasePack[]>([]);
  const [packsError, setPacksError] = useState('');
  const [streamError, setStreamError] = useState(false);
  const [streamEpoch, setStreamEpoch] = useState(0);
  const hasSnapshot = useRef(false);
  const bindingsDisabled = !bindingsReady || saving || !api.getToken();

  // 桌宠进程状态（#3091）：starting 时轮询，第一次启动装依赖要几分钟。
  const [petStatus, setPetStatus] = useState<PetControlStatus>({ state: 'stopped' });
  const [petActionError, setPetActionError] = useState('');

  // Unified Role Events Store keyed by roleKey (source:name)
  const [liveEvents, setLiveEvents] = useState<Record<string, RoleEvent>>({});
  const [simEvents, setSimEvents] = useState<Record<string, RoleEvent>>({});
  const events = { ...liveEvents, ...simEvents };

  const [simTargetRoleKey, setSimTargetRoleKey] = useState<string>('');
  const [simulatedRoles, setSimulatedRoles] = useState<Record<string, RoleEventType>>({});

  // 同一成员只出现一次：DSH 把自己跑的成员又报一遍（dsh:<id>），与 bridge 项目同名时丢掉 DSH 副本
  //（dshMerge.ts dshOnlyRows；流里 dsh 行的前缀在 role_key 上，这里借用键名适配一下）。
  const visibleRoles = useMemo(() => {
    const bridgeNames = roles.filter(r => (r.source ?? 'bridge') !== 'dsh').map(r => r.name);
    return dshOnlyRows(
      roles.map(r => ({ row: r, name: getRoleKey(r) })),
      bridgeNames,
    ).map(x => x.row);
  }, [roles]);

  const handleRoleBindingChange = useCallback(async (
    roleKey: string, pluginId: string, changes: Partial<RolePluginBinding> | null,
  ): Promise<boolean> => {
    if (!bindingsReady || savingRef.current || !api.getToken()) return false;
    savingRef.current = true;
    setSaving(true);
    const current = roleBindings[roleKey] || [];
    const existing = current.find(binding => binding.plugin_id === pluginId);
    const updated = current.filter(binding => binding.plugin_id !== pluginId);
    if (changes) updated.push({ plugin_id: pluginId, enabled: false, ...existing, ...changes });
    const next = { ...roleBindings };
    if (updated.length) next[roleKey] = updated;
    else delete next[roleKey];
    try {
      const saved = await saveRoleBindings(next);
      setRoleBindings(saved.bindings);
      setBindingsError('');
      return true;
    } catch (err) {
      setBindingsError(err instanceof Error ? err.message : '角色配置保存失败');
      return false;
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [bindingsReady, roleBindings]);

  const fetchSettings = useCallback(async () => {
    const results = await Promise.allSettled([getRoleBindings(), listInstalledPetPacks()]);
    const [bindings, packs] = results;
    if (bindings.status === 'fulfilled') {
      setRoleBindings(bindings.value.bindings);
      setBindingsReady(true);
      setBindingsError('');
    } else {
      setBindingsReady(false);
      setBindingsError('角色绑定读取失败：' + String(bindings.reason));
    }
    if (packs.status === 'fulfilled') {
      setPetPacks(packs.value.installed);
      setPetShowcase(packs.value.showcase ?? []);
      setPacksError('');
    } else {
      setPetPacks([]);
      setPetShowcase([]);
      setPacksError('本机形象包读取失败：' + String(packs.reason));
    }
  }, []);

  const fetchRoles = useCallback(async (isManual = false) => {
    if (isManual) setRefreshing(true);
    try {
      const res = await listRoles();
      if (res && Array.isArray(res.roles) && res.roles.length > 0) {
        const merged = res.roles.map((r) => {
          const ext = r as ExtendedRoleInfo;
          return {
            ...r,
            source: ext.source || 'bridge',
            active_sessions: ext.active_sessions || [],
          };
        });
        if (!hasSnapshot.current) setRoles(merged);
        setApiError(false);
      } else {
        setRoles((prev) => (prev.length > 0 ? prev : []));
        setApiError(true);
      }
    } catch {
      setRoles((prev) => (prev.length > 0 ? prev : []));
      setApiError(true);
    } finally {
      setLoading(false);
      if (isManual) setRefreshing(false);
    }
  }, []);

  // ── 桌宠进程：读状态、开/关、调大小；starting 时每 3 秒看一眼 ──
  const refreshPetStatus = useCallback(async () => {
    try {
      setPetStatus(await getPetControl());
    } catch {
      // 读状态失败（老版本没有这个接口、或桥没起来）：保持上次状态，开关仍然可点，错误在点了之后才报。
    }
  }, []);

  const petAction = useCallback(async (action: 'start' | 'stop') => {
    setPetActionError('');
    try {
      setPetStatus(await petControlAction(action));
    } catch (err) {
      setPetActionError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  const handlePetSize = useCallback(async (roleKey: string, size: number) => {
    setPetActionError('');
    try {
      setPetStatus(await setPetSize(roleKey, size));
    } catch (err) {
      setPetActionError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  useEffect(() => {
    if (petStatus.state !== 'starting') return;
    const t = setInterval(refreshPetStatus, 3000);
    return () => clearInterval(t);
  }, [petStatus.state, refreshPetStatus]);

  useEffect(() => {
    fetchRoles();
    fetchSettings();
    refreshPetStatus();
  }, [fetchRoles, fetchSettings, refreshPetStatus]);

  useEffect(() => {
    const roleEvent = (state: RoleState, time: string): RoleEvent => ({
      roleKey: state.role_key, roleName: state.name, source: state.source,
      roleDisplayName: state.display_name, type: state.status, timestamp: time,
    });
    let retry: ReturnType<typeof setTimeout> | undefined;
    const slow = hasSnapshot.current ? undefined : setTimeout(() => { if (!hasSnapshot.current) setStreamError(true); }, STREAM_SLOW_MS);
    const unsubscribe = subscribeRoleEvents({
      snapshot(snapshot) {
        hasSnapshot.current = true;
        setStreamError(false);
        setApiError(false);
        setLoading(false);
        // 断线重连快照替换整个集合，清掉旧角色、旧会话和旧气泡。
        const states = snapshot.roles.map(state => state.source === 'dsh' && snapshot.dsh.status !== 'running'
          ? { ...state, online: false, status: 'error' as const, busy_count: 0, sessions: [] } : state);
        setRoles(previous => states.map(state => streamRole(state, previous.find(role => getRoleKey(role) === state.role_key))));
        setLiveEvents(Object.fromEntries(states.map(state => [state.role_key, roleEvent(state, snapshot.time)])));
        setSimEvents(previous => Object.fromEntries(Object.entries(previous).filter(([key]) => states.some(state => state.role_key === key))));
        setSimulatedRoles(previous => Object.fromEntries(Object.entries(previous).filter(([key]) => states.some(state => state.role_key === key))));
      },
      event(event) {
        setStreamError(false);
        setRoles(previous => {
          const old = previous.find(role => getRoleKey(role) === event.role_key);
          const updated = streamRole(event.role, old);
          return old ? previous.map(role => getRoleKey(role) === event.role_key ? updated : role) : [...previous, updated];
        });
        setLiveEvents(previous => ({ ...previous, [event.role_key]: {
          ...roleEvent(event.role, event.time), sessionId: event.session_key,
          speechText: event.type === 'speech' ? event.text : previous[event.role_key]?.speechText,
        } }));
      },
      error(closed) {
        setStreamError(true);
        // EventSource only retries dropped connections; after a non-200 answer (bridge restarting,
        // proxy 502) it stays closed for good, so the "正在重连" banner never went away. Retry here.
        if (closed && !retry) retry = setTimeout(() => setStreamEpoch(epoch => epoch + 1), STREAM_RETRY_MS);
      },
    });
    return () => { if (retry) clearTimeout(retry); if (slow) clearTimeout(slow); unsubscribe(); };
  }, [streamEpoch]);

  useEffect(() => {
    if (visibleRoles.length > 0 && simTargetRoleKey !== 'all') {
      const keys = visibleRoles.map((r) => getRoleKey(r));
      if (!keys.includes(simTargetRoleKey)) {
        setSimTargetRoleKey(keys[0]);
      }
    }
  }, [visibleRoles, simTargetRoleKey]);

  const handleEmitEvent = (type: RoleEventType) => {
    const now = new Date().toISOString();

    if (simTargetRoleKey === 'all') {
      const updatedEvents: Record<string, RoleEvent> = {};
      const nextSimMap: Record<string, RoleEventType> = {};

      visibleRoles.forEach((r) => {
        const k = getRoleKey(r);
        let speechText: string | undefined;
        if (type === 'speech') {
          speechText = `${r.display_name || r.name}：统一插件事件联动正常！`;
        }
        updatedEvents[k] = {
          roleKey: k,
          roleName: r.name,
          source: r.source || 'bridge',
          roleDisplayName: r.display_name,
          type,
          timestamp: now,
          task: r.current_task,
          speechText,
        };
        nextSimMap[k] = type;
      });

      setSimEvents((prev) => ({ ...prev, ...updatedEvents }));
      setSimulatedRoles((prev) => ({ ...prev, ...nextSimMap }));
    } else {
      const targetRole = visibleRoles.find((r) => getRoleKey(r) === simTargetRoleKey) || visibleRoles[0];
      if (!targetRole) return;

      const k = getRoleKey(targetRole);
      let speechText: string | undefined;
      if (type === 'speech') {
        speechText = `${targetRole.display_name || targetRole.name}：统一插件事件联动正常！`;
      }

      setSimEvents((prev) => ({
        ...prev,
        [k]: {
          roleKey: k,
          roleName: targetRole.name,
          source: targetRole.source || 'bridge',
          roleDisplayName: targetRole.display_name,
          type,
          timestamp: now,
          task: targetRole.current_task,
          speechText,
        },
      }));
      setSimulatedRoles((prev) => ({
        ...prev,
        [k]: type,
      }));
    }
  };

  const handleResetLive = () => {
    if (simTargetRoleKey === 'all') {
      setSimEvents({});
      setSimulatedRoles({});
    } else {
      setSimEvents(previous => { const next = { ...previous }; delete next[simTargetRoleKey]; return next; });
      setSimulatedRoles(previous => { const next = { ...previous }; delete next[simTargetRoleKey]; return next; });
    }
  };

  const isTargetSimulated =
    simTargetRoleKey === 'all'
      ? Object.keys(simulatedRoles).length > 0
      : Boolean(simulatedRoles[simTargetRoleKey]);

  return (
    <div className="space-y-6 animate-fade-in" data-testid="plugin-hub-page">
      {/* Page Header */}
      <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between border-b border-hairline pb-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-ink flex items-center gap-2">
            <Boxes className="text-accent" size={24} />
            <span>桌宠与插件</span>
          </h1>
          <p className="mt-1 text-xs text-ink-soft">
            桌宠在这里开关和换形象；其他插件与调试工具在下面的「高级」里。
          </p>
        </div>

        <div className="flex items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              fetchRoles(true);
              setPluginListReload(n => n + 1);
              fetchSettings();
              refreshPetStatus();
              setStreamEpoch(epoch => epoch + 1);
            }}
            disabled={refreshing || loading || saving}
            data-testid="refresh-roles-btn"
          >
            <RotateCw size={14} className={refreshing ? 'animate-spin' : ''} />
            <span>刷新</span>
          </Button>
        </div>
      </div>

      {(apiError || streamError) && <div role="status" data-testid="roles-api-error-alert" className="rounded-xl border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
        {streamError
          ? (api.getToken() ? '实时状态连接断开了，正在自动重连；当前显示最后已知状态。' : '还没登录，看不到实时状态；当前显示最后已知状态，登录后自动更新。')
          : '成员列表读取失败。'}
      </div>}
      {bindingsError && <div role="alert" className="text-sm text-red-600">{bindingsError}</div>}
      {packsError && <div role="alert" className="text-sm text-amber-700">{packsError}</div>}
      {petActionError && <div role="alert" className="text-sm text-red-600" data-testid="pet-action-error">{petActionError}</div>}
      {!api.getToken() && <p className="text-xs text-ink-mute">当前为只读查看，登录后才能开关桌宠和换形象。</p>}

      {/* 桌宠：开/关、成员、形象、大小 —— 普通用户要的就这四样 */}
      <PetControlPanel
        roles={visibleRoles}
        bindings={roleBindings}
        status={petStatus}
        petPacks={petPacks}
        petShowcase={petShowcase}
        disabled={bindingsDisabled}
        onBindingChange={handleRoleBindingChange}
        onStart={() => void petAction('start')}
        onStop={() => void petAction('stop')}
        onSize={(key, px) => void handlePetSize(key, px)}
        onPacksChanged={fetchSettings}
      />

      {/* 高级：角色表、事件模拟、适配预览、形象包目录与其他插件，默认折叠 */}
      <details className="group rounded-2xl border border-hairline bg-surface" data-testid="advanced-section">
        <summary
          className="flex cursor-pointer list-none items-center gap-2 px-5 py-3.5 text-sm font-semibold text-ink select-none [&::-webkit-details-marker]:hidden"
          data-testid="advanced-summary"
        >
          <ChevronDown size={15} className="text-ink-soft transition-transform group-open:rotate-180" />
          <span>高级</span>
          <span className="text-xs font-normal text-ink-mute">按成员细配、事件模拟、形象包目录与其他插件</span>
        </summary>

        <div className="space-y-8 border-t border-hairline px-5 py-5">
          {/* 1. 按成员细配（角色表） */}
          <details className="space-y-3" data-testid="role-plugin-config-section">
            <summary className="cursor-pointer font-medium text-ink">按成员设置插件和形象 · 自动保存</summary>
            <div className="flex items-center justify-between">
              <div>
                <h2 className="text-base font-bold text-ink flex items-center gap-2">
                  <Sliders size={16} className="text-accent" />
                  <span>按成员细配</span>
                </h2>
                <p className="text-xs text-ink-soft mt-0.5">
                  每个成员一份配置：哪个插件开着、用哪个形象包。改动即时生效并保存，刷新不丢失。
                </p>
              </div>
              <span className="text-xs text-ink-mute">共 {visibleRoles.length} 个成员</span>
            </div>

            <div className="overflow-hidden rounded-card border border-hairline bg-surface shadow-ui-1">
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs" data-testid="role-config-table">
                  <thead className="border-b border-hairline bg-surface-sunken/50 text-[11px] font-semibold text-ink-soft">
                    <tr>
                      <th className="py-2.5 px-4">成员</th>
                      <th className="py-2.5 px-3">插件开关</th>
                      <th className="py-2.5 px-4">形象包</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-hairline">
                    {visibleRoles.map((r) => {
                      const k = getRoleKey(r);
                      const bindings = roleBindings[k] || [];
                      const cfg = bindings.find(binding => binding.plugin_id === PET_ADAPTER_ID);
                      const look = cfg?.avatar_pack || '';

                      return (
                        <tr key={k} className="hover:bg-surface-sunken/30 transition-colors" data-testid={`role-config-row-${k}`}>
                          <td className="py-3 px-4">
                            <span className="font-semibold text-ink text-sm">{r.display_name || r.name}</span>
                            {r.lead && <span className="ml-1.5 text-[10px] text-ink-mute">主角色</span>}
                          </td>

                          <td className="py-3 px-3">
                            {[{ name: PET_ADAPTER_ID, label: '桌宠' }, ...(dshPluginsState?.plugins || []).map(plugin => ({ name: plugin.name, label: plugin.name }))].map(plugin => {
                              const binding = bindings.find(item => item.plugin_id === plugin.name);
                              return <label key={plugin.name} className="mr-3 inline-flex items-center gap-1.5">
                                <input type="checkbox" checked={binding?.enabled || false} disabled={bindingsDisabled}
                                  data-testid={`checkbox-plugin-${k}-${plugin.name}`}
                                  onChange={event => void handleRoleBindingChange(k, plugin.name, { enabled: event.target.checked })} />
                                <span>{plugin.label}</span>
                              </label>;
                            })}
                          </td>
                          <td className="py-3 px-4">
                            <select value={look} disabled={bindingsDisabled}
                              data-testid={`select-pack-${k}`}
                              onChange={event => void handleRoleBindingChange(k, PET_ADAPTER_ID, event.target.value ? { enabled: true, avatar_pack: event.target.value } : null)}
                              className="h-8 rounded-md border border-hairline bg-surface px-2.5 text-xs text-ink disabled:opacity-50">
                              <option value="">未绑定形象包</option>
                              {look && isBuiltinPetSkin(look) && <option value={look}>内置形象：{builtinPetSkin(look)?.name || look}</option>}
                              {look && !isBuiltinPetSkin(look) && !petPacks.some(pack => pack.id === look) && <option value={look}>未安装的形象包：{look}</option>}
                              {petPacks.map(pack => <option key={pack.id} value={pack.id} disabled={!!pack.error}>{pack.name}{pack.error ? '（包异常）' : ''}</option>)}
                            </select>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          </details>

          {/* 2. 事件模拟：手动触发，看桌宠/展台怎么动 */}
          <details className="space-y-3" data-testid="unified-simulator">
            <summary className="cursor-pointer font-medium text-ink">模拟桌宠动作</summary>
            <div className="flex flex-col gap-3 xl:flex-row xl:items-center xl:justify-between">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-xs font-semibold text-ink flex items-center gap-1">
                  <Sliders size={14} className="text-accent" />
                  <span>事件模拟，触发给：</span>
                </span>

                <select
                  data-testid="sim-target-select"
                  value={simTargetRoleKey}
                  onChange={(e) => setSimTargetRoleKey(e.target.value)}
                  className="h-8 rounded-md border border-hairline bg-surface-sunken px-2.5 text-xs font-medium text-ink focus:border-accent focus:outline-none"
                >
                  <option value="all">全部成员</option>
                  {visibleRoles.map((r) => {
                    const k = getRoleKey(r);
                    return (
                      <option key={k} value={k}>
                        {r.display_name || r.name}
                      </option>
                    );
                  })}
                </select>

                {isTargetSimulated ? (
                  <span data-testid="sim-broadcasting-badge">
                    <Badge variant="warning" className="text-xs">
                      {simTargetRoleKey === 'all'
                        ? '正在对全部成员模拟'
                        : `正在模拟：${STATE_LABELS[simulatedRoles[simTargetRoleKey]] || ''}`}
                    </Badge>
                  </span>
                ) : (
                  <Badge variant="success" className="text-xs">
                    {streamError ? '事件流重连中' : '跟着真实状态走'}
                  </Badge>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-idle"
                  onClick={() => handleEmitEvent('idle')}
                  className="flex items-center gap-1 text-xs"
                >
                  <Coffee size={13} />
                  <span>待机呼吸</span>
                </Button>

                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-working"
                  onClick={() => handleEmitEvent('working')}
                  className="flex items-center gap-1 text-xs"
                >
                  <Flame size={13} className="text-amber-500" />
                  <span>干活中</span>
                </Button>

                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-thinking"
                  onClick={() => handleEmitEvent('thinking')}
                  className="flex items-center gap-1 text-xs"
                >
                  <HelpCircle size={13} className="text-blue-500" />
                  <span>思考中</span>
                </Button>

                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-celebrate"
                  onClick={() => handleEmitEvent('celebrate')}
                  className="flex items-center gap-1 text-xs"
                >
                  <PartyPopper size={13} className="text-emerald-500" />
                  <span>交活庆祝</span>
                </Button>

                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-error"
                  onClick={() => handleEmitEvent('error')}
                  className="flex items-center gap-1 text-xs"
                >
                  <AlertTriangle size={13} className="text-red-500" />
                  <span>出错/疲惫</span>
                </Button>

                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="sim-btn-speech"
                  onClick={() => handleEmitEvent('speech')}
                  className="flex items-center gap-1 text-xs"
                >
                  <MessageSquare size={13} />
                  <span>说了一句</span>
                </Button>

                {isTargetSimulated && (
                  <Button
                    variant="ghost"
                    size="sm"
                    data-testid="sim-btn-reset"
                    onClick={handleResetLive}
                    className="text-xs text-ink-soft hover:text-ink"
                  >
                    {simTargetRoleKey === 'all' ? '全部恢复真实状态' : '恢复真实状态'}
                  </Button>
                )}
              </div>
            </div>
          </details>

          {/* 3. 桌宠展台：实时动作预览与形象包目录（适配模式、包标识、许可原文都在这里） */}
          <div className="rounded-2xl border border-hairline bg-surface p-6 shadow-ui-1" data-testid="pet-showcase-viewport">
            {(() => {
              const PetView = dshPetPlugin.render;
              return (
                <PetView
                  events={events}
                  roles={visibleRoles}
                  isSimulated={Object.keys(simulatedRoles).length > 0}
                  roleBindings={roleBindings}
                  petPacks={petPacks}
                  petShowcase={petShowcase}
                  onPetPacksChanged={fetchSettings}
                  bindingsDisabled={bindingsDisabled}
                  onRoleBindingChange={(key, plugin, changes) => void handleRoleBindingChange(key, plugin, changes)}
                />
              );
            })()}
          </div>

          {/* 4. 其他插件（DSH Profile 里实际安装的）：列表、开关、安装卸载与单行配置只保留 PluginList 这一处 */}
          <div data-testid="dsh-real-plugins-section">
            <PluginList onState={setDshPluginsState} reloadKey={pluginListReload} />
          </div>
        </div>
      </details>
    </div>
  );
}
