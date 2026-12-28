import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { test, type TestContext } from 'node:test';
import { once } from 'node:events';
import type { LiveActor, LiveEvent } from '../../shared/live.ts';
import type { DesktopReplyEvent, ReplyDestination } from '../../shared/reply-playback.ts';
import { createRequestSecurity } from '../request-security.ts';
import { createReplyPlaybackRoutes } from './live.ts';
import { createReplyPlaybackQueue } from './reply-playback.ts';

async function fixture(t: TestContext, synthesize?: (text: string, signal: AbortSignal) => Promise<Buffer>) {
  const generated: string[] = [];
  const actor = { id: 'main', assetRoot: '', animations: {} } as LiveActor;
  const security = createRequestSecurity();
  const route = createReplyPlaybackRoutes(
    (id) => (id === 'main' || id === 'other' ? { ...actor, id } : undefined),
    createReplyPlaybackQueue(async (text, signal) => {
      generated.push(text);
      return synthesize ? synthesize(text, signal) : Buffer.from(text);
    }),
  );
  const server = createServer((req, res) => {
    if (!security.authorize(req, res)) return;
    void route(req, res, new URL(req.url!, 'http://localhost').pathname);
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert(address && typeof address !== 'string');
  const base = `http://127.0.0.1:${address.port}`;
  const abort = new AbortController();
  t.after(() => {
    abort.abort();
    server.closeAllConnections();
    server.close();
  });
  const post = async (
    path: string,
    body: unknown,
    authorize = path === '/live/cue' || path.startsWith('/replies/'),
  ) => {
    const response = await fetch(base + path, {
      method: 'POST',
      headers: { 'content-type': 'application/json', ...(authorize ? { 'x-dsh-pet-token': security.token } : {}) },
      body: JSON.stringify(body),
    });
    return { status: response.status, body: await response.json() };
  };
  const connect = async (playback = true, destination: ReplyDestination = 'live', pet = 'main') => {
    const prefix = destination === 'desktop' ? '/replies' : '/live';
    const response = await fetch(`${base}${prefix}/events?pet=${pet}&playback=${playback ? '1' : '0'}`, {
      signal: abort.signal,
      headers: destination === 'desktop' ? { 'x-dsh-pet-token': security.token } : {},
    });
    const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader();
    let buffer = '';
    return {
      async next(): Promise<LiveEvent | DesktopReplyEvent> {
        for (;;) {
          const end = buffer.indexOf('\n\n');
          if (end >= 0) {
            const line = buffer.slice(0, end);
            buffer = buffer.slice(end + 2);
            if (line.startsWith('data: ')) return JSON.parse(line.slice(6)) as LiveEvent | DesktopReplyEvent;
          } else {
            const chunk = await reader.read();
            assert(!chunk.done, 'event stream closed');
            buffer += chunk.value;
          }
        }
      },
      close: () => reader.cancel(),
    };
  };
  return {
    base,
    generated,
    connect,
    post,
    cue: (type: string, text = '') => post('/live/cue', { type, text }),
    acknowledge: (cue: { ack: string }, played = true) => post('/live/played', { ack: cue.ack, played }),
  };
}

test(
  'livestream replies wait for actual playback completion and preserve the active clip',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    const screen = await f.connect();
    assert.equal((await screen.next()).type, 'stop');
    await f.cue('start');
    assert.equal((await screen.next()).type, 'start');
    const first = await f.cue('say', 'first');
    const active = await screen.next();
    assert.equal(first.status, 200);
    assert.equal(first.body.receivers, 1);
    assert.equal(active.type, 'say');
    assert.equal(first.body.status, 'queued');
    assert.equal(active.text, 'first');
    const second = await f.cue('say', 'second');
    const third = await f.cue('say', 'third');
    assert.equal(second.status, 200);
    assert.equal(third.status, 200);
    assert.deepEqual(f.generated, ['first']);
    assert.equal(await (await fetch(f.base + active.audio)).text(), 'first');
    assert.equal((await f.acknowledge(active)).status, 200);
    const next = await screen.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'second');
    assert.equal((await f.acknowledge(active)).status, 409);
    assert.equal((await f.acknowledge(next)).status, 200);
    const last = await screen.next();
    assert.equal(last.type, 'say');
    assert.equal(last.text, 'third');
    assert.equal((await f.acknowledge(last)).status, 200);
    assert.deepEqual(f.generated, ['first', 'second', 'third']);
  },
);

