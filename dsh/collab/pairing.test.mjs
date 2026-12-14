// #131: number pairing between two DSH instances (pairing.mjs). Both sides run on loopback here,
// the same way docs/INSTANCE_SETUP.md simulates two devices on one machine.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, statSync } from 'node:fs';
import { createServer, request } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  ALIVE_EVERY_MS, CODE_TTL_MS, MAX_ATTEMPTS, UNTIL_GRACE_MS, tempDuration, PairClient, PairError, PairHost, PairListener, REMOTE_OWNER, hostHandler, isTailnetAddress,
  pairApiRoute, remoteProxyRoute, rewriteRemoteHTML, tailnetPeers, PAIR_COOKIE, isLANAddress, isOnLink, computerName, lanAddress, lanCandidates, lanName, phoneName,
} from './pairing.mjs';

const dir = () => mkdtempSync(join(tmpdir(), 'collab-pair-'));

test('tailnet address ranges', () => {
  assert.equal(isTailnetAddress('100.78.136.32'), true);
  assert.equal(isTailnetAddress('::ffff:100.95.83.14'), true);
  assert.equal(isTailnetAddress('fd7a:115c:a1e0::7f2c:8821'), true);
  assert.equal(isTailnetAddress('100.128.0.1'), false);
  assert.equal(isTailnetAddress('192.168.1.2'), false);
  assert.equal(isTailnetAddress('8.8.8.8'), false);
});

test('a number works once, and only before it expires', () => {
  let now = 1_000;
  const host = new PairHost({ file: join(dir(), 'd.json'), now: () => now });
  const { code } = host.newCode();
  assert.match(code, /^\d{6}$/);
  const { token, device } = host.claim({ code: code.slice(0, 3) + ' ' + code.slice(3), mode: 'temp', name: 'MacBook' });
  assert.equal(device.name, 'MacBook');
  assert.equal(host.verify(token).id, device.id);
  assert.throws(() => host.claim({ code, mode: 'temp', name: 'x' }), e => e instanceof PairError && e.code === 'no-code');

  const second = host.newCode();
  now += host.codeTtl;
  assert.throws(() => host.claim({ code: second.code, mode: 'temp', name: 'x' }), e => e.code === 'expired');
});

test('too many wrong numbers void the number', () => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const { code } = host.newCode();
  const wrong = String((Number(code) + 1) % 1_000_000).padStart(6, '0');
  for (let i = 1; i < MAX_ATTEMPTS; i++) assert.throws(() => host.claim({ code: wrong, mode: 'temp' }), e => e.code === 'wrong');
  assert.throws(() => host.claim({ code: wrong, mode: 'temp' }), e => e.code === 'locked');
  assert.throws(() => host.claim({ code, mode: 'temp' }), e => e.code === 'no-code');
});

test('codes last 5 minutes and allow 5 tries (user 11-04 16:58)', () => {
  assert.equal(CODE_TTL_MS, 5 * 60_000);
  assert.equal(MAX_ATTEMPTS, 5);
});

test('a temporary link lasts until someone disconnects unless a custom length is chosen', () => {
  let now = 0;
  const host = new PairHost({ file: join(dir(), 'd.json'), now: () => now });
  const until = host.claim({ code: host.newCode().code, mode: 'temp', name: 'U' });
  assert.equal(until.device.expires_at, null);
  // 3 days: no fixed upper limit any more.
  const long = host.claim({ code: host.newCode().code, mode: 'temp', name: 'L', duration_ms: 3 * 24 * 3600_000 });
  assert.equal(long.device.expires_at, 3 * 24 * 3600_000);
  const short = host.claim({ code: host.newCode().code, mode: 'temp', name: 'S', duration_ms: 30 * 60_000 });
  now += 30 * 60_000;
  assert.equal(host.verify(short.token), undefined);
  now += 365 * 24 * 3600_000;
  assert.equal(host.verify(until.token)?.name, 'U', 'untimed link never expires on its own');
  assert.equal(host.verify(long.token), undefined);
  assert.equal(host.revoke(until.device.id), true);
  assert.equal(host.verify(until.token), undefined);
  // A remembered link ignores any length.
  assert.equal(host.claim({ code: host.newCode().code, mode: 'remember', name: 'R', duration_ms: 60_000 }).device.expires_at, null);
  for (const bad of [0, -1, 1.5, 'abc', Number.MAX_VALUE]) {
    const { code } = host.newCode();
    assert.throws(() => host.claim({ code, mode: 'temp', duration_ms: bad }), e => e.code === 'mode', String(bad));
  }
  assert.equal(tempDuration('temp', '60000'), 60_000);
  assert.equal(tempDuration('temp', ''), null);
});

test('temporary devices end on time and are never written; remembered ones persist as a hash', () => {
  let now = 0;
  const file = join(dir(), 'd.json');
  const host = new PairHost({ file, now: () => now });
  const t = host.claim({ ...{ code: host.newCode().code }, mode: 'temp', name: 'A', duration_ms: 60_000 });
  const r = host.claim({ ...{ code: host.newCode().code }, mode: 'remember', name: 'B' });
  const saved = readFileSync(file, 'utf8');
  assert.ok(!saved.includes(r.token) && !saved.includes(t.token), 'credential not stored in clear');
  assert.ok(!saved.includes('"A"'), 'temporary device not stored');
  if (process.platform !== 'win32') assert.equal(statSync(file).mode & 0o777, 0o600); // no POSIX modes on Windows
  now += 60_000;
  assert.equal(host.verify(t.token), undefined);
  assert.equal(host.verify(r.token)?.name, 'B');
  const reloaded = new PairHost({ file, now: () => now });
  assert.deepEqual(reloaded.list().map(d => d.name), ['B']);
  assert.equal(reloaded.verify(r.token)?.name, 'B');
  assert.equal(reloaded.revoke(reloaded.list()[0].id), true);
  assert.equal(new PairHost({ file }).list().length, 0);
});

test('peers come from tailscale status', async () => {
  const status = { Peer: { a: { HostName: 'MacBook', TailscaleIPs: ['100.95.83.14', 'fd7a::1'], Online: true, OS: 'macOS' }, b: { HostName: 'phone', TailscaleIPs: ['100.91.6.91'], Online: false } } };
  const peers = await tailnetPeers(async () => JSON.stringify(status));
  assert.deepEqual(peers, [{ name: 'MacBook', ip: '100.95.83.14', online: true, os: 'macOS' }, { name: 'phone', ip: '100.91.6.91', online: false, os: '' }]);
});

