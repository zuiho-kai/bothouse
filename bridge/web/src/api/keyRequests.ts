import api from './client';

/** A role waiting for its API key ("bothouse provider ask-key") or another sensitive value ("bothouse secret ask"), bridge core/management_key_request.go. No secret in here. */
export interface KeyRequest {
  id: string;
  /** project name of the role */
  project: string;
  /** the role's display name */
  role: string;
  provider: string;
  base_url?: string;
  model?: string;
  /** set for a DSH role, which has no providers: the env variable of the role the key goes into (provider is then "") */
  env?: string;
  agent?: string;
  expires_at: string;
  /** "secret" for "bothouse secret ask": any sensitive value, stored under name; env is then the role variable pointed at it */
  kind?: string;
  name?: string;
  /** the AI's words on what the value is and what it is for */
  desc?: string;
}

export const listKeyRequests = () => api.get<{ requests: KeyRequest[] }>('/key-requests');

export const submitKeyRequest = (id: string, apiKey: string) => // the value of any kind goes in api_key
  api.post(`/key-requests/${encodeURIComponent(id)}/submit`, { api_key: apiKey });

export const cancelKeyRequest = (id: string) => api.post(`/key-requests/${encodeURIComponent(id)}/cancel`, {});
