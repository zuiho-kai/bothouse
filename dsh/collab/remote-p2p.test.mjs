// #2186: a remembered phone reaches this computer through the relay's introduction only.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash, createHmac } from 'node:crypto';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import nodeDataChannel from 'node-datachannel';
import { RTCPeerConnection } from 'node-datachannel/polyfill';
import { PairHost, hostHandler, inviteId, inviteKey } from './pairing.mjs';
import { DEFAULT_RELAY, PhoneRemote, answerText, joinText, joinedText, offerText, outsideURL } from './remote-p2p.mjs';

// libdatachannel keeps native threads until told to stop.
after(() => nodeDataChannel.cleanup());

const hmac = (token, text) => createHmac('sha256', createHash('sha256').update(token).digest()).update(text).digest('hex');

async function setup() {
  // The relay only passes the offer/answer through unchanged (tunnel-relay tests); call answer() directly.
  const url = 'https://relay.invalid';
  const dir = mkdtempSync(join(tmpdir(), 'p2p-'));
  const host = new PairHost({ file: join(dir, 'pair-devices.json') });
  const { code } = host.newCode();
  const { token, device } = host.claim({ code, mode: 'remember', name: 'p', kind: 'browser' });
  const route = (req, res) => { res.writeHead(200, { 'content-type': 'text/plain' }); res.end(`hello ${req.method} ${req.url}`); };
  const remote = new PhoneRemote({ host, relay: url, identityFile: join(dir, 'id.json'), handler: hostHandler({ host, name: 'pc', route, allowLoopback: true }) });
  return { url, host, token, device, remote };
}

/** The phone page's steps, with node-datachannel standing in for the browser. */
async function phone({ remote, device, token, mac }) {
  const pc = new RTCPeerConnection({ iceServers: [] });
  const dc = pc.createDataChannel('dsh');
  await pc.setLocalDescription(await pc.createOffer());
  await new Promise(r => { if (pc.iceGatheringState === 'complete') r(); else pc.onicegatheringstatechange = () => pc.iceGatheringState === 'complete' && r(); });
  const sdp = pc.localDescription.sdp, ts = Date.now();
  const sign = mac ?? hmac(token, offerText({ h: remote.hostId, d: device.id, ts, sdp }));
  const raw = JSON.stringify({ d: device.id, ts, sdp, mac: sign });
  const j = await remote.answer(raw);
  return { pc, dc, ts, j, raw };
}

