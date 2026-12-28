// Room-only process. The parent pipe is the sole control channel. OBS can
// render, fetch the current audio and acknowledge it, but cannot emit cues.
import { existsSync, readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { isValidPetId } from '../host/config/constants.ts';
import { sendFile, sendText } from '../host/http.ts';
import { serveOverlay } from '../host/overlay.ts';
import { PACKAGE_ROOT } from '../host/paths.ts';
import { ROUTE_SEGMENT } from '../shared/constants.ts';
import type { LiveActor } from '../shared/live.ts';
import { createReplyPlaybackRoutes } from './server/live.ts';
import { liveVoice } from './server/live-voice.ts';
import { createReplyPlaybackQueue } from './server/reply-playback.ts';

const [room, instance, ...pets] = process.argv.slice(2);
if (!room || !instance || !pets.length) throw new Error('Launch this stage from a Bothouse room');
const prefix = '/' + instance;
let voiceError = false;
const queue = createReplyPlaybackQueue(async (text, signal) => {
  try {
    const audio = await liveVoice(text, signal);
    if (voiceError) {
      voiceError = false;
      report();
    }
    return audio;
  } catch (error) {
    if (!signal.aborted) {
      voiceError = true;
      report();
    }
    throw error;
  }
});
const selected = new Map<string, LiveActor>();
const active = new Map<string, LiveActor>();
const clips = new Map<string, string>();
const playback = createReplyPlaybackRoutes(undefined, queue, active);

function loadAssets() {
  const roles = join(PACKAGE_ROOT, 'assets', 'roles');
  const manifest = JSON.parse(readFileSync(join(roles, 'skins.json'), 'utf8'));
  for (const pet of pets) {
    const skin = pet === 'main' ? manifest.default : pet;
    if (!isValidPetId(pet) || !isValidPetId(skin)) return false;
    for (const name of ['idle', 'talk']) {
      const file = join(roles, skin, name + '.webm');
      if (!existsSync(file)) return false;
      clips.set(ROUTE_SEGMENT + '/thumb/' + encodeURIComponent(pet) + '/' + name + '.webm', file);
    }
    selected.set(pet, {
      id: pet,
      assetRoot: pet,
      animations: {
        idle: ['idle'],
        turn: [],
        events: { whisper: ['talk'] },
        clicks: [],
        drag: [],
        moves: { default: {}, actions: [] },
        categories: [],
      },
    });
  }
  return ['lib/overlay.js', 'assets/overlay/index.html', 'assets/overlay/style.css'].every((file) =>
    existsSync(join(PACKAGE_ROOT, file)),
  );
}

let port = 0;
const connected = () => pets.every((pet) => queue.players(pet, 'live').length > 0);
function report(ok?: boolean) {
  process.stdout.write(
    JSON.stringify({
      protocol: 'bothouse-stage-1',
      room,
      instance,
      port,
      connected: connected(),
      playing: active.size > 0,
      voiceError,
      ok,
    }) + '\n',
  );
}

const server = createServer(async (req, res) => {
  const host = '127.0.0.1:' + port;
  const url = new URL(req.url ?? '/', 'http://' + host);
  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('Referrer-Policy', 'no-referrer');
  if (
    req.headers.host !== host ||
    (req.headers.origin && req.headers.origin !== 'http://' + host) ||
    !url.pathname.startsWith(prefix + '/')
  )
    return sendText(res, 404, 'Unknown stage');
  const path = url.pathname.slice(prefix.length);
  if (path === '/live' || path === '/overlay.css' || path === '/overlay.js') {
    serveOverlay(req, res, path === '/live' ? '/overlay' : path);
    return;
  }
  const file = clips.get(path);
  if (file && (req.method === 'GET' || req.method === 'HEAD')) return sendFile(req, res, file, 'video/webm');
  if (path === '/live/events' && selected.has(url.searchParams.get('pet') ?? 'main')) {
    await playback(req, res, path);
    report();
    res.once('close', () => report());
    return;
  }
  if (path === '/live/played' || path === '/live/audio') return playback(req, res, path);
  sendText(res, 404, 'Unknown stage route');
});

try {
  if (!loadAssets()) throw new Error('Missing assets');
} catch {
  report(false);
  process.exit(1);
}
server.listen(0, '127.0.0.1', () => {
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('Missing port');
  port = address.port;
  report();
});

const control = createInterface({ input: process.stdin as unknown as NodeJS.ReadableStream });
control.on('close', () => process.exit(0));
control.on('line', (line) => {
  const { action, pet, text } = JSON.parse(line);
  if (action === 'play' && connected() && !active.size) {
    for (const actor of selected.values()) {
      active.set(actor.id, actor);
      queue.broadcast(actor.id, 'live', { type: 'start', actor });
    }
    report(true);
  } else if (action === 'pause') {
    queue.cut(undefined, 'live', 'stop');
    for (const id of active.keys()) queue.broadcast(id, 'live', { type: 'stop' });
    active.clear();
    report(true);
  } else if (action === 'say' && active.has(pet) && text.trim() && text.length <= 240) {
    report(queue.enqueue({ pet, text, destination: 'live' }).ok);
  } else report(false);
});
