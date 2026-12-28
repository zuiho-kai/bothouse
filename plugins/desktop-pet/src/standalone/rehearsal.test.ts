import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { createStandaloneLogger } from './logger.ts';
import { checkPublicModel, rehearsal } from './rehearsal.ts';
import { createRequestSecurity } from './request-security.ts';
import { listenStandaloneServer } from './server.ts';
import type { LiveActor } from '../shared/live.ts';

test('live Start probes only the room public model and never returns its output or key', async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'pet-rehearsal-'));
  mkdirSync(join(home, 'dsh-pet'));
  const logger = createStandaloneLogger();
  const probes: string[] = [];
  const modelServer = createServer(async (req, res) => {
    let body = '';
    req.on('data', (chunk: Buffer) => {
      body += chunk;
    });
    await once(req, 'end');
    probes.push(JSON.parse(body).model);
    assert.equal(req.headers.authorization, 'Bearer fixture');
    if (req.url === '/redirect') {
      res.writeHead(307, { location: '/chat' }).end();
      return;
    }
    assert.equal(req.url, '/chat?version=1');
    res.end(
      JSON.stringify({ choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: 'secret reply' } }] }),
    );
  });
  modelServer.listen(0, '127.0.0.1');
  await once(modelServer, 'listening');
  t.after(() => modelServer.close());
  const addr = modelServer.address();
  assert.ok(addr && typeof addr !== 'string');
  const baseUrl = 'http://127.0.0.1:' + addr.port;
  const room = { model: 'chosen', url: baseUrl + '/chat?version=1', headers: { Authorization: 'Bearer fixture' } };
  assert.equal(await rehearsal(home).checkModel(), 'unconfigured');
  assert.equal(await checkPublicModel({ ...room, url: baseUrl + '/redirect' }), 'unavailable');
  assert.deepEqual(probes, ['chosen']);
  probes.length = 0;
  const live = rehearsal(home, room);
  const security = createRequestSecurity();
  const server = await listenStandaloneServer({
    port: 0,
    routes: [],
    logger,
    liveOnly: true,
    security,
    rehearsal: live,
    liveActor: (id) => ({ id, assetRoot: 'main', animations: {} }) as LiveActor,
  });
  t.after(() => server.close());
  const base = 'http://127.0.0.1:' + server.port;
  const headers = { 'X-DSH-Pet-Token': security.token };
  for (const path of ['/standalone-ai/', '/standalone-ai/settings', '/replies/events', '/overlay']) {
    assert.equal((await fetch(base + path, { headers })).status, 404);
  }
  const res = await fetch(base + '/live/cue', { method: 'POST', headers, body: JSON.stringify({ type: 'start' }) });
  assert.deepEqual(await res.json(), { ok: true, type: 'start', pet: 'main', receivers: 0, model: 'ready' });
  assert.equal((await fetch(base + '/live/model-status')).status, 403);
  assert.deepEqual(await (await fetch(base + '/live/model-status', { headers })).json(), { model: 'ready' });
  assert.deepEqual(probes, ['chosen']);
  live.save({ pet: 'other', pets: ['other', 'main'] });
  assert.deepEqual(rehearsal(home).read(), { pet: 'other', pets: ['other', 'main'] });
});
