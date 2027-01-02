import api from './client';

export interface PlatformStatus {
  name: string;
  ready: boolean;
  /** something the user must fix on this platform (e.g. Discord Server Members Intent off) */
  notice?: string;
}

export interface RoleQuotaWindow {
  name: string;
  label?: string;
  used_percent: number;
  remaining_percent: number;
  window_seconds?: number;
  reset_after_seconds?: number;
}

export interface RoleQuota {
  kind?: 'api';
  balance?: { amount: number; currency: string } | null;
  windows?: RoleQuotaWindow[];
}

export interface RoleQuotaResult {
  quota: RoleQuota | null;
  failed?: boolean;
}

export interface RoleQuotas {
  roles: Record<string, RoleQuotaResult>;
  members: Record<string, RoleQuotaResult>;
}

export function getRoleQuotas(roles: string[], members: string[]): Promise<RoleQuotas> {
  const query = new URLSearchParams();
  roles.forEach(name => query.append('role', name));
  members.forEach(id => query.append('member', id));
  return api.get(`/roles/quotas?${query}`);
}

export interface RoleInfo {
  name: string;
  /** the name people see: team_name (e.g. 橘), else the project name */
  display_name?: string;
  agent_type: string;
  model: string;
  conversation_model?: string;
  permission_mode?: string;
  online: boolean;
  login?: string;
  busy: boolean;
  current_task: string;
  paused: boolean;
  platforms: PlatformStatus[];
  sessions_count: number;
  /** "dsh" = a member DSH runs itself (no pause/restart in DSH); absent = bridge role */
  source?: string;
  quota?: RoleQuota;
  vendor?: string;
  cooling_until?: string;
  quota_warning?: boolean;
  login_command?: string;
  account_home?: string;
  backup_account_homes?: string[];
}

export async function listRoles(): Promise<{ roles: RoleInfo[]; dsh?: { status: 'running' | 'stopped' | 'error'; error?: string } }> {
  return api.get('/roles');
}

export async function getRoleBalance(name: string): Promise<RoleQuota> {
  const data = await api.get<{ quota: RoleQuota }>('/roles/' + encodeURIComponent(name) + '/balance');
  return data.quota;
}

export async function restartRole(name: string): Promise<{ role: string; status: string; message: string }> {
  return api.post(`/roles/${name}/restart`);
}

export async function setRolePaused(name: string, paused: boolean): Promise<{ role: string; paused: boolean; message: string }> {
  return api.post(`/roles/${name}/pause`, { paused });
}
