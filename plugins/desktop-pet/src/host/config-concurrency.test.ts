import assert from 'node:assert/strict';
import { after, before, beforeEach, test } from 'node:test';
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRequire } from 'node:module';
import { EventEmitter, once } from 'node:events';
import { rolldown } from 'rolldown';
import { createStandaloneContext } from '../standalone/context.ts';
import { listenStandaloneServer, type StandaloneServer } from '../standalone/server.ts';
import { createRequestSecurity } from '../standalone/request-security.ts';
import { readUserConfig } from './config.ts';
import { createReplyPlaybackQueue } from '../standalone/server/reply-playback.ts';
import { startDesktopReplyPlayback } from '../shared/desktop-replies.ts';
import type { ReplyPlaybackCue } from '../shared/reply-playback.ts';

// 把真实 host 打包进临时包，让它的 assets 能解析，同时不改动 src/assets。
const source = fileURLToPath(new URL('..', import.meta.url));
const pet = (id: string) => ({
  id,
  name: id,
  size: 240,
  display: 'web',
  balanceEnabled: false,
  whisperEnabled: false,
  workStatusEnabled: false,
  position: { corner: 'top-right', marginX: 20, marginY: 20 },
});
let dir = '';
let file = '';
let packFile = '';
let base = '';
let token = '';
let context: ReturnType<typeof createStandaloneContext>;
let server: StandaloneServer;
const previousHome = process.env.DSH_HOME;
const previousInProcess = process.env.DSH_PET_IN_PROCESS;

before(async () => {
  dir = mkdtempSync(join(tmpdir(), 'dsh-pet-config-concurrency-'));
  const pkg = join(dir, 'package');
  mkdirSync(join(pkg, 'assets'), { recursive: true });
  copyFileSync(new URL('../../assets/config.jsonc', import.meta.url), join(pkg, 'assets/config.jsonc'));
  const aliases = Object.fromEntries(
    ['dsh-home-paths', 'dsh-credentials', 'dsh-llm'].map((name) => [
      '@deepseek-ai/' + name,
      join(source, 'standalone/shims', name + '.ts'),
    ]),
  );
  const bundle = await rolldown({
    input: join(source, 'host/index.ts'),
    platform: 'node',
    external: (id) =>
      id.startsWith('node:') ||
      (id.startsWith('@deepseek-ai/') && !(id in aliases)) ||
      ['zod', '@electron/get', '@electron-internal/extract-zip', '@andresaya/edge-tts'].includes(id),
    plugins: [{ name: 'standalone-test-shims', resolveId: (id) => aliases[id] }],
  });
  const entry = join(pkg, 'lib/host.mjs');
  await bundle.write({ format: 'esm', file: entry });
  await bundle.close();
  const home = join(dir, 'home');
  process.env.DSH_HOME = home;
  process.env.DSH_PET_IN_PROCESS = '1';
  mkdirSync(join(home, 'dsh-pet/pet'), { recursive: true });
  file = join(home, 'dsh-pet/main-config.jsonc');
  packFile = join(home, 'dsh-pet/pet/pack-config.jsonc');
  writeFileSync(file, JSON.stringify({ trayEnabled: false, pets: [pet('alpha'), pet('beta')] }));
  const logger = { info() {}, warn() {}, error() {}, debug() {} };
  const replyPlayback = createReplyPlaybackQueue(async () => {
    throw new Error('Unexpected public speech');
  });
  context = createStandaloneContext({
    port: 0,
    logger,
    queueDesktopReply: (pet, { text, ...presentation }) =>
      replyPlayback.enqueue({ pet, destination: 'desktop', text, presentation }),
  });
  const { apply } = await import(pathToFileURL(entry).href);
  apply(context.ctx);
  assert.deepEqual(context.failures, []);
  const security = createRequestSecurity();
  token = security.token;
  server = await listenStandaloneServer({ routes: context.routes, logger, port: 0, security, replyPlayback });
  base = `http://127.0.0.1:${server.port}/dsh-pet-7340/`;
});

beforeEach(() => {
  writeFileSync(
    file,
    JSON.stringify({ trayEnabled: false, notificationsEnabled: true, pets: [pet('alpha'), pet('beta')] }),
  );
  rmSync(packFile, { force: true });
});

after(async () => {
  await server?.close();
  await context?.dispose();
  if (previousHome === undefined) delete process.env.DSH_HOME;
  else process.env.DSH_HOME = previousHome;
  if (previousInProcess === undefined) delete process.env.DSH_PET_IN_PROCESS;
  else process.env.DSH_PET_IN_PROCESS = previousInProcess;
  if (dir) rmSync(dir, { recursive: true, force: true });
});

