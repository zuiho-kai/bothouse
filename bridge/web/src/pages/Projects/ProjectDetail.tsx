import { backendLabel, roleLabel } from '@/lib/roleIdentity';
import { ModelInput } from '@/components/ModelInput';
import { withBase } from '@/lib/basePath';
import { useEffect, useState, useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { useParams, Link, useNavigate, useSearchParams } from 'react-router-dom';
import {
  ArrowLeft, Plug, Heart, Settings, Layers, Zap, Pause, Play,
  Trash2, Plus, Check, X, Clock, ExternalLink, Link2, UserRound, MessageSquare,
} from 'lucide-react';
import PersonaPanel from './PersonaPanel';
import SocialPanel from './SocialPanel';
import QQSettingsPanel from './QQSettingsPanel';
import QQBotSettingsPanel from './QQBotSettingsPanel';
import { DSHLocalPlatformForm } from '@/components/dsh/DSHLocalPlatformForm';
import { Card, Badge, Button, Input, Modal, EmptyState } from '@/components/ui';
import { getProject, updateProject, deleteProject, listAgentTypes, shownName, type ProjectDetail as ProjectDetailType } from '@/api/projects';
import { listProviders, addProvider, removeProvider, activateProvider, type Provider, listGlobalProviders, type GlobalProvider, saveProviderRefs } from '@/api/providers';
import { getHeartbeat, pauseHeartbeat, resumeHeartbeat, triggerHeartbeat, setHeartbeatInterval, type HeartbeatStatus } from '@/api/heartbeat';
import { restartSystem } from '@/api/status';
import { formatTime, cn } from '@/lib/utils';
import PlatformSetupQR from './PlatformSetupQR';
import PlatformManualForm from './PlatformManualForm';
import { platformMeta } from '@/lib/platformMeta';
import { listRoles, type RoleInfo } from '@/api/roles';
import { ProjectModelPicker } from '@/components/ProjectModelPicker';

const PLATFORM_OPTIONS: { key: string; label: string; color: string; abbr: string; qr?: boolean }[] = [
  { key: 'feishu', label: 'Feishu / Lark', abbr: 'FS', color: 'bg-blue-50 dark:bg-blue-900/30 text-blue-600 dark:text-blue-400', qr: true },
  { key: 'weixin', label: 'WeChat', abbr: 'WX', color: 'bg-green-50 dark:bg-green-900/30 text-green-600 dark:text-green-400', qr: true },
  { key: 'telegram', label: 'Telegram', abbr: 'TG', color: 'bg-sky-50 dark:bg-sky-900/30 text-sky-600 dark:text-sky-400' },
  { key: 'discord', label: 'Discord', abbr: 'DC', color: 'bg-slate-100 dark:bg-slate-800/50 text-slate-600 dark:text-slate-300' },
  { key: 'dsh', label: 'DSH (local)', abbr: 'DSH', color: 'bg-stone-100 dark:bg-stone-800/50 text-stone-600 dark:text-stone-300' },
  { key: 'slack', label: 'Slack', abbr: 'SK', color: 'bg-rose-50 dark:bg-rose-900/30 text-rose-600 dark:text-rose-400' },
  { key: 'wecom', label: 'WeChat Work', abbr: 'WC', color: 'bg-emerald-50 dark:bg-emerald-900/30 text-emerald-600 dark:text-emerald-400' },
  { key: 'qq', label: 'QQ (OneBot)', abbr: 'QQ', color: 'bg-cyan-50 dark:bg-cyan-900/30 text-cyan-600 dark:text-cyan-400' },
  { key: 'qqbot', label: 'QQ Bot (Official)', abbr: 'QB', color: 'bg-cyan-50 dark:bg-cyan-900/30 text-cyan-600 dark:text-cyan-400' },
  { key: 'cloud_web', label: 'Cloud Web (自建 IM)', abbr: 'CW', color: 'bg-stone-100 dark:bg-stone-800/50 text-stone-600 dark:text-stone-300' },
];

// Permission mode options per agent type. The values must match the keys
// emitted by each agent's `normalizeMode` / `PermissionModes` so that
// "save" round-trips correctly. See:
//   claudecode: agent/claudecode/claudecode.go:818  (PermissionModes)
//   codex:      agent/codex/codex.go:129            (normalizeMode)
const CLAUDECODE_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'acceptEdits', label: 'acceptEdits (edit)' },
  { value: 'plan', label: 'plan' },
  { value: 'bypassPermissions', label: 'bypassPermissions (yolo)' },
  { value: 'dontAsk', label: 'dontAsk' },
];
const CODEX_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'suggest', label: 'suggest (default)' },
  { value: 'auto-edit', label: 'auto-edit' },
  { value: 'full-auto', label: 'full-auto' },
  { value: 'yolo', label: 'yolo (bypass)' },
];
const GEMINI_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'auto_edit', label: 'auto_edit' },
  { value: 'yolo', label: 'yolo' },
  { value: 'plan', label: 'plan' },
];
const CURSOR_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'force', label: 'force (yolo)' },
  { value: 'plan', label: 'plan' },
  { value: 'ask', label: 'ask' },
];
const GENERIC_YOLO_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'yolo', label: 'yolo' },
];
const MODE_OPTIONS_BY_AGENT: Record<string, { value: string; label: string }[]> = {
  claudecode: CLAUDECODE_MODE_OPTIONS,
  copilot: CLAUDECODE_MODE_OPTIONS,
  codex: CODEX_MODE_OPTIONS,
  gemini: GEMINI_MODE_OPTIONS,
  cursor: CURSOR_MODE_OPTIONS,
  antigravity: [
    { value: 'default', label: 'default' },
    { value: 'yolo', label: 'yolo' },
    { value: 'plan', label: 'plan' },
  ],
  pi: GENERIC_YOLO_MODE_OPTIONS,
  qoder: GENERIC_YOLO_MODE_OPTIONS,
  opencode: GENERIC_YOLO_MODE_OPTIONS,
  kimi: GENERIC_YOLO_MODE_OPTIONS,
  iflow: [
    { value: 'default', label: 'default' },
    { value: 'auto-edit', label: 'auto-edit' },
    { value: 'plan', label: 'plan' },
    { value: 'yolo', label: 'yolo' },
  ],
  reasonix: [
    { value: 'default', label: 'default' },
    { value: 'yolo', label: 'yolo' },
    { value: 'plan', label: 'plan' },
  ],
};

