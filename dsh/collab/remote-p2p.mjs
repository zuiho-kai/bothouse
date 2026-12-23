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
import { createHash, createHmac, createPrivateKey, createPublicKey, generateKeyPairSync, randomBytes, sign, timingSafeEqual, verify as verifySig } from 'node:crypto';
import { execFile } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { createServer, request as httpRequest } from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRequire } from 'node:module';
import WebSocket from 'ws';
import { PairError, inviteId, loadJSON, phoneName, saveJSON } from './pairing.mjs';

// Remote signaling relay URL. Empty by default so installations remain LAN-only unless
// configured via CONEST_COLLAB_PHONE_RELAY or plugin config `phoneRelay`.
export const DEFAULT_RELAY = '';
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
// #2902: x-collab-pair lets a computer driving this one over the channel tell "kicked" from other 401s.
const PASS_HEADERS = ['content-type', 'content-disposition', 'cache-control', 'etag', 'last-modified', 'location', 'content-range', 'accept-ranges', 'x-collab-pair'];
// #2902: request headers a channel request may carry (pairing.mjs PASS_REQUEST; Authorization is set here from the channel's credential).
const PASS_REQUEST = ['accept', 'accept-language', 'content-type', 'if-none-match', 'if-modified-since', 'range', 'last-event-id', 'cache-control']; // 来源：RFC 9110 15.6.3 Bad Gateway，连不上本机转接口时回它

// #2902 同 Wi-Fi 直连：还没认证的通道最多这么多条（多了关最旧的），通道开了这么久还没认证/配上就关。
// 30 秒：配对码是在通道建好之后才发，人已经在输入框前；电脑端连上即发。
const LAN_PENDING_MAX = 8;
const LAN_AUTH_MS = 30_000;
// 签名串的前缀，换算法时换版本号。
export const LAN_SIG_PREFIX = 'bh-lan-answer-v1';
const LAN_SDP_MAX = 32 * 1024;

/** The DTLS fingerprint an SDP announces (first a=fingerprint line), lower-cased; undefined when none. */
export const sdpFingerprint = sdp => (/^a=fingerprint:[ \t]*(\S+[ \t]+\S+)/mi.exec(String(sdp ?? '')) ?? [])[1]?.toLowerCase().replace(/[ \t]+/, ' ');
/** What this computer signs when answering on the same Wi-Fi: binds its answer (and DTLS key) to the asker's nonce and DTLS key. */
export const lanAnswerText = ({ hostId, nonce, offerFp, sdp }) => `${LAN_SIG_PREFIX}|${hostId}|${nonce}|${offerFp}|${sdp}`;
/** hostId of a base64 SPKI Ed25519 public key (same as loadIdentity). */
export const hostIdOf = publicKey => createHash('sha256').update(Buffer.from(String(publicKey ?? ''), 'base64')).digest('hex');

/**
 * #2902: the asking side's check of a signed same-Wi-Fi answer. True only when the key hashes to
 * `hostId`, the signature covers our nonce and our own offer's DTLS fingerprint, and the answer
 * carries a fingerprint (so the DTLS handshake that follows can only finish with that computer).
 */
