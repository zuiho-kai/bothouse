import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { createStandaloneLogger } from './logger.ts';
import { rehearsal } from './rehearsal.ts';
import { createRequestSecurity } from './request-security.ts';
import { listenStandaloneServer } from './server.ts';
import type { LiveActor } from '../shared/live.ts';

test('rehearsal reports activity only between Start and Stop and restores saved IDs', async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'pet-rehearsal-'));
  mkdirSync(join(home, 'dsh-pet'));
  const logger = createStandaloneLogger();
  const live = rehearsal(home);
  assert.equal(live.active, false);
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
  assert.deepEqual(await res.json(), { ok: true, type: 'start', pet: 'main', receivers: 0 });
  assert.equal(live.active, true);
  const stop = await fetch(base + '/live/cue', { method: 'POST', headers, body: JSON.stringify({ type: 'stop' }) });
  assert.equal(stop.ok, true);
  assert.equal(live.active, false);
  live.save({ pet: 'other', pets: ['other', 'main'] });
  assert.deepEqual(rehearsal(home).read(), { pet: 'other', pets: ['other', 'main'] });
});
