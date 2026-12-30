import type { IncomingMessage, ServerResponse } from 'node:http';
import { isValidPetId } from '../../host/config.ts';
import { normalizeBroadcastText } from '../../host/broadcast.ts';
import { readBody } from '../../host/http.ts';
import type { LiveActor, LiveEvent } from '../../shared/live.ts';
import { liveVoice } from './live-voice.ts';
import type { StandaloneServerOptions } from './options.ts';
import { createReplyPlaybackQueue } from './reply-playback.ts';
import { sendJson } from './respond.ts';

export function createReplyPlaybackRoutes(
  resolveActor: StandaloneServerOptions['liveActor'],
  queue = createReplyPlaybackQueue(liveVoice),
) {
  let actors = new Map<string, LiveActor>();

  return async (req: IncomingMessage, res: ServerResponse, path: string): Promise<void> => {
    const url = new URL(req.url ?? '/', 'http://127.0.0.1');
    const desktop = path.startsWith('/replies/');
    const destination = desktop ? 'desktop' : 'live';
    const fail = (status: number, error: string) => sendJson(res, status, { ok: false, error });
    if (path === '/live/events' || path === '/replies/events') {
      if (req.method !== 'GET') return fail(405, 'expected-get');
      const pet = url.searchParams.get('pet') || 'main';
      if (!isValidPetId(pet)) return fail(400, 'invalid-pet');
      const playback = url.searchParams.get('playback') === '1';
      const actor = actors.get(pet);
      const initial = desktop
        ? { type: 'ready' as const, pet }
        : actor?.id === pet
          ? { type: 'start' as const, actor }
          : { type: 'stop' as const };
      if (!queue.connect(res, { pet, destination, playback }, initial)) return fail(503, 'too-many-outputs');
      return;
    }
    if (path === '/live/audio') {
      if (req.method !== 'GET' && req.method !== 'HEAD') return fail(405, 'expected-get');
      const wav = queue.liveAudio(url.searchParams.get('id'));
      if (!wav) return fail(404, 'expired');
      res.writeHead(200, { 'content-type': 'audio/wav', 'content-length': wav.length });
      res.end(req.method === 'HEAD' ? undefined : wav);
      return;
    }
    if (!['/live/cue', '/live/played', '/replies/queue', '/replies/played', '/replies/interrupt'].includes(path)) {
      return fail(404, 'not-found');
    }
    if (req.method !== 'POST') return fail(405, 'expected-post');
    let input: unknown;
    try {
      input = JSON.parse(await readBody(req));
    } catch {
      return fail(400, 'invalid-json');
    }
    if (!input || typeof input !== 'object') return fail(400, 'invalid-cue');
    if (path === '/live/played' || path === '/replies/played') {
      const { ack, played, speaking, seq } = input as Record<string, unknown>;
      if (
        !desktop &&
        typeof ack === 'string' &&
        typeof speaking === 'boolean' &&
        typeof seq === 'number' &&
        Number.isSafeInteger(seq) &&
        seq > 0
      ) {
        if (!queue.speech(ack, seq, speaking)) return fail(409, 'expired-playback-receipt');
        return sendJson(res, 200, { ok: true });
      }
      if (typeof ack !== 'string' || typeof played !== 'boolean') return fail(400, 'invalid-playback-receipt');
      if (!queue.acknowledge(destination, ack, played)) return fail(409, 'expired-playback-receipt');
      return sendJson(res, 200, { ok: true });
    }
    const { type, pet = 'main', pets, turn, mirror, enabled, text = '' } = input as Record<string, unknown>;
    if (typeof pet !== 'string' || !isValidPetId(pet)) return fail(400, 'invalid-pet');
    const submit = (line: string, turn?: string) => {
      const receipt = queue.enqueue({ pet, destination, text: line, turn });
      if (!receipt.ok) return fail(receipt.error === 'reply-queue-full' ? 429 : 409, receipt.error);
      sendJson(res, 200, { ...receipt, type: 'say', pet });
    };
    if (path === '/replies/interrupt') {
      queue.cut(pet, 'desktop', 'interrupt');
      const receivers = queue.broadcast(pet, 'desktop', { type: 'interrupt' });
      return sendJson(res, 200, { ok: true, type: 'interrupt', pet, receivers });
    }
    if (path === '/replies/queue') {
      const line = normalizeBroadcastText(text);
      if (!line) return fail(400, 'invalid-text');
      return submit(line);
    }
    if (typeof text !== 'string' || text.length > 240) return fail(400, 'invalid-text');
    const publish = (event: LiveEvent, actorIds: Iterable<string>) => {
      let receivers = 0;
      for (const id of actorIds) receivers += queue.broadcast(id, 'live', event);
      sendJson(res, 200, { ok: true, type, pet, receivers });
    };
    if (type === 'mirror') {
      if (typeof enabled === 'boolean') queue.setMirror(enabled);
      return sendJson(res, 200, { ok: true, enabled: queue.mirrorEnabled() });
    }
    if (type === 'start') {
      const ids = pets === undefined ? [pet] : pets;
      if (!Array.isArray(ids) || !ids.length || ids.some((id) => typeof id !== 'string' || !isValidPetId(id))) {
        return fail(400, 'invalid-pets');
      }
      const selected = new Map<string, LiveActor>();
      for (const id of ids) {
        const actor = resolveActor?.(id);
        if (!actor) return fail(404, 'unknown-pet');
        selected.set(id, actor);
      }
      if (actors.size) queue.cut(undefined, 'live', 'stage-started');
      for (const id of actors.keys()) {
        if (!selected.has(id)) queue.broadcast(id, 'live', { type: 'stop' });
      }
      actors = selected;
      if (typeof mirror === 'boolean') queue.setMirror(mirror);
      let receivers = 0;
      for (const actor of actors.values()) receivers += queue.broadcast(actor.id, 'live', { type, actor });
      return sendJson(res, 200, { ok: true, type, pet, receivers });
    }
    if (type === 'stop' || type === 'interrupt' || type === 'transition') {
      if (!actors.size) return fail(409, 'off-air');
      queue.cut(undefined, 'live', type);
      const actorIds = actors.keys();
      if (type === 'stop') actors = new Map();
      return publish(type === 'transition' ? { type, text: text.trim() } : { type }, actorIds);
    }
    if (!actors.has(pet)) return fail(409, 'off-air');
    if (turn !== undefined && (typeof turn !== 'string' || !turn || turn.length > 64)) return fail(400, 'invalid-turn');
    if (type === 'thinking' || type === 'cancel') {
      if (!turn) return fail(400, 'invalid-turn');
      if (!queue.activity(pet, turn, type === 'thinking')) return fail(409, 'no-output');
      return sendJson(res, 200, { ok: true, type, pet });
    }
    if (type !== 'say' || !text.trim()) return fail(400, 'invalid-cue');
    submit(text.trim(), turn);
  };
}
