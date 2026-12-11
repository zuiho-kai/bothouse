import api from './client';

export interface ChannelIsolationRule {
  channel: string;
  deny_bots: string[];
}

export interface IsolationRoleOption {
  project: string;
  display_name: string;
  source?: string;
}

export interface IsolationChannelOption {
  key: string;
  name?: string;
  platform?: string;
}

export interface IsolationSettings {
  enabled: boolean;
  rules_path: string;
  rules: ChannelIsolationRule[];
  roles: IsolationRoleOption[];
  channels: IsolationChannelOption[];
  reload_error?: string;
  feature_switch: string;
}

export const getIsolationSettings = () => api.get<IsolationSettings>('/isolation');

export const saveIsolationSettings = (body: { enabled?: boolean; rules: ChannelIsolationRule[] }) =>
  api.post<IsolationSettings>('/isolation', body);