test(
  'all playback outputs finish or disconnect before another reply starts; observers do not block playback',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    const observer = await f.connect(false);
    await observer.next();
    await f.cue('start');
    await observer.next();
    assert.equal((await f.cue('say', 'no player')).status, 409);
    assert.equal((await f.post('/live/cue', { type: 'stop' }, false)).status, 403);
    const left = await f.connect();
    const right = await f.connect();
    await left.next();
    await right.next();
    const first = await f.cue('say', 'Twitch reply');
    assert.equal(first.body.receivers, 2);
    const one = await left.next();
    const two = await right.next();
    assert.equal(one.type, 'say');
    assert.equal(two.type, 'say');
    assert.equal(one.id, two.id);
    assert.notEqual(one.ack, two.ack);
    await f.cue('say', 'YouTube reply');
    assert.equal((await f.acknowledge(one)).status, 200);
    assert.equal((await f.post('/live/played', { ack: 'unknown', played: true })).status, 409);
    assert.deepEqual(f.generated, ['Twitch reply']);
    assert.equal(await (await fetch(f.base + two.audio)).text(), 'Twitch reply');
    await right.close();
    assert.deepEqual(await observer.next(), { type: 'reply-status', id: first.body.id, status: 'played' });
    const next = await left.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'YouTube reply');
    assert.equal((await f.acknowledge(two)).status, 409);
    await f.acknowledge(next);
    assert.deepEqual(await observer.next(), { type: 'reply-status', id: next.id, status: 'played' });
  },
);

test(
  'a bounded queue accepts concurrent replies, rejects overflow, and expires waiting replies',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    let now = 1000;
    t.mock.method(Date, 'now', () => now);
    const screen = await f.connect();
    const observer = await f.connect(false);
    await screen.next();
    await observer.next();
    await f.cue('start');
    await screen.next();
    await observer.next();
    await f.cue('say', 'active');
    const active = await screen.next();
    assert.equal(active.type, 'say');
    const pending = await Promise.all(Array.from({ length: 10 }, (_, index) => f.cue('say', String(index))));
    assert(pending.every((receipt) => receipt.status === 200));
    assert.equal(new Set(pending.map((receipt) => receipt.body.id)).size, 10);
    assert.deepEqual(await f.cue('say', 'overflow'), { status: 429, body: { ok: false, error: 'reply-queue-full' } });
    assert.deepEqual(f.generated, ['active']);
    now += 60000;
    const fresh = await f.cue('say', 'fresh');
    assert.equal(fresh.status, 200);
    for (let index = 0; index < 10; index++) {
      const status = await observer.next();
      assert.equal(status.type, 'reply-status');
      assert.equal(status.status, 'expired');
      assert.equal(status.reason, 'queue-timeout');
    }
    assert.equal(await (await fetch(f.base + active.audio)).text(), 'active');
    await f.acknowledge(active);
    const next = await screen.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'fresh');
    assert.deepEqual(f.generated, ['active', 'fresh']);
    await f.acknowledge(next);
  },
);

test(
  'user replies and livestream replies share one pet queue with private playback and receipts',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    const desktop = await f.connect(true, 'desktop');
    const privateObserver = await f.connect(false, 'desktop');
    const screen = await f.connect();
    const publicObserver = await f.connect(false);
    assert.deepEqual(await desktop.next(), { type: 'ready', pet: 'main' });
    assert.equal((await privateObserver.next()).type, 'ready');
    assert.equal((await screen.next()).type, 'stop');
    assert.equal((await publicObserver.next()).type, 'stop');

    assert.equal((await fetch(f.base + '/replies/events?pet=main&playback=1')).status, 403);
    assert.equal((await f.post('/replies/queue', { text: 'unauthorized' }, false)).status, 403);
    const text = 'Private user reply '.repeat(1200).trim();
    const first = await f.post('/replies/queue', { text });
    assert.equal(first.status, 200);
    const user = await desktop.next();
    assert.equal(user.type, 'say');
    assert.equal(user.text, text);
    assert.equal(user.audio, undefined);
    assert.equal((await fetch(f.base + '/live/audio?id=' + user.id)).status, 404);
    assert.equal((await f.post('/live/played', { ack: user.ack, played: true })).status, 409);

    await f.cue('start');
    assert.equal((await screen.next()).type, 'start');
    assert.equal((await publicObserver.next()).type, 'start');
    const live = await f.cue('say', 'viewer reply');
    const last = await f.post('/replies/queue', { text: 'second user reply' });
    assert.deepEqual(f.generated, []);
    assert.equal((await f.post('/replies/played', { ack: user.ack, played: true }, false)).status, 403);
    assert.equal((await f.post('/replies/played', { ack: user.ack, played: true })).status, 200);
    assert.deepEqual(await privateObserver.next(), { type: 'reply-status', id: first.body.id, status: 'played' });
    const viewer = await screen.next();
    assert.equal(viewer.type, 'say');
    assert.equal(viewer.text, 'viewer reply');
    assert.equal((await f.post('/replies/played', { ack: viewer.ack, played: true })).status, 409);
    assert.deepEqual(f.generated, ['viewer reply']);
    await f.acknowledge(viewer);
    assert.deepEqual(await publicObserver.next(), { type: 'reply-status', id: live.body.id, status: 'played' });
    const next = await desktop.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'second user reply');
    assert.equal(next.id, last.body.id);
    await f.post('/replies/played', { ack: next.ack, played: true });
    assert.deepEqual(await privateObserver.next(), { type: 'reply-status', id: last.body.id, status: 'played' });
  },
);

