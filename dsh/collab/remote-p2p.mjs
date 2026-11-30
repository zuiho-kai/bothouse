// #2186: a phone that paired on the home Wi-Fi (#2183) reaches this computer from outside, with no
// app and no settings. Our server only introduces the two (one small offer/answer through the relay's
// /h/<hostId>/signal); the phone and this computer then talk over a direct WebRTC data channel, so
// chat never passes through the server. When no direct path exists the phone page says to come back
// to the home Wi-Fi or set up Tailscale (the user's 11-30 18:52/18:54 decision: no server relaying).
//
// Trust: this computer signs in to the relay with its own Ed25519 key (hostId = sha256 of the key,
// as in tunnel-relay). The phone signs its offer with HMAC keyed by sha256(device credential) — the
// value PairHost already stores as token_hash — and this computer signs its answer the same way, so
// the relay can neither introduce a stranger nor swap the DTLS fingerprints in between. Only
// remembered phones are introduced; a kicked phone is refused at the next offer. A replayed offer
// gets nowhere: finishing the DTLS handshake needs the phone's own key, which never leaves it.
// WebRTC on the computer side: node-datachannel (libdatachannel bindings, MPL-2.0, prebuilt for
// macOS, Windows and Linux).
import { createHash, createHmac, createPrivateKey, createPublicKey, generateKeyPairSync, sign, timingSafeEqual } from 'node:crypto';
import { execFile } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { createServer, request as httpRequest } from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRequire } from 'node:module';
import WebSocket from 'ws';
import { loadJSON, saveJSON } from './pairing.mjs';

// 部署在 RackNerd 的中继（~/wiki/infra/access/hosts/racknerd.md）；自建或测试用环境变量换（plugin.mjs）。
export const DEFAULT_RELAY = 'https://struggle-andale-half-putting.trycloudflare.com';
// 公共 STUN（只让两边各自看到自己的公网地址，不经它传数据）：Cloudflare、小米（国内可达）、Google。手机页同一份。
export const STUN = ['stun:stun.cloudflare.com:3478', 'stun:stun.miwifi.com:3478', 'stun:stun.l.google.com:19302'];
// 沿用 tunnel-relay CHALLENGE_PREFIX。
const CHALLENGE_PREFIX = 'bothouse-tunnel-relay-v1:';
// 重连退避沿用 #2314 tunnel-host.mjs（Kooyu 做法）：500 ms 起翻倍，最多 30 秒。
const BACKOFF_FIRST_MS = 500;
const BACKOFF_MAX_MS = 30_000;
// 数据通道单条消息按 16 KiB 切：MDN「Using WebRTC data channels · Understanding message size limits」说跨浏览器只有 16 KiB 以内稳。
const CHUNK = 16 * 1024;
const BAD_GATEWAY = 502; // 来源：RFC 9110 15.6.3 Bad Gateway，连不上本机转接口时回它

const hmacHex = (key, text) => createHmac('sha256', key).update(text).digest('hex');
const sameHex = (a, b) => typeof a === 'string' && typeof b === 'string' && a.length === b.length && timingSafeEqual(Buffer.from(a), Buffer.from(b));
/** What the phone signs, and what this computer signs back (the phone page builds the same strings). */
export const offerText = ({ h, d, ts, sdp }) => `${h}|${d}|${ts}|offer|${sdp}`;
export const answerText = ({ h, d, ts, sdp }) => `${h}|${d}|${ts}|answer|${sdp}`;

/** This computer's relay identity, made once and kept owner-only next to pair-devices.json. */
export function loadIdentity(file) {
  let saved = loadJSON(file);
  if (typeof saved?.privateKey !== 'string') {
    const { privateKey } = generateKeyPairSync('ed25519');
    saved = { privateKey: privateKey.export({ format: 'der', type: 'pkcs8' }).toString('base64') };
    saveJSON(file, saved);
  }
  const privateKey = createPrivateKey({ key: Buffer.from(saved.privateKey, 'base64'), format: 'der', type: 'pkcs8' });
  const der = createPublicKey(privateKey).export({ format: 'der', type: 'spki' });
  return { privateKey, publicKey: der.toString('base64'), hostId: createHash('sha256').update(der).digest('hex') };
}

