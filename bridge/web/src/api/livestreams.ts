import api from './client';
import type { LivestreamRoom, PlatformModule } from './modules';
import { withBase } from '@/lib/basePath';

export function refreshLivestream({ project, kind, id }: LivestreamRoom) {
  return api.post('/livestreams/refresh', { project, kind, id });
}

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