test('tailscale printing a sentence instead of JSON becomes a readable tailnet error', async () => {
  // macOS app CLI with the app not running: exit 0, stdout is prose (seen 2026-11-07 on the devices page).
  const out = 'The Tailscale GUI failed to start: The operation couldn’t be completed. (Tailscale.CLIError error 3.)\n';
  await assert.rejects(tailnetPeers(async () => out), err => err instanceof PairError && err.code === 'tailnet' && /Tailscale/.test(err.message) && !/JSON|token/.test(err.message));
});

test('HTML rewrite sends absolute /collab/ URLs back through the proxy', () => {
  const mount = '/collab/remote/x';
  assert.equal(rewriteRemoteHTML(`<base href="/collab/panel/"><script>fetch('/collab/api/state');new EventSource(\`/collab/api/events\`)</script>`, mount),
    `<base href="/collab/remote/x/panel/"><script>fetch('/collab/remote/x/api/state');new EventSource(\`/collab/remote/x/api/events\`)</script>`);
  // desk and wiki galaxy build URLs as `${ROOT}/collab/...`; ROOT is '' under the proxy.
  assert.equal(rewriteRemoteHTML('api(`${ROOT}/collab/api/rooms/${id}/messages`)', mount), 'api(`${ROOT}/collab/remote/x/api/rooms/${id}/messages`)');
});

async function freePort() { const s = createServer(); const p = await listen(s); await new Promise(r => s.close(r)); return p; }
function listen(server) { return new Promise(r => server.listen(0, '127.0.0.1', () => r(server.address().port))); }
function get(port, path, { method = 'GET', body, headers = {} } = {}) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : JSON.stringify(body);
    const req = request({ host: '127.0.0.1', port, path, method, headers: payload ? { 'content-type': 'application/json', ...headers } : headers }, res => {
      let text = '';
      res.on('data', c => { text += c; });
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, text, json: (() => { try { return JSON.parse(text); } catch { return undefined; } })() }));
    });
    req.on('error', reject);
    req.end(payload);
  });
}

test('two instances: number → link → proxied pages and API → kick', async t => {
  // Host machine: its plugin route sees only owner requests from paired devices.
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const seen = [];
  const route = (req, res) => {
    seen.push({ path: req.url, owner: req[REMOTE_OWNER] === true, auth: req.headers.authorization !== undefined });
    if (req.url === '/collab') { res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }); return res.end(`<script>fetch('/collab/api/state')</script>`); }
    if (req.url === '/collab/api/state') { res.writeHead(200, { 'content-type': 'application/json' }); return res.end('{"rooms":[1]}'); }
    if (req.url === '/collab/api/events') { res.writeHead(200, { 'content-type': 'text/event-stream' }); return res.end('data: hi\n\n'); }
    res.writeHead(404); res.end();
  };
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port: await freePort(),
    handler: hostHandler({ host, name: 'mac-mini', route, allowLoopback: true, whois: async () => undefined }) });
  t.after(() => listener.close());

  // Controller machine: its own DSH routes (owner already signed in).
  const client = new PairClient({ file: join(dir(), 'l.json'), port: listener.port, name: 'macbook' });
  const ctl = createServer((req, res) => {
    const url = new URL(req.url, 'http://x');
    return pairApiRoute(req, res, url, { host: new PairHost({ file: join(dir(), 'h2.json') }), client, listener: { ensure: async () => '', settle: async () => {}, bound: null },
      peers: async () => [{ name: 'mac-mini', ip: '127.0.0.1', online: true, os: 'macOS' }] })
      ?? remoteProxyRoute(req, res, url, { client })
      ?? (res.writeHead(404), res.end());
  });
  const ctlPort = await listen(ctl);
  t.after(() => ctl.close());

  // The host listens only after a number is asked for.
  assert.equal((await get(listener.port, '/collab/pair/hello').catch(() => ({ status: 0 }))).status, 0);
  const hostApi = createServer((req, res) => pairApiRoute(req, res, new URL(req.url, 'http://x'), { host, client: new PairClient({ file: join(dir(), 'l2.json') }), listener }));
  const hostApiPort = await listen(hostApi);
  t.after(() => hostApi.close());
  const issued = (await get(hostApiPort, '/collab/api/pair/code', { method: 'POST' })).json;
  assert.match(issued.code, /^\d{6}$/);

  const peers = (await get(ctlPort, '/collab/api/remote/peers')).json.peers;
  assert.equal(peers[0].waiting, true);

  const bad = await get(ctlPort, '/collab/api/remote/links', { method: 'POST', body: { host: '127.0.0.1', code: '000000' === issued.code ? '111111' : '000000', mode: 'remember' } });
  assert.equal(bad.status, 403);
  assert.match(bad.json.error, /还能再试/);

  const ok = await get(ctlPort, '/collab/api/remote/links', { method: 'POST', body: { host: '127.0.0.1', code: issued.code, mode: 'remember' } });
  assert.equal(ok.status, 200, ok.text);
  const link = ok.json.link;
  assert.equal(link.mode, 'remember');
  assert.equal('token' in link, false, 'credential never reaches the browser');
  assert.equal((await get(hostApiPort, '/collab/api/pair/devices')).json.devices[0].name, 'macbook');

  const page = await get(ctlPort, `/collab/remote/${link.id}/`);
  assert.equal(page.status, 200);
  assert.ok(page.text.includes(`/collab/remote/${link.id}/api/state`));
  const state = await get(ctlPort, `/collab/remote/${link.id}/api/state`);
  assert.deepEqual(state.json, { rooms: [1] });
  // #2404: the React page asks 'collab/api/state' against <base> = the mount.
  assert.deepEqual((await get(ctlPort, `/collab/remote/${link.id}/collab/api/state`)).json, { rooms: [1] });
  const events = await get(ctlPort, `/collab/remote/${link.id}/api/events`);
  assert.equal(events.text, 'data: hi\n\n');
  assert.ok(seen.every(s => s.owner && s.auth));

  // Pairing management cannot be driven from the other machine.
  const token = JSON.parse(readFileSync(client.file, 'utf8')).links[0].token;
  assert.equal((await get(listener.port, '/collab/api/pair/devices', { headers: { authorization: `Bearer ${token}` } })).status, 403);
  // No credential, no access.
  assert.equal((await get(listener.port, '/collab/api/state')).status, 401);

  // Kick on the host: the listener stays up for one question so the controller can tell a kick
  // from a host that is merely off (an idle listener is closed by the 60 s sweep, not here).
  const devId = (await get(hostApiPort, '/collab/api/pair/devices')).json.devices[0].id;
  assert.equal((await get(hostApiPort, `/collab/api/pair/devices/${devId}`, { method: 'DELETE' })).status, 200);
  assert.notEqual(listener.server, undefined, 'still serving the whoami that says "revoked"');
  const gone = await get(ctlPort, `/collab/remote/${link.id}/api/state`);
  assert.equal(gone.status, 401);
  assert.match(gone.json.error, /重新配对/);
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links, []);
  // The sweep right after the kick must not close the port: a late look at the list still needs
  // the whoami answer, or the link comes back as a 502 that never clears.
  await listener.settle();
  assert.notEqual(listener.server, undefined, 'a fresh kick keeps the listener for its grace');
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links, []);
});