test('public stage stop clears only public replies while the user continues playback', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const desktop = await f.connect(true, 'desktop');
  const screen = await f.connect();
  const observer = await f.connect(false);
  await desktop.next();
  await screen.next();
  await observer.next();
  await f.cue('start');
  await screen.next();
  await observer.next();
  await f.post('/replies/queue', { text: 'active user reply' });
  const active = await desktop.next();
  assert.equal(active.type, 'say');
  const discarded = await f.cue('say', 'pending public reply');
  await f.post('/replies/queue', { text: 'next user reply' });
  await f.cue('stop');
  assert.equal((await screen.next()).type, 'stop');
  assert.deepEqual(await observer.next(), {
    type: 'reply-status',
    id: discarded.body.id,
    status: 'interrupted',
    reason: 'stop',
  });
  assert.equal((await observer.next()).type, 'stop');
  assert.deepEqual(f.generated, []);
  assert.equal((await f.post('/replies/played', { ack: active.ack, played: true })).status, 200);
  const next = await desktop.next();
  assert.equal(next.type, 'say');
  assert.equal(next.text, 'next user reply');
  await f.post('/replies/played', { ack: next.ack, played: true });
});

test('different pet consumers share one FIFO across private and public producers', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const first = await f.connect(true, 'desktop', 'main');
  const second = await f.connect(true, 'live', 'other');
  await first.next();
  await second.next();
  await f.post('/live/cue', { type: 'start', pet: 'other' });
  assert.equal((await second.next()).type, 'start');
  await f.post('/replies/queue', { pet: 'main', text: 'first pet' });
  const a = await first.next();
  await f.post('/live/cue', { type: 'say', pet: 'other', text: 'other pet' });
  await f.post('/replies/queue', { pet: 'main', text: 'first pet again' });
  assert.equal(a.type, 'say');
  assert.equal(a.text, 'first pet');
  assert.deepEqual(f.generated, [], 'the other pet must wait for the current consumer');
  await f.post('/replies/played', { ack: a.ack, played: true });
  const b = await second.next();
  assert.equal(b.type, 'say');
  assert.equal(b.text, 'other pet');
  assert.equal(b.pet, 'other');
  await f.acknowledge(b);
  const c = await first.next();
  assert.equal(c.type, 'say');
  assert.equal(c.text, 'first pet again');
  assert.equal(c.pet, 'main');
  await f.post('/replies/played', { ack: c.ack, played: true });
});

