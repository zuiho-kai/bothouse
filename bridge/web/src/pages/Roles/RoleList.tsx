import { useEffect, useMemo, useRef, useState, useCallback } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import {
  RotateCw,
  Pause,
  Play,
  Bot,
  Layers,
  Gauge,
  Plus,
  CheckCircle2,
  AlertCircle,
  ExternalLink,
  FolderKanban,
  HeartPulse,
  MessageSquareText,
  Trash2,
  X,
  ChevronDown,
  UserPlus,
} from 'lucide-react';
import { Button, EmptyState, Modal, Badge, RoleAvatar, StatePill, roleState, ROLE_STATE_LABEL, type RoleState } from '@/components/ui';
import { cn } from '@/lib/utils';
import { listRoles, restartRole, setRolePaused, type RoleInfo } from '@/api/roles';
import { DSHNotice } from '@/components/DSHNotice';
import { backendLabel } from '@/lib/roleIdentity';
import { dshMemberId, dshOnlyRows } from '@/lib/dshMerge';
import { deleteProject, listProjects, shownName, type ProjectSummary } from '@/api/projects';
import { getStatus, type SystemStatus } from '@/api/status';
import { getDSHSummary, dshStatus, type DSHSummary } from '@/api/dsh';
import { getDSHStatus } from '@/api/wizard';
import { withBase } from '@/lib/basePath';
import { deleteDSHMember, listDSHMembers, type DSHManagedMember } from '@/api/dsh';
import { errorMessage } from '@/components/DSHNotice';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { useDismiss } from '@/lib/useDismiss';
import { DSHMemberEditor } from '@/components/dsh/DSHMemberEditor';
import { ProjectModelControl } from '@/components/ProjectModelControl';
import { useProjectModels } from '@/lib/useProjectModels';
import { LibraryAvatar } from '@/components/library/LibraryAvatar';
import { resolveRoleAvatar, useAvatarStyle } from '@/lib/avatarMap';
import TaskTracker from '@/pages/TaskTracker/TaskTracker';
import { ProjectDrawer } from '@/pages/Projects/ProjectDrawer';
import { ProjectFilterBar } from '@/pages/Projects/ProjectFilterBar';
import { ProjectRow, SelectBox } from '@/pages/Projects/ProjectRow';
import { ProjectWizard } from '@/pages/Projects/ProjectWizard';
import { agentFacets, emptyProjectFilters, filterProjects, type ProjectFilters, type ProjectView } from '@/pages/Projects/projectListModel';
import { RolesOverview } from './RolesOverview';

/** grid or list, kept on this machine; the key is the one the old 项目 page used, so the choice carries over */
const VIEW_KEY = 'cc.projects.view';
function initialListView(): ProjectView {
  try { return localStorage.getItem(VIEW_KEY) === 'list' ? 'list' : 'grid'; } catch { return 'grid'; }
}

/** a role as the project filter sees it: its bridge project when there is one, else the role's own fields */
function asProject(r: RoleInfo, projects: ProjectSummary[]): ProjectSummary {
  return projects.find((p) => p.name === r.name) ?? {
    name: r.name, display_name: r.display_name, agent_type: r.agent_type,
    platforms: (r.platforms ?? []).map((p) => p.name), sessions_count: r.sessions_count ?? 0, heartbeat_enabled: false,
  };
}

function isServerMembersIntentNotice(notice: string): boolean {
  return (
    /server_members_intent/i.test(notice) ||
    /SERVER MEMBERS INTENT/i.test(notice) ||
    /Server Members Intent/i.test(notice)
  );
}

/* 骨架卡的张数 = 下面网格的列数 × 2 行（lg 三列），先占住首屏的高度，加载完不跳。 */
const SKELETON_SEATS = 6;