test('the listener closes once the kick is old enough to be indistinguishable from off', async t => {
  let now = 1_000;
  const host = new PairHost({ file: join(dir(), 'd.json'), now: () => now });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'h', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true }) });
  t.after(() => listener.close());
  const { device } = host.claim({ code: host.newCode().code, mode: 'remember', name: 'old' });
  await listener.ensure();
  host.revoke(device.id);
  await listener.settle();
  assert.notEqual(listener.server, undefined, 'still inside the grace');
  now += host.codeTtl;
  await listener.settle();
  assert.equal(listener.server, undefined, 'grace over: nothing left to serve');
});

test('disconnect from the controller drops the device on the host too', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'h', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true }) });
  t.after(() => listener.close());
  await listener.ensure();
  const client = new PairClient({ file: join(dir(), 'l.json'), port, name: 'c' });
  const link = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'temp' });
  assert.equal(host.list().length, 1);
  assert.equal(link.expires_at, null, 'default temporary link: until disconnected');
  assert.equal(host.list()[0].expires_at, null);
  assert.equal(await client.disconnect(link.id), true);
  assert.equal(host.list().length, 0);
  // A custom length chosen on the controller reaches the host.
  const before = Date.now();
  const timed = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'temp', duration_ms: 2 * 3600_000 });
  const exp = host.list()[0].expires_at;
  assert.ok(exp >= before + 2 * 3600_000 && exp <= Date.now() + 2 * 3600_000);
  assert.equal(timed.expires_at, exp);
});

test('「直到我断开」: a refresh within the heartbeat grace keeps the link; a closed window ends it (user 11-04 17:34)', async t => {
  assert.ok(UNTIL_GRACE_MS > 2 * ALIVE_EVERY_MS, 'grace outlasts more than one missed beat');
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'h', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true }) });
  t.after(() => listener.close());
  await listener.ensure();
  let now = Date.now();
  const client = new PairClient({ file: join(dir(), 'l.json'), port, name: 'c', now: () => now });
  const until = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'temp' });
  const timed = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'temp', duration_ms: 3600_000 });
  const kept = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'remember' });
  assert.equal(host.list().length, 3);
  // Refresh: the page is gone for a few seconds, then beats again.
  now += UNTIL_GRACE_MS - 1;
  assert.deepEqual(await client.sweep(), []);
  client.alive();
  now += UNTIL_GRACE_MS - 1;
  assert.deepEqual(await client.sweep(), [], 'beat came back: still connected');
  assert.equal(client.list().length, 3);
  // Window closed: no beat for the whole grace → only the until-disconnect link ends, on both sides.
  now += 1;
  assert.deepEqual(await client.sweep(), [until.id]);
  assert.deepEqual(client.list().map(l => l.id).sort(), [timed.id, kept.id].sort());
  assert.equal(host.list().length, 2);
  assert.ok(!host.list().some(d => d.mode === 'temp' && d.expires_at === null));
});

test('POST /collab/api/remote/alive keeps until-disconnect links', async () => {
  let now = 0;
  const client = new PairClient({ file: join(dir(), 'l.json'), now: () => now });
  client.links.set('x', { id: 'x', name: 'n', host: '127.0.0.1', port: 1, token: 't', mode: 'temp', created_at: 0, expires_at: null, alive_at: 0 });
  now = UNTIL_GRACE_MS + 5;
  const res = { status: 0, writeHead(c) { this.status = c; }, setHeader() {}, end() {} };
  await pairApiRoute({ method: 'POST', headers: {} }, res, new URL('http://x/collab/api/remote/alive'), { host: new PairHost({ file: join(dir(), 'd.json') }), client, listener: {} });
  assert.equal(res.status, 200);
  assert.deepEqual(await client.sweep(), []);
});

test('the host listener refuses addresses outside the tailnet', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const server = createServer(hostHandler({ host, name: 'h', route: () => {} }));
  const port = await listen(server);
  t.after(() => server.close());
  assert.equal((await get(port, '/collab/pair/hello')).status, 403);
});

test('kicking a device ends the event stream it already holds; other devices keep theirs (review 6628171209)', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  // Like plugin.mjs events(): an open text/event-stream that pushes until the response closes.
  const pushers = new Set();
  const route = (req, res) => {
    if (req.url !== '/collab/api/events') { res.writeHead(404); return res.end(); }
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    res.write(': connected\n\n');
    const push = data => res.write(`data: ${data}\n\n`);
    pushers.add(push);
    res.on('close', () => pushers.delete(push));
  };
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port: await freePort(),
    handler: hostHandler({ host, name: 'mac-mini', route, allowLoopback: true, whois: async () => undefined }) });
  t.after(() => listener.close());
  const pair = name => host.claim({ code: host.newCode().code, mode: 'remember', name });
  const a = pair('A');
  const b = pair('B');
  await listener.ensure();

  const open = token => new Promise((resolve, reject) => {
    const req = request({ host: '127.0.0.1', port: listener.port, path: '/collab/api/events', headers: { authorization: `Bearer ${token}` } }, res => {
      const s = { status: res.statusCode, text: '', closed: false };
      res.on('data', c => { s.text += c; });
      res.on('close', () => { s.closed = true; });
      res.on('error', () => { s.closed = true; });
      resolve(s);
    });
    req.on('error', reject);
    req.end();
  });
  const until = async (cond, ms = 2000) => { const end = Date.now() + ms; while (!cond() && Date.now() < end) await new Promise(r => setTimeout(r, 10)); };

  const sa = await open(a.token);
  const sb = await open(b.token);
  assert.equal(sa.status, 200);
  assert.equal(sb.status, 200);
  await until(() => pushers.size === 2);
  for (const p of pushers) p('before');
  await until(() => sa.text.includes('before') && sb.text.includes('before'));
  assert.ok(sa.text.includes('data: before'));

  assert.equal(host.revoke(a.device.id), true);
  await until(() => sa.closed);
  assert.equal(sa.closed, true, 'kicked device stream must close at once');
  for (const p of pushers) p('after');
  await until(() => sb.text.includes('after'));
  assert.ok(!sa.text.includes('after'), 'kicked device must not get later events');
  assert.ok(sb.text.includes('data: after'), 'the other device keeps its stream');
  assert.equal(sb.closed, false);
  // And its next request is refused.
  const again = await get(listener.port, '/collab/api/events', { headers: { authorization: `Bearer ${a.token}` } });
  assert.equal(again.status, 401);
  assert.equal(again.headers['x-collab-pair'], 'revoked');
});

