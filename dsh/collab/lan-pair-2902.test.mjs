// #2902: same-Wi-Fi pairing goes inside the encrypted WebRTC data channel. Two isolated "computers"
// on this machine's own Wi-Fi address (not loopback, so the host treats them as same-Wi-Fi peers):
// pair over the channel, send one message, the remembered computer is checked by its key, found
// again by its key when its IP changed, and an old plain-http link has to pair again.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import vm from 'node:vm';
import { createServer, request } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { generateKeyPairSync, sign } from 'node:crypto';
import nodeDataChannel from 'node-datachannel';
import { RTCPeerConnection } from 'node-datachannel/polyfill';
import { PairClient, PairHost, PairListener, hostHandler, lanAddress, phonePairPage, remoteProxyRoute, requestJSON } from './pairing.mjs';
import { PhoneRemote, hostIdOf, lanAnswerText, sdpFingerprint, verifyLanAnswer } from './remote-p2p.mjs';
import { dialLan } from './lan-link.mjs';

const dir = () => mkdtempSync(join(tmpdir(), 'collab-lan-2902-'));
const rtc = async () => nodeDataChannel;
const LAN = lanAddress();
const skip = LAN === undefined ? 'no private IPv4 address on this machine' : false;
after(() => nodeDataChannel.cleanup());

async function freePort(at = '127.0.0.1') { const s = createServer(); await new Promise(r => s.listen(0, at, r)); const p = s.address().port; await new Promise(r => s.close(r)); return p; }

/** One computer that can be paired with: pairing port on the Wi-Fi address, its own key. */
async function computer(t, { port, name = 'mac-mini' } = {}) {
  const d = dir();
  const host = new PairHost({ file: join(d, 'devices.json') });
  const heard = [];
  const route = (req, res) => {
    const chunks = [];
    req.on('data', c => chunks.push(c));
    req.on('end', () => {
      heard.push({ method: req.method, url: req.url, body: Buffer.concat(chunks).toString('utf8') });
      if (req.url === '/collab/api/state') { res.writeHead(200, { 'content-type': 'application/json' }); return res.end('{"rooms":[1]}'); }
      if (req.url === '/collab/api/rooms/1/messages' && req.method === 'POST') { res.writeHead(200, { 'content-type': 'application/json' }); return res.end('{"ok":true}'); }
      res.writeHead(404); res.end();
    });
  };
  const remote = new PhoneRemote({ host, relay: 'http://127.0.0.1:9', identityFile: join(d, 'id.json'), rtc, name,
    handler: hostHandler({ host, name, route, allowLoopback: true }) });
  const listener = new PairListener({ host, address: async () => LAN, port: port ?? await freePort(LAN),
    handler: hostHandler({ host, name, route, whois: async () => undefined,
      rtc: (body, peer) => remote.lanAnswer(body, { address: peer }), hostKey: () => ({ hostId: remote.hostId }) }) });
  await listener.ensure();
  const stop = async () => { await listener.close(); await remote.stop(); };
  t.after(stop);
  return { host, remote, listener, heard, port: listener.port, stop };
}

