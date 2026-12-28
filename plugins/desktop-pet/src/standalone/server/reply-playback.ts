import { randomUUID } from 'node:crypto';
import type { ServerResponse } from 'node:http';
import type { LiveEvent } from '../../shared/live.ts';
import type {
  DesktopReplyEvent,
  ReplyDestination,
  ReplyPlaybackCue,
  ReplyPlaybackInput,
  ReplyPlaybackStatus,
} from '../../shared/reply-playback.ts';

const MAX_PENDING_REPLIES = 10;
const MAX_REPLY_AGE_MS = 60000;
const PLAYBACK_TIMEOUT_MS = 120000;

interface Reply extends ReplyPlaybackInput {
  id: string;
  queuedAt: number;
}

interface ActiveReply extends Reply {
  controller: AbortController;
  wav?: Buffer;
  awaiting: Map<string, ServerResponse>;
  played: boolean;
  delivered: boolean;
  interrupted?: boolean;
  timeout?: NodeJS.Timeout;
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

/** One FIFO serves every pet and destination; the head selects its playback consumer. */
export function createReplyPlaybackQueue(synthesizeLive: (text: string, signal: AbortSignal) => Promise<Buffer>) {
  // Keep only terminal public receipts. Never retain the text, audio or player acknowledgement.
  const receipts = new Map<string, ReplyPlaybackStatus>();
  const outputs = new Map<ServerResponse, Output>();
  let pending: Reply[] = [];
  let active: ActiveReply | undefined;

  function players(pet: string, destination: ReplyDestination): ServerResponse[] {
    return Array.from(outputs)
      .filter(
        ([output, target]) =>
          target.pet === pet && target.destination === destination && target.playback && !output.destroyed,
      )
      .map(([output]) => output);
  }

  function report(reply: Reply, status: ReplyPlaybackStatus['status'], reason?: string): void {
    if (reply.destination === 'live') {
      receipts.set(reply.id, { type: 'reply-status', id: reply.id, status, ...(reason ? { reason } : {}) });
      if (receipts.size > 32) receipts.delete(receipts.keys().next().value!);
    }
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

  function cut(pet: string | undefined, destination: ReplyDestination, reason: string): void {
    const matches = (reply: Reply) => (pet === undefined || reply.pet === pet) && reply.destination === destination;
    const canceled = pending.filter(matches);
    pending = pending.filter((reply) => !matches(reply));
    if (active && matches(active)) {
      if (!active.interrupted) {
        active.controller.abort();
        active.interrupted = true;
        canceled.unshift(active);
      }
      // A delivered cue still owns the shared slot until its player stops or disconnects.
      if (!active.delivered || reason === 'no-output') {
        clearTimeout(active.timeout);
        active = undefined;
      }
    }
    for (const reply of canceled) report(reply, 'interrupted', reason);
    void advance();
  }

  function finish(reply: ActiveReply, reason?: string): void {
    if (active !== reply) return;
    clearTimeout(reply.timeout);
    active = undefined;
    if (!reply.interrupted) report(reply, reply.played ? 'played' : 'failed', reply.played ? undefined : reason);
    void advance();
  }

  function expirePending(): void {
    while (pending.length && Date.now() - pending[0]!.queuedAt >= MAX_REPLY_AGE_MS) {
      report(pending.shift()!, 'expired', 'queue-timeout');
    }
  }

  async function advance(): Promise<void> {
    if (active) return;
    expirePending();
    while (pending.length && !players(pending[0]!.pet, pending[0]!.destination).length) {
      report(pending.shift()!, 'interrupted', 'no-output');
    }
    const reply = pending.shift();
    if (!reply) return;
    const current: ActiveReply = {
      ...reply,
      controller: new AbortController(),
      awaiting: new Map(),
      played: false,
      delivered: false,
    };
    active = current;
    try {
      if (current.destination === 'live') current.wav = await synthesizeLive(current.text, current.controller.signal);
      if (active !== current) return;
      current.delivered = true;
      for (const output of players(current.pet, current.destination)) {
        const ack = randomUUID();
        current.awaiting.set(ack, output);
        const cue: ReplyPlaybackCue = { type: 'say', id: current.id, pet: current.pet, text: current.text, ack };
        if (current.wav) cue.audio = `/live/audio?id=${current.id}`;
        if (current.destination === 'desktop' && current.presentation) cue.presentation = current.presentation;
        writeEvent(output, cue);
      }
      if (!current.awaiting.size) return finish(current, 'no-output');
      current.timeout = setTimeout(() => {
        for (const output of current.awaiting.values()) output.destroy();
        finish(current, 'playback-timeout');
      }, PLAYBACK_TIMEOUT_MS);
      current.timeout.unref();
    } catch {
      finish(current, 'local-voice-unavailable');
    }
  }

  function enqueue(input: ReplyPlaybackInput): EnqueueReceipt {
    const receivers = players(input.pet, input.destination).length;
    if (!receivers) return { ok: false, error: 'no-output' };
    expirePending();
    if (pending.length >= MAX_PENDING_REPLIES) return { ok: false, error: 'reply-queue-full' };
    const reply = { ...input, id: randomUUID(), queuedAt: Date.now() };
    pending.push(reply);
    void advance();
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
      if (!active?.delivered || active.pet !== pet || active.destination !== destination) return;
      for (const [ack, output] of active.awaiting) {
        if (output === res) active.awaiting.delete(ack);
      }
      if (!active.awaiting.size) finish(active, 'output-disconnected');
    });
    writeEvent(res, initial);
    return true;
  }

  function acknowledge(destination: ReplyDestination, ack: string, played: boolean): boolean {
    if (active?.destination !== destination || !active.awaiting.delete(ack)) return false;
    active.played ||= played;
    if (!active.awaiting.size) finish(active, 'playback-failed');
    return true;
  }

  function liveAudio(id: string | null): Buffer | undefined {
    return active?.destination === 'live' && !active.interrupted && active.id === id ? active.wav : undefined;
  }

  function liveReceipt(id: string) {
    const matches = (reply: Reply) => reply.destination === 'live' && reply.id === id;
    return (
      receipts.get(id) ?? ((active && matches(active)) || pending.some(matches) ? { id, status: 'queued' } : undefined)
    );
  }

  return { enqueue, cut, broadcast, connect, acknowledge, liveAudio, liveReceipt };
}

export type ReplyPlaybackQueue = ReturnType<typeof createReplyPlaybackQueue>;
