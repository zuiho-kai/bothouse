import api from './client';
import type { LivestreamRoom, LivestreamStatus } from './modules';

export type MonitorInput = Pick<LivestreamRoom, 'kind' | 'id' | 'login' | 'disabled' | 'runtime'> &
  ({ room: string } | { project: string });

export function refreshLivestream(input: MonitorInput) {
  const { kind, id } = input;
  const owner = 'room' in input ? { room: input.room } : { project: input.project };
  return api.post('/livestreams/refresh', { ...owner, kind, id });
}

export function getLivestreams() {
  return api.get<{ rooms: Room[]; legacy: LivestreamRoom[] }>('/livestreams/status');
}

export function controlStage(name: string, action: 'start-stage' | 'stop-stage') {
  return api.post(roomsPath, { action, name });
}

export function saveStage(settings: Pick<Room, 'name' | 'public_pet' | 'public_pet_port'> & {
  public_pet_url: string;
  public_pet_token?: string;
}) {
  return api.post(roomsPath, { action: 'stage', ...settings });
}

export type Room = {
  stage?: {
    state: 'stopped' | 'starting' | 'waiting' | 'ready' | 'offline' | 'failed' | 'mismatch' | 'connected' | 'inactive';
    port?: number;
    player_url?: string;
  };
  name: string;
  public_model: string;
  public_model_port: number;
  public_model_url?: string;
  has_model_headers?: boolean;
  public_pet: string;
  public_pet_port: number;
  public_pet_url?: string;
  has_pet_token?: boolean;
  public_topic: string;
  inputs: { type: 'twitch' | 'youtube'; kind: LivestreamRoom['kind']; id: string; disabled: boolean; runtime?: LivestreamStatus }[];
};

const roomsPath = '/livestreams/rooms';

export function createRoom(name: string, source?: LivestreamRoom) {
  return api.post(roomsPath, source
    ? { action: 'move', name, project: source.project, kind: source.kind, id: source.id }
    : { action: 'create', name });
}

type ModelSettings = Pick<Room, 'name' | 'public_model'> & {
  public_model_url: string;
  public_model_headers?: Record<string, string>;
};

export function testPublicModel(settings: ModelSettings) {
  return api.post<{ reply: string }>(roomsPath, { action: 'test', ...settings });
}

export function savePublicSettings(settings: ModelSettings & Pick<Room, 'public_topic'>) {
  return api.post<{ restart_required: boolean }>(roomsPath, { action: 'public', ...settings });
}
