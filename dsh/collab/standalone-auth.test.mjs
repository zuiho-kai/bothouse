import test from 'node:test';
import assert from 'node:assert/strict';
import { rejection } from './standalone.mjs';

test('standalone browser requests require a signed-in owner', () => {
  for (const site of [undefined, 'none', 'same-origin']) {
    const req = { method: 'GET', url: '/collab/api/state', headers: { host: '127.0.0.1:9830' } };
    if (site !== undefined) req.headers['sec-fetch-site'] = site;
    assert.equal(rejection(req, 9830), 401);
  }
});
