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
import { PhoneRemote, answerText, offerText, outsideURL } from './remote-p2p.mjs';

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
  const j = await remote.answer(JSON.stringify({ d: device.id, ts, sdp, mac: sign }));
  return { pc, dc, ts, j };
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
