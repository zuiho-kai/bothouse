import api from './client';

export interface InstalledPetPack {
  id: string;
  name: string;
  format: 'webp-sprite' | 'webm' | '';
  localPath: string;
  actionCount: number;
  manifest?: Record<string, unknown>;
  actions?: Array<Record<string, unknown>>;
  notice?: string;
  error?: string;
}

export interface PetFetchStatus {
  state: 'downloading' | 'done' | 'failed' | 'canceled' | string;
  done: number;
  total: number;
  bytes?: number;
  totalBytes?: number;
  error?: string;
}

/** 展示用的开源形象包：仓库里只有清单，点了才从作者仓库下载并校验。 */
export interface PetShowcasePack {
  id: string;
  dir: string;
  name: string;
  description: string;
  forRole: string;
  license: string;
  bytes: number;
  source: string;
  installed: boolean;
  fetch?: PetFetchStatus;
}

export interface PetPacksApiResponse {
  installed: InstalledPetPack[];
  baseDir: string;
  showcase?: PetShowcasePack[];
}

export async function listInstalledPetPacks(): Promise<PetPacksApiResponse> {
  return api.get<PetPacksApiResponse>('/plugins/pets');
}

export async function fetchShowcasePack(pack: string): Promise<PetFetchStatus> {
  return api.post<PetFetchStatus>('/plugins/pets/fetch', { pack });
}

export async function cancelShowcasePack(pack: string): Promise<PetFetchStatus> {
  return api.post<PetFetchStatus>('/plugins/pets/fetch', { pack, cancel: true });
}


/** 桌宠进程状态（#3091）：state 为 running / starting / stopped；running 时 sizes 是各绑定成员桌宠的宽度 px。 */
export interface PetControlStatus {
  state: 'running' | 'starting' | 'stopped' | string;
  port?: number;
  since?: string;
  error?: string;
  log?: string;
  sizes?: Record<string, number>;
}

export async function getPetControl(): Promise<PetControlStatus> {
  return api.get<PetControlStatus>('/plugins/pet');
}

export async function petControlAction(action: 'start' | 'stop'): Promise<PetControlStatus> {
  return api.post<PetControlStatus>('/plugins/pet', { action });
}

export async function setPetSize(role: string, size: number): Promise<PetControlStatus> {
  return api.post<PetControlStatus>('/plugins/pet/size', { role, size });
}