async function request(path: string, method = 'GET', body?: unknown) {
  const response = await fetch(base + path, {
    method,
    headers: { 'X-DSH-Pet-Token': token, 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return {
    status: response.status,
    body: (await response.json()) as {
      main?: { pets: Array<{ id: string; replyDetailsEnabled?: boolean; questionPreviewEnabled?: boolean }> };
      pets?: Record<string, { say?: { data: { text: string; replyTo?: string; voiceTo?: string; anim?: boolean } } }>;
      pack?: unknown;
    },
  };
}

const read = (path = file) => {
  const value = readUserConfig({ userFile: path, defaultFile: '', petDir: '' });
  assert.ok(value, 'the saved config must remain readable');
  return value as { pets: ReturnType<typeof pet>[]; [key: string]: unknown };
};
const displays = (value: { pets: Array<{ id: string; display: string }> }) =>
  Object.fromEntries(value.pets.map((p) => [p.id, p.display]));

test('concurrent display changes preserve both main pets', async () => {
  const results = await Promise.all([
    request('pet-display', 'POST', { id: 'alpha', display: 'none' }),
    request('pet-display', 'POST', { id: 'beta', display: 'both' }),
  ]);
  assert.ok(results.every((r) => r.status === 200 && r.body.main));
  assert.deepEqual(displays(read()), { alpha: 'none', beta: 'both' });
});

test('reply details persist for one pet alongside a concurrent display change', async () => {
  const [details, display] = await Promise.all([
    request('pet-reply-details', 'POST', { id: 'alpha', enabled: false }),
    request('pet-display', 'POST', { id: 'beta', display: 'both' }),
  ]);
  assert.equal(details.status, 200);
  assert.deepEqual(details.body, { ok: true });
  assert.equal(display.status, 200);
  assert.deepEqual(displays(read()), { alpha: 'web', beta: 'both' });
  const { body } = await request('config');
  assert.deepEqual(
    body.main?.pets.map(({ id, replyDetailsEnabled }) => [id, replyDetailsEnabled]),
    [
      ['alpha', false],
      ['beta', undefined],
    ],
  );
  const reenabled = await request('pet-reply-details', 'POST', { id: 'alpha', enabled: true });
  assert.deepEqual(reenabled.body, { ok: true });
  const reloaded = await request('config');
  assert.equal(reloaded.body.main?.pets.find(({ id }) => id === 'alpha')?.replyDetailsEnabled, true);
});

test('question preview can be switched off and on for one pet in settings', async () => {
  for (const enabled of [false, true]) {
    const saved = await request('config', 'PUT', {
      pets: [{ ...pet('alpha'), questionPreviewEnabled: enabled }, pet('beta')],
    });
    assert.equal(saved.status, 200);
    const { body } = await request('config');
    assert.deepEqual(
      body.main?.pets.map((p) => p.questionPreviewEnabled),
      [enabled, undefined],
    );
  }
});

test('desktop replies follow the voice switch without voicing ordinary broadcasts', async () => {
  for (const voiceEnabled of [true, false]) {
    const saved = await request('config', 'PUT', { pets: [{ ...pet('alpha'), display: 'desktop' }], voiceEnabled });
    assert.equal(saved.status, 200);
    for (const chatReply of [true, false]) {
      const sent = await request('broadcast?surface=any&pet=alpha', 'POST', { text: '你好', chatReply });
      assert.deepEqual(sent.body, { ok: true });
      const { body } = await request('state');
      assert.equal(body.pets?.alpha?.say?.data.voiceTo, voiceEnabled && chatReply ? 'desktop' : undefined);
    }
  }
});

test('broadcast stores a bounded quotation independently of the answer', async () => {
  for (const { chatReply, replyTo, preview } of [
    { chatReply: true, replyTo: '  What\n happened? ', preview: 'What happened?' },
    { chatReply: true, replyTo: '🐟'.repeat(80), preview: '🐟'.repeat(80) },
    { chatReply: true, replyTo: '🐟'.repeat(81), preview: '🐟'.repeat(77) + '...' },
    { chatReply: true, replyTo: ' \n ', preview: undefined },
    { chatReply: false, replyTo: 'This is a general announcement', preview: undefined },
  ]) {
    const sent = await request('broadcast?surface=any&pet=alpha', 'POST', {
      text: 'The full answer',
      chatReply,
      replyTo,
    });
    assert.deepEqual(sent.body, { ok: true });
    const { body } = await request('state');
    const say = body.pets?.alpha?.say?.data;
    assert.equal(say?.text, 'The full answer');
    assert.equal(say?.replyTo, preview);
  }
});

test(
  'desktop chat broadcasts wait for the previous playback receipt through the actual helper transport',
  { timeout: 10000 },
  async (t) => {
    const saved = await request('config', 'PUT', {
      pets: [{ ...pet('alpha'), display: 'desktop' }],
      voiceEnabled: true,
    });
    assert.equal(saved.status, 200);
    const before = (await request('state')).body.pets?.alpha?.say;
    const origin = new URL(base).origin;
    const { createBridge } = createRequire(import.meta.url)('../../runtime/electron-helper/main/bridge.js') as {
      createBridge(options: Record<string, unknown>): { handle(request: Request): Promise<Response> };
    };
    const bridge = createBridge({
      isBridge: true,
      prefix: '',
      origin,
      systemLanguage: () => 'en',
      standaloneReplySite: origin + '/standalone-ai/#token=' + token,
    });
    const events = new EventEmitter();
    const originalFetch = globalThis.fetch;
    globalThis.fetch = async (input, init) => {
      const url = input instanceof Request ? input.url : String(input);
      if (!url.startsWith('dsh-pet-bridge:')) return originalFetch(input, init);
      const response = await bridge.handle(new Request(input, init));
      if (url.includes('/events?')) events.emit('connected');
      if (url.endsWith('/played')) events.emit('acknowledged', response.status);
      if (url.endsWith('/interrupt')) events.emit('interrupted', response.status);
      return response;
    };
    const spoken: Array<{ cue: ReplyPlaybackCue; signal: AbortSignal; finish: (played: boolean) => void }> = [];
    const connected = once(events, 'connected');
    const client = startDesktopReplyPlayback({
      base: 'dsh-pet-bridge://dsh-pet/replies',
      pet: 'alpha',
      play: (cue, signal) =>
        new Promise<boolean>((finish) => {
          spoken.push({ cue, signal, finish });
          events.emit('play');
        }),
    });
    t.after(() => {
      client.close();
      globalThis.fetch = originalFetch;
    });
    await connected;
    const firstPlaying = once(events, 'play');
    const first = await request('broadcast?surface=any&pet=alpha', 'POST', {
      text: 'First full answer',
      chatReply: true,
      anim: false,
      replyTo: '  First question\n ',
      replyDetails: 'model · 10%',
    });
    assert.equal(first.status, 200);
    await firstPlaying;
    assert.equal(spoken[0]?.cue.text, 'First full answer');
    assert.equal(spoken[0]?.cue.presentation?.replyTo, 'First question');
    assert.equal(spoken[0]?.cue.presentation?.replyDetails, 'model · 10%');
    assert.equal(spoken[0]?.cue.presentation?.voiceTo, 'desktop');
    const second = await request('broadcast?surface=any&pet=alpha', 'POST', { text: 'Second answer', chatReply: true });
    assert.equal(second.status, 200);
    assert.equal(spoken.length, 1);
    assert.deepEqual((await request('state')).body.pets?.alpha?.say, before);
    const secondPlaying = once(events, 'play');
    const firstAcknowledged = once(events, 'acknowledged');
    spoken[0]!.finish(true);
    assert.deepEqual(await firstAcknowledged, [200]);
    await secondPlaying;
    assert.equal(spoken[1]?.cue.text, 'Second answer');
    const secondAcknowledged = once(events, 'acknowledged');
    spoken[1]!.finish(true);
    assert.deepEqual(await secondAcknowledged, [200]);
    const thirdPlaying = once(events, 'play');
    await request('broadcast?surface=any&pet=alpha', 'POST', { text: 'Interrupt this reply', chatReply: true });
    await thirdPlaying;
    await request('broadcast?surface=any&pet=alpha', 'POST', { text: 'Discard pending reply', chatReply: true });
    const interrupted = once(events, 'interrupted');
    client.interrupt();
    assert.equal(spoken[2]?.signal.aborted, true);
    assert.deepEqual(await interrupted, [200]);
    spoken[2]!.finish(false);
    const resumed = once(events, 'play');
    await request('broadcast?surface=any&pet=alpha', 'POST', { text: 'After interruption', chatReply: true });
    await resumed;
    assert.equal(spoken[3]?.cue.text, 'After interruption');
    const lastAcknowledged = once(events, 'acknowledged');
    spoken[3]!.finish(true);
    assert.deepEqual(await lastAcknowledged, [200]);
    const forbidden = await bridge.handle(new Request('dsh-pet-bridge://dsh-pet/replies/queue', { method: 'POST' }));
    assert.equal(forbidden.status, 403);
  },
);

test('concurrent display changes preserve both pack pets and custom fields', async () => {
  writeFileSync(packFile, JSON.stringify({ pets: [pet('pack-a'), pet('pack-b')], whisperPrompt: 'keep this persona' }));
  const results = await Promise.all([
    request('pet-display', 'POST', { id: 'pack-a', display: 'none' }),
    request('pet-display', 'POST', { id: 'pack-b', display: 'both' }),
  ]);
  assert.ok(results.every((r) => r.status === 200 && r.body.pack));
  assert.deepEqual(displays(read(packFile)), { 'pack-a': 'none', 'pack-b': 'both' });
  assert.equal(read(packFile).whisperPrompt, 'keep this persona');
  assert.deepEqual(displays(read()), { alpha: 'web', beta: 'web' });
});

test('concurrent pack write and settings save do not overwrite each other', async () => {
  writeFileSync(packFile, JSON.stringify({ pets: [pet('pack-a')], whisperPrompt: 'keep this persona' }));
  const results = await Promise.all([
    request('config', 'PUT', { pets: [pet('alpha'), pet('beta')], notificationsEnabled: false }),
    request('pet-config', 'POST', { entry: 'pack', pets: [pet('pack-a'), pet('pack-b')] }),
  ]);
  assert.ok(
    results.every((r) => r.status === 200 && r.body.main),
    '两条写端点都要成功，且响应都是成品聚合',
  );
  assert.deepEqual(
    read().pets.map((p: { id: string }) => p.id),
    ['alpha', 'beta'],
    '设置页保存的 main 实例不得被种类写回覆盖',
  );
  assert.equal(read().notificationsEnabled, false, '全局字段不得被种类写回覆盖');
  assert.deepEqual(
    read(packFile).pets.map((p: { id: string }) => p.id),
    ['pack-a', 'pack-b'],
    '种类写回的结果不得被设置页保存覆盖',
  );
  assert.equal(read(packFile).whisperPrompt, 'keep this persona', '条目人设要保留');
});

test('display changes cannot undo a concurrent settings save', async () => {
  const results = await Promise.all([
    request('config', 'PUT', { pets: [pet('alpha'), pet('beta')], notificationsEnabled: false }),
    request('pet-display', 'POST', { id: 'alpha', display: 'none' }),
  ]);
  assert.ok(results.every((r) => r.status === 200 && r.body.main));
  assert.equal(read().notificationsEnabled, false);
});

test('restoring defaults cannot be undone by a concurrent display change', async () => {
  writeFileSync(
    file,
    JSON.stringify({ trayEnabled: false, pets: [pet('main'), pet('extra')], note: 'remove on reset' }),
  );
  const results = await Promise.all([
    request('pet-display', 'POST', { id: 'main', display: 'none' }),
    request('config', 'POST'),
  ]);
  assert.ok(results.every((r) => r.status === 200 && r.body.main));
  assert.equal(read().note, undefined);
  assert.deepEqual(
    read().pets.map((p: { id: string }) => p.id),
    ['main'],
  );
});

test('config reads do not observe an incomplete concurrent save', async () => {
  const results = await Promise.all([
    request('config', 'PUT', { pets: [pet('alpha'), pet('beta')] }),
    ...Array.from({ length: 8 }, () => request('config')),
  ]);
  for (const result of results) {
    assert.equal(result.status, 200);
    assert.ok(result.body.main);
    assert.deepEqual(
      result.body.main.pets.map((p: { id: string }) => p.id),
      ['alpha', 'beta'],
    );
  }
});

test('a rejected config operation does not prevent later updates', async () => {
  const invalid = await request('pet-display', 'POST', null);
  assert.equal(invalid.status, 500);
  const valid = await request('pet-display', 'POST', { id: 'alpha', display: 'none' });
  assert.equal(valid.status, 200);
  assert.equal(read().pets[0].display, 'none');
});

test('silent desktop replies animate by default and respect the chat animation preference', async () => {
  for (const enabled of [false, true]) {
    const saved = await request('config', 'PUT', {
      pets: [{ ...pet('alpha'), display: 'desktop' }],
      voiceEnabled: false,
      chatAnimationEnabled: enabled,
    });
    assert.equal(saved.status, 200);
    await request('broadcast?surface=any&pet=alpha', 'POST', { text: 'A silent reply', chatReply: true });
    const { body } = await request('state');
    assert.equal(body.pets?.alpha?.say?.data.anim, enabled);
  }
});
