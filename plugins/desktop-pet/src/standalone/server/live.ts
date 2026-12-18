import { randomUUID } from 'node:crypto';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { isValidPetId } from '../../host/config.ts';
import { readBody } from '../../host/http.ts';
import type { LiveActor, LiveEvent } from '../../shared/live.ts';
import { liveVoice } from './live-voice.ts';
import type { StandaloneServerOptions } from './options.ts';
import { sendJson } from './respond.ts';

const MAX_PENDING_REPLIES = 10;
const MAX_REPLY_AGE_MS = 60000;
const PLAYBACK_TIMEOUT_MS = 120000;

interface Reply {
  id: string;
  pet: string;
  text: string;
  queuedAt: number;
}

interface ActiveReply extends Reply {
  controller: AbortController;
  wav?: Buffer;
  awaiting: Map<string, ServerResponse>;
  played: boolean;
  timeout?: NodeJS.Timeout;
}

function writeEvent(output: ServerResponse, event: LiveEvent): void {
  if (!output.write(`data: ${JSON.stringify(event)}\n\n`)) output.destroy();
}

export function createLiveStage(resolveActor: StandaloneServerOptions['liveActor'], synthesize = liveVoice) {
  const outputs = new Map<ServerResponse, { pet: string; playback: boolean }>();
  const queue: Reply[] = [];
  let actor: LiveActor | undefined;
  let active: ActiveReply | undefined;

  function players(pet: string): ServerResponse[] {
    return Array.from(outputs)
      .filter(([output, target]) => target.pet === pet && target.playback && !output.destroyed)
      .map(([output]) => output);
  }

  function report(reply: Reply, status: 'played' | 'failed' | 'expired' | 'interrupted', reason?: string): void {
    for (const [output, target] of outputs) {
      if (target.pet === reply.pet && !target.playback && !output.destroyed) {
        writeEvent(output, { type: 'reply-status', id: reply.id, status, ...(reason ? { reason } : {}) });
      }
    }
  }

  function cut(reason: string): void {
    const canceled = queue.splice(0);
    if (active) {
      active.controller.abort();
      clearTimeout(active.timeout);
      canceled.unshift(active);
      active = undefined;
    }
    for (const reply of canceled) report(reply, 'interrupted', reason);
  }

  function finish(reply: ActiveReply, reason?: string): void {
    if (active !== reply) return;
    clearTimeout(reply.timeout);
    active = undefined;
    report(reply, reply.played ? 'played' : 'failed', reply.played ? undefined : reason);
    void advance();
  }

  function expirePending(): void {
    while (queue.length && Date.now() - queue[0]!.queuedAt >= MAX_REPLY_AGE_MS) {
      report(queue.shift()!, 'expired', 'queue-timeout');
    }
  }

  async function advance(): Promise<void> {
    if (active || !actor || players(actor.id).length === 0) return;
    expirePending();
    const reply = queue.shift();
    if (!reply) return;
    const current: ActiveReply = { ...reply, controller: new AbortController(), awaiting: new Map(), played: false };
    active = current;
    try {
      const wav = await synthesize(current.text, current.controller.signal);
      if (active !== current) return;
      current.wav = wav;
      for (const output of players(current.pet)) {
        const ack = randomUUID();
        current.awaiting.set(ack, output);
        writeEvent(output, {
          type: 'say',
          id: current.id,
          text: current.text,
          audio: `/live/audio?id=${current.id}`,
          ack,
        });
      }
      if (!current.awaiting.size) return finish(current, 'no-output');
      // A stalled player cannot block the stage forever. Disconnect it before advancing.
      current.timeout = setTimeout(() => {
        for (const output of current.awaiting.values()) output.destroy();
        finish(current, 'playback-timeout');
      }, PLAYBACK_TIMEOUT_MS);
      current.timeout.unref();
    } catch {
      finish(current, 'local-voice-unavailable');
    }
  }

  function broadcast(pet: string, event: LiveEvent): number {
    let receivers = 0;
    for (const [output, target] of outputs) {
      if (target.pet !== pet || output.destroyed) continue;
      writeEvent(output, event);
      if (target.playback && !output.destroyed) receivers++;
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
      const playback = url.searchParams.get('playback') === '1';
      outputs.set(res, { pet, playback });
      const heartbeat = setInterval(() => {
        if (!res.write(': live\n\n')) res.destroy();
      }, 15000);
      heartbeat.unref();
      res.once('close', () => {
        clearInterval(heartbeat);
        outputs.delete(res);
        if (!playback || actor?.id !== pet) return;
        if (players(pet).length === 0) return cut('no-output');
        if (active?.wav) {
          for (const [ack, output] of active.awaiting) {
            if (output === res) active.awaiting.delete(ack);
          }
          if (!active.awaiting.size) finish(active, 'output-disconnected');
        }
      });
      writeEvent(res, actor?.id === pet ? { type: 'start', actor } : { type: 'stop' });
      return;
    }
    if (path === '/live/audio') {
      if (req.method !== 'GET' && req.method !== 'HEAD') return fail(405, 'expected-get');
      if (!active?.wav || active.id !== url.searchParams.get('id')) return fail(404, 'expired');
      res.writeHead(200, { 'content-type': 'audio/wav', 'content-length': active.wav.length });
      res.end(req.method === 'HEAD' ? undefined : active.wav);
      return;
    }
    if (path !== '/live/cue' && path !== '/live/played') return fail(404, 'not-found');
    if (req.method !== 'POST') return fail(405, 'expected-post');
    let input: unknown;
    try {
      input = JSON.parse(await readBody(req));
    } catch {
      return fail(400, 'invalid-json');
    }
    if (!input || typeof input !== 'object') return fail(400, 'invalid-cue');
    if (path === '/live/played') {
      const { ack, played } = input as Record<string, unknown>;
      if (typeof ack !== 'string' || typeof played !== 'boolean') return fail(400, 'invalid-playback-receipt');
      if (!active?.awaiting.delete(ack)) return fail(409, 'expired-playback-receipt');
      active.played ||= played;
      const current = active;
      sendJson(res, 200, { ok: true });
      if (!current.awaiting.size) finish(current, 'playback-failed');
      return;
    }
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
      cut('stage-started');
      if (actor && actor.id !== pet) broadcast(actor.id, { type: 'stop' });
      actor = selected;
      return publish({ type, actor });
    }
    if (actor?.id !== pet) return fail(409, 'off-air');
    if (type === 'stop' || type === 'interrupt' || type === 'transition') {
      cut(type);
      if (type === 'stop') actor = undefined;
      return publish(type === 'transition' ? { type, text: text.trim() } : { type });
    }
    if (type !== 'say' || !text.trim()) return fail(400, 'invalid-cue');
    const receivers = players(pet).length;
    if (!receivers) return fail(409, 'no-output');
    expirePending();
    if (queue.length >= MAX_PENDING_REPLIES) return fail(429, 'reply-queue-full');
    const reply = { id: randomUUID(), pet, text: text.trim(), queuedAt: Date.now() };
    queue.push(reply);
    sendJson(res, 200, { ok: true, type, pet, receivers, id: reply.id, status: 'queued' });
    void advance();
  };
}
