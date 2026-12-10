import api from './client';

/** A role waiting for its API key ("bothouse provider ask-key", bridge core/management_key_request.go). No secret in here. */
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
}

export const listKeyRequests = () => api.get<{ requests: KeyRequest[] }>('/key-requests');

export const submitKeyRequest = (id: string, apiKey: string) =>
  api.post(`/key-requests/${encodeURIComponent(id)}/submit`, { api_key: apiKey });

export const cancelKeyRequest = (id: string) => api.post(`/key-requests/${encodeURIComponent(id)}/cancel`, {});