test('a kicked device leaves 「我连着的电脑」 without that link being opened first', async t => {
  // Host side, listening on loopback: one live number, two devices paired.
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'mac-mini', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true, whois: async () => undefined }) });
  t.after(() => listener.close());
  const client = new PairClient({ file: join(dir(), 'l.json'), port, name: 'macbook' });
  const ctl = createServer((req, res) => {
    const url = new URL(req.url, 'http://x');
    return pairApiRoute(req, res, url, { host: new PairHost({ file: join(dir(), 'h2.json') }), client,
      listener: { ensure: async () => '', settle: async () => {}, bound: null }, peers: async () => [] })
      ?? (res.writeHead(404), res.end());
  });
  const ctlPort = await listen(ctl);
  t.after(() => ctl.close());

  await listener.ensure();
  const kicked = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'remember', name: 'old' });
  const oldId = host.list()[0].id;
  const kept = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'remember', name: 'kept' });
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links.map(l => l.name).sort(), ['kept', 'old']);

  // Kicked on the host while the listener keeps running for the other device: no page of the
  // kicked one is opened from now on.
  assert.equal(host.revoke(oldId), true); // what 「踢掉」 on the host does
  const listed = (await get(ctlPort, '/collab/api/remote/links')).json.links;
  assert.deepEqual(listed.map(l => l.name), ['kept'], 'kicked machine is gone from the list');
  assert.ok(listed.every(l => l.id !== kicked.id));
  assert.equal(JSON.parse(readFileSync(client.file, 'utf8')).links.some(l => l.id === kicked.id), false, 'and not written back');

  // A host that is simply off is not a kick: its link stays.
  await listener.close();
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links.map(l => l.name), ['kept']);
  assert.equal(kept.id, listed[0].id);
});

test('opening a link to a host that is off says so instead of hanging', async t => {
  // The one case a controller cannot tell apart from a kick: no answer at all. The page must say the
  // machine is unreachable (502) rather than spin or pretend the page loaded.
  const file = join(dir(), 'l.json');
  const client = new PairClient({ file, port: await freePort(), request: async () => ({ status: 200, body: { token: 't', host_name: 'own' } }) });
  const link = await client.connect({ host: '127.0.0.1', code: '123456', mode: 'remember', name: 'off' });
  const ctl = createServer((req, res) => remoteProxyRoute(req, res, new URL(req.url, 'http://x'), { client }) ?? (res.writeHead(404), res.end()));
  const ctlPort = await listen(ctl);
  t.after(() => ctl.close());
  const gone = await get(ctlPort, `/collab/remote/${link.id}/api/state`);
  assert.equal(gone.status, 502);
  assert.match(gone.json.error, /连不上/);
  assert.equal(client.list().length, 1, 'unreachable is not the same as revoked');
});

test('the last device kicked on the host clears 「我连着的电脑」 at once', async t => {
  // The common case: one machine has ever paired. Kicking it must not close the listener before the
  // controller can ask, or the kick reads as "host is off" and the link stays forever.
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'mac-mini', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true, whois: async () => undefined }) });
  t.after(() => listener.close());
  const client = new PairClient({ file: join(dir(), 'l.json'), port, name: 'macbook' });
  const ctl = createServer((req, res) => {
    const url = new URL(req.url, 'http://x');
    return pairApiRoute(req, res, url, { host, client, listener, peers: async () => [] })
      ?? (res.writeHead(404), res.end());
  });
  const ctlPort = await listen(ctl);
  t.after(() => ctl.close());

  await listener.ensure();
  const link = await client.connect({ host: '127.0.0.1', code: host.newCode().code, mode: 'remember', name: 'old' });
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links.map(l => l.name), ['old']);

  // 「踢掉」 through the real owner route, which must not stop serving before the controller asks.
  const dev = host.list()[0].id;
  assert.equal((await get(ctlPort, `/collab/api/pair/devices/${dev}`, { method: 'DELETE' })).status, 200);
  assert.deepEqual((await get(ctlPort, '/collab/api/remote/links')).json.links, [], 'kicked machine is gone from the list');
  assert.equal(JSON.parse(readFileSync(client.file, 'utf8')).links.some(l => l.id === link.id), false, 'and not written back');
});

test('a host that cannot be asked keeps its link (off is not kicked)', async t => {
  const file = join(dir(), 'l.json');
  let claim = 0;
  const client = new PairClient({ file, now: () => 0, request: async ({ path }) => {
    if (path === '/collab/pair/claim') { claim += 1; return { status: 200, body: { token: `t${claim}`, host_name: 'mini' } }; }
    throw new Error('timeout'); // the host is off or its port is closed
  } });
  const link = await client.connect({ host: '127.0.0.1', code: '123456', mode: 'remember', name: 'off' });
  assert.deepEqual(await client.refresh(), []);
  assert.deepEqual(client.list().map(l => l.name), ['off'], 'an unreachable host is not treated as a kick');
  assert.equal(JSON.parse(readFileSync(file, 'utf8')).links.some(l => l.id === link.id), true);
});