test('two public actors share the stage and play targeted cues in enqueue order', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const a = await f.connect(true, 'live', 'main');
  const b = await f.connect(true, 'live', 'other');
  assert.equal((await a.next()).type, 'stop');
  assert.equal((await b.next()).type, 'stop');
  const started = await f.post('/live/cue', { type: 'start', pets: ['main', 'other'] });
  assert.equal(started.body.receivers, 2);
  const initialA = await a.next();
  const initialB = await b.next();
  assert.equal(initialA.type, 'start');
  assert.equal(initialB.type, 'start');
  assert.equal(initialA.actor.id, 'main');
  assert.equal(initialB.actor.id, 'other');
  assert.equal((await f.post('/live/cue', { type: 'start', pets: ['main', 'missing'] })).status, 404);

  await f.post('/live/cue', { type: 'say', pet: 'main', text: 'first' });
  const first = await a.next();
  assert.equal(first.type, 'say');
  await f.post('/live/cue', { type: 'say', pet: 'other', text: 'second' });
  await f.post('/live/cue', { type: 'say', pet: 'main', text: 'third' });
  assert.deepEqual(f.generated, ['first']);
  assert.equal(first.pet, 'main');
  await f.acknowledge(first);
  const second = await b.next();
  assert.equal(second.type, 'say');
  assert.equal(second.pet, 'other');
  assert.equal(second.text, 'second');
  await f.acknowledge(second, false);
  const third = await a.next();
  assert.equal(third.type, 'say');
  assert.equal(third.pet, 'main');
  assert.equal(third.text, 'third');
  await f.acknowledge(third);
  assert.deepEqual(f.generated, ['first', 'second', 'third']);

  await f.cue('stop');
  assert.equal((await a.next()).type, 'stop');
  assert.equal((await b.next()).type, 'stop');
  assert.equal((await f.post('/live/cue', { type: 'say', pet: 'other', text: 'off air' })).status, 409);
  await f.post('/live/cue', { type: 'start', pets: ['other'] });
  assert.equal((await b.next()).type, 'start');
  assert.equal((await f.cue('stop')).status, 200);
  assert.equal((await b.next()).type, 'stop');
});

test('interrupting a public actor holds the shared slot until its consumer stops', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const live = await f.connect(true, 'live', 'main');
  const desktop = await f.connect(true, 'desktop', 'other');
  await live.next();
  await desktop.next();
  await f.cue('start');
  await live.next();
  await f.cue('say', 'active public reply');
  const active = await live.next();
  assert.equal(active.type, 'say');
  await f.post('/replies/queue', { pet: 'other', text: 'waiting private reply' });
  await f.cue('interrupt');
  assert.equal((await live.next()).type, 'interrupt');
  assert.equal((await fetch(f.base + active.audio)).status, 404);
  const receipt = await f.acknowledge(active, false);
  assert.equal(receipt.status, 200, 'interrupted consumer must release the slot');
  const next = await desktop.next();
  assert.equal(next.type, 'say');
  assert.equal(next.pet, 'other');
  assert.equal(next.text, 'waiting private reply');
  await f.post('/replies/played', { ack: next.ack, played: true });
});

test(
  'interrupting a private pet waits for its receipt before starting another public pet',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    const privatePet = await f.connect(true, 'desktop', 'other');
    const publicPet = await f.connect();
    await privatePet.next();
    await publicPet.next();
    await f.cue('start');
    await publicPet.next();
    await f.post('/replies/queue', { pet: 'other', text: 'active private reply' });
    const active = await privatePet.next();
    assert.equal(active.type, 'say');
    await f.cue('say', 'waiting public reply');
    await f.post('/replies/interrupt', { pet: 'other' });
    assert.equal((await privatePet.next()).type, 'interrupt');
    assert.deepEqual(f.generated, []);
    assert.equal((await f.post('/replies/played', { ack: active.ack, played: false })).status, 200);
    const next = await publicPet.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'waiting public reply');
    await f.acknowledge(next);
  },
);

test('an interrupted consumer can disconnect and release the shared slot', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const desktop = await f.connect(true, 'desktop', 'other');
  const screen = await f.connect();
  await desktop.next();
  await screen.next();
  await f.cue('start');
  await screen.next();
  await f.post('/replies/queue', { pet: 'other', text: 'private reply' });
  const active = await desktop.next();
  assert.equal(active.type, 'say');
  await f.cue('say', 'public reply');
  await f.post('/replies/interrupt', { pet: 'other' });
  assert.equal((await desktop.next()).type, 'interrupt');
  await desktop.close();
  const next = await screen.next();
  assert.equal(next.type, 'say');
  assert.equal(next.text, 'public reply');
  assert.equal((await f.post('/replies/played', { ack: active.ack, played: false })).status, 409);
  await f.acknowledge(next);
});

