import api from './client';

/** 功能开关 (#1861): one row of the bridge's feature switch registry (config/features.go). */
export interface FeatureState {
  /** config.toml path; a role's switch is relative to its [[projects]] block */
  key: string;
  scope: 'global' | 'project';
  name: string;
  name_en: string;
  desc: string;
  desc_en: string;
  /** the running bridge reads it only at start */
  restart: boolean;
  /** the config key means "off": on = the key is false */
  inverted?: boolean;
  project?: string;
  on: boolean;
  default: boolean;
  /** what the running bridge uses now */
  running: boolean;
  pending_restart: boolean;
  /** its service has no key yet: the page leaves the switch out */
  unconfigured?: boolean;
}

/** #2447: what the service behind a switch is doing (core/embed_proc.go EmbedStatus). */
export interface ServiceStatus {
  state: 'off' | 'installing' | 'downloading' | 'starting' | 'ready' | 'failed';
  detail?: string;
  resident: boolean;
  external?: boolean;
}

export interface FeatureList {
  features: FeatureState[];
  /** by switch key; only switches with a service running behind them */
  services?: Record<string, ServiceStatus>;
  lang: string;
  /** set on a save: this switch only acts after a restart */
  restart_required?: boolean;
  reload_error?: string;
}

export const getFeatures = () => api.get<FeatureList>('/features');

export const setFeature = (body: { project?: string; key: string; on: boolean }) =>
  api.post<FeatureList>('/features', body);