test('a paired phone gets a signed answer and talks to the computer directly', async () => {
  const s = await setup();
  const { pc, dc, ts, j } = await phone(s);
  assert.equal(j.mac, hmac(s.token, answerText({ h: s.remote.hostId, d: s.device.id, ts, sdp: j.sdp })));
  await pc.setRemoteDescription({ type: 'answer', sdp: j.sdp });
  await new Promise(r => { dc.onopen = r; });
  const got = [];
  dc.onmessage = e => got.push(JSON.parse(e.data));
  dc.send(JSON.stringify({ t: 'auth', token: s.token }));
  dc.send(JSON.stringify({ t: 'req', id: 1, method: 'GET', path: '/collab/x' }));
  while (!got.some(m => m.t === 'end')) await new Promise(r => setTimeout(r, 20));
  assert.equal(got[0].t, 'auth-ok');
  assert.equal(got.find(m => m.t === 'head').status, 200);
  assert.equal(Buffer.from(got.find(m => m.t === 'data').b, 'base64').toString(), 'hello GET /collab/x');
  assert.match(outsideURL({ relay: s.url, hostId: s.remote.hostId, device: s.device, token: s.token, name: 'pc' }), /\/m#h=[0-9a-f]{64}&d=/);
  pc.close();
  await s.remote.stop();
});

test('wrong signature and a kicked phone are refused before any connection', async () => {
  const s = await setup();
  const bad = await phone({ ...s, mac: '0'.repeat(64) });
  assert.equal(bad.j.code, 'bad-sign');
  bad.pc.close();
  s.host.revoke(s.device.id);
  const kicked = await phone(s);
  assert.equal(kicked.j.code, 'revoked');
  kicked.pc.close();
  await s.remote.stop();
});

const sha = s => createHash('sha256').update(s).digest('hex');
/** What the friend's page sends: the invite id (through our server) and a join signed with the invite key (never sent). */
function friendJoin(remote, secret, t, name, ts = Date.now(), key = inviteKey(secret)) {
  const inv = inviteId(secret), th = sha(t);
  return { inv, th, ts, raw: JSON.stringify({ join: { inv, th, name }, ts, mac: createHmac('sha256', key).update(joinText({ h: remote.hostId, inv, th, name, ts })).digest('hex') }) };
}
async function newInvite(remote) {
  remote.ready = true; // stands in for a signed-in relay connection
  const out = await remote.invite();
  return new URLSearchParams(out.url.split('#')[1]).get('i');
}

test('a friend on an invite link waits for the owner, then joins with its own credential as a guest', async () => {
  const { host, remote } = await setup();
  const secret = await newInvite(remote);
  const t = 'friend-made-credential', name = '小王';
  const f = friendJoin(remote, secret, t, name);
  // A forged signature is refused at once.
  assert.equal((await remote.answer(JSON.stringify({ join: { inv: f.inv, th: f.th, name }, ts: f.ts, mac: '0'.repeat(64) }))).code, 'bad-sign');
  const pending = remote.answer(f.raw);
  const asks = await remote.waitJoins(true, undefined);
  assert.deepEqual(asks.joins.map(a => a.name), [name]);
  assert.deepEqual(remote.decide(asks.joins[0].id, true), { ok: true });
  const j = await pending;
  assert.equal(j.mac, createHmac('sha256', inviteKey(secret)).update(joinedText({ h: remote.hostId, th: f.th, d: j.d, ts: f.ts })).digest('hex'));
  const dev = host.verify(t);
  assert.equal(dev.id, j.d);
  assert.equal(dev.guest, true);
  assert.equal(dev.name, name);
  // The same link cannot let a second person in.
  assert.equal((await remote.answer(friendJoin(remote, secret, 'someone-else', 'x').raw)).code, 'invite-gone');
  // Asking again after the yes (relay timed out meanwhile) gets the same device, not a new one.
  assert.equal((await remote.answer(f.raw)).d, j.d);
  await remote.stop();
});

test('review P0-2: what passes our server can not sign a join (id and key are separate)', async () => {
  const { remote } = await setup();
  const secret = await newInvite(remote);
  const f = friendJoin(remote, secret, 'real-friend', 'a');
  // The server saw f.inv. Signing with it (the old scheme's key) or with sha256(id) gets nowhere.
  for (const key of [Buffer.from(f.inv, 'hex'), createHash('sha256').update(f.inv).digest()]) {
    const forged = friendJoin(remote, secret, 'relay-made', 'a', Date.now(), key);
    assert.equal((await remote.answer(forged.raw)).code, 'bad-sign');
  }
  assert.notEqual(inviteId(secret), sha(secret));
  assert.equal(remote.joinList().length, 0);
  await remote.stop();
});

test('a friend the owner turns down is not let in, and the link stops working', async () => {
  const { host, remote } = await setup();
  const secret = await newInvite(remote);
  const f = friendJoin(remote, secret, 't2', 'n');
  const pending = remote.answer(f.raw);
  const { joins } = await remote.waitJoins(true, undefined);
  remote.decide(joins[0].id, false);
  assert.equal((await pending).code, 'denied');
  assert.equal(host.verify('t2'), undefined);
  // Review 6/9: asking again with the same link and credential does not come back to the owner.
  assert.equal((await remote.answer(friendJoin(remote, secret, 't2', 'n').raw)).code, 'invite-gone');
  assert.equal(remote.joinList().length, 0);
  await remote.stop();
});

test('review 6: the owner page long poll waits on an unchanged list instead of spinning', async () => {
  const { remote } = await setup();
  const secret = await newInvite(remote);
  const pending = remote.answer(friendJoin(remote, secret, 't3', 'n').raw);
  const first = await remote.waitJoins(true, undefined);
  assert.equal(first.joins.length, 1);
  let woke = false;
  const second = remote.waitJoins(true, first.v).then(r => { woke = true; return r; });
  await new Promise(r => setTimeout(r, 50));
  assert.equal(woke, false, 'same version must wait');
  remote.decide(first.joins[0].id, false);
  assert.equal((await second).joins.length, 0);
  await pending;
  await remote.stop();
});

test('review 8: a friend who leaves (relay cancel) has the request withdrawn; a yes on a used link says so', async () => {
  const { remote } = await setup();
  const secret = await newInvite(remote);
  const ac = new AbortController();
  const a = remote.answer(friendJoin(remote, secret, 'ta', 'A').raw, ac.signal);
  const b = remote.answer(friendJoin(remote, secret, 'tb', 'B').raw);
  const { joins } = await remote.waitJoins(true, undefined);
  assert.equal(joins.length, 2);
  ac.abort();
  assert.equal((await a).code, 'cancelled');
  const idB = joins.find(j => j.name === 'B').id, idA = joins.find(j => j.name === 'A').id;
  assert.deepEqual(remote.decide(idB, true), { ok: true });
  assert.ok((await b).d);
  // A was waiting on the same link: the link is used now, the owner hears it is gone.
  assert.equal(remote.decide(idA, true).ok, false);
  await remote.stop();
});

test('review 9: no invite link while our server is unreachable', async () => {
  const { remote } = await setup();
  const out = await remote.invite();
  assert.equal(out.code, 'relay-down');
  assert.equal(remote.host.invitesLive(), false);
  await remote.stop();
});

test('big messages are split under the data-channel size limit and put back together', async () => {
  const { frames, unframer, FRAME_MAX } = await import('./remote-p2p.mjs');
  const value = { t: 'data', id: 1, b: 'x'.repeat(50_000), zh: '中文'.repeat(9000) };
  let f = 0;
  const parts = frames(value, () => ++f);
  assert.ok(parts.length > 1);
  for (const p of parts) assert.ok(Buffer.byteLength(p) <= 16 * 1024, `piece ${Buffer.byteLength(p)} bytes`);
  const join = unframer();
  let whole;
  for (const p of parts.reverse()) whole = join(JSON.parse(p)) ?? whole;
  assert.deepEqual(JSON.parse(whole), value);
  assert.equal(frames({ t: 'end', id: 1 }, () => 0).length, 1);
  assert.ok(FRAME_MAX < 16 * 1024);
});

test('an old or replayed offer is refused', async () => {
  const { remote, device, token } = await setup();
  const old = Date.now() - 10 * 60_000;
  const j = await remote.answer(JSON.stringify({ d: device.id, ts: old, sdp: 'v=0', mac: hmac(token, offerText({ h: remote.hostId, d: device.id, ts: old, sdp: 'v=0' })) }));
  assert.equal(j.code, 'stale');
  const first = await phone({ remote, device, token });
  assert.ok(first.j.sdp);
  first.pc.close();
  // The very same signed offer sent a second time (a replay) gets no answer.
  assert.equal((await remote.answer(first.raw)).code, 'stale');
  await remote.stop();
});

test('review 5: a phone clock ahead of this one can not replay its offer once the first copy is forgotten', async () => {
  const { remote } = await setup();
  const real = Date.now;
  try {
    const t0 = real();
    Date.now = () => t0;
    const ts = t0 + 100_000; // phone 100 s ahead
    assert.equal(remote.fresh(ts, 'm1'), true);
    Date.now = () => t0 + 121_000;
    assert.equal(remote.fresh(ts, 'm1'), false);
  } finally { Date.now = real; }
  await remote.stop();
});

test('review 3: pieces out of range or too many half-built messages are dropped', async () => {
  const { unframer } = await import('./remote-p2p.mjs');
  const join = unframer();
  assert.equal(join({ t: 'frag', f: 1, i: 0, n: 1e9, s: 'x' }), undefined);
  assert.equal(join({ t: 'frag', f: 1, i: 5, n: 2, s: 'x' }), undefined);
  assert.equal(join({ t: 'frag', f: 1, i: 0, n: 0, s: 'x' }), undefined);
  for (let f = 0; f < 100; f++) join({ t: 'frag', f, i: 0, n: 2, s: 'a' });
  // still finishes one of the first ones
  assert.equal(join({ t: 'frag', f: 0, i: 1, n: 2, s: 'b' }), 'ab');
  // one the table had no room for never completes
  assert.equal(join({ t: 'frag', f: 99, i: 1, n: 2, s: 'b' }), undefined);
});

// #2186 二审 P1-4：和中继断了（或停掉）时，还在等回音的请求全部作废，朋友的加入申请按「走了」处理、过一会撤回。
test('relay link gone: every waiting relayed ask is aborted', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'p2p-abort-'));
  const host = new PairHost({ file: join(dir, 'd.json') });
  const remote = new PhoneRemote({ host, relay: 'http://127.0.0.1:9', identityFile: join(dir, 'id.json'), handler: () => {} });
  const a = new AbortController(), b = new AbortController();
  remote.signals.set('1', a);
  remote.signals.set('2', b);
  await remote.stop();
  assert.equal(a.signal.aborted && b.signal.aborted, true);
  assert.equal(remote.signals.size, 0);
});

test('default relay is empty and disables remote dialing cleanly', async () => {
  assert.equal(DEFAULT_RELAY, '');
  const dir = mkdtempSync(join(tmpdir(), 'p2p-norelay-'));
  const host = new PairHost({ file: join(dir, 'd.json') });
  const { code } = host.newCode();
  host.claim({ code, mode: 'remember', name: 'phone', kind: 'browser' });
  const remote = new PhoneRemote({ host, identityFile: join(dir, 'id.json'), handler: () => {} });
  assert.equal(remote.relay, '');
  remote.check();
  assert.equal(remote.ws, undefined);
  assert.equal(remote.timer, undefined);
  assert.equal(await remote.whenReady(200), false);
  const st0 = await remote.inviteStatus();
  assert.equal(st0.available, false);
  assert.equal(st0.code, 'relay-unconfigured');
  const st1 = await remote.inviteStatus({ install: true });
  assert.equal(st1.available, false);
  assert.equal(st1.code, 'relay-unconfigured');
  const inv = await remote.invite();
  assert.equal(inv.code, 'relay-unconfigured');
  assert.equal(host.invitesLive(), false);
  await remote.stop();
});