test('refreshes that overlap share one round of questions', async t => {
  // devices.html asks on open, after connecting and after disconnecting; one round is enough, and a
  // machine that is off must not be waited on twice for the same page action.
  const file = join(dir(), 'l.json');
  let asked = 0;
  const client = new PairClient({ file, now: () => 0, request: async ({ path }) => {
    if (path === '/collab/pair/claim') return { status: 200, body: { token: 't', host_name: 'mini' } };
    asked += 1;
    await new Promise(r => setTimeout(r, 30));
    return { status: 200, body: { ok: true } };
  } });
  await client.connect({ host: '127.0.0.1', code: '123456', mode: 'remember', name: 'mini' });
  const [a, b] = await Promise.all([client.refresh(), client.refresh()]);
  assert.deepEqual(a, []);
  assert.deepEqual(b, []);
  assert.equal(asked, 1, 'the two calls shared one whoami');
});

test('pair/whoami answers the device itself and refuses a revoked credential', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const port = await freePort();
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port,
    handler: hostHandler({ host, name: 'mac-mini', route: (q, s) => { s.writeHead(200); s.end(); }, allowLoopback: true, whois: async () => undefined }) });
  t.after(() => listener.close());
  await listener.ensure();
  const { token, device } = host.claim({ code: host.newCode().code, mode: 'remember', name: 'macbook' });
  const ok = await get(port, '/collab/pair/whoami', { headers: { authorization: `Bearer ${token}` } });
  assert.equal(ok.status, 200);
  assert.equal(ok.json.device.id, device.id);
  assert.equal(ok.json.host_name, 'mac-mini');
  host.revoke(device.id);
  const gone = await get(port, '/collab/pair/whoami', { headers: { authorization: `Bearer ${token}` } });
  assert.equal(gone.status, 401);
  assert.equal(gone.json.code, 'revoked');
  assert.equal(gone.headers['x-collab-pair'], 'revoked');
});

// #1327: a phone in the tailnet pairs in its browser with the same number and keeps a cookie.
test('phone browser: number page → wrong-number count → cookie → pages and events → kick ends it', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const route = (req, res) => {
    if (req.url === '/collab') { res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }); return res.end('<html><body><p>频道</p></body></html>'); }
    if (req.url === '/collab/api/state') { res.writeHead(200, { 'content-type': 'application/json' }); return res.end('{"rooms":[1]}'); }
    if (req.url === '/collab/api/events') { res.writeHead(200, { 'content-type': 'text/event-stream' }); return res.write(': connected\n\n'); }
    res.writeHead(404); res.end();
  };
  const listener = new PairListener({ host, address: async () => '127.0.0.1', port: await freePort(),
    handler: hostHandler({ host, name: 'mac-studio', route, allowLoopback: true, whois: async () => 'galaxy-s25-ultra' }) });
  t.after(() => listener.close());
  const { code } = host.newCode();
  await listener.ensure();
  const port = listener.port;
  const html = { accept: 'text/html' };

  // The number page, and pages without a cookie lead back to it.
  const page = await get(port, '/', { headers: html });
  assert.equal(page.status, 200);
  assert.match(page.text, /inputmode="numeric"/);
  assert.equal((await get(port, '/collab', { headers: html })).headers.location, '/');
  assert.equal((await get(port, '/collab/api/state')).status, 401);

  // Wrong numbers count down, same rule as between computers.
  const wrong = code === '000000' ? '111111' : '000000';
  const bad = await get(port, '/collab/pair/browser', { method: 'POST', body: { code: wrong } });
  assert.equal(bad.status, 403);
  assert.match(bad.json.error, new RegExp(`还能再试 ${MAX_ATTEMPTS - 1} 次`));
  assert.equal(bad.headers['set-cookie'], undefined);

  const ok = await get(port, '/collab/pair/browser', { method: 'POST', body: { code } });
  assert.equal(ok.status, 200, ok.text);
  const cookie = ok.headers['set-cookie'][0];
  assert.match(cookie, new RegExp(`^${PAIR_COOKIE}=`));
  assert.match(cookie, /HttpOnly/);
  assert.match(cookie, /SameSite=Strict/);
  assert.doesNotMatch(cookie, /Secure/);
  assert.doesNotMatch(cookie, /Max-Age/, 'temporary: browser-session cookie');
  const jar = { cookie: cookie.split(';')[0] };

  // The phone shows up as one device (whois names tailnet peers only; this test runs on loopback).
  const [dev] = host.list();
  assert.equal(host.list().length, 1);
  assert.equal(dev.name, '手机浏览器');
  assert.equal(dev.kind, 'browser');

  assert.equal((await get(port, '/', { headers: { ...html, ...jar } })).headers.location, '/collab');
  const channel = await get(port, '/collab', { headers: { ...html, ...jar } });
  assert.equal(channel.status, 200);
  assert.match(channel.text, /<p>频道<\/p><script>.*pair\/whoami.*<\/script><\/body>/s, 'kick watcher added before </body>');
  assert.deepEqual((await get(port, '/collab/api/state', { headers: jar })).json, { rooms: [1] });
  assert.equal((await get(port, '/collab/pair/whoami', { headers: jar })).status, 200);
  // Pairing management stays on the host even with the cookie; a foreign origin cannot write.
  assert.equal((await get(port, '/collab/api/pair/devices', { headers: jar })).status, 403);
  assert.equal((await get(port, '/collab/api/rooms/1/messages', { method: 'POST', body: {}, headers: { ...jar, origin: 'http://evil.example' } })).status, 403);

  // An open event stream ends the moment the phone is kicked; then 401 and the page says why.
  const stream = await new Promise((resolve, reject) => {
    const req = request({ host: '127.0.0.1', port, path: '/collab/api/events', headers: jar }, res => {
      const s = { status: res.statusCode, closed: false };
      res.on('data', () => {});
      res.on('close', () => { s.closed = true; });
      res.on('error', () => { s.closed = true; });
      resolve(s);
    });
    req.on('error', reject);
    req.end();
  });
  assert.equal(stream.status, 200);
  assert.equal(host.revoke(dev.id), true);
  const end = Date.now() + 2000;
  while (!stream.closed && Date.now() < end) await new Promise(r => setTimeout(r, 10));
  assert.equal(stream.closed, true);
  assert.equal((await get(port, '/collab/api/state', { headers: jar })).status, 401);
  assert.equal((await get(port, '/collab/pair/whoami', { headers: jar })).status, 401);
  const after = await get(port, '/', { headers: { ...html, ...jar } });
  assert.match(after.text, /已被那台电脑断开/);
  assert.match(after.headers['set-cookie'][0], /Max-Age=0/);
});