/** The address a paired phone keeps as its home-screen icon: our page, with what it needs in the fragment (never sent to the server). */
export function outsideURL({ relay, hostId, device, token, name }) {
  const q = new URLSearchParams({ h: hostId, d: device.id, t: token, n: name });
  return `${relay.replace(/\/+$/, '')}/m#${q}`;
}

/**
 * #2190 审查 3: node-datachannel is a native module (one build per OS and CPU), so the page bothouse runs
 * without DSH (dsh_bundle, standalone.mjs) does not carry it. The first time a phone calls from outside it is
 * installed next to the page with the npm that came with this node (the version collab/package.json pins),
 * then loaded; DSH's own install already has it and loads it at once.
 */
export async function loadDatachannel({ logger, install = installDatachannel, dir = RTC_DIR } = {}) {
  try {
    return await import('node-datachannel');
  } catch (error) {
    if (error?.code !== 'ERR_MODULE_NOT_FOUND') throw error;
  }
  const fromSide = () => import(pathToFileURL(createRequire(join(dir, 'package.json')).resolve('node-datachannel')).href);
  try { return await fromSide(); } catch { /* not installed yet */ }
  installing ??= install(dir, logger).finally(() => { installing = undefined; });
  await installing;
  return fromSide();
}
let installing;
// Its own directory next to collab/: an npm install into <dsh>/node_modules would prune ws (not in a package.json there).
const RTC_DIR = join(dirname(dirname(fileURLToPath(import.meta.url))), 'rtc');

function installDatachannel(dir, logger) {
  const version = JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')).dependencies['node-datachannel'];
  const win = process.platform === 'win32';
  const npm = join(dirname(process.execPath), win ? 'npm.cmd' : 'npm');
  logger?.info?.('conest-collab: installing node-datachannel@%s into %s (phone from outside)', version, dir);
  return new Promise((resolve, reject) => {
    // 来源：npm install 首次下载预编译包，本机实测约 2 秒；给 5 分钟上限防网络慢。
    execFile(npm, ['install', '--no-save', '--no-package-lock', '--no-audit', '--no-fund', '--prefix', dir, `node-datachannel@${version}`],
      { timeout: 5 * 60_000, windowsHide: true, shell: win, env: { ...process.env, PATH: `${dirname(process.execPath)}${win ? ';' : ':'}${process.env.PATH ?? ''}` } },
      (error, _out, err) => error ? reject(new Error(`npm install node-datachannel failed: ${String(err || error.message).trim().slice(-300)}`)) : resolve());
  });
}

/**
 * Keeps one WebSocket to the relay while a remembered phone exists, answers phones' offers and
 * serves each phone's data channel by replaying its requests on a loopback copy of the pairing
 * listener's handler (same device checks as on the Wi-Fi).
 */
export class PhoneRemote {
  /**
   * @param {{ host: import('./pairing.mjs').PairHost, handler: Function, identityFile: string, relay?: string, logger?: any, rtc?: () => Promise<any> }} opts
   */
  constructor({ host, handler, identityFile, relay = DEFAULT_RELAY, logger, rtc = () => loadDatachannel({ logger }) }) {
    this.host = host;
    this.handler = handler;
    this.identity = loadIdentity(identityFile);
    this.relay = relay;
    this.logger = logger;
    this.rtc = rtc;
    this.ws = undefined;
    this.backoff = BACKOFF_FIRST_MS;
    this.timer = undefined;
    this.stopped = false;
    this.peers = new Set();
    this.loop = undefined;
    this.ready = false;
  }