export function verifyLanAnswer({ hostId, publicKey, nonce, offer, sdp, sig }) {
  try {
    if (typeof hostId !== 'string' || hostIdOf(publicKey) !== hostId) return false;
    const offerFp = sdpFingerprint(offer);
    if (offerFp === undefined || sdpFingerprint(sdp) === undefined) return false;
    const key = createPublicKey({ key: Buffer.from(publicKey, 'base64'), format: 'der', type: 'spki' });
    return verifySig(null, Buffer.from(lanAnswerText({ hostId, nonce, offerFp, sdp })), key, Buffer.from(String(sig ?? ''), 'base64'));
  } catch { return false; }
}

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
    // #2186 审稿 3: a piece out of range, or too many messages half-built, is dropped (no unbounded memory).
    if (!Number.isInteger(m.n) || m.n < 1 || m.n > FRAG_MAX_PARTS || !Number.isInteger(m.i) || m.i < 0 || m.i >= m.n) return undefined;
    // #2186 二审 P1-4 小边角: a piece is text and never bigger than one frames() chunk; reject the rest
    // before it is stored, so 1024 slots can not be filled with arbitrarily large strings.
    if (typeof m.s !== 'string' || Buffer.byteLength(m.s) > FRAG_PART_MAX) return undefined;
    let p = parts.get(m.f);
    if (p === undefined) {
      if (parts.size >= FRAG_MAX_OPEN) return undefined;
      parts.set(m.f, p = { got: 0, n: m.n, s: [] });
    }
    if (p.n !== m.n) return undefined;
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
/** #2186 多人：朋友的加入请求和电脑的答复。inv = inviteId(秘密)（经中继），签名键 = inviteKey(秘密)（不出两端，审稿 P0-2）。 */
export const joinText = ({ h, inv, th, name, ts }) => `${h}|join|${inv}|${th}|${ts}|${name}`;
export const joinedText = ({ h, th, d, ts }) => `${h}|joined|${th}|${d}|${ts}`;
// 主人页长轮询一次最多挂这么久，来源：沿用中继 requestTimeoutMs 的量级再留余量（低于常见代理 60 秒空闲断开）。
const JOIN_WAIT_MS = 25_000;
// 同时等主人同意的加入请求最多这么多，多的直接回「人太多」（#2186 审稿 9）；一次邀请一般一两个人，留余量。
const JOINS_MAX = 5;
// 朋友页关掉后（中继转来 cancel、或不再重发）这么久没人再问就撤掉这条请求（#2186 审稿 8/9）；朋友页 504 后立刻重发，30 秒足够接上。
const JOIN_IDLE_MS = 30_000;
// 分片拼装：一条消息最多这么多段、同时最多拼这么多条（#2186 审稿 3）。12 KiB 一段 × 1024 段 ≈ 12 MiB，够上限内的附件。
const FRAG_MAX_PARTS = 1024;
const FRAG_MAX_OPEN = 16;
// 单段 m.s 的上限（#2186 二审 P1-4 小边角）：frames() 按 12 KiB 的 1/4 字符切，最坏全 CJK 也只有 9 KiB
// 左右；这里放到 FRAME_MAX 本身，正常大文件/长消息不受影响，认证后的手机也没法用一段塞爆内存。
const FRAG_PART_MAX = FRAME_MAX;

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
  if (install === false) throw new Error('node-datachannel is not installed');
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
   * @param {{ host: import('./pairing.mjs').PairHost, handler: Function, identityFile: string, relay?: string, logger?: any, rtc?: (options?: { install?: false }) => Promise<any> }} opts
   */
  constructor({ host, handler, identityFile, relay = DEFAULT_RELAY, logger, rtc = options => loadDatachannel({ logger, ...options }), name = 'bothouse' }) {
    this.name = name;
    // #2186 多人：等主人同意的加入请求，按朋友凭证哈希；主人页长轮询的等待者。
    this.joins = new Map();
    this.joinWaiters = new Set();
    this.joinV = 0;
    // relay request id -> abort, so a friend who closes the page withdraws the request (#2186 审稿 8).
    this.signals = new Map();
    this.onJoins = undefined;
    this.host = host;
    this.handler = handler;
    this.identity = loadIdentity(identityFile);
    this.relay = String(relay ?? '').trim();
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

  /** Resolves true once signed in to the relay, false after `ms` (or immediately when no relay is configured). */
  whenReady(ms) {
    if (!this.relay) return Promise.resolve(false);
    if (this.ready) return Promise.resolve(true);
    return new Promise(resolve => {
      const t = setTimeout(() => { this.readyWaiters = this.readyWaiters.filter(w => w !== done); resolve(false); }, ms);
      const done = () => { clearTimeout(t); resolve(true); };
      this.readyWaiters.push(done);
    });
  }

  get hostId() { return this.identity.hostId; }

  wanted() { return this.host.invitesLive() || this.host.list().some(d => d.mode === 'remember' && d.kind === 'browser' && d.legacy !== true); }

  async inviteStatus({ install = false } = {}) {
    if (!this.relay) {
      return {
        available: false,
        code: 'relay-unconfigured',
        error: '未配置远程中继服务（CONEST_COLLAB_PHONE_RELAY），当前仅支持局域网配对。',
      };
    }
    try {
      await this.rtc(install ? {} : { install: false });
      return { available: true };
    } catch (e) {
      return { available: false, code: 'no-rtc', error: install
        ? '安装直连组件失败：' + e.message
        : '邀请朋友要用直连组件，本机还没装好；点「安装直连组件」后就能邀请。手机扫码和配对不受影响。' };
    }
  }

  /** Fresh invite link for a friend; requires an explicitly configured relay and WebRTC support. */
  async invite() {
    if (!this.relay) return { error: '未配置远程中继服务（CONEST_COLLAB_PHONE_RELAY），当前仅支持局域网配对。', code: 'relay-unconfigured' };
    // A build without the direct-link library (node-datachannel) can not let a friend in; say so instead of a dead link.
    try { await this.rtc(); } catch { return { error: '这个版本还不能邀请朋友（缺直连组件），请用装了 DSH 的完整版。', code: 'no-rtc' }; }
    const { secret, expires_at } = this.host.newInvite();
    this.check();
    if (!await this.whenReady(3000)) {
      this.host.dropInvite(inviteId(secret));
      return { error: '连不上我们的服务器，邀请链接发出去朋友也打不开。检查一下这台电脑的网络再试。', code: 'relay-down' };
    }
    return { url: inviteURL({ relay: this.relay, hostId: this.hostId, secret, name: this.name }), expires_at };
  }

  joinList() {
    for (const [th, j] of this.joins) if (this.host.invite(j.inv) === undefined) this.endJoin(th, { gone: true });
    return [...this.joins.values()].map(j => ({ id: j.id, name: j.name, at: j.at }));
  }

  /** The list changed: wake the owner pages waiting on it. */
  joinsChanged() {
    this.joinV += 1;
    for (const w of [...this.joinWaiters]) w();
    try { this.onJoins?.(this.joinList()); } catch { /* the page's own business */ }
  }

  /**
   * The owner page's long poll: the pending join requests with a version; answers at once when the
   * list changed since `since`, else as soon as it changes (#2186 审稿 6: no spinning on an unchanged list).
   */
  waitJoins(wait, since, res) {
    const now = () => ({ v: this.joinV, joins: this.joinList() });
    if (!wait || String(since ?? '') !== String(this.joinV)) return Promise.resolve(now());
    return new Promise(resolve => {
      const done = () => { clearTimeout(t); this.joinWaiters.delete(done); resolve(now()); };
      const t = setTimeout(done, JOIN_WAIT_MS);
      this.joinWaiters.add(done);
      res?.on?.('close', done);
    });
  }

  endJoin(th, outcome) {
    const j = this.joins.get(th);
    if (j === undefined) return;
    this.joins.delete(th);
    clearTimeout(j.idle);
    j.resolve(outcome);
    this.joinsChanged();
  }

  /**
   * The owner's yes or no. A no ends the link (#2186 审稿 9). A yes lets this friend in now, and
   * says so when it can't (the link was used or ran out meanwhile); others waiting on the same
   * link are told it is used.
   */
  decide(id, approve) {
    const hit = [...this.joins.entries()].find(([, j]) => j.id === id);
    if (hit === undefined) return { ok: false, error: '这个加入请求已经没了（朋友关了页面或超时）', code: 'missing' };
    const [th, j] = hit;
    const others = () => { for (const [t, x] of [...this.joins]) if (x.inv === j.inv) this.endJoin(t, { gone: true }); };
    if (!approve) {
      this.host.dropInvite(j.inv);
      this.endJoin(th, { denied: true });
      others();
      return { ok: true };
    }
    let device;
    try { device = this.host.admit(j.inv, { token_hash: th, name: j.name }); }
    catch (err) { this.endJoin(th, { gone: true }); return { ok: false, error: err.message, code: 'invite-gone' }; }
    this.endJoin(th, { device });
    others();
    this.check();
    return { ok: true };
  }

  /** A friend's signed join: waits for the owner's yes, then lets the friend's own credential in. */
  async join(o, signal) {
    const { inv, th, name } = o.join ?? {};
    const record = this.host.invite(inv);
    if (record === undefined) return { error: '这个邀请链接已过期、已用过或主人没同意，请向主人要新的。', code: 'invite-gone' };
    const key = record.key;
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
      if (this.joins.size >= JOINS_MAX) return { error: '现在等主人同意的人太多了，过一会儿再试。', code: 'busy' };
      let resolve;
      const decided = new Promise(r => { resolve = r; });
      j = { id: randomBytes(16).toString('hex'), inv, name: nm || '朋友', at: Date.now(), resolve, decided, waiting: 0, idle: undefined };
      this.joins.set(th, j);
      this.logger?.info?.('conest-collab: %s asks to join', j.name);
      this.joinsChanged();
    }
    j.waiting += 1;
    clearTimeout(j.idle);
    let outcome;
    try {
      outcome = await new Promise(resolve => {
        j.decided.then(resolve);
        if (signal?.aborted) resolve({ left: true });
        signal?.addEventListener?.('abort', () => resolve({ left: true }), { once: true });
      });
    } finally {
      j.waiting -= 1;
      // Nobody asks any more (the friend closed the page): withdraw it after a while.
      if (j.waiting === 0 && this.joins.get(th) === j) {
        j.idle = setTimeout(() => this.endJoin(th, { gone: true }), JOIN_IDLE_MS);
        j.idle.unref?.();
      }
    }
    if (outcome.left) return { error: 'cancelled', code: 'cancelled' };
    if (outcome.denied) return { error: '主人没有同意你加入。', code: 'denied' };
    if (outcome.gone) return { error: '这个邀请链接已用过或过期，请向主人要新的。', code: 'invite-gone' };
    return reply(outcome.device.id);
  }

  /** Connect or disconnect to match whether a relay is configured and a remembered phone exists. */
  check() {
    if (this.stopped) return;
    if (!this.relay) {
      this.disconnect();
      return;
    }
    if (this.wanted()) {
      // #2190 审查 3: load (install once, without DSH) the WebRTC module now, not while a phone waits for its answer.
      this.rtcReady ??= this.rtc().catch(error => { this.rtcReady = undefined; this.logger?.warn?.('conest-collab: phone from outside unavailable: %s', error?.message ?? error); });
      if (this.ws === undefined && this.timer === undefined) this.connect();
    }
    else this.disconnect();
  }

  connect() {
    this.timer = undefined;
    if (this.stopped || !this.relay) return;
    const ws = this.ws = new WebSocket(new URL('/v1/host', this.relay.replace(/^http/, 'ws')));
    // #2186 二审 P1-4: the asks this socket is holding. If it drops, only these are aborted and removed;
    // a controller made by the connection opened next is not in this map, so a late close can not
    // withdraw a request that already arrived on the new socket. AbortController.abort() is idempotent.
    const held = new Map();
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
        const ac = new AbortController();
        this.signals.set(m.id, ac);
        held.set(m.id, ac);
        this.answer(Buffer.from(String(m.body), 'base64').toString('utf8'), ac.signal)
          .catch(err => ({ error: String(err?.message ?? err) }))
          .then(reply => {
            held.delete(m.id);
            if (this.signals.get(m.id) === ac) this.signals.delete(m.id);
            if (!ac.signal.aborted && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'signal-reply', id: m.id, body: Buffer.from(JSON.stringify(reply)).toString('base64') }));
          });
      } else if (m.type === 'cancel' && typeof m.id === 'string') {
        // #2186 审稿 8: the asker went away (closed the page, or the relay stopped waiting).
        this.signals.get(m.id)?.abort();
        this.signals.delete(m.id);
        held.delete(m.id);
      }
    });
    ws.on('close', () => {
      if (this.ws === ws) this.ws = undefined;
      this.ready = false;
      // #2186 二审 P1-4: no answer can reach the relay any more; let every ask this socket held end,
      // so a friend's pending join counts as left and is withdrawn after JOIN_IDLE_MS.
      for (const [id, ac] of held) { ac.abort(); if (this.signals.get(id) === ac) this.signals.delete(id); }
      held.clear();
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

  /** End every relayed ask still waiting for an answer. */
  abortSignals() {
    for (const ac of this.signals.values()) ac.abort();
    this.signals.clear();
  }

  async stop() {
    this.stopped = true;
    this.abortSignals();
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
      s.listen(0, '127.0.0.1', () => { if (this.stopped) { s.close(); return reject(new Error('stopped')); } this.loop = s; resolve(s.address().port); });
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
    // #2186 审稿 5: remember an offer until its signed time is out of the window, not 120 s from now —
    // a phone clock ahead by 100 s would otherwise be replayable 121 s later.
    for (const [k, until] of this.seen) if (now > until) this.seen.delete(k);
    if (!Number.isFinite(ts) || Math.abs(now - ts) > OFFER_MAX_AGE_MS || this.seen.has(mac)) return false;
    this.seen.set(mac, ts + OFFER_MAX_AGE_MS);
    return true;
  }

  /** Check a phone's signed offer and return this computer's signed answer. */
  async answer(text, signal) {
    const o = JSON.parse(text);
    if (o?.join !== undefined) return this.join(o, signal);
    const d = this.host.devices.get(String(o?.d ?? ''));
    // #2902: a phone whose credential went over plain http on the Wi-Fi is retired until it pairs again.
    if (d === undefined || d.mode !== 'remember' || d.legacy === true) return { error: '这台手机没有和电脑配对，或已被电脑断开。请回家连上同一个 WiFi，在电脑上点「让手机连我」重新扫码。', code: 'revoked' };
    const key = Buffer.from(d.token_hash, 'hex');
    if (typeof o.sdp !== 'string' || !sameHex(o.mac, hmacHex(key, offerText({ h: this.hostId, d: d.id, ts: o.ts, sdp: o.sdp })))) return { error: '连接信息校验没通过', code: 'bad-sign' };
    if (!this.fresh(o.ts, o.mac)) return { error: '连接信息过期了（手机时间和电脑差太多，或是旧的请求），请再试一次。', code: 'stale' };
    const sdp = await this.accept(o.sdp, d);
    return { sdp, mac: hmacHex(key, answerText({ h: this.hostId, d: d.id, ts: o.ts, sdp })) };
  }

  /**
   * #2902: a computer or phone on the same Wi-Fi asks over the pairing port (plain http). No
   * credential travels there: we answer its offer, sign the answer with this computer's Ed25519
   * key (bound to the asker's nonce and its DTLS fingerprint) and only inside the encrypted data
   * channel does it prove a remembered credential or send the pairing number.
   */
  async lanAnswer(body, { address } = {}) {
    const sdp = body?.sdp, nonce = body?.nonce;
    if (typeof sdp !== 'string' || sdp.length > LAN_SDP_MAX || typeof nonce !== 'string' || !/^[A-Za-z0-9_-]{16,128}$/.test(nonce)) throw new PairError('mode', 'bad offer');
    const offerFp = sdpFingerprint(sdp);
    if (offerFp === undefined) throw new PairError('mode', 'bad offer');
    // Same Wi-Fi: host addresses are enough, no STUN.
    const answer = await this.accept(sdp, undefined, { iceServers: [], address });
    const { hostId, publicKey, privateKey } = this.identity;
    const sig = sign(null, Buffer.from(lanAnswerText({ hostId, nonce, offerFp, sdp: answer })), privateKey).toString('base64');
    return { sdp: answer, hostId, publicKey, sig };
  }

  /** Register an open peer connection under a device (kick closes them; cap per device). */
  bind(deviceId, pc) {
    let mine = this.byDevice.get(deviceId);
    if (mine === undefined) this.byDevice.set(deviceId, mine = []);
    if (mine.includes(pc)) return;
    mine.push(pc);
    while (mine.length > PEERS_PER_DEVICE) { const old = mine.shift(); this.peers.delete(old); try { old.close(); } catch { /* gone */ } }
  }

  /**
   * Answer one offer. With a device `d` (from outside, offer signed with its credential) the data
   * channel is bound to it; without (#2902 same Wi-Fi) the channel must authenticate or pair inside.
   */
  async accept(offer, d, { iceServers = STUN, address } = {}) {
    const ndc = await this.rtc();
    const PeerConnection = ndc.PeerConnection ?? ndc.default?.PeerConnection;
    const pc = new PeerConnection(d === undefined ? 'lan' : `phone-${d.id.slice(0, 8)}`, { iceServers });
    this.peers.add(pc);
    if (d !== undefined) this.bind(d.id, pc);
    else {
      this.lanPending ??= [];
      this.lanPending.push(pc);
      while (this.lanPending.length > LAN_PENDING_MAX) { const old = this.lanPending.shift(); this.peers.delete(old); try { old.close(); } catch { /* gone */ } }
    }
    const drop = () => {
      this.peers.delete(pc);
      if (this.lanPending !== undefined) { const i = this.lanPending.indexOf(pc); if (i >= 0) this.lanPending.splice(i, 1); }
      for (const [id, list] of this.byDevice) { const i = list.indexOf(pc); if (i >= 0) list.splice(i, 1); if (list.length === 0) this.byDevice.delete(id); }
      try { pc.close(); } catch { /* gone */ }
    };
    const port = await this.loopback();
    let dead;
    const died = new Promise(r => { dead = r; });
    pc.onStateChange(state => { if (state === 'failed' || state === 'closed') { drop(); dead(); } });
    pc.onDataChannel(dc => this.serve(dc, d?.id, port, drop, d === undefined ? { pc, address } : undefined));
    // Answer once this computer knows its public address (first STUN answer) or gathering ends;
    // a blocked STUN server can hold the end back for a long time. Home addresses come first.
    // A connection that dies meanwhile ends the wait at once (#2186 审稿 5).
    const gathered = new Promise(resolve => {
      died.then(resolve);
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

  /**
   * One data channel: auth with a credential (or, #2902 on the same Wi-Fi, pair with the number),
   * then HTTP requests replayed on loopback. `lan` = { pc, address } for a same-Wi-Fi channel, which
   * may authenticate as any device and may pair; otherwise only device `deviceId` may authenticate.
   */
  serve(dc, deviceId, port, drop, lan) {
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
    // #2902: a same-Wi-Fi channel that neither authenticates nor pairs in time is closed.
    const deadline = lan === undefined ? undefined : setTimeout(() => { if (token === undefined) { try { dc.close(); } catch { /* gone */ } drop(); } }, LAN_AUTH_MS);
    deadline?.unref?.();
    dc.onClosed(() => { clearTimeout(deadline); for (const r of open.values()) r.destroy(); open.clear(); for (const r of paused) r.destroy(); paused.clear(); drop(); });
    const authed = (dev, credential) => {
      token = credential;
      clearTimeout(deadline);
      if (lan !== undefined) {
        const i = this.lanPending?.indexOf(lan.pc) ?? -1;
        if (i >= 0) this.lanPending.splice(i, 1);
        this.bind(dev.id, lan.pc);
      }
    };
    dc.onMessage(raw => {
      let m;
      try { m = JSON.parse(String(raw)); } catch { return; }
      // #2186 审稿 3: nothing is reassembled before the phone proved who it is (auth is one small message).
      if (m.t === 'frag' && token === undefined) { out({ t: 'auth-fail' }); dc.close(); return; }
      if (m.t === 'frag') { const whole = join(m); if (whole === undefined) return; try { m = JSON.parse(whole); } catch { return; } }
      if (token === undefined) {
        if (m.t === 'claim' && lan !== undefined) { this.lanClaim(m, lan, out, authed); return; }
        const dev = m.t === 'auth' ? this.host.verify(m.token) : undefined;
        if (dev === undefined || (deviceId !== undefined && dev.id !== deviceId)) { out({ t: 'auth-fail' }); dc.close(); return; }
        authed(dev, m.token);
        out({ t: 'auth-ok', device: this.host.view(dev), host_name: this.name });
        return;
      }
      if (m.t === 'cancel') {
        const r = open.get(m.id);
        open.delete(m.id);
        if (r !== undefined) { r.destroy(); for (const x of paused) if (x.req === r) { x.destroy(); paused.delete(x); } }
        return;
      }
      if (m.t !== 'req' || typeof m.path !== 'string' || !m.path.startsWith('/')) return;
      const headers = { authorization: `Bearer ${token}` };
      for (const h of PASS_REQUEST) if (m.headers?.[h] !== undefined) headers[h] = String(m.headers[h]);
      headers.accept ??= '*/*';
      const body = m.body === undefined ? undefined : Buffer.from(String(m.body), 'base64');
      if (body !== undefined) headers['content-length'] = body.length;
      const up = httpRequest({ host: '127.0.0.1', port, method: String(m.method ?? 'GET'), path: m.path, headers }, res => {
        const headers = {};
        for (const k of PASS_HEADERS) if (res.headers[k] !== undefined) headers[k] = String(res.headers[k]);
        // #2186 审稿 3: the channel already gone — stop reading this response.
        if (!out({ t: 'head', id: m.id, status: res.statusCode, headers })) { res.destroy(); open.delete(m.id); return; }
        res.on('data', c => {
          for (let i = 0; i < c.length; i += CHUNK) {
            if (!out({ t: 'data', id: m.id, b: c.subarray(i, i + CHUNK).toString('base64') })) { res.destroy(); return; }
          }
          if (full()) { res.pause(); paused.add(res); }
        });
        res.on('end', () => { paused.delete(res); open.delete(m.id); out({ t: 'end', id: m.id }); });
        res.on('error', () => { paused.delete(res); open.delete(m.id); out({ t: 'end', id: m.id }); });
      });
      up.on('error', () => { open.delete(m.id); out({ t: 'head', id: m.id, status: BAD_GATEWAY, headers: {} }); out({ t: 'end', id: m.id }); });
      open.set(m.id, up);
      up.end(body);
    });
  }

  /**
   * #2902: the pairing number, sent inside the encrypted channel. Right number: the credential goes
   * back on the same channel, which is from then on that device's. Wrong: say why, the channel stays
   * (PairHost counts the attempts).
   */
  async lanClaim(m, lan, out, authed) {
    if (this.claiming === lan.pc) return;
    this.claiming = lan.pc;
    try {
      const browser = m.kind === 'browser';
      const address = lan.address ?? (() => { try { return lan.pc.getSelectedCandidatePair()?.remote?.address; } catch { return undefined; } })() ?? '';
      const { token, device } = this.host.claim({
        code: m.code, mode: browser ? (m.remember === true ? 'remember' : 'temp') : m.mode,
        name: browser ? phoneName(m.ua) : m.name, address, duration_ms: browser ? undefined : m.duration_ms, kind: browser ? 'browser' : 'dsh', via: 'rtc',
      });
      authed(this.host.devices.get(device.id), token);
      const away = browser && device.mode === 'remember' ? await this.outside?.(token, device).catch(() => undefined) : undefined;
      out({ t: 'claimed', token, device, host_name: this.name, outside: away ?? null });
    } catch (err) {
      out({ t: 'claim-fail', code: err instanceof PairError ? err.code : 'internal', error: err instanceof PairError ? err.message : 'internal error' });
    } finally {
      if (this.claiming === lan.pc) this.claiming = undefined;
    }
  }
}