test('phone browser: 5 wrong numbers void it; 「记住这台手机」 keeps the cookie and survives a restart', async t => {
  const file = join(dir(), 'd.json');
  const host = new PairHost({ file });
  const handler = hostHandler({ host, name: 'h', route: (req, res) => { res.writeHead(200); res.end('ok'); }, allowLoopback: true, whois: async () => undefined });
  const server = createServer(handler);
  const port = await listen(server);
  t.after(() => server.close());
  let { code } = host.newCode();
  const wrong = code === '000000' ? '111111' : '000000';
  for (let i = 1; i < MAX_ATTEMPTS; i++) assert.equal((await get(port, '/collab/pair/browser', { method: 'POST', body: { code: wrong } })).status, 403);
  const locked = await get(port, '/collab/pair/browser', { method: 'POST', body: { code: wrong } });
  assert.equal(locked.status, 429);
  assert.equal((await get(port, '/collab/pair/browser', { method: 'POST', body: { code } })).status, 410, 'the voided number no longer works');

  ({ code } = host.newCode());
  const ok = await get(port, '/collab/pair/browser', { method: 'POST', body: { code, remember: true } });
  assert.match(ok.headers['set-cookie'][0], /Max-Age=\d+/);
  assert.equal(ok.json.device.name, '手机浏览器');
  const jar = { cookie: ok.headers['set-cookie'][0].split(';')[0] };
  // A restarted host still knows the remembered phone.
  const again = new PairHost({ file });
  const s2 = createServer(hostHandler({ host: again, name: 'h', route: (req, res) => { res.writeHead(200); res.end('ok'); }, allowLoopback: true }));
  const p2 = await listen(s2);
  t.after(() => s2.close());
  assert.equal((await get(p2, '/collab/x', { headers: jar })).status, 200);
  assert.equal(again.list()[0].kind, 'browser');
});

test('phone browser: addresses outside the tailnet get 403, cookie or not', async t => {
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const server = createServer(hostHandler({ host, name: 'h', route: () => {} }));
  const port = await listen(server);
  t.after(() => server.close());
  const { token } = host.claim({ code: host.newCode().code, mode: 'remember', kind: 'browser' });
  host.newCode();
  assert.equal((await get(port, '/', { headers: { accept: 'text/html' } })).status, 403);
  assert.equal((await get(port, '/collab/pair/browser', { method: 'POST', body: { code: '123456' } })).status, 403);
  assert.equal((await get(port, '/collab', { headers: { cookie: `${PAIR_COOKIE}=${token}` } })).status, 403);
});

// ---- #2183: a phone on the same Wi-Fi, no Tailscale ----

test('home-network addresses count as LAN; public and tailnet ones do not', () => {
  for (const a of ['192.168.31.111', '::ffff:10.0.0.5', '172.16.0.1', '172.31.255.1', 'fe80::1c2b:3a', 'fd12:3456::1']) assert.equal(isLANAddress(a), true, a);
  for (const a of ['8.8.8.8', '172.32.0.1', '100.78.136.32', '127.0.0.1', '2001:db8::1']) assert.equal(isLANAddress(a), false, a);
  assert.equal(lanAddress({ lo0: [{ address: '127.0.0.1', family: 'IPv4', internal: true }], utun: [{ address: '100.92.234.51', family: 'IPv4', internal: false }], en0: [{ address: '192.168.31.111', family: 'IPv4', internal: false }] }), '192.168.31.111');
  assert.equal(lanAddress({ en0: [{ address: '8.8.8.8', family: 'IPv4', internal: false }] }), undefined);
  assert.equal(lanName({ platform: 'darwin', run: () => 'zuihodeMac-Studio\n' }), 'zuihodeMac-Studio.local');
  assert.equal(lanName({ platform: 'win32', host: 'DESKTOP-AB12.lan' }), 'DESKTOP-AB12.local');
  assert.equal(phoneName('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)'), 'iPhone');
  assert.equal(phoneName('Mozilla/5.0 (Linux; Android 15; SM-S938B Build/AP3A) Chrome/131'), '安卓手机 SM-S938B');
  assert.equal(phoneName('Mozilla/5.0 (Linux; Android 10; K) Chrome/131'), '安卓手机');
  assert.equal(computerName({ platform: 'darwin', run: () => 'zuiho的Mac Studio\n' }), 'zuiho的Mac Studio');
  assert.equal(computerName({ platform: 'linux', host: 'box.tail5b89bb.ts.net' }), 'box');
});

test('a phone on a home network with global IPv6 is on-link; the same prefix from elsewhere is not', () => {
  const ifaces = { en0: [
    { address: '2409:8a55:2e50:5350::8c8', family: 'IPv6', internal: false, cidr: '2409:8a55:2e50:5350::8c8/64' },
    { address: '192.168.31.111', family: 'IPv4', internal: false, cidr: '192.168.31.111/24' },
  ], lo0: [{ address: '::1', family: 'IPv6', internal: true, cidr: '::1/128' }] };
  assert.equal(isOnLink('2409:8a55:2e50:5350:78:b2bc:1852:6f1c', ifaces), true);
  assert.equal(isOnLink('2409:8a55:2e50:5351::1', ifaces), false);
  assert.equal(isOnLink('::ffff:192.168.31.40', ifaces), true);
  assert.equal(isOnLink('192.168.32.40', ifaces), false);
  assert.equal(isOnLink('::1', ifaces), false);
  assert.equal(isOnLink('not an ip', ifaces), false);
});

test('#3061 PairClient claims under the computer name, not the raw hostname', () => {
  assert.equal(new PairClient({ file: '/nonexistent/pair-links.json' }).name, computerName());
  assert.equal(new PairClient({ file: '/nonexistent/pair-links.json', name: 'macbook' }).name, 'macbook');
});