  get hostId() { return this.identity.hostId; }

  wanted() { return this.host.list().some(d => d.mode === 'remember' && d.kind === 'browser'); }

  /** Connect or disconnect to match whether a remembered phone exists. */
  check() {
    if (this.stopped) return;
    if (this.wanted()) {
      // #2190 审查 3: load (install once, without DSH) the WebRTC module now, not while a phone waits for its answer.
      this.rtcReady ??= this.rtc().catch(error => { this.rtcReady = undefined; this.logger?.warn?.('conest-collab: phone from outside unavailable: %s', error?.message ?? error); });
      if (this.ws === undefined && this.timer === undefined) this.connect();
    }
    else this.disconnect();
  }

  connect() {
    this.timer = undefined;
    if (this.stopped) return;
    const ws = this.ws = new WebSocket(new URL('/v1/host', this.relay.replace(/^http/, 'ws')));
    ws.on('error', () => {});
    ws.on('message', raw => {
      let m;
      try { m = JSON.parse(String(raw)); } catch { return; }
      if (m.type === 'challenge' && typeof m.challenge === 'string' && m.challenge.startsWith(CHALLENGE_PREFIX)) {
        const signature = sign(null, Buffer.from(m.challenge), this.identity.privateKey).toString('base64');
        ws.send(JSON.stringify({ type: 'authenticate', publicKey: this.identity.publicKey, signature }));
      } else if (m.type === 'ready') {
        this.ready = true;
        this.backoff = BACKOFF_FIRST_MS;
        this.logger?.info?.('conest-collab: phone relay ready (%s)', this.hostId.slice(0, 8));
      } else if (m.type === 'signal' && typeof m.id === 'string') {
        this.answer(Buffer.from(String(m.body), 'base64').toString('utf8'))
          .catch(err => ({ error: String(err?.message ?? err) }))
          .then(reply => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'signal-reply', id: m.id, body: Buffer.from(JSON.stringify(reply)).toString('base64') })); });
      }
    });
    ws.on('close', () => {
      if (this.ws === ws) this.ws = undefined;
      this.ready = false;
      if (this.stopped || !this.wanted()) return;
      this.timer = setTimeout(() => this.connect(), this.backoff);
      this.timer.unref?.();
      this.backoff = Math.min(this.backoff * 2, BACKOFF_MAX_MS);
    });
  }

  disconnect() {
    clearTimeout(this.timer);
    this.timer = undefined;
    const ws = this.ws;
    this.ws = undefined;
    ws?.close();
  }

  async stop() {
    this.stopped = true;
    this.disconnect();
    for (const pc of this.peers) { try { pc.close(); } catch { /* gone */ } }
    this.peers.clear();
    const s = this.loop;
    this.loop = undefined;
    if (s !== undefined) { s.closeAllConnections?.(); await new Promise(r => s.close(() => r())); }
  }

  /** Loopback copy of the pairing listener the data channels replay requests on. */
  async loopback() {
    if (this.loop !== undefined) return this.loop.address().port;
    const s = createServer(this.handler);
    await new Promise((resolve, reject) => { s.once('error', reject); s.listen(0, '127.0.0.1', resolve); });
    this.loop = s;
    return s.address().port;
  }

  /** Check a phone's signed offer and return this computer's signed answer. */
  async answer(text) {
    const o = JSON.parse(text);
    const d = this.host.devices.get(String(o?.d ?? ''));
    if (d === undefined || d.mode !== 'remember') return { error: '这台手机没有和电脑配对，或已被电脑断开。请回家连上同一个 WiFi，在电脑上点「让手机连我」重新扫码。', code: 'revoked' };
    const key = Buffer.from(d.token_hash, 'hex');
    if (typeof o.sdp !== 'string' || !sameHex(o.mac, hmacHex(key, offerText({ h: this.hostId, d: d.id, ts: o.ts, sdp: o.sdp })))) return { error: '连接信息校验没通过', code: 'bad-sign' };
    const sdp = await this.accept(o.sdp, d);
    return { sdp, mac: hmacHex(key, answerText({ h: this.hostId, d: d.id, ts: o.ts, sdp })) };
  }

  /** Answer one offer; the data channel that opens is bound to device `d`. */
  async accept(offer, d) {
    const ndc = await this.rtc();
    const PeerConnection = ndc.PeerConnection ?? ndc.default?.PeerConnection;
    const pc = new PeerConnection(`phone-${d.id.slice(0, 8)}`, { iceServers: STUN });
    this.peers.add(pc);
    const port = await this.loopback();
    const drop = () => { this.peers.delete(pc); try { pc.close(); } catch { /* gone */ } };
    pc.onStateChange(state => { if (state === 'failed' || state === 'closed') drop(); });
    pc.onDataChannel(dc => this.serve(dc, d.id, port, drop));
    // Answer once this computer knows its public address (first STUN answer) or gathering ends;
    // a blocked STUN server can hold the end back for a long time. Home addresses come first.
    const gathered = new Promise(resolve => {
      pc.onGatheringStateChange(state => { if (state === 'complete') resolve(); });
      pc.onLocalCandidate(c => { if (/ typ srflx /.test(c)) resolve(); });
    });
    pc.setRemoteDescription(offer, 'offer');
    await gathered;
    const local = pc.localDescription();
    if (local?.sdp === undefined) { drop(); throw new Error('no answer'); }
    return local.sdp;
  }

  /** One phone's data channel: auth with its credential, then HTTP requests replayed on loopback. */
  serve(dc, deviceId, port, drop) {
    let token;
    const open = new Map();
    const out = v => { try { if (dc.isOpen()) dc.sendMessage(JSON.stringify(v)); } catch { /* closed */ } };
    dc.onClosed(() => { for (const r of open.values()) r.destroy(); open.clear(); drop(); });
    dc.onMessage(raw => {
      let m;
      try { m = JSON.parse(String(raw)); } catch { return; }
      if (token === undefined) {
        const dev = m.t === 'auth' ? this.host.verify(m.token) : undefined;
        if (dev === undefined || dev.id !== deviceId) { out({ t: 'auth-fail' }); dc.close(); return; }
        token = m.token;
        out({ t: 'auth-ok' });
        return;
      }
      if (m.t === 'cancel') { open.get(m.id)?.destroy(); open.delete(m.id); return; }
      if (m.t !== 'req' || typeof m.path !== 'string' || !m.path.startsWith('/')) return;
      const headers = { authorization: `Bearer ${token}`, accept: String(m.headers?.accept ?? '*/*') };
      if (m.headers?.['content-type'] !== undefined) headers['content-type'] = String(m.headers['content-type']);
      const body = m.body === undefined ? undefined : Buffer.from(String(m.body), 'base64');
      if (body !== undefined) headers['content-length'] = body.length;
      const up = httpRequest({ host: '127.0.0.1', port, method: String(m.method ?? 'GET'), path: m.path, headers }, res => {
        out({ t: 'head', id: m.id, status: res.statusCode, headers: { 'content-type': res.headers['content-type'] ?? '' } });
        res.on('data', c => { for (let i = 0; i < c.length; i += CHUNK) out({ t: 'data', id: m.id, b: c.subarray(i, i + CHUNK).toString('base64') }); });
        res.on('end', () => { open.delete(m.id); out({ t: 'end', id: m.id }); });
        res.on('error', () => { open.delete(m.id); out({ t: 'end', id: m.id }); });
      });
      up.on('error', () => { open.delete(m.id); out({ t: 'head', id: m.id, status: BAD_GATEWAY, headers: {} }); out({ t: 'end', id: m.id }); });
      open.set(m.id, up);
      up.end(body);
    });
  }
}