test(
  'operator transitions and loss of the final player clear active and waiting replies',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t);
    const screen = await f.connect();
    const observer = await f.connect(false);
    await screen.next();
    await observer.next();
    await f.cue('start');
    await screen.next();
    await observer.next();
    const first = await f.cue('say', 'old topic');
    const active = await screen.next();
    assert.equal(active.type, 'say');
    const second = await f.cue('say', 'waiting old topic');
    await f.cue('transition', 'new topic');
    assert.deepEqual(await screen.next(), { type: 'transition', text: 'new topic' });
    for (const id of [first.body.id, second.body.id]) {
      assert.deepEqual(await observer.next(), {
        type: 'reply-status',
        id,
        status: 'interrupted',
        reason: 'transition',
      });
    }
    assert.equal((await observer.next()).type, 'transition');
    assert.equal((await f.acknowledge(active, false)).status, 200);
    assert.equal((await fetch(f.base + active.audio)).status, 404);
    const third = await f.cue('say', 'new topic');
    assert.equal((await screen.next()).type, 'say');
    const fourth = await f.cue('say', 'waiting new topic');
    await screen.close();
    for (const id of [third.body.id, fourth.body.id]) {
      assert.deepEqual(await observer.next(), { type: 'reply-status', id, status: 'interrupted', reason: 'no-output' });
    }
    assert.deepEqual(f.generated, ['old topic', 'new topic']);
    const resumed = await f.connect();
    assert.equal((await resumed.next()).type, 'start');
    await f.cue('say', 'after reconnect');
    const next = await resumed.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'after reconnect');
    await f.acknowledge(next);
  },
);

test(
  'synthesis and playback failures report their result and allow the next reply through',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t, async (text) => {
      if (text === 'bad voice') throw new Error('voice unavailable');
      return Buffer.from(text);
    });
    const screen = await f.connect();
    const observer = await f.connect(false);
    await screen.next();
    await observer.next();
    await f.cue('start');
    await screen.next();
    await observer.next();
    const failed = await f.cue('say', 'bad voice');
    assert.deepEqual(await observer.next(), {
      type: 'reply-status',
      id: failed.body.id,
      status: 'failed',
      reason: 'local-voice-unavailable',
    });
    await f.cue('say', 'bad playback');
    const current = await screen.next();
    assert.equal(current.type, 'say');
    await f.cue('say', 'next reply');
    await f.acknowledge(current, false);
    assert.deepEqual(await observer.next(), {
      type: 'reply-status',
      id: current.id,
      status: 'failed',
      reason: 'playback-failed',
    });
    const next = await screen.next();
    assert.equal(next.type, 'say');
    assert.equal(next.text, 'next reply');
    await f.acknowledge(next);
  },
);

test(
  'stopping during synthesis cancels it and prevents late audio from replacing the next reply',
  { timeout: 5000 },
  async (t) => {
    let release: (() => void) | undefined;
    let synthesisSignal: AbortSignal | undefined;
    const f = await fixture(t, async (text, signal) => {
      if (text === 'slow') {
        synthesisSignal = signal;
        await new Promise<void>((resolve) => {
          release = resolve;
        });
      }
      return Buffer.from(text);
    });
    const screen = await f.connect();
    const observer = await f.connect(false);
    await screen.next();
    await observer.next();
    await f.cue('start');
    await screen.next();
    await observer.next();
    const old = await f.cue('say', 'slow');
    const pending = await f.cue('say', 'queued');
    await f.cue('stop');
    assert.equal((await screen.next()).type, 'stop');
    assert.equal(synthesisSignal?.aborted, true);
    for (const id of [old.body.id, pending.body.id]) {
      assert.deepEqual(await observer.next(), { type: 'reply-status', id, status: 'interrupted', reason: 'stop' });
    }
    assert.equal((await f.cue('say', 'off-air')).status, 409);
    await f.cue('start');
    assert.equal((await screen.next()).type, 'start');
    await f.cue('say', 'new');
    const next = await screen.next();
    assert.equal(next.type, 'say');
    release?.();
    assert.equal(await (await fetch(f.base + next.audio)).text(), 'new');
    assert.equal((await fetch(f.base + '/live/audio?id=' + old.body.id)).status, 404);
    assert.deepEqual(f.generated, ['slow', 'new']);
    await f.acknowledge(next);
  },
);