test('LAN phone: QR opens the page; #2902 the number, cookie and credential are refused in plain http on the Wi-Fi', async t => {
  const ip = lanAddress();
  if (ip === undefined) return t.skip('no private IPv4 on this machine');
  const host = new PairHost({ file: join(dir(), 'd.json') });
  const lan = () => ({ ip, name: 'box.local', port: listener.port, id: 'run-1' });
  const listener = new PairListener({ host, port: 0, handler: hostHandler({ host, name: 'box', lan, route: (req, res) => {
    if (req.url === '/collab/api/events') { res.writeHead(200, { 'content-type': 'text/event-stream' }); res.write('data: hi\n\n'); return; }
    res.writeHead(200, { 'content-type': 'text/html' }); res.end('<body>channel</body>');
  } }) });
  // port 0 → ask the OS; the listener reports what it bound.
  await listener.ensure();
  listener.port = Number(listener.server.address().port);
  t.after(() => listener.close());
  assert.equal(listener.any(), true, 'binds every interface by default');
  const api = (method, path) => new Promise(resolve => {
    const res = { headers: {}, writeHead(s, h) { this.status = s; Object.assign(this.headers, h); }, end(b) { this.body = JSON.parse(b); resolve(this); }, setHeader() {} };
    pairApiRoute({ method, headers: {} }, res, new URL(path, 'http://x'), { host, client: {}, listener, lan, tailnet: async () => { throw new Error('no tailscale'); } });
  });
  const made = await api('POST', '/collab/api/pair/code');
  assert.equal(made.body.phone.url, `http://${ip}:${listener.port}/#c=${made.body.code}`);
  assert.match(made.body.phone.qr, /^<svg /);
  assert.equal(made.body.listening, null);
  const at = (path, opts = {}) => new Promise((resolve, reject) => {
    const payload = opts.body === undefined ? undefined : JSON.stringify(opts.body);
    const req = request({ host: ip, port: listener.port, path, method: opts.method ?? 'GET', headers: { ...(payload ? { 'content-type': 'application/json' } : {}), ...opts.headers } }, res => {
      let text = ''; res.on('data', c => { text += c; if (opts.first) { res.destroy(); resolve({ status: res.statusCode, text }); } });
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, text }));
    });
    req.on('error', reject); req.end(payload);
  });
  const hello = await at('/collab/pair/hello');
  assert.equal(hello.headers['access-control-allow-origin'], '*');
  assert.equal(JSON.parse(hello.text).id, 'run-1');
  const page = await at('/', { headers: { accept: 'text/html' } });
  assert.equal(page.status, 200);
  assert.match(page.text, /"name":"box.local"/);
  // #2902: pairing and everything behind it go inside the encrypted channel (lan-pair-2902.test.mjs); in plain http only refusals.
  const paired = await at('/collab/pair/browser', { method: 'POST', body: { code: made.body.code, remember: true } });
  assert.equal(paired.status, 403, paired.text);
  assert.equal(JSON.parse(paired.text).code, 'insecure');
  assert.equal(paired.headers['set-cookie'], undefined);
  assert.equal(host.list().length, 0);
  assert.equal(host.codeLive(), true, 'a refused plain request does not use up the number');
  const { token } = host.claim({ code: made.body.code, mode: 'remember', name: 'p', kind: 'browser' });
  for (const headers of [{ cookie: `dsh_pair=${token}`, accept: 'text/html' }, { authorization: `Bearer ${token}` }]) {
    const r = await at('/collab', { headers });
    assert.equal(r.status, 403, JSON.stringify(headers));
    assert.doesNotMatch(r.text, /channel/);
  }
  // An old cookie at the page: cleared, and the page says why (pair once more).
  const stale = await at('/', { headers: { cookie: `dsh_pair=${token}`, accept: 'text/html' } });
  assert.match(String(stale.headers['set-cookie']), /dsh_pair=;.*Max-Age=0/);
});

// ---- #2899: another computer on the same Wi-Fi, no Tailscale ----

const HOME_NET = { en0: [{ family: 'IPv4', address: '192.168.31.111', cidr: '192.168.31.111/24', internal: false }],
  utun4: [{ family: 'IPv4', address: '100.92.234.51', cidr: '100.92.234.51/32', internal: false }],
  docker0: [{ family: 'IPv4', address: '172.17.0.1', cidr: '172.17.0.1/16', internal: false }],
  lo0: [{ family: 'IPv4', address: '127.0.0.1', cidr: '127.0.0.1/8', internal: true }] };

test('same Wi-Fi candidates: own /24 only, without this machine, tunnels or containers', () => {
  const ips = lanCandidates(HOME_NET);
  assert.equal(ips.length, 253);
  assert.ok(ips.includes('192.168.31.177') && !ips.includes('192.168.31.111'));
  assert.ok(ips.every(a => a.startsWith('192.168.31.')));
  assert.equal(lanCandidates({ en0: [{ family: 'IPv4', address: '10.1.2.3', cidr: '10.1.2.3/8', internal: false }] }).length, 253, 'a wide subnet is not scanned whole');
  assert.deepEqual(lanCandidates({ en0: [{ family: 'IPv4', address: '8.8.8.9', cidr: '8.8.8.9/24', internal: false }] }), []);
});

function fakeRes() {
  const out = {};
  return { out, writeHead(status) { out.status = status; }, end(body) { out.json = JSON.parse(body); }, setHeader() {}, on() {} };
}

test('no Tailscale: the computer on the same Wi-Fi is listed; one reachable both ways shows once', async () => {
  const hellos = { '192.168.31.177': { app: 'dsh-collab', id: 'nas', name: 'NAS', waiting: true }, '192.168.31.5': { app: 'dsh-collab', id: 'self', name: '我' },
    '192.168.31.6': { app: 'dsh-collab', id: 'mini', name: 'mini' }, '100.64.0.6': { app: 'dsh-collab', id: 'mini', name: 'mini' } };
  const client = new PairClient({ file: '/nonexistent/pair-links.json', request: async ({ host }) => { if (!hellos[host]) throw new Error('off'); return { status: 200, body: hellos[host] }; } });
  const ask = async peers => {
    const res = fakeRes();
    await pairApiRoute({ method: 'GET', headers: {} }, res, new URL('http://x/collab/api/remote/peers'), { client, peers, lan: () => ({ id: 'self' }), near: () => lanCandidates(HOME_NET) });
    return res.out;
  };
  const without = await ask(async () => { throw new PairError('tailnet', '找不到 Tailscale'); });
  assert.equal(without.status, 200);
  assert.deepEqual(without.json.peers.map(p => [p.ip, p.via, p.waiting]), [['192.168.31.177', 'lan', true], ['192.168.31.6', 'lan', false]]);
  const both = await ask(async () => [{ name: 'mini', ip: '100.64.0.6', online: true, os: 'macOS' }]);
  assert.deepEqual(both.json.peers.map(p => [p.ip, p.via]), [['192.168.31.177', 'lan'], ['100.64.0.6', 'tailnet']]);
});

