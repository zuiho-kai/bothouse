// #2186: a remembered phone reaches this computer through the relay's introduction only.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash, createHmac } from 'node:crypto';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import nodeDataChannel from 'node-datachannel';
import { RTCPeerConnection } from 'node-datachannel/polyfill';
import { PairHost, hostHandler } from './pairing.mjs';
import { PhoneRemote, answerText, joinText, joinedText, offerText, outsideURL } from './remote-p2p.mjs';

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

test('a friend on an invite link waits for the owner, then joins with its own credential as a guest', async () => {
  const { host, remote } = await setup();
  const { url } = remote.invite();
  const secret = new URLSearchParams(url.split('#')[1]).get('i');
  const sha = s => createHash('sha256').update(s).digest('hex');
  const inv = sha(secret), t = 'friend-made-credential', th = sha(t), name = '小王', ts = Date.now();
  const mac = hmac(secret, joinText({ h: remote.hostId, inv, th, name, ts }));
  // A forged signature is refused at once.
  assert.equal((await remote.answer(JSON.stringify({ join: { inv, th, name }, ts, mac: '0'.repeat(64) }))).code, 'bad-sign');
  const pending = remote.answer(JSON.stringify({ join: { inv, th, name }, ts, mac }));
  const asks = await remote.waitJoins(true);
  assert.deepEqual(asks.map(a => [a.id, a.name]), [[th, name]]);
  assert.equal(remote.decide(th, true), true);
  const j = await pending;
  assert.equal(j.mac, hmac(secret, joinedText({ h: remote.hostId, th, d: j.d, ts })));
  const dev = host.verify(t);
  assert.equal(dev.id, j.d);
  assert.equal(dev.guest, true);
  assert.equal(dev.name, name);
  // The same link cannot let a second person in.
  const other = sha('someone-else');
  const r2 = await remote.answer(JSON.stringify({ join: { inv, th: other, name: 'x' }, ts, mac: hmac(secret, joinText({ h: remote.hostId, inv, th: other, name: 'x', ts })) }));
  assert.equal(r2.code, 'invite-gone');
  // Asking again after the yes (relay timed out meanwhile) gets the same device, not a new one.
  assert.equal((await remote.answer(JSON.stringify({ join: { inv, th, name }, ts, mac }))).d, j.d);
  await remote.stop();
});

test('a friend the owner turns down is not let in', async () => {
  const { host, remote } = await setup();
  const secret = new URLSearchParams(remote.invite().url.split('#')[1]).get('i');
  const sha = s => createHash('sha256').update(s).digest('hex');
  const inv = sha(secret), th = sha('t2'), ts = Date.now();
  const pending = remote.answer(JSON.stringify({ join: { inv, th, name: 'n' }, ts, mac: hmac(secret, joinText({ h: remote.hostId, inv, th, name: 'n', ts })) }));
  await remote.waitJoins(true);
  remote.decide(th, false);
  assert.equal((await pending).code, 'denied');
  assert.equal(host.verify('t2'), undefined);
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
