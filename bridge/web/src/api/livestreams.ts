import api from './client';
import type { LivestreamRoom, PlatformModule } from './modules';
import { withBase } from '@/lib/basePath';

const retryDelay = 3000;

const modelPath = '/livestreams/model';

export function listPublicModels(port: number) {
  return api.post<{ models: string[] }>(modelPath, { action: 'catalog', port });
}

export function testPublicModel(model: string, port: number) {
  return api.post<{ reply: string }>(modelPath, { action: 'test', model, port });
}

export function savePublicModel({ project, kind, id }: LivestreamRoom, model: string, port: number) {
  return api.post<{ restart_required: boolean }>(modelPath, { action: 'save', project, kind, id, model, port });
}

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