test('#2902 a computer already connected is not listed again under 已发现; another one on its old address is', async () => {
  const hellos = { '192.168.31.177': { app: 'dsh-collab', id: 'nas', name: 'NAS', hostId: 'K-nas' }, '192.168.31.6': { app: 'dsh-collab', id: 'mini', name: 'mini', hostId: 'K-other' },
    '192.168.31.7': { app: 'dsh-collab', id: 'pi', name: 'pi' }, '100.64.0.8': { app: 'dsh-collab', id: 'ts', name: 'ts' } };
  const client = new PairClient({ file: '/nonexistent/pair-links.json', request: async ({ host }) => { if (!hellos[host]) throw new Error('off'); return { status: 200, body: hellos[host] }; } });
  const link = (id, host, extra) => client.links.set(id, { id, name: id, host, port: 3082, token: 't', mode: 'remember', expires_at: null, created_at: 1, ...extra });
  link('nas', '192.168.31.50', { hostId: 'K-nas' }); // moved: found by key at .177
  link('mini', '192.168.31.6', { hostId: 'K-mini' }); // its old address now answers with another key
  link('pi', '192.168.31.7', { legacy: true }); // old plain-http link: stays listed to pair again
  link('ts', '100.64.0.8'); // Tailscale link, no key: by address
  const res = fakeRes();
  await pairApiRoute({ method: 'GET', headers: {} }, res, new URL('http://x/collab/api/remote/peers'), { client, peers: async () => [{ name: 'ts', ip: '100.64.0.8', online: true, os: 'linux' }], lan: () => ({ id: 'self' }), near: () => lanCandidates(HOME_NET) });
  assert.deepEqual(res.out.json.peers.map(p => p.ip).sort(), ['192.168.31.6', '192.168.31.7']);
  assert.equal(client.list().find(l => l.id === 'nas').hostId, 'K-nas');
});

test('connecting takes the same Wi-Fi and the tailnet; another subnet and public addresses are refused on both ends', async () => {
  const tried = [];
  const client = { connect: async ({ host }) => { tried.push(host); return {}; } };
  const onLink = a => isOnLink(a, HOME_NET);
  const connect = async host => {
    const res = fakeRes();
    await pairApiRoute({ method: 'POST', headers: {} }, res, new URL('http://x/collab/api/remote/links'), { client, onLink, readJSON: async () => ({ host, code: '123456', mode: 'temp' }) });
    return res.out;
  };
  for (const ok of ['192.168.31.177', '100.64.0.6', '127.0.0.1']) assert.equal((await connect(ok)).status, 200, ok);
  for (const bad of ['192.168.32.5', '10.0.0.5', '8.8.8.8', 'example.com', '']) {
    const r = await connect(bad);
    assert.equal(r.status, 400, bad);
    assert.match(r.json.error, /Wi-Fi.*Tailscale/);
  }
  assert.deepEqual(tried, ['192.168.31.177', '100.64.0.6', '127.0.0.1']);
  const host = { claim: () => ({ token: 't', device: {} }) };
  const handler = hostHandler({ host, name: 'nas', route: () => {}, whois: async () => undefined, onLink });
  const claim = async remoteAddress => {
    const res = fakeRes();
    const body = Buffer.from('{"code":"123456","mode":"temp"}');
    await handler({ method: 'POST', url: '/collab/pair/claim', headers: {}, socket: { remoteAddress },
      on(ev, fn) { if (ev === 'data') fn(body); if (ev === 'end') fn(); return this; } }, res);
    return res.out.status;
  };
  // #2902: on the Wi-Fi the number no longer goes in plain http (it goes inside the encrypted channel).
  assert.equal(await claim('::ffff:192.168.31.111'), 403);
  assert.equal(await claim('100.64.0.6'), 200);
  assert.equal(await claim('192.168.32.5'), 403);
  assert.equal(await claim('8.8.8.8'), 403);
});

test('#2902: only a Mac gets the 「本地网络」 permission hint', async () => {
  const { macLanHint } = await import('./pairing.mjs');
  assert.match(macLanHint('darwin'), /系统设置 › 隐私与安全性 › 本地网络/);
  assert.equal(macLanHint('linux'), '');
  assert.equal(macLanHint('win32'), '');
});

test('lanAddress ignores virtual and tunnel interfaces and phone.via reflects address source', async () => {
  const { lanAddress } = await import('./pairing.mjs');
  const ifaces = {
    utun4: [{ address: '198.18.0.1', family: 'IPv4', internal: false }],
    bridge100: [{ address: '192.168.64.1', family: 'IPv4', internal: false }],
    docker0: [{ address: '172.17.0.1', family: 'IPv4', internal: false }],
    en0: [{ address: '192.168.31.42', family: 'IPv4', internal: false }],
  };
  assert.equal(lanAddress(ifaces), '192.168.31.42');

  const host = new PairHost({ file: join(dir(), 'h-via.json') });
  const listener = { any: () => true, port: 3082, ensure: async () => '0.0.0.0:3082' };

  const resLan = fakeRes();
  await pairApiRoute({ method: 'POST', headers: {} }, resLan, new URL('http://x/collab/api/pair/code'), {
    host,
    listener,
    tailnet: async () => '100.64.0.9',
    lan: () => ({ ip: '192.168.31.42', name: 'mac.local' }),
  });
  assert.equal(resLan.out.status, 200);
  assert.equal(resLan.out.json.phone.via, 'lan');
  assert.equal(resLan.out.json.phone.name, 'mac.local');
  assert.match(resLan.out.json.phone.url, /^http:\/\/192\.168\.31\.42:3082\/#c=\d{6}$/);

  const resTailnet = fakeRes();
  await pairApiRoute({ method: 'POST', headers: {} }, resTailnet, new URL('http://x/collab/api/pair/code'), {
    host,
    listener,
    tailnet: async () => '100.64.0.9',
    lan: () => ({ ip: undefined, name: null }),
  });
  assert.equal(resTailnet.out.status, 200);
  assert.equal(resTailnet.out.json.phone.via, 'tailnet');
  assert.equal(resTailnet.out.json.phone.name, null);
  assert.match(resTailnet.out.json.phone.url, /^http:\/\/100\.64\.0\.9:3082\/#c=\d{6}$/);
});
