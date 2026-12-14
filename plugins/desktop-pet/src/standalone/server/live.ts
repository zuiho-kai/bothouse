import { randomUUID } from 'node:crypto';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { isValidPetId } from '../../host/config.ts';
import { readBody } from '../../host/http.ts';
import type { LiveActor, LiveEvent } from '../../shared/live.ts';
import { liveVoice } from './live-voice.ts';
import type { StandaloneServerOptions } from './options.ts';
import { sendJson } from './respond.ts';

function writeEvent(output: ServerResponse, event: LiveEvent): void {
  if (!output.write(`data: ${JSON.stringify(event)}\n\n`)) output.destroy();
}

export function createLiveStage(resolveActor: StandaloneServerOptions['liveActor']) {
  const outputs = new Map<ServerResponse, string>();
  let actor: LiveActor | undefined;
  let synthesis: AbortController | undefined;
  let audio: { id: string; wav: Buffer } | undefined;
  let expiry: NodeJS.Timeout | undefined;

  function cut(): void {
    synthesis?.abort();
    synthesis = undefined;
    clearTimeout(expiry);
    audio = undefined;
  }

  function broadcast(pet: string, event: LiveEvent): number {
    let receivers = 0;
    for (const [output, target] of outputs) {
      if (target !== pet || output.destroyed) continue;
      writeEvent(output, event);
      if (!output.destroyed) receivers++;
    }
    return receivers;
  }

  return async (req: IncomingMessage, res: ServerResponse, path: string): Promise<void> => {
    const url = new URL(req.url ?? '/', 'http://127.0.0.1');
    const fail = (status: number, error: string) => sendJson(res, status, { ok: false, error });
    if (path === '/live/events') {
      if (req.method !== 'GET') return fail(405, 'expected-get');
      const pet = url.searchParams.get('pet') || 'main';
      if (!isValidPetId(pet)) return fail(400, 'invalid-pet');
      if (outputs.size >= 16) return fail(503, 'too-many-outputs');
      res.writeHead(200, { 'content-type': 'text/event-stream; charset=utf-8' });
      outputs.set(res, pet);
      const heartbeat = setInterval(() => {
        if (!res.write(': live\n\n')) res.destroy();
      }, 15000);
      heartbeat.unref();
      res.once('close', () => {
        clearInterval(heartbeat);
        outputs.delete(res);
        if (actor?.id === pet && !Array.from(outputs.values()).includes(pet)) cut();
      });
      writeEvent(res, actor?.id === pet ? { type: 'start', actor } : { type: 'stop' });
      return;
    }
    if (path === '/live/audio') {
      if (req.method !== 'GET' && req.method !== 'HEAD') return fail(405, 'expected-get');
      if (!audio || audio.id !== url.searchParams.get('id')) return fail(404, 'expired');
      res.writeHead(200, { 'content-type': 'audio/wav', 'content-length': audio.wav.length });
      res.end(req.method === 'HEAD' ? undefined : audio.wav);
      return;
    }
    if (path !== '/live/cue') return fail(404, 'not-found');
    if (req.method !== 'POST') return fail(405, 'expected-post');
    let input: unknown;
    try {
      input = JSON.parse(await readBody(req));
    } catch {
      return fail(400, 'invalid-json');
    }
    if (!input || typeof input !== 'object') return fail(400, 'invalid-cue');
    const { type, pet = 'main', text = '' } = input as Record<string, unknown>;
    if (typeof pet !== 'string' || !isValidPetId(pet)) return fail(400, 'invalid-pet');
    if (typeof text !== 'string' || text.length > 240) return fail(400, 'invalid-text');
    const publish = (event: LiveEvent) => {
      const receivers = broadcast(pet, event);
      sendJson(res, 200, { ok: true, type, pet, receivers });
    };
    if (type === 'start') {
      const selected = resolveActor?.(pet);
      if (!selected) return fail(404, 'unknown-pet');
      cut();
      if (actor && actor.id !== pet) broadcast(actor.id, { type: 'stop' });
      actor = selected;
      return publish({ type, actor });
    }
    if (actor?.id !== pet) return fail(409, 'off-air');
    if (type === 'stop' || type === 'interrupt' || type === 'transition') {
      cut();
      if (type === 'stop') actor = undefined;
      return publish(type === 'transition' ? { type, text: text.trim() } : { type });
    }
    if (type !== 'say' || !text.trim()) return fail(400, 'invalid-cue');
    if (!Array.from(outputs.values()).includes(pet)) return fail(409, 'no-output');
    cut();
    broadcast(pet, { type: 'interrupt' });
    const pending = new AbortController();
    synthesis = pending;
    try {
      const wav = await liveVoice(text.trim(), pending.signal);
      if (pending.signal.aborted) return fail(409, 'interrupted');
      audio = { id: randomUUID(), wav };
      expiry = setTimeout(() => {
        audio = undefined;
      }, 120000);
      expiry.unref();
      return publish({ type, text: text.trim(), audio: `/live/audio?id=${audio.id}` });
    } catch {
      if (pending.signal.aborted) return fail(409, 'interrupted');
      return fail(503, 'local-voice-unavailable');
    } finally {
      if (synthesis === pending) synthesis = undefined;
    }
  };
}
