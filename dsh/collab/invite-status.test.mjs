import { test } from 'node:test';
import assert from 'node:assert/strict';
import { PhoneRemote } from './remote-p2p.mjs';
import { PairHost, pairApiRoute } from './pairing.mjs';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

test('invitation preflight never installs; explicit preparation loads the dependency', async () => {
  const calls = [];
  let installed = false;
  const remote = { relay: 'http://relay.test', rtc: async options => {
    calls.push(options);
    if (options.install === false && !installed) throw new Error('missing');
    installed = true;
  }, inviteStatus: PhoneRemote.prototype.inviteStatus };
  const unavailable = await remote.inviteStatus();
  assert.equal(unavailable.available, false);
  assert.match(unavailable.error, /安装直连组件/);
  assert.equal(installed, false);
  assert.deepEqual(await remote.inviteStatus({ install: true }), { available: true });
  assert.deepEqual(await remote.inviteStatus(), { available: true });
  assert.deepEqual(calls, [{ install: false }, {}, { install: false }]);
});

test('preparation errors retain the installation failure and leave invitations unavailable', async () => {
  const remote = { relay: 'http://relay.test', rtc: async () => { throw new Error('download failed'); } };
  const result = await PhoneRemote.prototype.inviteStatus.call(remote, { install: true });
  assert.equal(result.available, false);
  assert.match(result.error, /download failed/);
});

test('owner API reports dependency readiness and prepares only on explicit POST', async () => {
  const calls = [];
  const remote = { inviteStatus: async options => {
    calls.push(options);
    return options?.install ? { available: true } : { available: false, code: 'no-rtc' };
  } };
  const invoke = async (method, path) => {
    const res = { writeHead(status) { this.status = status; }, end(body) { this.body = JSON.parse(body); } };
    await pairApiRoute({ method }, res, new URL(path, 'http://localhost'), { remote });
    return res;
  };
  assert.equal((await invoke('GET', '/collab/api/pair/invite')).body.available, false);
  assert.deepEqual(calls, [undefined]);
  assert.equal((await invoke('POST', '/collab/api/pair/invite/prepare')).body.available, true);
  assert.deepEqual(calls, [undefined, { install: true }]);
  const absent = { writeHead() {}, end(body) { this.body = JSON.parse(body); } };
  await pairApiRoute({ method: 'GET' }, absent, new URL('/collab/api/pair/invite', 'http://localhost'), {});
  assert.equal(absent.body.available, false);
});

test('Tailscale-only pairing produces a QR containing the address and current code', async () => {
  const host = new PairHost({ file: join(mkdtempSync(join(tmpdir(), 'pair-qr-')), 'devices.json') });
  const listener = { ensure: async () => '0.0.0.0:3082', any: () => true, port: 3082 };
  const res = { writeHead(status) { this.status = status; }, end(body) { this.body = JSON.parse(body); } };
  await pairApiRoute({ method: 'POST' }, res, new URL('/collab/api/pair/code', 'http://localhost'), {
    host, listener, lan: () => undefined, tailnet: async () => '100.64.0.8',
  });
  assert.equal(res.body.phone.url, 'http://100.64.0.8:3082/#c=' + res.body.code);
  assert.match(res.body.phone.qr, /^<svg /);
});
