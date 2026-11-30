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
import { createServer, request as httpRequest } from 'node:http';
import WebSocket from 'ws';
import { loadJSON, saveJSON } from './pairing.mjs';

// 部署在 RackNerd 的中继，固定 IP + Let's Encrypt IP 证书（~/wiki/infra/access/hosts/racknerd.md，#2186 审稿 1）；自建或测试用环境变量换（plugin.mjs）。
export const DEFAULT_RELAY = 'https://23.94.57.60';
// 公共 STUN（只让两边各自看到自己的公网地址，不经它传数据）：Cloudflare、小米（国内可达）、Google。手机页同一份。
export const STUN = ['stun:stun.cloudflare.com:3478', 'stun:stun.miwifi.com:3478', 'stun:stun.l.google.com:19302'];
// 沿用 tunnel-relay CHALLENGE_PREFIX。
const CHALLENGE_PREFIX = 'bothouse-tunnel-relay-v1:';
// 重连退避沿用 #2314 tunnel-host.mjs（Kooyu 做法）：500 ms 起翻倍，最多 30 秒。
const BACKOFF_FIRST_MS = 500;
const BACKOFF_MAX_MS = 30_000;
// 数据通道单条消息要在 16 KiB 以内：MDN「Using WebRTC data channels · Understanding message size limits」说跨浏览器只有 16 KiB 以内稳。
// 原始字节按 8 KiB 切，base64 后约 11 KiB，加上外层字段仍在 16 KiB 内（#2186 审稿 3：原来 16 KiB 切完实测 21 KiB）。
const CHUNK = 8 * 1024;
// 任何一条 JSON 超过这个字节数就拆成几段发（手机页同一份），留出外层字段的余量。
export const FRAME_MAX = 12 * 1024;
// 缓冲超过这么多就先停读本机响应，等发出去再接着读（#2186 审稿 3 背压）；量级取 WebRTC 常见做法 1 MiB。
const HIGH_WATER = 1024 * 1024;
// 手机签名里的时间和电脑时钟差超过这么久就拒（防重放）；取中继最长等待 120 秒（tunnel-relay requestTimeoutMs）。
const OFFER_MAX_AGE_MS = 120_000;
// 一台设备同时最多这么多条直连，多出来关最旧的（#2186 审稿 5：重放的 offer 不能无限开连接）；手机 + 一次重连留余量。
const PEERS_PER_DEVICE = 3;
// 电脑端收集地址最多等这么久，超时就用已拿到的地址答复（#2186 审稿 5）。
const GATHER_MAX_MS = 5000;
const BAD_GATEWAY = 502;
// 本机响应里透传给手机的头（#2186 审稿 10），同 pairing.mjs PASS_RESPONSE 的思路，加上跳转。
const PASS_HEADERS = ['content-type', 'content-disposition', 'cache-control', 'etag', 'last-modified', 'location', 'content-range', 'accept-ranges']; // 来源：RFC 9110 15.6.3 Bad Gateway，连不上本机转接口时回它

const hmacHex = (key, text) => createHmac('sha256', key).update(text).digest('hex');
/** One JSON message as data-channel strings, split into pieces when it would exceed FRAME_MAX (the phone page reassembles). */
export function frames(value, nextId) {
  const text = JSON.stringify(value);
  if (Buffer.byteLength(text) <= FRAME_MAX) return [text];
  // Split by characters; a quarter of the byte limit keeps even all-CJK text inside it.
  const step = FRAME_MAX >> 2, n = Math.ceil(text.length / step), f = nextId();
  return Array.from({ length: n }, (_, i) => JSON.stringify({ t: 'frag', f, i, n, s: text.slice(i * step, (i + 1) * step) }));
}
/** Reassembles pieces made by frames(); returns the whole message text when complete, else undefined. */
export function unframer() {
  const parts = new Map();
  return m => {
    let p = parts.get(m.f);
    if (p === undefined) parts.set(m.f, p = { got: 0, s: [] });
    if (p.s[m.i] === undefined) p.got += 1;
    p.s[m.i] = String(m.s);
    if (p.got < m.n) return undefined;
    parts.delete(m.f);
    return p.s.join('');
  };
}
const sameHex = (a, b) => typeof a === 'string' && typeof b === 'string' && a.length === b.length && timingSafeEqual(Buffer.from(a), Buffer.from(b));
/** What the phone signs, and what this computer signs back (the phone page builds the same strings). */
export const offerText = ({ h, d, ts, sdp }) => `${h}|${d}|${ts}|offer|${sdp}`;
export const answerText = ({ h, d, ts, sdp }) => `${h}|${d}|${ts}|answer|${sdp}`;
/** #2186 多人：朋友的加入请求和电脑的答复（HMAC 键 = sha256(邀请秘密)，即电脑存的邀请哈希的原始字节）。 */
export const joinText = ({ h, inv, th, name, ts }) => `${h}|join|${inv}|${th}|${ts}|${name}`;
export const joinedText = ({ h, th, d, ts }) => `${h}|joined|${th}|${d}|${ts}`;
// 主人页长轮询一次最多挂这么久，来源：沿用中继 requestTimeoutMs 的量级再留余量（低于常见代理 60 秒空闲断开）。
const JOIN_WAIT_MS = 25_000;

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

