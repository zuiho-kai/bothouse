import api from './client';
import type { LivestreamRoom, PlatformModule } from './modules';

export function refreshLivestream({ project, kind, id }: LivestreamRoom) {
  return api.post('/livestreams/refresh', { project, kind, id });
}

export function getLivestreams() {
  return api.get<PlatformModule[]>('/livestreams/status');
}