const DSH_MODE_OPTIONS = [
  { value: 'yolo', label: 'projects.permissionAutomatic' },
  { value: 'default', label: 'projects.permissionAsk' },
];

function permissionOptions(agentType: string) {
  return agentType === 'dsh' ? DSH_MODE_OPTIONS : (MODE_OPTIONS_BY_AGENT[agentType] || CLAUDECODE_MODE_OPTIONS);
}

function shownPermissionMode(agentType: string, mode: string) {
  if (agentType !== 'dsh') return mode || 'default';
  // Same bridge auto-approval aliases as isYoloModeStr in core/engine_permission.go.
  return ['yolo', 'bypasspermissions', 'bypass-permissions', 'bypass_permissions', 'force'].includes(mode.trim().toLowerCase()) ? 'yolo' : 'default';
}

const isQRPlatform = (type: string) => type === 'feishu' || type === 'lark' || type === 'weixin';

type Tab = 'overview' | 'persona' | 'providers' | 'heartbeat' | 'social' | 'settings';

const tabs: { key: Tab; icon: React.ElementType }[] = [
  { key: 'overview', icon: Layers },
  { key: 'persona', icon: UserRound },
  { key: 'providers', icon: Zap },
  { key: 'heartbeat', icon: Heart },
  { key: 'social', icon: MessageSquare },
  { key: 'settings', icon: Settings },
];

