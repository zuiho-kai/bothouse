import api from './client';

export interface ProjectSummary {
  name: string;
  /** the name people see: team_name, e.g. a custom display label for project role-1 (falls back to name) */
  display_name?: string;
  agent_type: string;
  platforms: string[];
  sessions_count: number;
  heartbeat_enabled: boolean;
}

/** The project's name for people (display_name), else its project name. */
export const shownName = (p?: { name: string; display_name?: string } | null) => p?.display_name || p?.name || '';

/** project name → shown name, for places that only hold the project name. */
export const shownNames = (ps: { name: string; display_name?: string }[]) => (n: string) =>
  shownName(ps.find((p) => p.name === n)) || n;

export interface PlatformConfigInfo {
  type: string;
  allow_from?: string;
}

export interface AgentPermissions {
  default_mode: string;
  modes: { key: string; access: string; name: string; name_zh: string; desc: string; desc_zh: string }[];
}

export interface ProjectDetail {
  name_customized?: boolean | null;
  name: string;
  display_name?: string;
  agent_type: string;
  work_dir?: string;
  agent_mode?: string;
  permissions?: AgentPermissions;
  provider_refs?: string[];
  platform_configs?: PlatformConfigInfo[];
  platforms: { type: string; connected: boolean }[];
  sessions_count: number;
  active_session_keys: string[];
  heartbeat: {
    enabled: boolean;
    paused: boolean;
    interval_mins: number;
    session_key: string;
  };
  settings: {
    admin_from: string;
    language: string;
    disabled_commands: string[];
  };
}

export interface ProjectSettingsUpdate {
  display_name?: string; name_customized?: boolean;
  language?: string;
  admin_from?: string;
  disabled_commands?: string[];
  work_dir?: string;
  mode?: string;
  agent_type?: string;
  platform_allow_from?: Record<string, string>;
}

export const listAgentTypes = () => api.get<{
  agents: string[]; platforms: string[]; permissions?: Record<string, AgentPermissions>;
}>('/agents');

export const listProjects = () => api.get<{ projects: ProjectSummary[] }>('/projects');
export const getProject = (name: string) => api.get<ProjectDetail>(`/projects/${name}`);
export const updateProject = (name: string, body: ProjectSettingsUpdate) => api.patch(`/projects/${name}`, body);

export const addPlatformToProject = (projectName: string, body: {
  type: string; options: Record<string, any>; work_dir?: string; agent_type?: string;
}) => api.post<{ message: string; restart_required: boolean }>(`/projects/${projectName}/add-platform`, body);

// hot_load: the service stopped the role without a restart (projects_removed), or why it could
// not (hot_load_error; restart_required is then true)
export const deleteProject = (name: string) =>
  api.delete<{
    message: string;
    restart_required: boolean;
    hot_load?: { projects_removed?: string[]; hot_load_error?: string };
  }>(`/projects/${name}`);
