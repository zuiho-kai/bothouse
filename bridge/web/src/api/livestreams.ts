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

export type MessageRule = {
  disabled: boolean;
  priority: 'low' | 'normal' | 'high';
  cooldown: string;
};

export type Filters = {
  chat: MessageRule;
  paid: MessageRule;
  gift: MessageRule;
  blocked_terms: string[];
  queue_capacity: number;
  duplicate_window: string;
};

export function saveFilters(name: string, { kind, id }: Room['inputs'][number], filters: Filters) {
  return api.post(roomsPath, { action: 'filters', name, kind, id, filters });
}

export type Room = {
  name: string;
  public_model: string;
  public_model_port: number;
  public_model_url?: string;
  has_model_headers?: boolean;
  public_pet: string;
  public_pet_port: number;
  public_topic: string;
  inputs: { filters?: Filters; type: 'twitch' | 'youtube'; kind: LivestreamRoom['kind']; id: string; disabled: boolean; runtime?: LivestreamStatus }[];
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

export function savePublicSettings(settings: ModelSettings & Pick<Room, 'public_pet' | 'public_pet_port' | 'public_topic'>) {
  return api.post<{ restart_required: boolean }>(roomsPath, { action: 'public', ...settings });
}