export default function ProjectDetail() {
  const { t } = useTranslation();
  const { name } = useParams<{ name: string }>();
  const [searchParams] = useSearchParams();
  const initialTab = tabs.find(({ key }) => key === searchParams.get('tab'))?.key ?? 'overview';
  const [tab, setTab] = useState<Tab>(initialTab);
  const [roleInfo, setRoleInfo] = useState<RoleInfo | undefined>(undefined);
  useEffect(() => { setTab(initialTab); }, [name, initialTab]);
  const refreshRoleModel = useCallback(async () => {
    try {
      const { roles } = await listRoles();
      setRoleInfo(roles.find(role => role.name === name && role.source !== 'dsh'));
    } catch { setRoleInfo(undefined); }
  }, [name]);
  const [project, setProject] = useState<ProjectDetailType | null>(null);
  const [providers, setProviders] = useState<Provider[]>([]);
  const [activeProvider, setActiveProvider] = useState('');
  const [heartbeat, setHeartbeatState] = useState<HeartbeatStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [savingPermission, setSavingPermission] = useState(false);
  const [permissionError, setPermissionError] = useState('');
  const [confirmEngineChange, setConfirmEngineChange] = useState(false);

  // Settings form
  const [language, setLanguage] = useState('');
  const [adminFrom, setAdminFrom] = useState('');
  const [disabledCmds, setDisabledCmds] = useState('');
  const [workDir, setWorkDir] = useState('');
  const [agentMode, setAgentMode] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [nameTouched, setNameTouched] = useState(false);
  const [showCtxIndicator, setShowCtxIndicator] = useState(true);
  const [showWorkdirIndicator, setShowWorkdirIndicator] = useState(true);
  const [replyFooter, setReplyFooter] = useState(true);
  const [injectSender, setInjectSender] = useState(false);
  const [platformAllowFrom, setPlatformAllowFrom] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [settingsError, setSettingsError] = useState('');
  const [settingsSaved, setSettingsSaved] = useState(false);

  // Agent type
  const [agentTypes, setAgentTypes] = useState<string[]>([]);
  const [selectedAgentType, setSelectedAgentType] = useState('');

  // Global providers & refs
  const [globalProviders, setGlobalProviders] = useState<GlobalProvider[]>([]);
  const [providerRefs, setProviderRefs] = useState<string[]>([]);
  const [savingRefs, setSavingRefs] = useState(false);

  // Add provider modal
  const [showAddProvider, setShowAddProvider] = useState(false);
  const [addMode, setAddMode] = useState<'pick' | 'custom'>('pick');
  const [newProvider, setNewProvider] = useState({ name: '', api_key: '', base_url: '', model: '' });

  // Interval modal
  const [showInterval, setShowInterval] = useState(false);
  const [newInterval, setNewInterval] = useState('30');

  // Add platform
  const [showAddPlatform, setShowAddPlatform] = useState(false);
  const [addPlatType, setAddPlatType] = useState('');
  const [showRestartModal, setShowRestartModal] = useState(false);
  // Changes when this page restarts the bridge and re-reads the detail, so the QQ panel
  // stops saying "saved, not restarted yet" once the new process is actually up.
  const [restartSeq, setRestartSeq] = useState(0);

  // Delete project
  const navigate = useNavigate();
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [deleting, setDeleting] = useState(false);

  // Permission mode options track the *effective* agent type: a freshly-picked
  // type overrides the saved one so the dropdown matches what would be saved.
  // Unknown agent types fall back to ClaudeCode (matches the previous hardcoded
  // behavior) so this change is non-breaking for other agents.
  const effectiveAgentType = selectedAgentType || project?.agent_type || '';
  const modeOptions = permissionOptions(effectiveAgentType);
  const selectedMode = shownPermissionMode(effectiveAgentType, agentMode);
  const currentType = project?.agent_type ?? '';
  const currentMode = shownPermissionMode(currentType, project?.agent_mode ?? '');
  const currentModeOptions = permissionOptions(currentType);

  const savePermission = async (mode: string) => {
    if (!name) return;
    setSavingPermission(true);
    setPermissionError('');
    try {
      await updateProject(name, { mode });
      setProject(current => current?.name === name ? { ...current, agent_mode: mode } : current);
      setAgentMode(mode);
    } catch (err) {
      setPermissionError(err instanceof Error ? err.message : String(err));
    } finally {
      setSavingPermission(false);
    }
  };

  const handleDeleteProject = async () => {
    if (!name) return;
    setDeleting(true);
    try {
      const res = await deleteProject(name);
      setShowDeleteConfirm(false);
      const why = res.hot_load?.hot_load_error;
      if (res.restart_required && window.confirm(why ? `${t('setup.restartAfterDelete')}\n${why}` : t('setup.restartAfterDelete'))) {
        await restartSystem();
        // Wait for service to come back up before navigating
        await waitForService(8000);
      }
      navigate('/projects');
    } catch (e: any) {
      alert(e?.message || String(e));
    } finally {
      setDeleting(false);
    }
  };

  const waitForService = (maxMs: number) =>
    new Promise<void>((resolve) => {
      const start = Date.now();
      const poll = () => {
        fetch(withBase('/api/v1/status'))
          .then((r) => { if (r.ok) resolve(); else throw new Error(); })
          .catch(() => {
            if (Date.now() - start > maxMs) { resolve(); return; }
            setTimeout(poll, 500);
          });
      };
      setTimeout(poll, 1500);
    });

  const fetchAll = useCallback(async () => {
    if (!name) return;
    try {
      setLoading(true);
      const [proj, provs, hb, gp, at] = await Promise.allSettled([
        getProject(name),
        listProviders(name),
        getHeartbeat(name),
        listGlobalProviders(),
        listAgentTypes(),
        refreshRoleModel(),
      ]);
      if (proj.status === 'fulfilled') {
        setProject(proj.value);
        setLanguage(proj.value.settings?.language || '');
        setAdminFrom(proj.value.settings?.admin_from || '');
        setDisabledCmds(proj.value.settings?.disabled_commands?.join(', ') || '');
        setWorkDir(proj.value.work_dir || '');
        setAgentMode(proj.value.agent_mode || 'default');
        setSelectedAgentType(proj.value.agent_type || '');
        setDisplayName(shownName(proj.value)); setNameTouched(false);
        setShowCtxIndicator(proj.value.show_context_indicator !== false);
        setShowWorkdirIndicator(proj.value.show_workdir_indicator !== false);
        setReplyFooter(proj.value.reply_footer !== false);
        setInjectSender(proj.value.inject_sender === true);
        setProviderRefs(proj.value.provider_refs || []);
        const afMap: Record<string, string> = {};
        proj.value.platform_configs?.forEach(pc => {
          if (pc.allow_from !== undefined) afMap[pc.type] = pc.allow_from;
        });
        setPlatformAllowFrom(afMap);
      }
      if (provs.status === 'fulfilled') {
        setProviders(provs.value.providers || []);
        setActiveProvider(provs.value.active_provider || '');
      }
      if (hb.status === 'fulfilled') {
        const hbVal = hb.value;
        setHeartbeatState(hbVal?.enabled ? hbVal : null);
      }
      if (gp.status === 'fulfilled') {
        setGlobalProviders(gp.value.providers || []);
      }
      if (at.status === 'fulfilled') {
        setAgentTypes((at.value.agents || []).sort());
      }
    } finally {
      setLoading(false);
    }
  }, [name, refreshRoleModel]);

  useEffect(() => {
    fetchAll();
    const handler = () => fetchAll();
    window.addEventListener('cc:refresh', handler);
    return () => window.removeEventListener('cc:refresh', handler);
  }, [fetchAll]);

  const handleSaveSettings = async (engineConfirmed = false) => {
    if (!name) return;
    const agentTypeChanged = project && selectedAgentType !== project.agent_type;
    if (agentTypeChanged && !engineConfirmed) {
      setConfirmEngineChange(true);
      return;
    }
    setConfirmEngineChange(false);
    setSaving(true);
    setSettingsError('');
    setSettingsSaved(false);
    try {
      const res = await updateProject(name, {
        language,
        ...(nameTouched ? { display_name: displayName, name_customized: true } : {}),
        admin_from: adminFrom,
        disabled_commands: disabledCmds.split(',').map(s => s.trim()).filter(Boolean),
        work_dir: workDir,
        mode: agentMode,
        ...(agentTypeChanged ? { agent_type: selectedAgentType } : {}),
        show_context_indicator: showCtxIndicator,
        show_workdir_indicator: showWorkdirIndicator,
        reply_footer: replyFooter,
        inject_sender: injectSender,
        platform_allow_from: platformAllowFrom,
      });
      if (res && (res as any).restart_required) {
        setShowRestartModal(true);
        return;
      }
      await fetchAll();
      setSettingsSaved(true);
    } catch (e: unknown) {
      setSettingsError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const handleAddProvider = async () => {
    if (!name || !newProvider.name) return;
    await addProvider(name, newProvider);
    setShowAddProvider(false);
    setNewProvider({ name: '', api_key: '', base_url: '', model: '' });
    fetchAll();
  };

  const handleSetInterval = async () => {
    if (!name) return;
    await setHeartbeatInterval(name, parseInt(newInterval));
    setShowInterval(false);
    fetchAll();
  };

  if (loading && !project) {
    return <div className="flex items-center justify-center h-64 text-gray-400">{t('common.loading')}</div>;
  }

  const headerName = nameTouched
    ? displayName
    : project?.name_customized === false && selectedAgentType !== project.agent_type
      ? backendLabel(selectedAgentType)
      : shownName(project) || name || '';

  return (
    <div className="space-y-6 animate-fade-in ">
      {/* Back + title */}
      <div className="flex items-center gap-3">
        <Link to={searchParams.get('embed') === 'desktop' ? '/roles?embed=desktop' : '/projects'} aria-label={t('common.back')} className="p-2 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors">
          <ArrowLeft size={18} className="text-gray-400" />
        </Link>
        <h2 className="text-xl font-bold text-gray-900 dark:text-white">{roleLabel(headerName, selectedAgentType || project?.agent_type || '')}</h2>
      </div>

      {/* Tabs */}
      <div className="flex gap-2">
        {tabs.map(({ key, icon: Icon }) => (
          <button
            key={key}
            onClick={() => setTab(key)}
            className={cn(
              'flex items-center gap-2 px-4 py-2 rounded-lg text-sm font-medium transition-colors',
              tab === key
                ? 'bg-gray-900 dark:bg-gray-700 text-white'
                : 'bg-gray-100 dark:bg-gray-800 text-gray-500 dark:text-gray-400 hover:bg-gray-200 dark:hover:bg-gray-700'
            )}
          >
            <Icon size={16} />
            {key === 'providers' ? t('providers.model') : t(`projects.tabs.${key}`)}
          </button>
        ))}
      </div>

      {/* Tab content */}
      {tab === 'persona' && name && <PersonaPanel key={name} project={name} />}
      {tab === 'social' && name && <SocialPanel project={name} />}
      {tab === 'overview' && project && (
        <div className="space-y-4">
          {/* #3102: 「成员卡和概览直接显示当前模型，点一下可换」 */}
          <Card>
            <div className="flex items-center justify-between gap-3" data-testid="overview-model">
              <div className="min-w-0">
                <h3 className="text-sm font-semibold text-gray-900 dark:text-white">{t('projects.currentModel', 'Current model')}</h3>
                <p className="text-sm text-gray-500 dark:text-gray-400 mt-1 truncate">
                  {(roleInfo?.name === name && (roleInfo?.conversation_model || roleInfo?.model)) || (providers.length === 0
                    ? t('projects.currentModelCliDefault', { cli: backendLabel(project.agent_type), defaultValue: 'Uses {{cli}}\'s own login and default model' })
                    : t('projects.currentModelUnknown', 'Not reported yet'))}
                </p>
              </div>
              <Button size="sm" variant="secondary" onClick={() => setTab('providers')}>{t('projects.changeModel', 'Change')}</Button>
            </div>
          </Card>
          <Card>
            <label className="grid max-w-sm gap-1 text-sm font-medium text-ink">
              {t('projects.agentMode')}
              <select className="rounded-control border border-hairline bg-surface px-3 py-2 text-ink" value={currentMode}
                disabled={savingPermission} onChange={event => { void savePermission(event.target.value); }}>
                {currentModeOptions.map(option =>
                  <option key={option.value} value={option.value}>{currentType === 'dsh' ? t(option.label) : option.label}</option>)}
                {!currentModeOptions.some(option => option.value === currentMode) && <option value={currentMode}>{currentMode}</option>}
              </select>
            </label>
            {permissionError && <p role="alert" className="mt-2 text-sm text-red-600">{permissionError}</p>}
          </Card>
          <Card>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-sm font-semibold text-gray-900 dark:text-white">{t('projects.platforms')}</h3>
              <Button size="sm" onClick={() => { setShowAddPlatform(true); setAddPlatType(''); }}>
                <Plus size={14} /> {t('setup.addPlatform', 'Add platform')}
              </Button>
            </div>
            <div className="flex flex-wrap gap-2">
              {project.platforms?.map((p) => (
                <Badge key={p.type} variant={p.connected ? 'success' : 'danger'}>
                  <Plug size={12} className="mr-1" /> {p.type} {p.connected ? <Check size={12} className="ml-1 text-emerald-600 dark:text-emerald-400" aria-label="connected" /> : <X size={12} className="ml-1 text-rose-600 dark:text-rose-400" aria-label="offline" />}
                </Badge>
              ))}
            </div>
          </Card>
          <Card>
            <h3 className="text-sm font-semibold text-gray-900 dark:text-white mb-3">{t('sessions.title')}</h3>
            <p className="text-sm text-gray-500 dark:text-gray-400">
              {project.sessions_count} {t('nav.sessions').toLowerCase()}
            </p>
            {project.active_session_keys?.length > 0 && (
              <div className="mt-2 flex flex-wrap gap-1">
                {project.active_session_keys.map((k) => (
                  <Badge key={k} variant="default">{k}</Badge>
                ))}
              </div>
            )}
          </Card>
        </div>
      )}

      {tab === 'providers' && (() => {
        const globalByName = new Map(globalProviders.map(g => [g.name, g] as const));
        const isGlobal = (pName: string) => globalByName.has(pName) && providerRefs.includes(pName);
        const currentAgentType = project?.agent_type || selectedAgentType || '';
        // A global provider with agent_types only serves those CLIs (config.go ResolveProviderRefs skips the
        // rest), so it can be linked and still resolve to nothing for this project.
        const fitsAgentType = (g: GlobalProvider) => !g.agent_types?.length || g.agent_types.includes(currentAgentType);
        const unlinkedGlobals = globalProviders.filter(g => !providerRefs.includes(g.name) && fitsAgentType(g));
        // Linked refs the backend skips for this project's agent type, and unlinked globals hidden by the same
        // filter. Both used to be invisible: the list looked unconfigured while the dialog claimed every global
        // provider was already linked (#636).
        const skippedRefs = providerRefs
          .map(r => globalByName.get(r))
          .filter((g): g is GlobalProvider => !!g && !fitsAgentType(g));
        const typeBlockedGlobals = globalProviders.filter(g => !providerRefs.includes(g.name) && !fitsAgentType(g));
        return (
        <div className="space-y-4">
          {name && <Card><ProjectModelPicker key={name} project={name} onSaved={refreshRoleModel} /></Card>}
          {/* Header */}
          <div className="flex justify-between items-center">
            <h3 className="text-sm font-semibold text-gray-900 dark:text-white">{t('providers.title')}</h3>
            <Button size="sm" onClick={() => { setAddMode('pick'); setShowAddProvider(true); }}><Plus size={14} /> {t('providers.add')}</Button>
          </div>

          {/* Unified provider list */}
          {providers.length === 0 ? (
            <Card>
              <div className="py-6 text-center">
                <Plug size={32} className="mx-auto text-gray-300 dark:text-gray-600 mb-2" />
                {skippedRefs.length > 0 ? (
                  <>
                    <p className="text-sm text-gray-500 dark:text-gray-400">{t('providers.emptyProjectMismatch', "Linked global providers do not match this project's agent type.")}</p>
                    <p className="text-xs text-gray-400 dark:text-gray-500 mt-1">{t('providers.emptyProjectMismatchHint', 'Change their agent types on the Providers page, or add a custom one.')}</p>
                  </>
                ) : (
                  <>
                    <p className="text-sm text-gray-500 dark:text-gray-400">{t('providers.emptyProject', 'No providers configured for this project.')}</p>
                    <p className="text-xs text-gray-400 dark:text-gray-500 mt-1">{t('providers.emptyProjectHint', 'Link a global provider or add a custom one.')}</p>
                  </>
                )}
              </div>
            </Card>
          ) : (
            <div className="space-y-2">
              {providers.map((p) => (
                <div
                  key={p.name}
                  className={cn(
                    'flex items-center justify-between px-4 py-3 rounded-xl border transition-all',
                    p.active
                      ? 'border-emerald-200 dark:border-emerald-500/20 bg-emerald-50/50 dark:bg-emerald-900/10'
                      : 'border-gray-200 dark:border-gray-700/60 bg-white dark:bg-gray-800/40',
                  )}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-medium text-gray-900 dark:text-white">{p.name}</span>
                      {p.active && <Badge variant="success">{t('providers.active')}</Badge>}
                      {isGlobal(p.name) && (
                        <Link to="/providers" className="inline-flex items-center gap-0.5 text-[10px] text-gray-400 hover:text-accent transition-colors">
                          <Link2 size={10} /> {t('providers.global', 'global')}
                        </Link>
                      )}
                    </div>
                    <p className="text-xs text-gray-500 dark:text-gray-400 mt-0.5 truncate">
                      {p.model}{p.base_url ? ` · ${p.base_url}` : ''}
                    </p>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0 ml-3">
                    {!p.active && (
                      <Button size="sm" variant="ghost" onClick={() => { activateProvider(name!, p.name).then(fetchAll); }}>
                        <Zap size={14} /> {t('providers.activate')}
                      </Button>
                    )}
                    {!p.active && (
                      isGlobal(p.name) ? (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-gray-400 hover:text-red-500"
                          onClick={async () => {
                            const next = providerRefs.filter(r => r !== p.name);
                            setSavingRefs(true);
                            try {
                              await saveProviderRefs(name!, next);
                              await fetchAll();
                            } finally { setSavingRefs(false); }
                          }}
                        >
                          <Trash2 size={14} />
                        </Button>
                      ) : (
                        <Button size="sm" variant="ghost" className="text-gray-400 hover:text-red-500" onClick={() => { removeProvider(name!, p.name).then(fetchAll); }}>
                          <Trash2 size={14} />
                        </Button>
                      )
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}

          {/* Add Provider Modal */}
          <Modal open={showAddProvider} onClose={() => setShowAddProvider(false)} title={t('providers.add')}>
            <div className="space-y-4">
              {/* Toggle */}
              <div className="flex rounded-lg bg-gray-100 dark:bg-gray-800 p-0.5">
                <button
                  className={cn('flex-1 px-3 py-1.5 rounded-md text-xs font-medium transition-colors', addMode === 'pick' ? 'bg-white dark:bg-gray-700 text-gray-900 dark:text-white' : 'text-gray-500')}
                  onClick={() => setAddMode('pick')}
                >{t('providers.linkGlobal', 'Link global')}</button>
                <button
                  className={cn('flex-1 px-3 py-1.5 rounded-md text-xs font-medium transition-colors', addMode === 'custom' ? 'bg-white dark:bg-gray-700 text-gray-900 dark:text-white' : 'text-gray-500')}
                  onClick={() => setAddMode('custom')}
                >{t('providers.addCustom', 'Add custom')}</button>
              </div>

              {addMode === 'pick' ? (
                unlinkedGlobals.length === 0 ? (
                  <div className="py-4 text-center">
                    <p className="text-sm text-gray-500 dark:text-gray-400">
                      {/* Only claim "all linked" when nothing is hidden by agent type: a linked-but-skipped ref
                          is why the project page used to look unconfigured while this said everything was linked. */}
                      {globalProviders.length === 0
                        ? t('providers.noGlobal', 'No global providers yet. Create one on the Providers page first.')
                        : skippedRefs.length > 0
                          ? t('providers.emptyProjectMismatch', "Linked global providers do not match this project's agent type.")
                          : typeBlockedGlobals.length > 0
                            ? t('providers.noCompatible', "No global provider matches this project's agent type.")
                            : t('providers.allLinked', 'All global providers are already linked.')}
                    </p>
                    <Link to="/providers" className="inline-flex items-center gap-1 mt-2 text-xs text-accent hover:underline">
                      {t('providers.manageGlobal', 'Manage global providers')} <ExternalLink size={11} />
                    </Link>
                  </div>
                ) : (
                  <div className="space-y-1.5 max-h-64 overflow-y-auto">
                    {unlinkedGlobals.map(gp => (
                      <button
                        key={gp.name}
                        className="flex items-center justify-between w-full px-3 py-2.5 rounded-lg border border-gray-200 dark:border-gray-700 hover:border-accent/40 hover:bg-accent/5 transition-all text-left"
                        onClick={async () => {
                          const next = [...providerRefs, gp.name];
                          setSavingRefs(true);
                          try {
                            await saveProviderRefs(name!, next);
                            await fetchAll();
                          } finally { setSavingRefs(false); }
                          setShowAddProvider(false);
                        }}
                      >
                        <div className="min-w-0">
                          <div className="text-sm font-medium text-gray-900 dark:text-white">{gp.name}</div>
                          <div className="text-xs text-gray-500 dark:text-gray-400 truncate">{gp.model}{gp.base_url ? ` · ${gp.base_url}` : ''}</div>
                        </div>
                        <Plus size={16} className="shrink-0 text-gray-400" />
                      </button>
                    ))}
                  </div>
                )
              ) : (
                <div className="space-y-3">
                  <Input label={t('providers.name')} value={newProvider.name} onChange={(e) => setNewProvider({...newProvider, name: e.target.value})} />
                  <Input label="API Key" type="password" value={newProvider.api_key} onChange={(e) => setNewProvider({...newProvider, api_key: e.target.value})} />
                  <Input label={t('providers.baseUrl')} value={newProvider.base_url} onChange={(e) => setNewProvider({...newProvider, base_url: e.target.value})} placeholder="https://api.example.com" />
                  <ModelInput label={t('providers.model')} value={newProvider.model} onChange={(v) => setNewProvider({...newProvider, model: v})} baseUrl={newProvider.base_url} apiKey={newProvider.api_key} testid="proj-provider-model" />
                  <div className="flex justify-end gap-2 pt-1">
                    <Button variant="secondary" onClick={() => setShowAddProvider(false)}>{t('common.cancel')}</Button>
                    <Button onClick={handleAddProvider}>{t('providers.add')}</Button>
                  </div>
                </div>
              )}
            </div>
          </Modal>
        </div>
        );
      })()}

      {tab === 'heartbeat' && (
        <div className="space-y-4">
          {!heartbeat ? (
            <EmptyState message={t('heartbeat.notEnabled', 'Heartbeat is not configured for this project. Add [heartbeat] section in config.toml to enable.')} />
          ) : (
            <>
              <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
                <Card><p className="text-xs text-gray-500">{t('heartbeat.status')}</p><p className="text-lg font-bold text-gray-900 dark:text-white mt-1">{heartbeat.paused ? t('heartbeat.paused') : t('heartbeat.running')}</p></Card>
                <Card><p className="text-xs text-gray-500">{t('heartbeat.interval')}</p><p className="text-lg font-bold text-gray-900 dark:text-white mt-1">{heartbeat.interval_mins}m</p></Card>
                <Card><p className="text-xs text-gray-500">{t('heartbeat.runCount')}</p><p className="text-lg font-bold text-gray-900 dark:text-white mt-1">{heartbeat.run_count}</p></Card>
                <Card><p className="text-xs text-gray-500">{t('heartbeat.errorCount')}</p><p className="text-lg font-bold text-gray-900 dark:text-white mt-1">{heartbeat.error_count}</p></Card>
              </div>
              <Card>
                <div className="space-y-2 text-sm">
                  <p className="text-gray-500">{t('heartbeat.lastRun')}: <span className="text-gray-900 dark:text-white">{formatTime(heartbeat.last_run)}</span></p>
                  <p className="text-gray-500">{t('heartbeat.skippedBusy')}: <span className="text-gray-900 dark:text-white">{heartbeat.skipped_busy}</span></p>
                  {heartbeat.last_error && <p className="text-red-500">{heartbeat.last_error}</p>}
                </div>
              </Card>
              <div className="flex gap-2">
                {heartbeat.paused ? (
                  <Button onClick={() => { resumeHeartbeat(name!).then(fetchAll); }}><Play size={14} /> {t('heartbeat.resume')}</Button>
                ) : (
                  <Button variant="secondary" onClick={() => { pauseHeartbeat(name!).then(fetchAll); }}><Pause size={14} /> {t('heartbeat.pause')}</Button>
                )}
                <Button variant="secondary" onClick={() => { triggerHeartbeat(name!).then(fetchAll); }}><Heart size={14} /> {t('heartbeat.trigger')}</Button>
                <Button variant="secondary" onClick={() => setShowInterval(true)}><Clock size={14} /> {t('heartbeat.setInterval')}</Button>
              </div>
            </>
          )}
          <Modal open={showInterval} onClose={() => setShowInterval(false)} title={t('heartbeat.setInterval')}>
            <div className="space-y-3">
              <Input label={`${t('heartbeat.interval')} (min)`} type="number" value={newInterval} onChange={(e) => setNewInterval(e.target.value)} />
              <div className="flex justify-end gap-2 pt-2">
                <Button variant="secondary" onClick={() => setShowInterval(false)}>{t('common.cancel')}</Button>
                <Button onClick={handleSetInterval}>{t('common.save')}</Button>
              </div>
            </div>
          </Modal>
        </div>
      )}

      {tab === 'settings' && project && (
        <div className="space-y-4">
        {project.platform_configs?.some(p => p.type === 'qq') && <QQSettingsPanel project={project.name} platforms={project.platforms} restartSeq={restartSeq} />}
        {/* The official Bot is its own platform ("qqbot") with its own options, so it gets
            its own panel; sharing one block with the OneBot bridge would offer keys the
            other adapter ignores (#710 件 5). */}
        {project.platform_configs?.some(p => p.type === 'qqbot') && <QQBotSettingsPanel project={project.name} />}
        {/* Agent settings */}
        <Card>
          <h3 className="text-sm font-semibold text-gray-900 dark:text-white mb-4">{t('projects.agentSettings', 'Agent')}</h3>
          <Input label={t('common.name', 'Name')} value={!nameTouched && project?.name_customized === false && selectedAgentType !== project.agent_type ? backendLabel(selectedAgentType) : displayName} onChange={e => { setDisplayName(e.target.value); setNameTouched(true); }} />
          <div className="space-y-4 max-w-lg">
            {name && <ProjectModelPicker key={name} project={name} onSaved={refreshRoleModel} />}
            <details className="rounded-control border border-hairline p-3">
              <summary className="cursor-pointer text-sm font-medium text-ink">{t('projects.advancedEngine', 'Advanced engine settings')}</summary>
              <label htmlFor="member-engine" className="mt-3 block text-xs font-medium text-ink-soft mb-1">{t('projects.agentType')}</label>
              <select
                id="member-engine"
                value={selectedAgentType}
                onChange={(e) => setSelectedAgentType(e.target.value)}
                className="w-full px-3 py-2 text-sm rounded-lg border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-accent/50"
              >
                {agentTypes.map(a => <option key={a} value={a}>{backendLabel(a)}</option>)}
                {selectedAgentType && !agentTypes.includes(selectedAgentType) && (
                  <option value={selectedAgentType}>{backendLabel(selectedAgentType)}</option>
                )}
              </select>
              <p className="mt-1 text-xs text-ink-soft">{t('projects.agentTypeChangeHint')}</p>
            </details>
            <Input label={t('projects.workDir', 'Working directory')} value={workDir} onChange={(e) => setWorkDir(e.target.value)} placeholder="/path/to/project" />
            <div>
              <label className="block text-xs font-medium text-gray-600 dark:text-gray-400 mb-1">
                {t('projects.agentMode', 'Permission mode')}
              </label>
              <select
                value={selectedMode}
                onChange={(e) => setAgentMode(e.target.value)}
                className="w-full px-3 py-2 text-sm rounded-lg border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-accent/50"
              >
                {modeOptions.map((opt) => (
                  <option key={opt.value} value={opt.value}>{effectiveAgentType === 'dsh' ? t(opt.label) : opt.label}</option>
                ))}
                {!modeOptions.some((o) => o.value === selectedMode) && (
                  <option value={selectedMode}>{selectedMode}</option>
                )}
              </select>
            </div>
          </div>
        </Card>

        {/* General settings */}
        <Card>
          <h3 className="text-sm font-semibold text-gray-900 dark:text-white mb-4">{t('projects.generalSettings', 'General')}</h3>
          <div className="space-y-4 max-w-lg">
            <div className="flex items-center justify-between">
              <div>
                <label className="text-sm font-medium text-gray-700 dark:text-gray-300">{t('projects.replyFooter', 'Reply footer')}</label>
                <p className="text-[11px] text-gray-400 mt-0.5">{t('projects.replyFooterHint', 'Master toggle for the per-turn reply footer')}</p>
              </div>
              <button
                type="button" role="switch" aria-checked={replyFooter} aria-label={t('projects.replyFooter', 'Reply footer')}
                onClick={() => setReplyFooter(!replyFooter)}
                className={cn('w-10 h-6 rounded-full transition-colors', replyFooter ? 'bg-accent' : 'bg-gray-300 dark:bg-gray-700')}
              >
                <div className={cn('w-4 h-4 bg-white rounded-full transition-transform mx-1', replyFooter ? 'translate-x-4' : 'translate-x-0')} />
              </button>
            </div>
            <div className="flex items-center justify-between">
              <div>
                <label className="text-sm font-medium text-gray-700 dark:text-gray-300">{t('projects.showCtxIndicator', 'Footer line 1: context')}</label>
                <p className="text-[11px] text-gray-400 mt-0.5">{t('projects.showCtxIndicatorHint', 'Show model · effort · token usage · context % line in the reply footer')}</p>
              </div>
              <button
                type="button" role="switch" aria-checked={showCtxIndicator} aria-label={t('projects.showContextIndicator', 'Context indicator')}
                onClick={() => setShowCtxIndicator(!showCtxIndicator)}
                className={cn('w-10 h-6 rounded-full transition-colors', showCtxIndicator ? 'bg-accent' : 'bg-gray-300 dark:bg-gray-700')}
              >
                <div className={cn('w-4 h-4 bg-white rounded-full transition-transform mx-1', showCtxIndicator ? 'translate-x-4' : 'translate-x-0')} />
              </button>
            </div>
            <div className="flex items-center justify-between">
              <div>
                <label className="text-sm font-medium text-gray-700 dark:text-gray-300">{t('projects.showWorkdirIndicator', 'Footer line 2: workdir')}</label>
                <p className="text-[11px] text-gray-400 mt-0.5">{t('projects.showWorkdirIndicatorHint', 'Show workspace directory line in the reply footer')}</p>
              </div>
              <button
                type="button" role="switch" aria-checked={showWorkdirIndicator} aria-label={t('projects.showWorkdirIndicator', 'Footer line 2: workdir')}
                onClick={() => setShowWorkdirIndicator(!showWorkdirIndicator)}
                className={cn('w-10 h-6 rounded-full transition-colors', showWorkdirIndicator ? 'bg-accent' : 'bg-gray-300 dark:bg-gray-700')}
              >
                <div className={cn('w-4 h-4 bg-white rounded-full transition-transform mx-1', showWorkdirIndicator ? 'translate-x-4' : 'translate-x-0')} />
              </button>
            </div>
            <div className="flex items-center justify-between">
              <div>
                <label className="text-sm font-medium text-gray-700 dark:text-gray-300">{t('projects.injectSender', 'Inject sender')}</label>
                <p className="text-[11px] text-gray-400 mt-0.5">{t('projects.injectSenderHint', 'Prepend sender identity to messages sent to agent')}</p>
              </div>
              <button
                type="button" role="switch" aria-checked={injectSender} aria-label={t('projects.injectSender', 'Inject sender')}
                onClick={() => setInjectSender(!injectSender)}
                className={cn('w-10 h-6 rounded-full transition-colors', injectSender ? 'bg-accent' : 'bg-gray-300 dark:bg-gray-700')}
              >
                <div className={cn('w-4 h-4 bg-white rounded-full transition-transform mx-1', injectSender ? 'translate-x-4' : 'translate-x-0')} />
              </button>
            </div>
            <Input label={t('projects.language')} value={language} onChange={(e) => setLanguage(e.target.value)} placeholder="en, zh, ja..." />
            <Input label={t('projects.adminFrom')} value={adminFrom} onChange={(e) => setAdminFrom(e.target.value)} placeholder="user1,user2 or *" />
            <Input label={t('projects.disabledCommands')} value={disabledCmds} onChange={(e) => setDisabledCmds(e.target.value)} placeholder="restart, upgrade, cron" />
          </div>
        </Card>

        {/* Per-platform allow_from */}
        {project.platform_configs && project.platform_configs.length > 0 && (
        <Card>
          <h3 className="text-sm font-semibold text-gray-900 dark:text-white mb-4">{t('projects.platformAccess', 'Platform access control')}</h3>
          <div className="space-y-3 max-w-lg">
            {project.platform_configs.map(pc => (
              <Input
                key={pc.type}
                label={`${pc.type} — ${t('fields.allowFrom')}`}
                value={platformAllowFrom[pc.type] ?? pc.allow_from ?? ''}
                onChange={(e) => setPlatformAllowFrom(prev => ({ ...prev, [pc.type]: e.target.value }))}
                placeholder='user1,user2 or *'
              />
            ))}
          </div>
        </Card>
        )}

        <div className="max-w-lg">
          {settingsError && <p role="alert" className="text-sm text-red-600 dark:text-red-400 mb-3">{settingsError}</p>}
          {settingsSaved && <p role="status" className="text-sm text-green-600 dark:text-green-400 mb-3">{t('common.saved', 'Saved')}</p>}
          <Button data-testid="save-project-settings" loading={saving} onClick={() => { void handleSaveSettings(); }}>{t('common.save')}</Button>
        </div>
        <Card>
          <h3 className="text-sm font-semibold text-red-600 dark:text-red-400 mb-3">{t('projects.dangerZone', 'Danger Zone')}</h3>
          <div className="flex items-center justify-between">
            <div>
              <p className="text-sm text-gray-700 dark:text-gray-300">{t('projects.deleteTitle')}</p>
              <p className="text-xs text-gray-500 dark:text-gray-400 mt-0.5">{t('projects.deleteHint', 'Remove this project from config. Requires restart.')}</p>
            </div>
            <Button variant="danger" size="sm" onClick={() => setShowDeleteConfirm(true)}>
              <Trash2 size={14} /> {t('common.delete')}
            </Button>
          </div>
        </Card>
        </div>
      )}

      {/* Delete confirmation */}
      <Modal open={showDeleteConfirm} onClose={() => setShowDeleteConfirm(false)} title={t('projects.deleteTitle')}>
        <div className="space-y-4 py-2">
          <p className="text-sm text-gray-600 dark:text-gray-400">
            {t('projects.deleteConfirm', { name })}
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setShowDeleteConfirm(false)}>{t('common.cancel')}</Button>
            <Button variant="danger" onClick={handleDeleteProject} disabled={deleting}>
              {deleting ? t('common.deleting', 'Deleting...') : t('common.delete')}
            </Button>
          </div>
        </div>
      </Modal>

      {/* Add Platform Modal */}
      <Modal open={showAddPlatform} onClose={() => setShowAddPlatform(false)} title={t('setup.addPlatform', 'Add platform')}>
        {!addPlatType ? (
          <div className="space-y-3 py-2">
            <p className="text-sm text-gray-500 dark:text-gray-400 mb-2">
              {t('setup.choosePlatform', 'Choose a platform to connect:')}
            </p>
            <div className="grid grid-cols-2 gap-2 max-h-80 overflow-y-auto">
              {PLATFORM_OPTIONS.map(({ key, label, color, qr, abbr }) => (
                <button
                  key={key}
                  onClick={() => setAddPlatType(key)}
                  className="flex items-center gap-2.5 p-3 rounded-xl border border-gray-200 dark:border-gray-700 hover:border-accent/50 hover:bg-accent/5 transition-all text-left"
                >
                  <div className={`w-9 h-9 rounded-lg ${color} flex items-center justify-center shrink-0 font-bold text-xs`}>
                    {abbr}
                  </div>
                  <div className="min-w-0">
                    <div className="text-sm font-medium text-gray-900 dark:text-white truncate">{key === 'dsh' ? t('dshProject.platform', label) : label}</div>
                    <div className="text-[11px] text-gray-400">
                      {key === 'dsh' ? t('dshProject.automatic') : qr ? t('setup.scanToConnect', 'Scan QR code') : t('setup.manualSetup', 'Manual setup')}
                    </div>
                  </div>
                </button>
              ))}
            </div>
          </div>
        ) : addPlatType === 'dsh' && name ? (
          <DSHLocalPlatformForm
            key={name}
            projectName={name}
            onComplete={restartRequired => {
              setShowAddPlatform(false);
              if (restartRequired) setShowRestartModal(true);
              else void fetchAll();
            }}
            onCancel={() => setAddPlatType('')}
          />
        ) : isQRPlatform(addPlatType) ? (
          <PlatformSetupQR
            platformType={addPlatType as 'feishu' | 'weixin'}
            projectName={name!}
            onComplete={() => {
              setShowAddPlatform(false);
              setShowRestartModal(true);
            }}
            onCancel={() => setAddPlatType('')}
          />
        ) : platformMeta[addPlatType] ? (
          <PlatformManualForm
            platformType={addPlatType}
            projectName={name!}
            onComplete={() => {
              setShowAddPlatform(false);
              setShowRestartModal(true);
            }}
            onCancel={() => setAddPlatType('')}
          />
        ) : (
          <div className="space-y-4 py-4 text-center">
            <p className="text-sm text-gray-600 dark:text-gray-400">
              {t('setup.manualHint', 'For {{platform}}, please configure credentials in config.toml and restart the service.', { platform: PLATFORM_OPTIONS.find(o => o.key === addPlatType)?.label || addPlatType })}
            </p>
            <Button variant="secondary" onClick={() => setAddPlatType('')}>{t('common.back')}</Button>
          </div>
        )}
      </Modal>

      <Modal open={confirmEngineChange} onClose={() => setConfirmEngineChange(false)} title={t('projects.confirmEngine', 'Change member engine?')}>
        <div className="space-y-4">
          <p className="text-sm text-ink">{backendLabel(project?.agent_type || '')} → {backendLabel(selectedAgentType)}</p>
          <p className="text-sm text-ink-soft">{t('projects.engineConsequences')}</p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setConfirmEngineChange(false)}>{t('common.cancel')}</Button>
            <Button onClick={() => { void handleSaveSettings(true); }}>{t('projects.confirmEngineAction')}</Button>
          </div>
        </div>
      </Modal>

      {/* Restart Required Modal */}
      <Modal open={showRestartModal} onClose={() => setShowRestartModal(false)} title={t('setup.restartRequired', 'Restart required')}>
        <div className="space-y-4 py-2">
          <p className="text-sm text-gray-600 dark:text-gray-400">
            {t('setup.restartHint', 'Restart the service for the new platform to take effect.')}
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => { setShowRestartModal(false); setTimeout(fetchAll, 300); }}>
              {t('setup.later', 'Later')}
            </Button>
            <Button onClick={async () => { await restartSystem(); setShowRestartModal(false); await waitForService(8000); await fetchAll(); setRestartSeq(n => n + 1); }}>
              {t('setup.restartNow', 'Restart now')}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