/** #2186: the link the owner sends a friend (secret in the fragment, never sent to the server). */
export function inviteURL({ relay, hostId, secret, name }) {
  const q = new URLSearchParams({ h: hostId, i: secret, n: name });
  return `${relay.replace(/\/+$/, '')}/m#${q}`;
}

/** The address a paired phone keeps as its home-screen icon: our page, with what it needs in the fragment (never sent to the server). */
export function outsideURL({ relay, hostId, device, token, name }) {
  const q = new URLSearchParams({ h: hostId, d: device.id, t: token, n: name });
  return `${relay.replace(/\/+$/, '')}/m#${q}`;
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
  constructor({ host, handler, identityFile, relay = DEFAULT_RELAY, logger, rtc = () => import('node-datachannel'), name = 'bothouse' }) {
    this.name = name;
    // #2186 多人：等主人同意的加入请求，按朋友凭证哈希；主人页长轮询的等待者。
    this.joins = new Map();
    this.joinWaiters = new Set();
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
    // device id -> its open peer connections, oldest first (kick closes them; cap per device).
    this.byDevice = new Map();
    // offers already answered (by signature) within OFFER_MAX_AGE_MS: a replay is refused.
    this.seen = new Map();
    this.loop = undefined;
    this.ready = false;
    this.readyWaiters = [];
  }

  /** Resolves true once signed in to the relay, false after `ms` (#2186 审稿 11). */
  whenReady(ms) {
    if (this.ready) return Promise.resolve(true);
    return new Promise(resolve => {
      const t = setTimeout(() => { this.readyWaiters = this.readyWaiters.filter(w => w !== done); resolve(false); }, ms);
      const done = () => { clearTimeout(t); resolve(true); };
      this.readyWaiters.push(done);
    });
  }

  get hostId() { return this.identity.hostId; }

  wanted() { return this.host.invitesLive() || this.host.list().some(d => d.mode === 'remember' && d.kind === 'browser'); }

  /** #2186: a fresh invite link for a friend. */
  invite() {
    const { secret, expires_at } = this.host.newInvite();
    this.check();
    return { url: inviteURL({ relay: this.relay, hostId: this.hostId, secret, name: this.name }), expires_at };
  }

  joinList() { return [...this.joins.entries()].map(([id, j]) => ({ id, name: j.name, at: j.at })); }

  /** The owner page's long poll: pending join requests now, or as soon as one arrives. */
  waitJoins(wait, res) {
    const now = this.joinList();
    if (!wait || now.length > 0) return Promise.resolve(now);
    return new Promise(resolve => {
      const done = () => { clearTimeout(t); this.joinWaiters.delete(done); resolve(this.joinList()); };
      const t = setTimeout(done, JOIN_WAIT_MS);
      this.joinWaiters.add(done);
      res?.on?.('close', done);
    });
  }

  decide(id, approve) {
    const j = this.joins.get(id);
    if (j === undefined) return false;
    this.joins.delete(id);
    j.resolve(approve);
    return true;
  }

  /** A friend's signed join: waits for the owner's yes, then lets the friend's own credential in. */
  async join(o) {
    const { inv, th, name } = o.join ?? {};
    const record = this.host.invite(inv);
    if (record === undefined) return { error: '这个邀请链接已过期或无效，请向主人要新的。', code: 'invite-gone' };
    const key = Buffer.from(String(inv), 'hex');
    const nm = String(name ?? '').trim().slice(0, 40);
    if (!/^[0-9a-f]{64}$/.test(String(th)) || !sameHex(o.mac, hmacHex(key, joinText({ h: this.hostId, inv, th, name: nm, ts: o.ts })))) return { error: '连接信息校验没通过', code: 'bad-sign' };
    if (!Number.isFinite(o.ts) || Math.abs(Date.now() - o.ts) > OFFER_MAX_AGE_MS) return { error: '连接信息过期了，请再试一次。', code: 'stale' };
    const reply = d => ({ d, mac: hmacHex(key, joinedText({ h: this.hostId, th, d, ts: o.ts })) });
    // The relay gives up on a held request after a while and the friend's page asks again: the same
    // friend (same credential hash) finds the request still pending, or the yes already given.
    const already = [...this.host.devices.values()].find(d => d.token_hash === th && d.guest === true);
    if (already !== undefined) return reply(already.id);
    if (record.device !== undefined) return { error: '这个邀请链接已用过，请向主人要新的。', code: 'invite-gone' };
    let j = this.joins.get(th);
    if (j === undefined) {
      let resolve;
      const decided = new Promise(r => { resolve = r; });
      j = { name: nm || '朋友', at: Date.now(), resolve, decided };
      this.joins.set(th, j);
      for (const w of [...this.joinWaiters]) w();
      this.logger?.info?.('conest-collab: %s asks to join', j.name);
    }
    const yes = await j.decided;
    if (!yes) return { error: '主人没有同意你加入。', code: 'denied' };
    const d = [...this.host.devices.values()].find(x => x.token_hash === th) ?? this.host.admit(inv, { token_hash: th, name: j.name });
    this.check();
    return reply(d.id);
  }

  /** Connect or disconnect to match whether a remembered phone exists. */
  check() {
    if (this.stopped) return;
    if (this.wanted()) { if (this.ws === undefined && this.timer === undefined) this.connect(); }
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
        for (const w of this.readyWaiters.splice(0)) w();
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
    this.loopP = undefined;
    if (s !== undefined) { s.closeAllConnections?.(); await new Promise(r => s.close(() => r())); }
  }

  /** Loopback copy of the pairing listener the data channels replay requests on (one, even when two phones arrive at once). */
  loopback() {
    this.loopP ??= new Promise((resolve, reject) => {
      const s = createServer(this.handler);
      s.once('error', err => { this.loopP = undefined; reject(err); });
      s.listen(0, '127.0.0.1', () => { this.loop = s; resolve(s.address().port); });
    });
    return this.loopP;
  }

  /** A device was kicked or forgotten: end its direct links now, so its page learns at once. */
  dropDevice(id) {
    for (const pc of [...(this.byDevice.get(id) ?? [])]) { try { pc.close(); } catch { /* gone */ } }
    this.byDevice.delete(id);
    this.check();
  }

  /** Signed time near now and not answered before (#2186 审稿 5). */
  fresh(ts, mac) {
    const now = Date.now();
    for (const [k, at] of this.seen) if (now - at > OFFER_MAX_AGE_MS) this.seen.delete(k);
    if (!Number.isFinite(ts) || Math.abs(now - ts) > OFFER_MAX_AGE_MS || this.seen.has(mac)) return false;
    this.seen.set(mac, now);
    return true;
  }

  /** Check a phone's signed offer and return this computer's signed answer. */
  async answer(text) {
    const o = JSON.parse(text);
    if (o?.join !== undefined) return this.join(o);
    const d = this.host.devices.get(String(o?.d ?? ''));
    if (d === undefined || d.mode !== 'remember') return { error: '这台手机没有和电脑配对，或已被电脑断开。请回家连上同一个 WiFi，在电脑上点「让手机连我」重新扫码。', code: 'revoked' };
    const key = Buffer.from(d.token_hash, 'hex');
    if (typeof o.sdp !== 'string' || !sameHex(o.mac, hmacHex(key, offerText({ h: this.hostId, d: d.id, ts: o.ts, sdp: o.sdp })))) return { error: '连接信息校验没通过', code: 'bad-sign' };
    if (!this.fresh(o.ts, o.mac)) return { error: '连接信息过期了（手机时间和电脑差太多，或是旧的请求），请再试一次。', code: 'stale' };
    const sdp = await this.accept(o.sdp, d);
    return { sdp, mac: hmacHex(key, answerText({ h: this.hostId, d: d.id, ts: o.ts, sdp })) };
  }

  /** Answer one offer; the data channel that opens is bound to device `d`. */
  async accept(offer, d) {
    const ndc = await this.rtc();
    const PeerConnection = ndc.PeerConnection ?? ndc.default?.PeerConnection;
    const pc = new PeerConnection(`phone-${d.id.slice(0, 8)}`, { iceServers: STUN });
    this.peers.add(pc);
    let mine = this.byDevice.get(d.id);
    if (mine === undefined) this.byDevice.set(d.id, mine = []);
    mine.push(pc);
    while (mine.length > PEERS_PER_DEVICE) { try { mine.shift().close(); } catch { /* gone */ } }
    const drop = () => {
      this.peers.delete(pc);
      const list = this.byDevice.get(d.id);
      if (list !== undefined) { const i = list.indexOf(pc); if (i >= 0) list.splice(i, 1); if (list.length === 0) this.byDevice.delete(d.id); }
      try { pc.close(); } catch { /* gone */ }
    };
    const port = await this.loopback();
    pc.onStateChange(state => { if (state === 'failed' || state === 'closed') drop(); });
    pc.onDataChannel(dc => this.serve(dc, d.id, port, drop));
    // Answer once this computer knows its public address (first STUN answer) or gathering ends;
    // a blocked STUN server can hold the end back for a long time. Home addresses come first.
    const gathered = new Promise(resolve => {
      setTimeout(resolve, GATHER_MAX_MS).unref?.();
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
    let token, fid = 0;
    const open = new Map();
    const paused = new Set();
    const join = unframer();
    // Returns false once the channel is gone; the caller then stops reading what it was sending.
    const out = v => {
      try {
        if (!dc.isOpen()) return false;
        for (const f of frames(v, () => ++fid)) dc.sendMessage(f);
        return true;
      } catch { return false; }
    };
    // Backpressure: past HIGH_WATER stop reading local responses until the buffer drains.
    try { dc.setBufferedAmountLowThreshold(HIGH_WATER >> 2); } catch { /* old binding */ }
    dc.onBufferedAmountLow?.(() => { for (const r of paused) r.resume(); paused.clear(); });
    const full = () => { try { return dc.bufferedAmount() > HIGH_WATER; } catch { return false; } };
    dc.onClosed(() => { for (const r of open.values()) r.destroy(); open.clear(); drop(); });
    dc.onMessage(raw => {
      let m;
      try { m = JSON.parse(String(raw)); } catch { return; }
      if (m.t === 'frag') { const whole = join(m); if (whole === undefined) return; try { m = JSON.parse(whole); } catch { return; } }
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
        const headers = {};
        for (const k of PASS_HEADERS) if (res.headers[k] !== undefined) headers[k] = String(res.headers[k]);
        out({ t: 'head', id: m.id, status: res.statusCode, headers });
        res.on('data', c => {
          for (let i = 0; i < c.length; i += CHUNK) {
            if (!out({ t: 'data', id: m.id, b: c.subarray(i, i + CHUNK).toString('base64') })) { res.destroy(); return; }
          }
          if (full()) { res.pause(); paused.add(res); }
        });
        res.on('end', () => { open.delete(m.id); out({ t: 'end', id: m.id }); });
        res.on('error', () => { open.delete(m.id); out({ t: 'end', id: m.id }); });
      });
      up.on('error', () => { open.delete(m.id); out({ t: 'head', id: m.id, status: BAD_GATEWAY, headers: {} }); out({ t: 'end', id: m.id }); });
      open.set(m.id, up);
      up.end(body);
    });
  }
}