function RoleModelDialog({ role, onClose, onSaved }: { role: RoleInfo; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation();
  const controller = useProjectModels(role.name);
  return (
    <Modal open onClose={onClose} title={`${t('projects.changeModel')} · ${shownName(role)}`}>
      <p className="mb-4 text-sm text-ink-soft">{t('projects.modelHint')}</p>
      <ProjectModelControl controller={controller} onSaved={onSaved} />
    </Modal>
  );
}

export default function RoleList() {
  const { t } = useTranslation();
  const avatarStyle = useAvatarStyle();
  const [dsh, setDsh] = useState<{ status: 'running' | 'stopped' | 'error'; error?: string }>();
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [actionLoading, setActionLoading] = useState<Record<string, boolean>>({});
  const [error, setError] = useState('');
  const [msg, setMsg] = useState('');
  const [members, setMembers] = useState<DSHManagedMember[]>([]);
  const [memberError, setMemberError] = useState('');
  const [editor, setEditor] = useState<DSHManagedMember | 'new' | null>(null);
  const [modelRole, setModelRole] = useState<RoleInfo | null>(null);
  const [deleteMember, setDeleteMember] = useState<DSHManagedMember | null>(null);
  const [deleting, setDeleting] = useState(false);
  // #579 v2: filter by state; 'all' keeps the old full grid
  const [filter, setFilter] = useState<RoleState | 'all'>('all');
  const [viewMode, setViewMode] = useState<'cards' | 'desk'>('cards');
  // #2739: 像素办公室 shows the office as pixels or as the activity map (moved here from 全局任务与定时)
  const [officeView, setOfficeView] = useState<'pixel' | 'map'>('pixel');
  const [addOpen, setAddOpen] = useState(false);
  const addRef = useDismiss(addOpen, () => setAddOpen(false));
  const [searchParams] = useSearchParams();
  const navigate = useNavigate();
  const embedSuffix = searchParams.get('embed') === 'desktop' ? '?embed=desktop' : '';
  const requestId = useRef(0);
  const loaded = useRef(false);
  // #2739: what the old 概览 (/) and 项目 (/projects) pages read, now read here
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [projectsKnown, setProjectsKnown] = useState(false);
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [statusError, setStatusError] = useState('');
  const [summary, setSummary] = useState<DSHSummary | null>(null);
  const [summaryError, setSummaryError] = useState('');
  const [pluginInstalled, setPluginInstalled] = useState<boolean | undefined>(undefined);
  const [adminError, setAdminError] = useState('');
  const [fresh, setFresh] = useState(false);
  const [projectFilters, setProjectFilters] = useState<ProjectFilters>(emptyProjectFilters);
  const [listView, setListView] = useState<ProjectView>(initialListView);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [preview, setPreview] = useState<ProjectSummary | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deletingProjects, setDeletingProjects] = useState(false);
  const [deleteNote, setDeleteNote] = useState('');

  const fetchRoles = useCallback(async () => {
    const request = ++requestId.current;
    try {
      if (!loaded.current) setLoading(true);
      setError('');
      const [res, roster, [p, st, sum, install]] = await Promise.all([
        listRoles(),
        listDSHMembers().then(value => ({ value })).catch(error => ({ error })),
        Promise.allSettled([listProjects(), getStatus(), getDSHSummary(), getDSHStatus()]),
      ]);
      if (request !== requestId.current) return;
      const projs = p.status === 'fulfilled' ? p.value.projects || [] : [];
      if (p.status === 'fulfilled') { setProjects(projs); setProjectsKnown(true); }
      if (st.status === 'fulfilled') { setStatus(st.value); setStatusError(''); } else setStatusError(errorMessage(st.reason));
      setSummary(sum.status === 'fulfilled' ? sum.value : null);
      setSummaryError(sum.status === 'rejected' ? errorMessage(sum.reason) : '');
      setPluginInstalled(install.status === 'fulfilled' ? install.value.plugin_installed : undefined);
      // the old 项目 page: a failed project list, or (with no project) a failed install check, is an error
      setAdminError(p.status === 'rejected' ? errorMessage(p.reason) : projs.length === 0 && install.status === 'rejected' ? errorMessage(install.reason) : '');
      // first run: no bridge project, DSH neither running nor installed → the setup wizard
      setFresh(p.status === 'fulfilled' && projs.length === 0 && sum.status === 'fulfilled' && dshStatus(sum.value) === 'stopped'
        && install.status === 'fulfilled' && !install.value.plugin_installed);
      if ('error' in roster) { setMembers([]); setMemberError(errorMessage(roster.error)); }
      else { setMembers(Array.isArray(roster.value?.members) ? roster.value.members : []); setMemberError(''); }
      const all = res.roles || [];
      // Keep bridge controls when DSH reports the same registered bot.
      setRoles(dshOnlyRows(all, all.filter((r) => r.source !== 'dsh').map((r) => r.name)));
      setDsh(res.dsh);
    } catch (e: any) {
      if (request === requestId.current) setError(e.message || 'Failed to load roles');
    } finally {
      if (request === requestId.current) { loaded.current = true; setLoading(false); }
    }
  }, []);

  usePageRefresh(fetchRoles);
  useEffect(() => () => { requestId.current++; }, []);
  // old links: ?manual=1 opens the manual project wizard
  useEffect(() => { if (searchParams.get('manual') === '1') setWizardOpen(true); }, [searchParams]);
  useEffect(() => {
    // say why: the wizard shows a note instead of the page silently swapping (#3090 #3)
    if (fresh && searchParams.get('manual') !== '1') navigate('/setup?reason=unconfigured', { replace: true });
  }, [fresh, searchParams, navigate]);
  const changed = () => { setEditor(null); setDeleteMember(null); window.dispatchEvent(new CustomEvent('cc:refresh')); };
  const removeMember = async () => {
    if (!deleteMember) return;
    setDeleting(true); setError('');
    try { await deleteDSHMember(deleteMember.id); changed(); }
    catch (e) { setError(errorMessage(e)); }
    finally { setDeleting(false); }
  };
  const memberActions = (member?: DSHManagedMember) => member ? <div className="mt-auto space-y-2">
    <p className="text-xs text-ink-mute">{t('dshManage.source')}: {member.source} · {t(`dshManage.apply_${member.apply.status}`)}{member.apply.error ? `: ${member.apply.error}` : ''}</p>
    {member.source === 'ui' && (member.can_edit || member.can_delete) && member.cli === 'codex' && (member.cliConfig?.model || member.cliConfig?.reasoningEffort) && <div className="space-y-1 text-xs text-ink-soft">
      <p className="text-ink-mute">{t('dshManage.savedConfigNextTurn')}</p>
      {member.cliConfig.model && <p className="break-all">{t('dshManage.model')}: {member.cliConfig.model}</p>}
      {member.cliConfig.reasoningEffort && <p className="break-all">{t('dshManage.effort')}: {member.cliConfig.reasoningEffort}</p>}
    </div>}
    {member.source === 'ui' && (member.can_edit || member.can_delete) && !member.cli && member.model && <div className="space-y-1 text-xs text-ink-soft">
      <p className="text-ink-mute">{t('dshManage.savedRoute')}</p>
      <p className="break-all">{t('dshManage.provider')}: {member.model.provider}</p>
      <p className="break-all">{t('dshManage.model')}: {member.model.model}</p>
    </div>}
    {member.source === 'ui' && (member.can_edit || member.can_delete) ? <div className="flex flex-wrap gap-2">
      {member.can_edit && <Button variant="secondary" size="sm" onClick={() => setEditor(member)}>{t('dshManage.edit')}</Button>}
      {member.can_delete && <Button variant="secondary" size="sm" onClick={() => setDeleteMember(member)}>{t('dshManage.delete')}</Button>}
    </div> : <p className="text-xs text-ink-mute">{t('dshManage.readOnly')}</p>}
  </div> : <p className="mt-auto text-xs text-ink-mute">{t('dshManage.unavailable')}</p>;

  const handleRestart = async (name: string) => {
    try {
      setActionLoading((prev) => ({ ...prev, [`restart-${name}`]: true }));
      setMsg('');
      const res = await restartRole(name);
      setMsg(res.message || `Role ${shownName(roles.find((r) => r.name === name)) || name} restarted`);
      await fetchRoles();
    } catch (e: any) {
      setError(e.message || 'Restart failed');
    } finally {
      setActionLoading((prev) => ({ ...prev, [`restart-${name}`]: false }));
    }
  };

  const handleTogglePause = async (role: RoleInfo) => {
    try {
      setActionLoading((prev) => ({ ...prev, [`pause-${role.name}`]: true }));
      setMsg('');
      const targetPaused = !role.paused;
      const res = await setRolePaused(role.name, targetPaused);
      setMsg(res.message || `Role ${shownName(role)} updated`);
      await fetchRoles();
    } catch (e: any) {
      setError(e.message || 'Toggle pause failed');
    } finally {
      setActionLoading((prev) => ({ ...prev, [`pause-${role.name}`]: false }));
    }
  };

  // 这一屏的「一个发现」：谁在忙、谁掉线，写在标题下面一行，别让它埋在卡片里。
  const counts = roles.reduce(
    (acc, r) => {
      acc[roleState(r)] += 1;
      return acc;
    },
    { busy: 0, idle: 0, offline: 0, paused: 0, login: 0 }
  );

  const extraMembers = members.filter(m => !roles.some(r => r.source === 'dsh' ? dshMemberId(r.name) === m.id : r.name === m.id));
  const roleProjects = useMemo(() => roles.map((r) => asProject(r, projects)), [roles, projects]);
  const facets = useMemo(() => agentFacets(roleProjects), [roleProjects]);
  const matched = useMemo(() => new Set(filterProjects(roleProjects, projectFilters).map((p) => p.name)), [roleProjects, projectFilters]);
  const shownRoles = roles.filter((r) => (filter === 'all' || roleState(r) === filter) && matched.has(r.name));
  const projectOf = (r: RoleInfo) => (r.source !== 'dsh' ? projects.find((p) => p.name === r.name) : undefined);
  // only bridge projects can be selected: deleting removes the project from the bridge config
  const selectable = shownRoles.filter((r) => projectOf(r));
  const selectedNames = [...selected];
  const allShownSelected = selectable.length > 0 && selectable.every((r) => selected.has(r.name));
  const toggleSelect = (name: string) => setSelected((prev) => {
    const next = new Set(prev);
    if (next.has(name)) next.delete(name); else next.add(name);
    return next;
  });
  const toggleSelectAll = () => setSelected((prev) => {
    const next = new Set(prev);
    if (allShownSelected) selectable.forEach((r) => next.delete(r.name)); else selectable.forEach((r) => next.add(r.name));
    return next;
  });
  const changeListView = (next: ProjectView) => {
    setListView(next);
    try { localStorage.setItem(VIEW_KEY, next); } catch { /* private mode: the view still holds for this visit */ }
  };
  const runDelete = async () => {
    setDeletingProjects(true); setDeleteNote('');
    const failed: string[] = [];
    let restart = false;
    for (const name of selectedNames) {
      try { const res = await deleteProject(name); if (res?.restart_required) restart = true; }
      catch { failed.push(name); }
    }
    setDeletingProjects(false); setConfirmDelete(false); setSelected(new Set());
    await fetchRoles();
    setDeleteNote(failed.length
      ? t('projects.deleteFailed', '{{count}} 个没删掉：{{names}}', { count: failed.length, names: failed.join(', ') })
      : restart ? t('projects.deleteNeedsRestart', '已删除，重启服务后生效。') : '');
  };
  const filters: { key: RoleState | 'all'; n: number }[] = [
    { key: 'all', n: roles.length },
    { key: 'busy', n: counts.busy },
    { key: 'idle', n: counts.idle },
    { key: 'offline', n: counts.offline },
    ...(counts.login > 0 ? [{ key: 'login' as const, n: counts.login }] : []),
    ...(counts.paused > 0 ? [{ key: 'paused' as const, n: counts.paused }] : []),
  ];
  return (
    <div className="space-y-6">
      <header className="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
        <div className="min-w-0">
          <h1 className="text-[24px] font-semibold leading-tight tracking-tight text-ink">{t('roles.title', '团队与角色')}</h1>
          <p className="mt-1 text-sm text-ink-soft">
            {t('roles.subtitle', '全局忙闲唯一页 · 查看角色状态、当前工作、模型配置与用量明细')}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div
            className="inline-flex rounded-[9px] bg-[#EFECE6] p-0.5 dark:bg-[#222530]"
            role="group"
            aria-label={t('roles.viewSwitch', '团队视图切换')}
          >
            <button
              type="button"
              onClick={() => setViewMode('cards')}
              aria-pressed={viewMode === 'cards'}
              className={cn(
                'rounded-[7px] px-3 py-1 text-xs font-semibold transition-[background-color,color,transform] duration-base active:scale-[0.96] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100',
                viewMode === 'cards'
                  ? 'bg-white text-[#161618] shadow-sm dark:bg-[#15171E] dark:text-[#ECECEF]'
                  : 'text-[#78767E] hover:text-[#161618] dark:text-[#8C90A0] dark:hover:text-[#ECECEF]',
              )}
            >
              {t('roles.viewCards', '成员卡片')}
            </button>
            <button
              type="button"
              onClick={() => setViewMode('desk')}
              aria-pressed={viewMode === 'desk'}
              className={cn(
                'rounded-[7px] px-3 py-1 text-xs font-semibold transition-[background-color,color,transform] duration-base active:scale-[0.96] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100',
                viewMode === 'desk'
                  ? 'bg-white text-[#161618] shadow-sm dark:bg-[#15171E] dark:text-[#ECECEF]'
                  : 'text-[#78767E] hover:text-[#161618] dark:text-[#8C90A0] dark:hover:text-[#ECECEF]',
              )}
            >
              {t('roles.viewOffice', '像素办公室')}
            </button>
          </div>
          {/* One add entry, two paths: a new member inside DSH, or a new role from a platform.
              They used to be a "add DSH member" button plus the top bar's separate wizard shortcut. */}
          <div className="relative" ref={addRef}>
            <Button
              size="sm"
              onClick={() => setAddOpen((v) => !v)}
              aria-expanded={addOpen}
              aria-haspopup="menu"
              data-testid="roles-add"
              className="gap-1.5"
            >
              <Plus size={14} />{t('roles.addMember')}
              <ChevronDown size={13} className={cn('transition-transform duration-base', addOpen && 'rotate-180')} />
            </Button>
            {addOpen && (
              <div
                role="menu"
                aria-label={t('roles.addMember')}
                className="absolute right-0 top-full z-40 mt-1.5 w-60 overflow-hidden rounded-card border border-hairline bg-surface p-1 shadow-ui-2 animate-[ui-rise_240ms_var(--ui-ease-out)]"
              >
                <button
                  type="button"
                  role="menuitem"
                  data-testid="roles-add-dsh"
                  onClick={() => { setAddOpen(false); setEditor('new'); }}
                  className="flex w-full items-start gap-2.5 rounded-control px-2.5 py-2 text-left transition-colors duration-base ease-ui-out hover:bg-surface-sunken"
                >
                  <UserPlus size={15} className="mt-0.5 shrink-0 text-ink-mute" />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium text-ink">{t('dshManage.add')}</span>
                    <span className="block text-xs text-ink-soft">{t('roles.addDSHHint')}</span>
                  </span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  data-testid="roles-add-new"
                  onClick={() => { setAddOpen(false); navigate('/setup?add=1'); }}
                  className="flex w-full items-start gap-2.5 rounded-control px-2.5 py-2 text-left transition-colors duration-base ease-ui-out hover:bg-surface-sunken"
                >
                  <Plus size={15} className="mt-0.5 shrink-0 text-ink-mute" />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium text-ink">{t('nav.addRole')}</span>
                    <span className="block text-xs text-ink-soft">{t('roles.addNewRoleHint')}</span>
                  </span>
                </button>
              </div>
            )}
          </div>
          <Button variant="secondary" size="sm" onClick={fetchRoles} disabled={loading} className="gap-2 self-start">
            <RotateCw size={14} className={cn(loading && 'animate-spin motion-reduce:animate-none')} />
            {t('common.refresh', '刷新')}
          </Button>
        </div>
      </header>

      {viewMode === 'cards' && (
        <RolesOverview
          roles={roles}
          projects={projects}
          projectsKnown={projectsKnown}
          status={status}
          statusError={statusError}
          summary={summary}
          summaryError={summaryError}
          pluginInstalled={pluginInstalled}
          adminError={adminError}
        />
      )}

      {roles.length > 0 && viewMode === 'cards' && (
        // 这一屏的「一个发现」：谁在忙、谁掉线，做成可点的筛选，而不是埋在标题下的一行小字。
        <div className="-mx-1 flex gap-1 overflow-x-auto px-1 pb-1" role="tablist" aria-label={t('roles.title', '团队与角色')}>
          {filters.map(({ key, n }) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={filter === key}
              onClick={() => setFilter(key)}
              className={cn(
                'flex h-9 shrink-0 items-center gap-2 rounded-pill px-3.5 text-[13px] font-medium transition-colors duration-base',
                filter === key ? 'bg-ink text-canvas' : 'bg-surface text-ink-soft shadow-ui-1 hover:text-ink',
              )}
            >
              {key === 'all' ? t('roles.all', '全部') : t(`roles.state.${key}`, ROLE_STATE_LABEL[key])}
              <span className={cn('tabular-nums', filter === key ? 'opacity-70' : 'text-ink-mute')}>{n}</span>
            </button>
          ))}
        </div>
      )}

      {roles.length > 0 && viewMode === 'cards' && (
        <ProjectFilterBar
          filters={projectFilters}
          facets={facets}
          view={listView}
          onChange={setProjectFilters}
          onViewChange={changeListView}
          shown={shownRoles.length}
          total={roles.length}
        />
      )}

      {/* 批量条：只在选中时出现（从原 /projects 搬来）；高度固定，不跳版。 */}
      {viewMode === 'cards' && (
        <div
          data-testid="project-bulk-bar"
          data-ui="bulk-bar"
          className={cn(
            'sticky top-0 z-20 flex min-h-11 flex-wrap items-center gap-2 overflow-hidden rounded-card px-3 py-1',
            'border border-hairline bg-surface transition-[border-color] duration-state ease-ui-standard',
            selectedNames.length > 0 ? 'pointer-events-auto translate-y-0 opacity-100' : 'pointer-events-none invisible -translate-y-1 opacity-0 h-0 min-h-0 py-0 border-0',
          )}
          aria-hidden={selectedNames.length === 0}
        >
          <button type="button" onClick={toggleSelectAll} className="min-h-11 px-1 text-[13px] font-medium text-accent-text hover:underline active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 sm:min-h-0">
            {allShownSelected ? t('projects.unselectAll', '取消全选') : t('projects.selectAll', '全选当前')}
          </button>
          <Badge variant="info" className="tabular-nums">{selectedNames.length}</Badge>
          <span className="hidden min-w-0 flex-1 truncate text-[13px] text-ink-mute sm:block">{t('projects.selectedHint', '已选中的项目可批量删除')}</span>
          <Button size="sm" variant="danger" className="ml-auto h-11 active:scale-[0.97] sm:ml-0 sm:h-7" onClick={() => setConfirmDelete(true)}>
            <Trash2 size={13} /> {t('common.delete')}
          </Button>
          <button type="button" onClick={() => setSelected(new Set())} aria-label={t('projects.clearSelection', '清空选择')}
            className="grid h-11 w-11 place-items-center rounded-control text-ink-mute hover:bg-surface-sunken hover:text-ink active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 sm:h-8 sm:w-8">
            <X size={15} />
          </button>
        </div>
      )}
      {deleteNote && <p className="rounded-control bg-surface-sunken px-3 py-2 text-[13px] text-ink-soft" role="status">{deleteNote}</p>}

      <DSHNotice status={dsh?.status} error={dsh?.error} />
      {/* DSH 没在跑或读不到时，上面那条已经把原因说清了，成员管理这里不再重复同一句话（#226）。 */}
      {memberError && dsh?.status === 'running' && <p role="alert" className="text-sm text-red-600">{t('dshManage.rosterError')}: {memberError}</p>}
      {msg && (
        <div className="flex items-center gap-2 rounded-card bg-surface px-4 py-2.5 text-sm text-ink shadow-ui-1">
          <CheckCircle2 size={15} className="shrink-0 text-emerald-600 dark:text-emerald-400" />
          <span className="min-w-0">{msg}</span>
        </div>
      )}

      {error && (
        <div className="flex items-center gap-2 rounded-card border border-red-500/25 bg-red-500/[0.06] px-4 py-2.5 text-sm text-red-700 dark:text-red-400">
          <AlertCircle size={15} className="shrink-0" />
          <span className="min-w-0">{error}</span>
        </div>
      )}

      {viewMode === 'desk' ? (
        <div className="space-y-3">
          <div className="inline-flex rounded-[9px] bg-[#EFECE6] p-0.5 dark:bg-[#222530]" role="group" aria-label={t('roles.officeViewSwitch', '像素办公室显示方式')}>
            {([['pixel', t('roles.officePixel', '像素')], ['map', t('roles.officeMap', '地图')]] as const).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setOfficeView(key)}
                aria-pressed={officeView === key}
                data-testid={`office-view-${key}`}
                className={cn(
                  'rounded-[7px] px-3 py-1 text-xs font-semibold transition-[background-color,color,transform] duration-base active:scale-[0.96] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 motion-reduce:active:scale-100',
                  officeView === key
                    ? 'bg-white text-[#161618] shadow-sm dark:bg-[#15171E] dark:text-[#ECECEF]'
                    : 'text-[#78767E] hover:text-[#161618] dark:text-[#8C90A0] dark:hover:text-[#ECECEF]',
                )}
              >
                {label}
              </button>
            ))}
          </div>
          {officeView === 'map' ? (
            <div className="animate-fade-in"><TaskTracker embedded /></div>
          ) : (
            <div className="animate-fade-in overflow-hidden rounded-card border border-hairline bg-surface shadow-ui-1">
              <iframe
                src={withBase('/dsh/collab/desk')}
                title={t('roles.viewOffice', '像素办公室')}
                className="h-[560px] w-full border-0"
              />
            </div>
          )}
        </div>
      ) : loading && roles.length === 0 ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3" aria-hidden>
          {Array.from({ length: SKELETON_SEATS }).map((_, i) => (
            <div key={i} className="h-[220px] animate-pulse rounded-card bg-surface shadow-ui-1" />
          ))}
        </div>
      ) : roles.length === 0 ? (
        <div className="rounded-card bg-surface p-8 shadow-ui-1">
          <EmptyState icon={Bot} message={t('roles.noRoles', '暂无角色配置')} />
          <div className="flex flex-wrap justify-center gap-4 text-sm text-accent-text underline">
            <Link to="/setup?add=1">{t('nav.addRole')}</Link>
            <Link to="/providers">{t('globalProviders.add')}</Link>
          </div>
        </div>
      ) : shownRoles.length === 0 ? (
        <div className="rounded-card bg-surface p-8 shadow-ui-1">
          <EmptyState icon={FolderKanban} message={t('projects.noMatch', '没有符合筛选的项目')} hint={t('projects.noMatchHint', '换个关键词，或清掉筛选条件。')} />
        </div>
      ) : listView === 'list' ? (
        <div className="flex flex-col gap-1.5">
          {shownRoles.map((role) => {
            const proj = projectOf(role);
            return (
              <ProjectRow
                key={role.name}
                project={asProject(role, projects)}
                selected={selected.has(role.name)}
                onToggleSelect={proj ? toggleSelect : undefined}
                onPreview={setPreview}
                detailHref={role.source !== 'dsh' ? `/projects/${encodeURIComponent(role.name)}${embedSuffix}` : undefined}
              />
            );
          })}
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {shownRoles.map((role) => {
            const isRestarting = !!actionLoading[`restart-${role.name}`];
            const isPausing = !!actionLoading[`pause-${role.name}`];
            const shown = shownName(role);
            const state = roleState(role);
            const busy = state === 'busy';
            const model = role.conversation_model || role.model;
            const isDSH = role.source === 'dsh';
            const member = isDSH ? members.find(m => m.id === dshMemberId(role.name)) : undefined;
            const proj = projectOf(role);

            return (
              <article
                key={role.name}
                data-selected={selected.has(role.name) || undefined}
                className={cn(
                  'group/card relative flex flex-col overflow-hidden rounded-card bg-surface shadow-ui-1',
                  'transition-[box-shadow,transform] duration-state ease-ui-standard hover:-translate-y-px hover:shadow-ui-2 motion-reduce:hover:translate-y-0',
                  selected.has(role.name) && 'ring-2 ring-accent-text',
                )}
              >
                {/* 在忙的卡片顶上一道强调色细条：扫一眼就分得出谁在干活 */}
                {busy && <span aria-hidden className="absolute inset-x-0 top-0 h-[3px] bg-gradient-to-r from-accent via-accent/70 to-accent/30" />}
                <div className="flex flex-1 flex-col gap-4 p-5">
                  {/* 头像 + 名字 + 状态，操作缩成右上角两个图标 */}
                  <div className="flex items-start gap-3.5">
                    <RoleAvatar name={shown} state={state} size={48} model={role.model} agentType={role.agent_type} />
                    <div className="min-w-0 flex-1 pt-0.5">
                      <div className="flex items-center gap-2">
                        {/* the name opens the quick preview (the old 项目 page's drawer) */}
                        <button
                          type="button"
                          onClick={() => setPreview(asProject(role, projects))}
                          aria-label={`${t('projects.preview', '预览')} ${shown}`}
                          className="min-w-0 truncate rounded-control text-left text-[17px] font-semibold leading-6 tracking-tight text-ink transition-[color,transform] duration-base hover:text-accent-text active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
                        >
                          {shown}
                        </button>
                        <StatePill state={state} />
                      </div>
                      {/* 型号和平台降级：后端 · 型号，一行小字 */}
                      <p className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-ink-mute" title={model || undefined}>
                        <span className="shrink-0">{backendLabel(role.agent_type)}</span>
                        {(!isDSH || member?.can_edit) ? (
                          <button
                            type="button"
                            title={t('projects.changeModel')}
                            onClick={() => member ? setEditor(member) : setModelRole(role)}
                            className="inline-flex min-w-0 items-center gap-1 rounded-control text-accent-text hover:underline focus-visible:ring-2 focus-visible:ring-accent/50"
                          >
                            <span className="truncate font-mono text-[11px]">{model || t('projects.modelDefault')}</span>
                            <span className="shrink-0">{t('projects.changeModel')}</span>
                            <ChevronDown aria-hidden className="h-3 w-3 shrink-0" />
                          </button>
                        ) : <span className="truncate font-mono text-[11px]">{model}</span>}
                      </p>
                    </div>
                    {role.source !== 'dsh' && (
                      <div className="-mr-1.5 -mt-1 flex shrink-0 items-center">
                        {proj && (
                          <SelectBox
                            selected={selected.has(role.name)}
                            label={`${t('projects.select', '选择')} ${shown}`}
                            onToggle={() => toggleSelect(role.name)}
                            className="h-9 w-9"
                          />
                        )}
                        <button
                          type="button"
                          onClick={() => handleTogglePause(role)}
                          disabled={isPausing}
                          title={role.paused ? t('roles.resume', '恢复') : t('roles.pause', '暂停')}
                          aria-label={`${role.paused ? t('roles.resume', '恢复') : t('roles.pause', '暂停')} ${shown}`}
                          className="grid h-9 w-9 place-items-center rounded-control text-ink-mute transition-colors duration-base hover:bg-surface-sunken hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 disabled:opacity-50"
                        >
                          {role.paused ? <Play size={16} /> : <Pause size={16} />}
                        </button>
                        <button
                          type="button"
                          onClick={() => handleRestart(role.name)}
                          disabled={isRestarting}
                          title={t('roles.restart', '重启')}
                          aria-label={`${t('roles.restart', '重启')} ${shown}`}
                          className="grid h-9 w-9 place-items-center rounded-control text-ink-mute transition-colors duration-base hover:bg-surface-sunken hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50 disabled:opacity-50"
                        >
                          <RotateCw size={16} className={cn(isRestarting && 'animate-spin motion-reduce:animate-none')} />
                        </button>
                      </div>
                    )}
                  </div>

                  {/* 当前在做的事：卡片的主角；空闲时只留一行淡字，不占一个空盒子 */}
                  {busy ? (
                    <div className="rounded-[12px] bg-accent-wash px-4 py-3">
                      <p className="flex items-center gap-1.5 text-[11px] font-semibold tracking-wide text-accent-text">
                        <span className="relative flex h-1.5 w-1.5"><span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-accent opacity-60 motion-reduce:animate-none" /><span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-accent" /></span>
                        {t('roles.workingOn', '正在做')}
                      </p>
                      <p className="mt-1.5 line-clamp-3 text-sm font-medium leading-[1.55] text-ink">{role.current_task || '—'}</p>
                    </div>
                  ) : (
                    <p className="text-sm leading-6 text-ink-mute">
                      {role.login || role.current_task || (state === 'idle' ? t('roles.idleNote', '待命中，等新消息') : state === 'paused' ? t('roles.pausedNote', '已暂停，恢复后继续接消息') : t('roles.offlineNote', '离线'))}
                    </p>
                  )}

                  {role.quota?.windows && role.quota.windows.length > 0 && (
                    <div className="space-y-2" data-testid={`role-quota-${role.name}`}>
                      <p className="flex items-center gap-1.5 text-[11px] text-ink-mute">
                        <Gauge size={12} className="shrink-0" />
                        <span>{t('roles.quota', '模型额度：')}</span>
                        <span className="ml-auto text-[10px]">{t('roles.remaining', '剩余')}</span>
                      </p>
                      <div className="grid gap-x-4 gap-y-2" style={{ gridTemplateColumns: `repeat(${Math.min(role.quota.windows.length, 2)}, minmax(0, 1fr))` }}>
                        {role.quota.windows.map((w, idx) => {
                          const remaining = Math.max(0, Math.min(100, w.remaining_percent));
                          const used = Math.max(0, Math.min(100, w.used_percent));
                          return (
                            <div key={w.name || idx} className="space-y-1" data-testid={`quota-window-${w.label || idx}`} title={t('roles.quotaUsed', '已用 {{pct}}%', { pct: used })}>
                              <div className="flex items-baseline justify-between text-[11px]">
                                <span className="text-ink-soft">{w.label || w.name}</span>
                                <span className="font-mono text-[10px] tabular-nums text-ink-soft">{t('roles.quotaLeft', '剩 {{pct}}%', { pct: remaining })}</span>
                              </div>
                              <div className="h-1 w-full overflow-hidden rounded-full bg-surface-sunken">
                                <div className={cn('h-full rounded-full', remaining < 20 ? 'bg-amber-500' : 'bg-accent')} style={{ width: `${remaining}%` }} />
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  )}

                  {role.platforms
                    ?.filter((p) => p.notice && !isServerMembersIntentNotice(p.notice))
                    .map((p) => (
                      <p key={'notice-' + p.name} data-testid="role-platform-notice" className="rounded-control bg-amber-500/[0.08] px-3 py-2 text-xs leading-relaxed text-amber-700 dark:text-amber-400">
                        {p.notice}
                      </p>
                    ))}

                  {isDSH && memberActions(member)}
                </div>

                {/* 底栏：连接平台，小圆点 + 名字 */}
                <div data-testid="role-platforms" className="flex min-h-[44px] flex-wrap items-center gap-x-3 gap-y-1 border-t border-hairline bg-surface-sunken/40 px-5 py-2.5 text-[11px] text-ink-soft">
                  {role.platforms && role.platforms.length > 0 ? (
                    role.platforms.map((p) => {
                      const notice = p.notice;
                      const isIntentNotice = notice ? isServerMembersIntentNotice(notice) : false;
                      let fixUrl: string | null = null;
                      let description = '';
                      if (isIntentNotice && notice) {
                        const urlMatch = notice.match(/https?:\/\/[^\s]+/);
                        fixUrl = urlMatch ? urlMatch[0] : null;
                        description = fixUrl ? notice.replace(fixUrl, '').trim() : notice;
                      }
                      return (
                        <span key={p.name} className="inline-flex items-center gap-1.5" title={p.ready ? t('projects.connected', '已连接') : t('projects.disconnected', '未连接')}>
                          <span className={cn('h-1.5 w-1.5 rounded-full', p.ready ? 'bg-emerald-500' : 'bg-ink-mute/60')} />
                          <span>{p.name}</span>
                          {isIntentNotice && (
                            <span className="group relative inline-flex items-center">
                              <button
                                type="button"
                                className="inline-flex items-center gap-1 rounded-pill text-left focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
                                aria-label={`${t('roles.membersIntentOff', '未开成员事件')}: ${description}`}
                              >
                                <Badge variant="warning" className="cursor-help px-1.5 py-0 text-[10px] font-normal">
                                  {t('roles.membersIntentOff', '未开成员事件')}
                                </Badge>
                              </button>
                              <div
                                role="tooltip"
                                className="pointer-events-none absolute bottom-full left-0 z-50 mb-1.5 hidden w-72 max-w-[calc(100vw-3rem)] flex-col rounded-card border border-hairline bg-surface p-3 text-left text-xs leading-relaxed text-ink shadow-ui-2 transition-all duration-base before:absolute before:inset-x-0 before:-bottom-2 before:h-2 group-hover:pointer-events-auto group-hover:flex group-focus-within:pointer-events-auto group-focus-within:flex"
                              >
                                <p className="select-text whitespace-normal text-ink-soft">{description}</p>
                                {fixUrl && (
                                  <a href={fixUrl} target="_blank" rel="noreferrer" className="mt-2.5 inline-flex items-center gap-1 font-medium text-accent-text hover:underline select-text">
                                    <span>{t('roles.openDeveloperPortal', '打开 Discord 开发者后台')}</span>
                                    <ExternalLink size={12} className="shrink-0" />
                                  </a>
                                )}
                              </div>
                            </span>
                          )}
                        </span>
                      );
                    })
                  ) : (
                    <span className="text-ink-mute">{t('projects.noPlatforms', '未连接平台')}</span>
                  )}
                  {shown !== role.name && role.source !== 'dsh' && (
                    <span className="hidden truncate font-mono text-[10px] text-ink-mute sm:inline">{role.name}</span>
                  )}
                  {proj && (
                    <span className="inline-flex items-center gap-2 tabular-nums text-ink-mute">
                      <span className="inline-flex items-center gap-1" title={t('nav.sessions')}><MessageSquareText size={12} />{proj.sessions_count ?? 0}</span>
                      {proj.heartbeat_enabled && <span className="inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400"><HeartPulse size={12} />{t('projects.heartbeat', '心跳')}</span>}
                    </span>
                  )}
                  {role.source !== 'dsh' && (
                    <Link
                      to={`/projects/${encodeURIComponent(role.name)}${embedSuffix}`}
                      className="ml-auto shrink-0 font-medium text-ink-soft transition-colors hover:text-ink"
                    >
                      {t('roles.settingsLink', '角色设置 →')}
                    </Link>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}
      {viewMode === 'cards' && extraMembers.length > 0 && <section className="space-y-3">
        <h2 className="px-1 text-[13px] font-semibold uppercase tracking-wider text-ink-mute">{t('dshManage.otherMembers')}</h2>
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">{extraMembers.map(m => <article key={m.id} className="flex flex-col gap-4 rounded-card bg-surface p-5 shadow-ui-1"><div className="flex items-center gap-3"><LibraryAvatar url={resolveRoleAvatar({ name: m.name, agentType: m.cli ?? undefined, model: m.model?.model }, avatarStyle)} name={m.name} size={40} /><p className="font-semibold text-ink">{m.name}</p></div>{memberActions(m)}</article>)}</div>
      </section>}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-card border border-hairline bg-surface/80 px-4 py-2.5 text-xs text-ink-soft">
        <span>{t('roles.projectsMoved', '原「项目页」已并入角色卡详情，点击任意卡片右下角「角色设置」即可修改人设、目录与平台开关')}</span>
      </div>
      <ProjectDrawer project={preview} onClose={() => setPreview(null)} />
      {modelRole && <RoleModelDialog key={modelRole.name} role={modelRole} onClose={() => setModelRole(null)} onSaved={fetchRoles} />}
      <ProjectWizard open={wizardOpen} onClose={() => setWizardOpen(false)} onCreated={() => { setWizardOpen(false); void fetchRoles(); }} />
      <Modal open={confirmDelete} onClose={() => setConfirmDelete(false)} title={t('projects.deleteTitle', '删除项目')}>
        <p className="text-sm text-ink-soft">{t('projects.deleteBody', '将删除选中的 {{count}} 个项目及其配置，此操作不可撤销。', { count: selectedNames.length })}</p>
        <ul className="mt-3 max-h-40 space-y-1 overflow-y-auto text-[13px] text-ink-mute">
          {selectedNames.map((n) => <li key={n} className="truncate">{n}</li>)}
        </ul>
        <div className="mt-5 flex justify-end gap-2">
          <Button variant="secondary" onClick={() => setConfirmDelete(false)} disabled={deletingProjects}>{t('common.cancel')}</Button>
          <Button variant="danger" onClick={runDelete} loading={deletingProjects}>{t('common.delete')}</Button>
        </div>
      </Modal>
      {editor && <DSHMemberEditor member={editor === 'new' ? null : editor} onClose={() => setEditor(null)} onSaved={changed} />}
      <Modal open={!!deleteMember} onClose={() => setDeleteMember(null)} title={t('dshManage.delete')}>
        <p className="text-sm text-ink-soft">{t('dshManage.deleteConfirm', { name: deleteMember?.name })}</p>
        {error && <p role="alert" className="mt-2 text-sm text-red-600">{error}</p>}
        <div className="mt-4 flex justify-end gap-2"><Button variant="secondary" onClick={() => setDeleteMember(null)}>{t('common.cancel')}</Button><Button disabled={deleting} onClick={removeMember}>{t('dshManage.delete')}</Button></div>
      </Modal>
    </div>
  );
}
