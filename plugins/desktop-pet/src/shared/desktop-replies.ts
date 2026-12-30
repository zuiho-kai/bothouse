import type { DesktopReplyEvent, ReplyPlaybackCue, MirrorPose } from './reply-playback.ts';

interface DesktopReplyPlayer {
  base: string;
  pet: string;
  mirror?(pose: MirrorPose): void;
  play(cue: ReplyPlaybackCue, signal: AbortSignal): Promise<boolean>;
}

/** Wait for a text-only reply to remain visible for its normal bubble duration. */
export function waitForReplyDisplay(duration: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted || duration <= 0) return Promise.resolve();
  return new Promise((resolve) => {
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', finish);
      resolve();
    };
    const timer = setTimeout(finish, duration);
    signal.addEventListener('abort', finish, { once: true });
  });
}

/** Subscribe to the pet's private playback stream and acknowledge completed presentations. */
export function startDesktopReplyPlayback({ base, pet, play, mirror }: DesktopReplyPlayer) {
  const lifetime = new AbortController();
  let connection: AbortController | undefined;
  let active: { controller: AbortController; interruption?: Promise<void> } | undefined;

  function cancelActive(): void {
    active?.controller.abort();
  }

  async function post(path: string, body: unknown, current: AbortController): Promise<void> {
    try {
      const response = await fetch(base + path, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify(body),
        signal: current.signal,
      });
      if (!response.ok && response.status !== 409) current.abort();
      await response.body?.cancel();
    } catch {
      current.abort();
    }
  }

  function handle(event: DesktopReplyEvent, current: AbortController): void {
    if (event.type === 'mirror') return mirror?.(event.pose);
    if (event.type === 'interrupt') {
      cancelActive();
      return;
    }
    if (event.type !== 'say') return;
    cancelActive();
    const turn: NonNullable<typeof active> = { controller: new AbortController() };
    active = turn;
    void play(event, turn.controller.signal)
      .catch(() => false)
      .then(async (played) => {
        await turn.interruption;
        if (active !== turn || current.signal.aborted) return;
        active = undefined;
        void post('/played', { ack: event.ack, played: played && !turn.controller.signal.aborted }, current);
      });
  }

  async function follow(): Promise<void> {
    while (!lifetime.signal.aborted) {
      const current = new AbortController();
      connection = current;
      try {
        const response = await fetch(`${base}/events?pet=${encodeURIComponent(pet)}&playback=1`, {
          signal: current.signal,
        });
        if (response.status === 403 || response.status === 404) return;
        if (!response.ok || !response.body) throw new Error('Desktop reply stream unavailable');
        const reader = response.body.pipeThrough(new globalThis.TextDecoderStream()).getReader();
        let buffer = '';
        try {
          while (!current.signal.aborted) {
            const chunk = await reader.read();
            if (chunk.done) break;
            buffer += chunk.value;
            for (;;) {
              const end = buffer.indexOf('\n\n');
              if (end < 0) break;
              const line = buffer.slice(0, end);
              buffer = buffer.slice(end + 2);
              if (line.startsWith('data: ')) handle(JSON.parse(line.slice(6)) as DesktopReplyEvent, current);
            }
          }
        } finally {
          await reader.cancel().catch(() => {});
        }
      } catch {
        // The queue releases a disconnected receiver; reconnect for future replies.
      } finally {
        current.abort();
        mirror?.('idle');
        cancelActive();
        active = undefined;
      }
      if (!lifetime.signal.aborted) await waitForReplyDisplay(1000, lifetime.signal);
    }
  }

  void follow();
  return {
    interrupt(): void {
      if (connection && !connection.signal.aborted) {
        const interruption = post('/interrupt', { pet }, connection);
        if (active) active.interruption = interruption;
      }
      cancelActive();
    },
    close(): void {
      lifetime.abort();
      connection?.abort();
      cancelActive();
    },
  };
}
