import { randomUUID } from 'node:crypto';
import type { ServerResponse } from 'node:http';
import type { LiveEvent } from '../../shared/live.ts';
import type {
  DesktopReplyEvent,
  DesktopReplyPresentation,
  ReplyDestination,
  ReplyPlaybackCue,
  ReplyPlaybackStatus,
} from '../../shared/reply-playback.ts';

const MAX_PENDING_REPLIES = 10;
const MAX_REPLY_AGE_MS = 60000;
const PLAYBACK_TIMEOUT_MS = 120000;

interface Reply {
  id: string;
  pet: string;
  destination: ReplyDestination;
  text: string;
  queuedAt: number;
  presentation?: DesktopReplyPresentation;
}

interface ActiveReply extends Reply {
  controller: AbortController;
  wav?: Buffer;
  awaiting: Map<string, ServerResponse>;
  played: boolean;
  delivered: boolean;
  timeout?: NodeJS.Timeout;
}

interface PetQueue {
  pending: Reply[];
  active?: ActiveReply;
}

interface Output {
  pet: string;
  destination: ReplyDestination;
  playback: boolean;
}

type OutputEvent = LiveEvent | DesktopReplyEvent;
type EnqueueReceipt =
  | { ok: true; id: string; receivers: number; status: 'queued' }
  | { ok: false; error: 'no-output' | 'reply-queue-full' };

function writeEvent(output: ServerResponse, event: OutputEvent): void {
  if (output.writableNeedDrain) {
    output.destroy();
    return;
  }
  output.write(`data: ${JSON.stringify(event)}\n\n`);
}