/** The controlling computer: its PairClient dials the channel; its page asks /collab/remote/<id>/… */
async function controller(t, { port, file = join(dir(), 'links.json'), near = () => [] }) {
  const client = new PairClient({ file, port, name: 'macbook', near, dial: o => dialLan({ ...o, rtc }) });
  const server = createServer((req, res) => {
    const url = new URL(req.url, 'http://x');
    const p = remoteProxyRoute(req, res, url, { client });
    if (p === undefined) { res.writeHead(404); res.end(); }
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  t.after(() => { for (const id of [...client.chans.keys()]) client.unchannel(id); return new Promise(r => server.close(r)); });
  return { client, port: server.address().port };
}

function http(port, path, { method = 'GET', body, headers = {} } = {}) {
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

test('#2902 the answer is signed for this offer: a changed answer, another offer or another key fail', () => {
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');
  const pub = publicKey.export({ type: 'spki', format: 'der' }).toString('base64');
  const hostId = hostIdOf(pub);
  const offer = 'v=0\r\na=fingerprint:sha-256 AA:BB:CC\r\n';
  const sdp = 'v=0\r\na=fingerprint:sha-256 11:22:33\r\n';
  const nonce = 'n'.repeat(32);
  assert.equal(sdpFingerprint(offer), 'sha-256 aa:bb:cc');
  const sig = sign(null, Buffer.from(lanAnswerText({ hostId, nonce, offerFp: sdpFingerprint(offer), sdp })), privateKey).toString('base64');
  assert.equal(verifyLanAnswer({ hostId, publicKey: pub, nonce, offer, sdp, sig }), true);
  assert.equal(verifyLanAnswer({ hostId, publicKey: pub, nonce, offer, sdp: sdp.replace('11:22', '11:23'), sig }), false, 'answer swapped by someone in the middle');
  assert.equal(verifyLanAnswer({ hostId, publicKey: pub, nonce, offer: offer.replace('AA', 'AB'), sdp, sig }), false, 'answer made for another offer');
  assert.equal(verifyLanAnswer({ hostId, publicKey: pub, nonce: 'm'.repeat(32), offer, sdp, sig }), false, 'replayed for another nonce');
  const other = generateKeyPairSync('ed25519').publicKey.export({ type: 'spki', format: 'der' }).toString('base64');
  assert.equal(verifyLanAnswer({ hostId, publicKey: other, nonce, offer, sdp, sig }), false, 'key does not hash to hostId');
});

test('#2902 two computers on the same Wi-Fi pair inside the channel and send one message', { skip }, async t => {
  const a = await computer(t);
  const b = await controller(t, { port: a.port });
  const { code } = a.host.newCode();

  // Plain http on the Wi-Fi: the number is refused there, only the channel takes it.
  const plain = await requestJSON({ host: LAN, port: a.port, path: '/collab/pair/claim', method: 'POST', body: { code, mode: 'remember', name: 'x' } });
  assert.equal(plain.status, 403);
  assert.equal(plain.body.code, 'insecure');
  assert.equal(a.host.list().length, 0);

  const view = await b.client.connect({ host: LAN, code, mode: 'remember' });
  assert.equal(view.via, 'rtc');
  assert.equal(view.name, 'mac-mini', 'named as the computer says, not the Tailscale host name');
  const [dev] = a.host.list();
  assert.equal(dev.via, 'rtc');
  assert.equal(a.host.view(dev).via, 'rtc');
  const link = b.client.get(view.id);
  assert.equal(link.hostId, a.remote.hostId, 'remembered by its key');

  const state = await http(b.port, `/collab/remote/${view.id}/api/state`);
  assert.equal(state.status, 200, state.text);
  assert.deepEqual(state.json, { rooms: [1] });
  const sent = await http(b.port, `/collab/remote/${view.id}/api/rooms/1/messages`, { method: 'POST', body: { text: '你好，走的加密通道' } });
  assert.equal(sent.status, 200, sent.text);
  assert.ok(a.heard.some(h => h.method === 'POST' && h.body.includes('你好，走的加密通道')));

  // Restart of the controller: the saved link is not legacy and reconnects by its key.
  const again = await controller(t, { port: a.port, file: b.client.file });
  assert.equal(again.client.get(view.id).legacy, undefined);
  assert.equal((await http(again.port, `/collab/remote/${view.id}/api/state`)).status, 200);
});

test('#2902 another computer at the remembered IP gets no credential', { skip }, async t => {
  const a = await computer(t);
  const b = await controller(t, { port: a.port });
  const { code } = a.host.newCode();
  const view = await b.client.connect({ host: LAN, code, mode: 'remember' });
  b.client.unchannel(view.id);
  await a.stop();

  // Same IP and port, another key.
  const c = await computer(t, { port: a.port, name: 'stranger' });
  const asked = [];
  const verify = c.host.verify.bind(c.host);
  c.host.verify = tok => { asked.push(tok); return verify(tok); };
  const r = await http(b.port, `/collab/remote/${view.id}/api/state`);
  assert.equal(r.status, 403, r.text);
  assert.equal(r.json.code, 'mismatch');
  assert.deepEqual(asked, [], 'the credential never reached the other computer');
  assert.equal(c.heard.length, 0);
  assert.ok(b.client.get(view.id), 'link kept: the right computer may come back');
});

test('#2902 a remembered computer whose IP changed is found again by its key', { skip }, async t => {
  const a = await computer(t);
  const b = await controller(t, { port: a.port, near: () => [LAN] });
  const { code } = a.host.newCode();
  const view = await b.client.connect({ host: LAN, code, mode: 'remember' });
  b.client.unchannel(view.id);
  // Pretend the router gave it another address: the remembered one is now silent.
  const link = b.client.get(view.id);
  link.host = '127.0.0.1';
  const r = await http(b.port, `/collab/remote/${view.id}/api/state`);
  assert.equal(r.status, 200, r.text);
  assert.equal(b.client.get(view.id).host, LAN, 'new address kept');
});

test('#2902 an old plain-http same-Wi-Fi link and device have to pair again', { skip }, async t => {
  const a = await computer(t);
  // Host side: a #2899 computer and a #2183 phone that paired in plain http.
  const hd = dir();
  writeFileSync(join(hd, 'devices.json'), JSON.stringify({ devices: [
    { id: 'd1', name: 'old pc', address: LAN, kind: 'dsh', mode: 'remember', token_hash: 'x', created_at: 1 },
    { id: 'd2', name: 'tail pc', address: '100.64.0.9', kind: 'dsh', mode: 'remember', token_hash: 'y', created_at: 1 },
  ] }));
  const host = new PairHost({ file: join(hd, 'devices.json') });
  const byId = Object.fromEntries(host.list().map(d => [d.id, host.view(d)]));
  assert.equal(byId.d1?.legacy, true);
  assert.equal(byId.d2?.legacy, false);
  assert.equal(byId.d2?.via, 'tailnet');

  // Controller side: a link without a key to check.
  const file = join(dir(), 'links.json');
  writeFileSync(file, JSON.stringify({ links: [{ id: '00000000-0000-4000-8000-000000000001', name: 'old', host: LAN, port: a.port, token: 'plain', mode: 'remember', created_at: 1 }] }));
  const b = await controller(t, { port: a.port, file });
  const l = b.client.view(b.client.get('00000000-0000-4000-8000-000000000001'));
  assert.equal(l.legacy, true);
  const r = await http(b.port, '/collab/remote/00000000-0000-4000-8000-000000000001/api/state');
  assert.equal(r.status, 409, r.text);
  assert.equal(r.json.code, 'legacy');
  assert.equal(a.heard.length, 0, 'nothing sent, not even the old credential');
});

test('#2902 the phone page steps: offer, signed answer, number inside the channel, then pages', { skip }, async t => {
  const a = await computer(t);
  const { code } = a.host.newCode();
  const pc = new RTCPeerConnection({ iceServers: [] });
  t.after(() => pc.close());
  const dc = pc.createDataChannel('dsh');
  const inbox = [];
  let wake;
  dc.onmessage = e => { inbox.push(JSON.parse(e.data)); wake?.(); };
  const next = async () => { while (inbox.length === 0) await new Promise(r => { wake = r; }); return inbox.shift(); };
  const opened = new Promise(r => { dc.onopen = r; });
  await pc.setLocalDescription(await pc.createOffer());
  await new Promise(r => { if (pc.iceGatheringState === 'complete') r(); else pc.onicegatheringstatechange = () => { if (pc.iceGatheringState === 'complete') r(); }; });
  const offer = pc.localDescription.sdp;
  const nonce = 'p'.repeat(24);
  const ans = await requestJSON({ host: LAN, port: a.port, path: '/collab/pair/rtc', method: 'POST', body: { sdp: offer, nonce } });
  assert.equal(ans.status, 200, JSON.stringify(ans.body));
  assert.equal(verifyLanAnswer({ ...ans.body, nonce, offer }), true);
  await pc.setRemoteDescription({ type: 'answer', sdp: ans.body.sdp });
  await opened;

  const wrong = code === '000000' ? '111111' : '000000';
  dc.send(JSON.stringify({ t: 'claim', kind: 'browser', code: wrong, remember: true, ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)' }));
  const bad = await next();
  assert.equal(bad.t, 'claim-fail');
  assert.equal(bad.code, 'wrong');
  dc.send(JSON.stringify({ t: 'claim', kind: 'browser', code, remember: true, ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)' }));
  const ok = await next();
  assert.equal(ok.t, 'claimed');
  assert.equal(typeof ok.token, 'string');
  const [dev] = a.host.list();
  assert.equal(dev.kind, 'browser');
  assert.equal(dev.via, 'rtc');
  assert.equal(dev.mode, 'remember');

  dc.send(JSON.stringify({ t: 'req', id: 1, method: 'GET', path: '/collab/api/state', headers: { accept: 'application/json' } }));
  const head = await next();
  assert.equal(head.t, 'head');
  assert.equal(head.status, 200);
  let body = '';
  for (let m = await next(); m.t !== 'end'; m = await next()) body += Buffer.from(m.b, 'base64').toString('utf8');
  assert.deepEqual(JSON.parse(body), { rooms: [1] });

  // The same credential, in plain http from the Wi-Fi, is refused.
  const plain = await requestJSON({ host: LAN, port: a.port, path: '/collab/api/state', headers: { authorization: `Bearer ${ok.token}` } });
  assert.equal(plain.status, 403);
});

test('#2902 the phone page reuses the relay page channel client word for word', () => {
  const shared = readFileSync(new URL('./phone-tunnel.js', import.meta.url), 'utf8');
  const block = shared.slice(shared.indexOf('\n// ---- HTTP over the data channel') + 1);
  assert.ok(block.length > 1000);
  const relay = readFileSync(new URL('../../tunnel-relay/public/m.html', import.meta.url), 'utf8');
  assert.ok(relay.includes(block), 'phone-tunnel.js drifted from tunnel-relay/public/m.html');
  // phone-rtc.js swaps these two URLs of the channel page for blobs fetched through the channel; if the
  // page stops naming them so, the phone would load them over plain http.
  const plugin = readFileSync(new URL('./plugin.mjs', import.meta.url), 'utf8');
  for (const u of ["'collab/assets/app.js'", "'collab/assets/style.css'"]) assert.ok(plugin.includes(u), u);
});

test('#2902 a phone on the Wi-Fi gets the channel page; an old cookie is cleared and told to type the number once', { skip }, async t => {
  const a = await computer(t);
  const get = headers => new Promise((resolve, reject) => {
    request({ host: LAN, port: a.port, path: '/', headers }, res => {
      let text = ''; res.on('data', c => { text += c; }); res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, text }));
    }).on('error', reject).end();
  });
  const fresh = await get({});
  assert.equal(fresh.status, 200);
  assert.match(fresh.text, /端到端加密/);
  assert.doesNotMatch(fresh.text, /Tailscale 加密|\/collab\/pair\/browser/);
  assert.match(fresh.text, /\/collab\/pair\/rtc/);
  assert.match(fresh.text, /<div id="upgraded" class="notice" role="status" hidden>/);
  assert.equal(fresh.headers['set-cookie'], undefined);
  // Every inline script parses (the two shared files are pasted into the page).
  for (const [, s] of fresh.text.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(s);
  const old = await get({ cookie: 'dsh_pair=whatever' });
  assert.match(String(old.headers['set-cookie']), /Max-Age=0/);
  assert.match(old.text, /<div id="upgraded" class="notice" role="status">/);
  // Tailscale or this machine: the cookie page, labelled for what it is, never "end-to-end".
  const tail = phonePairPage({ name: 'x', via: 'tailnet' }), here = phonePairPage({ name: 'x', via: 'local' });
  assert.match(tail, /Tailscale 加密/);
  assert.doesNotMatch(tail + here, /端到端加密/);
});

test('devices page: 「端到端加密」 only on the WebRTC route; no red leftover note; rows say how they connect', () => {
  const html = readFileSync(new URL('./devices.html', import.meta.url), 'utf8');
  assert.doesNotMatch(html, /端到端加密直传/);
  assert.match(html, /x\.via === 'rtc'\) return '同一个 Wi-Fi · 端到端加密'/);
  assert.match(html, /x\.via === 'tailnet'\) return 'Tailscale 加密'/);
  assert.doesNotMatch(html, /hostErr'\)\.textContent = '刚才生成的配对码/);
});