test(
  'thinking survives synthesis and mirrors only the selected pet without another player',
  { timeout: 5000 },
  async (t) => {
    let release!: (audio: Buffer) => void;
    const voice = new Promise<Buffer>((resolve) => {
      release = resolve;
    });
    const f = await fixture(t, () => voice);
    const live = await f.connect(),
      desk = await f.connect(true, 'desktop'),
      other = await f.connect(true, 'desktop', 'other');
    await live.next();
    await desk.next();
    await other.next();
    await f.post('/live/cue', { type: 'start', pets: ['main', 'other'], mirror: true });
    await live.next();
    const send = (type: string, turn: string) =>
      f.post('/live/cue', { type, turn, text: type === 'say' ? 'hello' : '' });
    assert.equal((await send('thinking', 'one')).status, 200);
    assert.deepEqual(await live.next(), { type: 'thinking', active: true });
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'think' });
    assert.equal((await send('say', 'one')).body.receivers, 1);
    release(Buffer.from('audio'));
    const cue = await live.next();
    assert.equal(cue.type, 'say');
    const pose = (speaking: boolean, seq: number) => f.post('/live/played', { ack: cue.ack, speaking, seq });
    await pose(true, 1);
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'talk' });
    await pose(false, 2);
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'idle' });
    await pose(true, 1);
    await pose(true, 3);
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'talk' });
    await f.post('/live/cue', { type: 'mirror', enabled: false });
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'idle' });
    assert.equal((await f.acknowledge(cue)).status, 200);
    assert.equal((await pose(true, 4)).status, 409);
    await f.post('/replies/interrupt', { pet: 'other' });
    assert.deepEqual(await other.next(), { type: 'interrupt' });
    assert.deepEqual(f.generated, ['hello']);
  },
);
test(
  'stale generation cannot clear a newer turn, failures and disconnect release thinking',
  { timeout: 5000 },
  async (t) => {
    const f = await fixture(t, async () => {
      throw Error('no voice');
    });
    const live = await f.connect(),
      desk = await f.connect(true, 'desktop');
    await live.next();
    await desk.next();
    await f.post('/live/cue', { type: 'start', mirror: true });
    await live.next();
    const send = (type: string, turn: string) =>
      f.post('/live/cue', { type, turn, text: type === 'say' ? 'hello' : '' });
    await send('thinking', 'a');
    await send('thinking', 'b');
    assert.deepEqual(await live.next(), { type: 'thinking', active: true });
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'think' });
    await send('cancel', 'a');
    assert.equal((await send('say', 'a')).status, 409);
    await send('say', 'b');
    assert.deepEqual(await live.next(), { type: 'thinking', active: false });
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'idle' });
    await send('thinking', 'c');
    await live.next();
    await desk.next();
    await live.close();
    assert.deepEqual(await desk.next(), { type: 'mirror', pose: 'idle' });
    assert.equal((await send('say', 'c')).status, 409);
  },
);

test('two-pet generation does not interrupt speech or create a playback receiver', { timeout: 5000 }, async (t) => {
  const f = await fixture(t);
  const first = await f.connect(),
    second = await f.connect(true, 'live', 'other'),
    desktop = await f.connect(true, 'desktop', 'other');
  await first.next();
  await second.next();
  await desktop.next();
  await f.post('/live/cue', { type: 'start', pets: ['main', 'other'] });
  await first.next();
  await second.next();
  await f.cue('say', 'first');
  const cue = await first.next();
  assert.equal(cue.type, 'say');
  await f.post('/live/played', { ack: cue.ack, speaking: true, seq: 1 });
  await f.post('/live/cue', { type: 'thinking', turn: 'next', pet: 'other' });
  assert.deepEqual(await second.next(), { type: 'thinking', active: true });
  assert.equal((await f.post('/live/cue', { type: 'mirror' })).body.enabled, false);
  await f.post('/live/cue', { type: 'mirror', enabled: true });
  assert.deepEqual(await desktop.next(), { type: 'mirror', pose: 'think' });
  assert.equal(
    (await f.post('/live/cue', { type: 'say', turn: 'next', pet: 'other', text: 'second' })).body.receivers,
    1,
  );
  assert.deepEqual(f.generated, ['first']);
  assert.equal((await f.acknowledge(cue)).status, 200);
  const next = await second.next();
  assert.equal(next.type, 'say');
  await f.post('/live/played', { ack: next.ack, speaking: true, seq: 1 });
  assert.deepEqual(await desktop.next(), { type: 'mirror', pose: 'talk' });
  await f.cue('stop');
  assert.deepEqual(await desktop.next(), { type: 'mirror', pose: 'idle' });
  assert.equal((await f.acknowledge(next)).status, 200);
});