/** Each pet shares one playback slot across its public and private reply destinations. */
export function createReplyPlaybackQueue(synthesizeLive: (text: string, signal: AbortSignal) => Promise<Buffer>) {
  const outputs = new Map<ServerResponse, Output>();
  const pets = new Map<string, PetQueue>();

  function players(pet: string, destination: ReplyDestination): ServerResponse[] {
    return Array.from(outputs)
      .filter(
        ([output, target]) =>
          target.pet === pet && target.destination === destination && target.playback && !output.destroyed,
      )
      .map(([output]) => output);
  }

  function report(reply: Reply, status: ReplyPlaybackStatus['status'], reason?: string): void {
    for (const [output, target] of outputs) {
      if (
        target.pet === reply.pet &&
        target.destination === reply.destination &&
        !target.playback &&
        !output.destroyed
      ) {
        writeEvent(output, { type: 'reply-status', id: reply.id, status, ...(reason ? { reason } : {}) });
      }
    }
  }

  function cut(pet: string, destination: ReplyDestination, reason: string): void {
    const queue = pets.get(pet);
    if (!queue) return;
    const canceled = queue.pending.filter((reply) => reply.destination === destination);
    queue.pending = queue.pending.filter((reply) => reply.destination !== destination);
    if (queue.active?.destination === destination) {
      queue.active.controller.abort();
      clearTimeout(queue.active.timeout);
      canceled.unshift(queue.active);
      queue.active = undefined;
    }
    for (const reply of canceled) report(reply, 'interrupted', reason);
    void advance(pet, queue);
  }

  function finish(queue: PetQueue, reply: ActiveReply, reason?: string): void {
    if (queue.active !== reply) return;
    clearTimeout(reply.timeout);
    queue.active = undefined;
    report(reply, reply.played ? 'played' : 'failed', reply.played ? undefined : reason);
    void advance(reply.pet, queue);
  }

  function expirePending(queue: PetQueue): void {
    while (queue.pending.length && Date.now() - queue.pending[0]!.queuedAt >= MAX_REPLY_AGE_MS) {
      report(queue.pending.shift()!, 'expired', 'queue-timeout');
    }
  }

  async function advance(pet: string, queue: PetQueue): Promise<void> {
    if (queue.active) return;
    expirePending(queue);
    while (queue.pending.length && !players(pet, queue.pending[0]!.destination).length) {
      report(queue.pending.shift()!, 'interrupted', 'no-output');
    }
    const reply = queue.pending.shift();
    if (!reply) {
      pets.delete(pet);
      return;
    }
    const current: ActiveReply = {
      ...reply,
      controller: new AbortController(),
      awaiting: new Map(),
      played: false,
      delivered: false,
    };
    queue.active = current;
    try {
      if (current.destination === 'live') current.wav = await synthesizeLive(current.text, current.controller.signal);
      if (queue.active !== current) return;
      current.delivered = true;
      for (const output of players(pet, current.destination)) {
        const ack = randomUUID();
        current.awaiting.set(ack, output);
        const cue: ReplyPlaybackCue = { type: 'say', id: current.id, text: current.text, ack };
        if (current.wav) cue.audio = `/live/audio?id=${current.id}`;
        if (current.destination === 'desktop' && current.presentation) cue.presentation = current.presentation;
        writeEvent(output, cue);
      }
      if (!current.awaiting.size) return finish(queue, current, 'no-output');
      current.timeout = setTimeout(() => {
        for (const output of current.awaiting.values()) output.destroy();
        finish(queue, current, 'playback-timeout');
      }, PLAYBACK_TIMEOUT_MS);
      current.timeout.unref();
    } catch {
      finish(queue, current, 'local-voice-unavailable');
    }
  }

  function enqueue(
    pet: string,
    destination: ReplyDestination,
    text: string,
    presentation?: DesktopReplyPresentation,
  ): EnqueueReceipt {
    const receivers = players(pet, destination).length;
    if (!receivers) return { ok: false, error: 'no-output' };
    let queue = pets.get(pet);
    if (!queue) {
      queue = { pending: [] };
      pets.set(pet, queue);
    }
    expirePending(queue);
    if (queue.pending.length >= MAX_PENDING_REPLIES) return { ok: false, error: 'reply-queue-full' };
    const reply = { id: randomUUID(), pet, destination, text, queuedAt: Date.now(), presentation };
    queue.pending.push(reply);
    void advance(pet, queue);
    return { ok: true, id: reply.id, receivers, status: 'queued' };
  }

  function broadcast(pet: string, destination: ReplyDestination, event: OutputEvent): number {
    let receivers = 0;
    for (const [output, target] of outputs) {
      if (target.pet !== pet || target.destination !== destination || output.destroyed) continue;
      writeEvent(output, event);
      if (target.playback && !output.destroyed) receivers++;
    }
    return receivers;
  }

  function connect(res: ServerResponse, target: Output, initial: OutputEvent): boolean {
    if (outputs.size >= 16) return false;
    res.writeHead(200, { 'content-type': 'text/event-stream; charset=utf-8' });
    outputs.set(res, target);
    const heartbeat = setInterval(() => {
      if (!res.write(': live\n\n')) res.destroy();
    }, 15000);
    heartbeat.unref();
    res.once('close', () => {
      clearInterval(heartbeat);
      outputs.delete(res);
      if (!target.playback) return;
      const { pet, destination } = target;
      if (!players(pet, destination).length) return cut(pet, destination, 'no-output');
      const queue = pets.get(pet);
      const active = queue?.active;
      if (!queue || !active?.delivered || active.destination !== destination) return;
      for (const [ack, output] of active.awaiting) {
        if (output === res) active.awaiting.delete(ack);
      }
      if (!active.awaiting.size) finish(queue, active, 'output-disconnected');
    });
    writeEvent(res, initial);
    return true;
  }

  function acknowledge(destination: ReplyDestination, ack: string, played: boolean): boolean {
    for (const queue of pets.values()) {
      const active = queue.active;
      if (active?.destination !== destination || !active.awaiting.delete(ack)) continue;
      active.played ||= played;
      if (!active.awaiting.size) finish(queue, active, 'playback-failed');
      return true;
    }
    return false;
  }

  function liveAudio(id: string | null): Buffer | undefined {
    for (const queue of pets.values()) {
      const active = queue.active;
      if (active?.destination === 'live' && active.id === id) return active.wav;
    }
    return undefined;
  }

  return { enqueue, cut, broadcast, connect, acknowledge, liveAudio };
}

export type ReplyPlaybackQueue = ReturnType<typeof createReplyPlaybackQueue>;
