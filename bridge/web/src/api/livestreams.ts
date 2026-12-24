import api from './client';
import type { LivestreamRoom, PlatformModule } from './modules';
import { withBase } from '@/lib/basePath';

const retryDelay = 3000;

/** Each connection starts with the current rooms, including after a bridge restart. */
export function subscribeLivestreams(onSnapshot: (modules: PlatformModule[]) => void, onDisconnect: () => void) {
  let stream: EventSource;
  let retry: ReturnType<typeof setTimeout> | undefined;

  function connect() {
    const token = api.getToken();
    const query = token ? '?' + new URLSearchParams({ token }) : '';
    stream = new EventSource(withBase('/api/v1/livestreams/events') + query);
    stream.addEventListener('snapshot', (event: MessageEvent<string>) => {
      onSnapshot(JSON.parse(event.data) as PlatformModule[]);
    });
    stream.onerror = () => {
      onDisconnect();
      // EventSource retries interrupted streams, but a failed HTTP response can close it permanently.
      if (stream.readyState === EventSource.CLOSED && retry === undefined) {
        retry = setTimeout(() => {
          retry = undefined;
          connect();
        }, retryDelay);
      }
    };
  }

  connect();
  return () => {
    clearTimeout(retry);
    stream.close();
  };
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
  inputs: { type: 'twitch' | 'youtube'; kind: LivestreamRoom['kind']; id: string; disabled: boolean }[];
};

const roomsPath = '/livestreams/rooms';

export async function getRooms() {
  return (await api.get<{ rooms: Room[] }>(roomsPath)).rooms;
}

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
