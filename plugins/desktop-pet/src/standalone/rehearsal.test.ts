import assert from 'node:assert/strict';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { createStandaloneAi } from './ai-provider.ts';
import { createStandaloneLogger } from './logger.ts';
import { rehearsal } from './rehearsal.ts';
import { createRequestSecurity } from './request-security.ts';
import { listenStandaloneServer } from './server.ts';
import type { LiveActor } from '../shared/live.ts';

test('live Start probes only the selected local model and never returns its output or key', async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'pet-rehearsal-'));
  const logger = createStandaloneLogger();
  const probes: string[] = [];
  const ai = createStandaloneAi(home, logger, {
    fetch: async (_url, options) => {
      probes.push(JSON.parse(String(options?.body)).model);
      return new Response('not connected', { status: 401 });
    },
  });
  t.after(() => ai.dispose());
  const live = rehearsal(home, ai);
  assert.equal(await live.checkModel(), 'unconfigured');
  await ai.saveSettings({ baseUrl: 'https://example.test/v1', model: 'cloud', apiKey: 'fixture' });
  assert.equal(await live.checkModel(), 'not-local');
  assert.deepEqual(probes, []);
  await ai.saveSettings({ baseUrl: 'http://127.0.0.1:11434/v1', model: 'chosen', clearApiKey: true });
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
  assert.deepEqual(await res.json(), { ok: true, type: 'start', pet: 'main', receivers: 0, model: 'unavailable' });
  assert.equal((await fetch(base + '/live/model-status')).status, 403);
  assert.deepEqual(await (await fetch(base + '/live/model-status', { headers })).json(), { model: 'unavailable' });
  assert.deepEqual(probes, ['chosen']);
  live.save({ pet: 'other', pets: ['other', 'main'] });
  assert.deepEqual(rehearsal(home, ai).read(), { pet: 'other', pets: ['other', 'main'] });
});
