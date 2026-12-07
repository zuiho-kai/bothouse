import api from './client';

export interface ActivityLead {
  name: string;
  agent_type?: string;
  model?: string;
}

interface ActivityRelayOrigin {
  project: string;
  display_name: string;
  channel_key: string;
  platform: string;
}

interface ActivitySession {
  key: string;
  name: string;
  platform?: string;
  session_id?: string;
  channel_key?: string;
  channel_name?: string;
  relay?: boolean;
  relay_from?: ActivityRelayOrigin;
}

export interface ActivitySnapshot {
  projects: { name: string; display_name: string; sessions: ActivitySession[] }[];
  dsh: { status: 'running' | 'stopped' | 'error' };
  dsh_channels: { key: string; channel_key?: string; name: string; members?: string[] }[];
  channel_leads?: Record<string, ActivityLead>;
}

export const getActivity = () => api.get<ActivitySnapshot>('/activity');
