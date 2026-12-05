// #131 / issue #981: two DSH computers pair with a short number, so one DSH drives the other's
// channels, team desk and bothouse panel without a terminal or a hand-copied token.
//
// The machine being driven ("host", PairHost) shows a one-time number and, only while it has a
// live number or a paired device, listens on its own Tailscale address. The driving machine
// ("controller", PairClient) lists the tailnet's online machines, sends the number once and gets
// back a device credential. From then on the controller's DSH forwards /collab/remote/<link>/* to
// the host's /collab/* with that credential, so the browser keeps talking to its own DSH and never
// holds the credential. Tailscale (WireGuard) already encrypts and authenticates every peer, so
// the number only has to prove "the person at both screens"; a PAKE (SPAKE2, magic-wormhole) is
// not needed on top. The host listener refuses addresses outside the tailnet ranges.
import { createHash, createHmac, randomBytes, randomInt, randomUUID, timingSafeEqual } from 'node:crypto';
import { execFile, execFileSync } from 'node:child_process';
import { chmodSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { createServer, request as httpRequest } from 'node:http';
import { hostname, networkInterfaces } from 'node:os';
import { dirname } from 'node:path';
import { renderQRSvg } from './qr-svg.mjs';

// 来源：用户 11-04 16:4x 认可的 C酱 方案，示例码「482 913」为 6 位数字、只能用一次。
export const CODE_DIGITS = 6;
// 来源：用户 11-04 16:58 定「数字码 5 分钟有效」。
export const CODE_TTL_MS = 5 * 60_000;
// 来源：用户 11-04 16:58 定「输错 5 次作废」。
export const MAX_ATTEMPTS = 5;
// 踢掉一台电脑后，宿主还留这么久让指挥端能问一句「我还在吗」：沿用上面用户定的 5 分钟码有效期
// （PairHost.kickGrace 用当次的 codeTtl，不另造数字）。过了这段，空转的监听照旧收掉；更晚才打开
// 列表的连接与「那台电脑关机」已无从区分。
// Temporary links: 用户 11-04 16:58 定——默认「直到我断开」（不设时长），或连接时填「自定义时长」，
// 到时自动断；不设固定上限。
// 沿用：DSH web 常用端口 3081（docs/INSTANCE_SETUP.md）的下一个；两端同一常量，发现才对得上。
export const PAIR_PORT = 3082;
export const MODES = ['temp', 'remember'];
// 「直到我断开」的临时连接靠指挥端页面心跳保活：刷新页面不断，心跳停了才断。
// 来源：用户 11-04 17:34「给几秒心跳宽限自动接回，只有关窗/点断开/踢掉才断」；每 3 秒一跳，
// 连丢三跳多一点（10 秒）算关窗，沿用 bridge/core/team.go:28 teamStaleAfter「三跳没来算掉线」的做法。
export const ALIVE_EVERY_MS = 3000;
export const UNTIL_GRACE_MS = 10_000;
export const REMOTE_PREFIX = '/collab/remote';
// Marks a request the host listener authenticated with the owner's own device credential (plugin.mjs owner()).
export const REMOTE_OWNER = Symbol('collab.remoteOwner');
// #2186 审稿 P0-1: a request from a friend's device (one the owner let in by invite). Two levels by device:
// the owner's devices act as the owner; a friend's device only gets plugin.mjs guestMay()'s list.
export const REMOTE_GUEST = Symbol('collab.remoteGuest');
// #2186: the device a request came in on (a friend's device is signed with its own name, not the owner's).
export const REMOTE_DEVICE = Symbol('collab.remoteDevice');
/**
 * #2186 审稿 P0-2: two values from one invite secret, in separate domains. The id goes through our
 * server so the computer can find the invite; the key signs the join and never goes on the wire,
 * so neither the server nor anyone watching can forge a join or swap the friend's credential.
 * (The secret is 32 random bytes: nothing here comes from a clock.) The phone page derives the same.
 */
export const inviteId = secret => createHash('sha256').update(`bh-invite-id|${secret}`).digest('hex');
export const inviteKey = secret => createHmac('sha256', String(secret)).update('bh-invite-key').digest();
// #2186 多人：邀请链接有效期，来源：主角色方案 notes/bothouse-web-default-plan-1130.md「三条路·3」（10 分钟）。
export const INVITE_TTL_MS = 10 * 60_000;
// #1327: a phone in the tailnet opens this machine's pairing port in a browser, types the same
// number and keeps the device credential in this cookie (no DSH on the phone to forward for it).
export const PAIR_COOKIE = 'dsh_pair';
// 「记住这台手机」的 cookie 存活：浏览器允许的上限 400 天（RFC 6265bis Max-Age 上限）；踢掉即失效。
const REMEMBER_COOKIE_S = 400 * 24 * 3600;

const TAILSCALE_BINS = ['tailscale', '/opt/homebrew/bin/tailscale', '/usr/local/bin/tailscale', '/Applications/Tailscale.app/Contents/MacOS/Tailscale', 'C:\\Program Files\\Tailscale\\tailscale.exe'];
// 沿用 plugin.mjs MAX_BODY（256 KiB）。
const MAX_PAIR_BODY = 256 * 1024;

/** Error with a code the routes turn into an HTTP status and a plain-language message. */
export class PairError extends Error {
  constructor(code, message) { super(message); this.code = code; }
}
// 来源：HTTP 状态码语义（RFC 9110 / RFC 6585 429）。
export const PAIR_STATUS = { 'no-code': 410, expired: 410, wrong: 403, locked: 429, mode: 400, unreachable: 502, refused: 403, missing: 404, tailnet: 503 };

const sha256 = s => createHash('sha256').update(String(s)).digest();
function sameHash(a, b) { return a.length === b.length && timingSafeEqual(a, b); }

/** Write JSON atomically with owner-only permissions (credentials live here). */
export function saveJSON(file, value) {
  mkdirSync(dirname(file), { recursive: true });
  const tmp = `${file}.${process.pid}.tmp`;
  writeFileSync(tmp, JSON.stringify(value, null, 2), { mode: 0o600 });
  renameSync(tmp, file);
  try { chmodSync(file, 0o600); } catch { /* best effort */ }
}
export function loadJSON(file) {
  try { return JSON.parse(readFileSync(file, 'utf8')); } catch { return undefined; }
}

/** True for Tailscale's IPv4 CGNAT range 100.64.0.0/10 and its IPv6 ULA fd7a:115c:a1e0::/48. */
export function isTailnetAddress(addr) {
  const a = String(addr ?? '').replace(/^::ffff:/, '');
  const v4 = /^(\d+)\.(\d+)\.\d+\.\d+$/.exec(a);
  // 来源：Tailscale 文档，tailnet IPv4 取自 100.64.0.0/10（第二段 64–127）。
  if (v4) return Number(v4[1]) === 100 && Number(v4[2]) >= 64 && Number(v4[2]) <= 127;
  return a.toLowerCase().startsWith('fd7a:115c:a1e0:');
}
/**
 * #2183: a phone on the same Wi-Fi. Private IPv4 ranges (RFC 1918) and IPv6 link-local / unique
 * local (RFC 4291, RFC 4193). Public addresses stay refused even though the listener binds all
 * interfaces.
 */
export function isLANAddress(addr) {
  const a = String(addr ?? '').replace(/^::ffff:/, '').toLowerCase();
  const v4 = /^(\d+)\.(\d+)\.\d+\.\d+$/.exec(a);
  if (v4) {
    const [x, y] = [Number(v4[1]), Number(v4[2])];
    return x === 10 || (x === 172 && y >= 16 && y <= 31) || (x === 192 && y === 168);
  }
  return /^fe[89ab][0-9a-f]:/.test(a) || /^f[cd][0-9a-f]{2}:/.test(a);
}

/** Address → bytes (IPv4 4, IPv6 16), or undefined. */
function ipBytes(addr) {
  const a = String(addr ?? '').replace(/^::ffff:(?=\d+\.)/, '').replace(/%.*$/, '').toLowerCase();
  const v4 = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(a);
  if (v4) return v4.slice(1).map(Number);
  if (!a.includes(':')) return undefined;
  const [head, tail = ''] = a.split('::');
  const part = x => (x === '' ? [] : x.split(':'));
  const h = part(head), t = part(a.includes('::') ? tail : '');
  const groups = a.includes('::') ? [...h, ...Array(8 - h.length - t.length).fill('0'), ...t] : h;
  if (groups.length !== 8) return undefined;
  return groups.flatMap(g => { const n = parseInt(g, 16); return [n >> 8, n & 255]; });
}

/**
 * #2183: whether `addr` sits in the same subnet as one of this machine's own interfaces. A home
 * router that hands out global IPv6 (common on Chinese ISPs) puts the phone on a public-looking
 * address; the phone is still on the same Wi-Fi when it shares the interface's prefix.
 */
export function isOnLink(addr, ifaces = networkInterfaces()) {
  const a = ipBytes(addr);
  if (a === undefined) return false;
  for (const list of Object.values(ifaces)) {
    for (const i of list ?? []) {
      if (i.internal) continue;
      const own = ipBytes(i.address);
      const bits = Number(String(i.cidr ?? '').split('/')[1]);
      if (own === undefined || own.length !== a.length || !Number.isInteger(bits) || bits <= 0) continue;
      let ok = true;
      for (let k = 0; k < bits && ok; k++) ok = ((own[k >> 3] >> (7 - (k & 7))) & 1) === ((a[k >> 3] >> (7 - (k & 7))) & 1);
      if (ok) return true;
    }
  }
  return false;
}

/** How this computer calls itself to people (macOS ComputerName), else its host name. */
export function computerName({ platform = process.platform, run = execFileSync, host = hostname() } = {}) {
  if (platform === 'darwin') { try { const n = String(run('scutil', ['--get', 'ComputerName'], { timeout: 2000 })).trim(); if (n !== '') return n; } catch { /* fall back */ } }
  return String(host).split('.')[0] || String(host);
}

/** This machine's address on the home network (first private IPv4 that is not the tailnet). */
export function lanAddress(ifaces = networkInterfaces()) {
  for (const list of Object.values(ifaces)) {
    for (const i of list ?? []) {
      if (i.internal || i.family !== 'IPv4' && i.family !== 4) continue;
      if (isLANAddress(i.address) && !isTailnetAddress(i.address)) return i.address;
    }
  }
  return undefined;
}

/**
 * The name phones on the same Wi-Fi find this machine by (Bonjour/mDNS `<name>.local`), so the
 * phone does not depend on today's IP. macOS answers for its LocalHostName; elsewhere the host
 * name is the usual mDNS name (Windows 10+, Linux with Avahi).
 */
export function lanName({ platform = process.platform, run = execFileSync, host = hostname() } = {}) {
  let n = '';
  if (platform === 'darwin') { try { n = String(run('scutil', ['--get', 'LocalHostName'], { timeout: 2000 })).trim(); } catch { /* fall back */ } }
  if (n === '') n = String(host).split('.')[0];
  n = n.replace(/[^A-Za-z0-9-]/g, '');
  return n === '' ? undefined : `${n}.local`;
}

/** A readable name for a phone that paired over the LAN (no tailnet whois there). */
export function phoneName(ua) {
  const u = String(ua ?? '');
  if (/iPhone/.test(u)) return 'iPhone';
  if (/iPad/.test(u)) return 'iPad';
  const m = /Android[^;)]*;\s*([^;)]+?)\s*(?:Build|\))/.exec(u);
  if (m && m[1] !== 'K') return `安卓手机 ${m[1]}`.slice(0, 80);
  if (/Android/.test(u)) return '安卓手机';
  return '手机浏览器';
}

export function isLoopback(addr) {
  const a = String(addr ?? '').replace(/^::ffff:/, '');
  return a === '::1' || a.startsWith('127.');
}

/**
 * A temporary link's length: null = until someone disconnects, else a whole number of
 * milliseconds chosen when connecting. Remembered links never time out.
 */
export function tempDuration(mode, durationMs) {
  if (mode !== 'temp' || durationMs === undefined || durationMs === null || durationMs === '') return null;
  const ms = Number(durationMs);
  if (!Number.isSafeInteger(ms) || ms <= 0) throw new PairError('mode', '自定义时长要填大于 0 的整数分钟或小时');
  return ms;
}

/**
 * Host side: the one live number, and the devices it let in.
 * Remembered devices persist (credential hash only); temporary ones live in memory and end when
 * either side disconnects, at the custom length chosen when connecting (if any), or when this
 * DSH restarts.
 */
export class PairHost {
  /**
   * @param {{ file: string, now?: () => number, codeTtl?: number }} opts
   */
  constructor({ file, now = Date.now, codeTtl = CODE_TTL_MS }) {
    this.file = file;
    this.now = now;
    this.codeTtl = codeTtl;
    this.code = undefined;
    this.lastRevokeAt = undefined;
    this.devices = new Map();
    // Responses still open per device (event streams, proxied requests): cut when it is dropped,
    // so kicking a device ends what it already holds, not only its next request.
    this.open = new Map();
    // #2186: invite links for friends, by sha256(secret) hex; only the hash is kept.
    this.invites = new Map();
    const saved = loadJSON(file);
    for (const d of Array.isArray(saved?.devices) ? saved.devices : []) {
      if (typeof d?.id === 'string' && typeof d.token_hash === 'string') this.devices.set(d.id, { ...d, mode: 'remember', expires_at: null });
    }
  }

  /** A fresh number; any earlier one stops working. */
  newCode() {
    // 10^CODE_DIGITS numbers, leading zeros kept.
    const code = String(randomInt(0, 10 ** CODE_DIGITS)).padStart(CODE_DIGITS, '0');
    this.code = { hash: sha256(code), expires_at: this.now() + this.codeTtl, attempts: 0 };
    return { code, expires_at: this.code.expires_at, ttl_ms: this.codeTtl, max_attempts: MAX_ATTEMPTS };
  }

  cancelCode() { this.code = undefined; }

  /** #2186: a one-time invite secret for a friend (32 random bytes; the secret itself is not kept). */
  newInvite() {
    const secret = randomBytes(32).toString('base64url');
    const expires_at = this.now() + INVITE_TTL_MS;
    this.invites.set(inviteId(secret), { key: inviteKey(secret), expires_at, device: undefined });
    return { secret, expires_at };
  }

  /** #2186 审稿 9: the owner said no — the link stops working, so nobody can keep asking with it. */
  dropInvite(id) { this.invites.delete(String(id ?? '')); }

  /** The live invite for inviteId(secret), or undefined (unknown or expired). */
  invite(hashHex) {
    for (const [k, v] of this.invites) if (v.expires_at <= this.now()) this.invites.delete(k);
    return this.invites.get(String(hashHex ?? ''));
  }

  invitesLive() { return [...this.invites.values()].some(v => v.expires_at > this.now() && v.device === undefined); }

  /** Let a friend in on an invite the owner approved; the friend's browser made its own credential (only its hash arrives). */
  admit(hashHex, { token_hash, name }) {
    const inv = this.invite(hashHex);
    if (inv === undefined || inv.device !== undefined) throw new PairError('expired', '这个邀请链接已用过或过期，请向主人要新的');
    if (!/^[0-9a-f]{64}$/.test(String(token_hash))) throw new PairError('mode', 'bad credential');
    const now = this.now();
    const device = { id: randomUUID(), name: String(name ?? '').trim().slice(0, 40) || '朋友', address: '', kind: 'browser', mode: 'remember', guest: true,
      token_hash, created_at: now, last_seen: now, expires_at: null };
    this.devices.set(device.id, device);
    inv.device = device.id;
    this.save();
    this.onChange?.();
    return device;
  }

  /** Whether a number is waiting to be typed in. */
  codeLive() {
    if (this.code !== undefined && this.code.expires_at <= this.now()) this.code = undefined;
    return this.code !== undefined;
  }

  /**
   * Check a typed number and, if right, let the device in.
   * @param {{ code: string, mode: string, name: string, address?: string, duration_ms?: number|null }} claim
   * @returns {{ token: string, device: object }}
   */
  claim({ code, mode, name, address, duration_ms, kind }) {
    if (!MODES.includes(mode)) throw new PairError('mode', '连接方式只能是「临时」或「记住这台电脑」');
    const duration = tempDuration(mode, duration_ms);
    if (this.code === undefined) throw new PairError('no-code', '那台电脑现在没有在等配对，请在那台电脑上点「生成数字」');
    if (this.code.expires_at <= this.now()) { this.code = undefined; throw new PairError('expired', '这串数字已过期，请在那台电脑上重新生成'); }
    const typed = String(code ?? '').replace(/\D/g, '');
    if (!sameHash(sha256(typed), this.code.hash)) {
      this.code.attempts += 1;
      const left = MAX_ATTEMPTS - this.code.attempts;
      if (left <= 0) { this.code = undefined; throw new PairError('locked', '输错次数太多，这串数字已作废，请在那台电脑上重新生成'); }
      throw new PairError('wrong', `数字不对，还能再试 ${left} 次`);
    }
    this.code = undefined;
    const token = randomBytes(32).toString('base64url');
    const now = this.now();
    const device = {
      id: randomUUID(), name: String(name ?? '').trim().slice(0, 80) || (kind === 'browser' ? '手机浏览器' : '另一台电脑'), address: String(address ?? ''),
      kind: kind === 'browser' ? 'browser' : 'dsh', mode, token_hash: sha256(token).toString('hex'), created_at: now, last_seen: now,
      expires_at: duration === null ? null : now + duration,
    };
    this.devices.set(device.id, device);
    if (mode === 'remember') this.save();
    return { token, device: this.view(device) };
  }

  /** The device a credential belongs to, or undefined (unknown, revoked or expired). */
  verify(token) {
    if (typeof token !== 'string' || token === '') return undefined;
    const hash = sha256(token);
    for (const d of this.devices.values()) {
      if (!sameHash(Buffer.from(d.token_hash, 'hex'), hash)) continue;
      if (d.expires_at !== null && d.expires_at <= this.now()) { this.drop(d.id); return undefined; }
      d.last_seen = this.now();
      return d;
    }
    return undefined;
  }

  list() {
    const now = this.now();
    for (const d of [...this.devices.values()]) if (d.expires_at !== null && d.expires_at <= now) this.drop(d.id);
    return [...this.devices.values()].sort((a, b) => b.created_at - a.created_at).map(d => this.view(d));
  }

  revoke(id) {
    const d = this.devices.get(id);
    if (d === undefined) return false;
    this.lastRevokeAt = this.now();
    this.drop(id);
    if (d.mode === 'remember') this.save();
    return true;
  }

  /** Remember a response a device has open, until it closes. */
  hold(id, res) {
    let set = this.open.get(id);
    // #2186 二审 P2-2: a device coming online or going offline changes the member list everyone sees.
    if (set === undefined) { this.open.set(id, set = new Set()); this.onChange?.(); }
    set.add(res);
    res.on('close', () => {
      set.delete(res);
      if (set.size === 0 && this.open.get(id) === set) { this.open.delete(id); this.onChange?.(); }
    });
  }

  /** Forget a device and end every response it still has open. */
  drop(id) {
    this.devices.delete(id);
    // #2186 审稿 4: whoever holds other links for this device (the phone's direct link) ends them too.
    this.onDrop?.(id);
    const set = this.open.get(id);
    this.open.delete(id);
    for (const res of set ?? []) res.destroy();
    this.onChange?.();
  }

  /** Whether the tailnet listener has anything to serve. */
  active() { return this.codeLive() || this.list().length > 0; }

  /** Just kicked something: stay up a little so this machine can answer "was I kicked?". */
  // Same clock and length the number itself uses (a constructor may override codeTtl in tests).
  kickGrace() { return this.lastRevokeAt !== undefined && this.now() - this.lastRevokeAt < this.codeTtl; }

  view(d) { return { id: d.id, name: d.name, address: d.address, kind: d.kind ?? 'dsh', mode: d.mode, guest: d.guest === true, created_at: d.created_at, last_seen: d.last_seen, expires_at: d.expires_at }; }

  save() {
    saveJSON(this.file, { devices: [...this.devices.values()].filter(d => d.mode === 'remember')
      .map(({ id, name, address, kind, guest, token_hash, created_at, last_seen }) => ({ id, name, address, kind, ...(guest === true ? { guest } : {}), token_hash, created_at, last_seen })) });
  }
}

/** Run the tailscale CLI; resolves stdout or rejects. */
export function tailscale(args, { bins = TAILSCALE_BINS, timeout = 5000 } = {}) {
  return new Promise((resolve, reject) => {
    const tryAt = i => {
      if (i >= bins.length) return reject(new PairError('tailnet', '这台电脑找不到 Tailscale，请先安装并登录 Tailscale'));
      execFile(bins[i], args, { timeout, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
        if (err?.code === 'ENOENT') return tryAt(i + 1);
        if (err) return reject(new PairError('tailnet', 'Tailscale 没在运行或没登录，请先打开 Tailscale'));
        resolve(stdout);
      });
    };
    tryAt(0);
  });
}

/** This machine's tailnet IPv4 address. */
export async function tailnetAddress(run = tailscale) {
  const ip = String(await run(['ip', '-4'])).trim().split(/\s+/)[0];
  if (!isTailnetAddress(ip)) throw new PairError('tailnet', '这台电脑还没连上 Tailscale');
  return ip;
}

/** Tailnet name of the machine at `ip` (tailscale whois), or undefined. */
export async function whoisName(ip, run = tailscale) {
  try {
    const w = JSON.parse(await run(['whois', '--json', ip]));
    return w?.Node?.ComputedName || w?.Node?.Hostinfo?.Hostname || undefined;
  } catch { return undefined; }
}

/**
 * Parse tailscale's --json output. The macOS app's CLI prints a plain sentence instead
 * ("The Tailscale GUI failed to start: …") and still exits 0 when the app is not running,
 * so a bare JSON.parse would put "Unexpected token 'T'…" on the devices page.
 */
export function tailscaleJSON(out) {
  try { return JSON.parse(out); } catch {
    throw new PairError('tailnet', 'Tailscale 没在运行或没登录，请先打开 Tailscale');
  }
}

/** Other machines in the tailnet: [{ name, ip, online, os }]. */
export async function tailnetPeers(run = tailscale) {
  const status = tailscaleJSON(await run(['status', '--json']));
  return Object.values(status?.Peer ?? {}).map(p => ({
    name: String(p.HostName || p.DNSName || '').trim() || '未命名电脑',
    ip: (p.TailscaleIPs ?? []).find(isTailnetAddress) ?? p.TailscaleIPs?.[0],
    online: p.Online === true, os: String(p.OS ?? ''),
  })).filter(p => p.ip);
}

/** Small JSON request to another machine. */
export function requestJSON({ host, port, path, method = 'GET', body, headers = {}, timeout = 4000 }) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : JSON.stringify(body);
    const req = httpRequest({ host, port, path, method, timeout,
      headers: { accept: 'application/json', ...(payload ? { 'content-type': 'application/json', 'content-length': Buffer.byteLength(payload) } : {}), ...headers } }, res => {
      const chunks = [];
      res.on('data', c => chunks.push(c));
      res.on('end', () => {
        let value;
        try { value = JSON.parse(Buffer.concat(chunks).toString('utf8') || 'null'); } catch { value = undefined; }
        resolve({ status: res.statusCode ?? 0, body: value });
      });
    });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
    req.end(payload);
  });
}

/**
 * Controller side: machines this DSH paired with. Remembered links persist (the credential has
 * to, file mode 0600); temporary ones live in memory only.
 */
export class PairClient {
  constructor({ file, now = Date.now, port = PAIR_PORT, request = requestJSON, name = hostname(), grace = UNTIL_GRACE_MS }) {
    this.grace = grace;
    this.file = file;
    this.now = now;
    this.port = port;
    this.request = request;
    this.name = name;
    this.links = new Map();
    this.refreshing = undefined;
    const saved = loadJSON(file);
    for (const l of Array.isArray(saved?.links) ? saved.links : []) {
      if (typeof l?.id === 'string' && typeof l.token === 'string' && typeof l.host === 'string') this.links.set(l.id, { ...l, mode: 'remember', expires_at: null });
    }
  }

  /** Ask a host whether it runs DSH pairing and is waiting for a number. */
  async hello(host, port = this.port) {
    try {
      const r = await this.request({ host, port, path: '/collab/pair/hello', timeout: 1500 });
      return r.status === 200 && r.body?.app === 'dsh-collab' ? r.body : undefined;
    } catch { return undefined; }
  }

  /** Send the number once; on success keep the credential. */
  async connect({ host, port = this.port, code, mode, name, duration_ms }) {
    if (!MODES.includes(mode)) throw new PairError('mode', '连接方式只能是「临时」或「记住这台电脑」');
    const duration = tempDuration(mode, duration_ms);
    let r;
    try {
      r = await this.request({ host, port, path: '/collab/pair/claim', method: 'POST', body: { code: String(code ?? ''), mode, name: this.name, duration_ms: duration } });
    } catch {
      throw new PairError('unreachable', '连不上那台电脑：确认它开着 bothouse、连着 Tailscale，并且点了「生成数字」');
    }
    if (r.status !== 200 || typeof r.body?.token !== 'string') {
      throw new PairError(r.body?.code ?? 'refused', r.body?.error ?? '那台电脑拒绝了配对');
    }
    const link = { id: randomUUID(), name: String(name || r.body.host_name || host), host, port, token: r.body.token,
      mode, created_at: this.now(), expires_at: r.body.device?.expires_at ?? null, alive_at: this.now() };
    this.links.set(link.id, link);
    if (mode === 'remember') this.save();
    return this.view(link);
  }

  get(id) {
    const l = this.links.get(id);
    if (l !== undefined && l.expires_at !== null && l.expires_at <= this.now()) { this.links.delete(id); return undefined; }
    return l;
  }

  list() {
    for (const id of [...this.links.keys()]) this.get(id);
    return [...this.links.values()].sort((a, b) => b.created_at - a.created_at).map(l => this.view(l));
  }

  /** A DSH window on this machine is still open: keep its 「直到我断开」 links. */
  alive() {
    const now = this.now();
    for (const l of this.links.values()) l.alive_at = now;
  }

  /** End 「直到我断开」 links whose window stopped beating (closed, not just refreshed). */
  async sweep() {
    const stale = [...this.links.values()].filter(l => l.mode === 'temp' && l.expires_at === null && (l.alive_at ?? l.created_at) + this.grace <= this.now());
    for (const l of stale) await this.disconnect(l.id);
    return stale.map(l => l.id);
  }

  /**
   * Ask each host whether this machine is still paired, and forget the ones it revoked, so the
   * 「我连着的电脑」 list clears after a kick even if that link is never opened again. A host that
   * cannot be reached is kept: it may only be off, which is not the same as being kicked.
   */
  async refresh() {
    // One round for every caller, so the open/connect/disconnect refreshes of devices.html share it
    // instead of each paying the slowest host's timeout. No time-based cache: a kick must show at
    // once, not after a grace period.
    if (this.refreshing !== undefined) return this.refreshing;
    this.refreshing = (async () => {
      const dropped = [];
      try {
        await Promise.all([...this.links.values()].map(async l => {
          const r = await this.request({ host: l.host, port: l.port, path: '/collab/pair/whoami', headers: { authorization: `Bearer ${l.token}` }, timeout: 1500 })
            .catch(() => undefined);
          if (r?.status === 401 && r.body?.code === 'revoked') { this.drop(l.id); dropped.push(l.id); }
        })).catch(() => {}); // best effort: a broken host must not turn the list into an error
      } finally {
        this.refreshing = undefined;
      }
      return dropped;
    })();
    return this.refreshing;
  }

  /** Forget a link here and tell the host to drop its device (best effort). */
  async disconnect(id) {
    const l = this.links.get(id);
    if (l === undefined) return false;
    this.links.delete(id);
    if (l.mode === 'remember') this.save();
    try { await this.request({ host: l.host, port: l.port, path: '/collab/pair/forget', method: 'POST', headers: { authorization: `Bearer ${l.token}` }, timeout: 2000 }); } catch { /* host off: it expires or is kicked there */ }
    return true;
  }

  /** The host dropped this device: forget it here too. */
  drop(id) {
    const l = this.links.get(id);
    if (l === undefined) return;
    this.links.delete(id);
    if (l.mode === 'remember') this.save();
  }

  view(l) { return { id: l.id, name: l.name, host: l.host, mode: l.mode, created_at: l.created_at, expires_at: l.expires_at }; }

  save() {
    saveJSON(this.file, { links: [...this.links.values()].filter(l => l.mode === 'remember')
      .map(({ id, name, host, port, token, created_at }) => ({ id, name, host, port, token, created_at })) });
  }
}

// Request headers the controller passes to the host; cookies, Origin, Host and Authorization
// stay on this side (same idea as panel.mjs PASS_REQUEST).
const PASS_REQUEST = ['accept', 'accept-language', 'content-type', 'content-length', 'if-none-match', 'if-modified-since', 'range', 'last-event-id', 'cache-control'];
const PASS_RESPONSE = ['content-type', 'cache-control', 'etag', 'last-modified', 'content-disposition', 'content-range', 'accept-ranges'];

/**
 * Point the host's absolute /collab/ URLs in an HTML page back through this proxy, so the
 * channel page, desk, wiki galaxy and panel (<base href="/collab/panel/">) keep working.
 */
export function rewriteRemoteHTML(html, mount) {
  // `}` covers template literals such as `${ROOT}/collab/api/...` (page.html, desk, wiki galaxy).
  return html.replace(/(["'`(=}]\s*)\/collab\//g, `$1${mount}/`);
}

/**
 * Forward one controller request under /collab/remote/<id>/ to the paired host.
 * @returns {Promise<void>|undefined} undefined when the path is not a remote path.
 */
export function remoteProxyRoute(req, res, url, { client, request = httpRequest }) {
  if (url.pathname !== REMOTE_PREFIX && !url.pathname.startsWith(`${REMOTE_PREFIX}/`)) return undefined;
  const m = /^\/collab\/remote\/([0-9a-f-]{36})(\/.*)?$/.exec(url.pathname);
  const link = m === null ? undefined : client.get(m[1]);
  if (link === undefined) return Promise.resolve(sendError(req, res, 404, { error: '没有这个连接，可能已断开，请重新连接', code: 'missing' }));
  const mount = `${REMOTE_PREFIX}/${link.id}`;
  if (m[2] === undefined) { res.writeHead(308, { location: `${mount}/${url.search}` }); res.end(); return Promise.resolve(); }
  const rest = m[2] === '/' ? '' : m[2];
  // #2404: the channel page asks for 'collab/...' against <base> = the mount, so '<mount>/collab/x' is the other side's '/collab/x'.
  const upPath = rest === '/collab' || rest.startsWith('/collab/') ? rest : `/collab${rest}`;
  const headers = { authorization: `Bearer ${link.token}` };
  for (const h of PASS_REQUEST) if (req.headers[h] !== undefined) headers[h] = req.headers[h];
  return new Promise(resolve => {
    const up = request({ host: link.host, port: link.port, method: req.method, path: `${upPath}${url.search}`, headers }, upRes => {
      const status = upRes.statusCode ?? 502;
      if (status === 401 && upRes.headers['x-collab-pair'] === 'revoked') {
        client.drop(link.id);
        upRes.resume();
        sendError(req, res, 401, { error: '连接已断开（那台电脑点了断开、把这台移出，或临时连接到时间了），请重新配对', code: 'revoked' });
        return resolve();
      }
      const out = {};
      for (const h of PASS_RESPONSE) if (upRes.headers[h] !== undefined) out[h] = upRes.headers[h];
      if (status >= 300 && status < 400 && typeof upRes.headers.location === 'string') {
        out.location = upRes.headers.location.replace(/^\/collab(?=\/|$)/, mount);
      }
      if (String(upRes.headers['content-type'] ?? '').startsWith('text/html')) {
        const chunks = [];
        upRes.on('data', c => chunks.push(c));
        upRes.on('end', () => {
          const body = Buffer.from(rewriteRemoteHTML(Buffer.concat(chunks).toString('utf8'), mount));
          res.writeHead(status, { ...out, 'content-length': body.length });
          res.end(body);
          resolve();
        });
        upRes.on('error', () => { res.destroy(); resolve(); });
        return;
      }
      res.writeHead(status, out);
      res.flushHeaders?.();
      upRes.pipe(res);
      upRes.on('end', resolve);
      upRes.on('error', () => { res.destroy(); resolve(); });
    });
    up.on('error', () => {
      if (!res.headersSent) sendError(req, res, 502, { error: '连不上那台电脑：它可能关机、bothouse 没开、Tailscale 断了，或已经把这台踢掉', code: 'unreachable' });
      else res.destroy();
      resolve();
    });
    // Stop the upstream stream (SSE) when the page goes away.
    res.on('close', () => { if (!res.writableEnded) up.destroy(); });
    req.pipe(up);
  });
}

/** A page navigation gets a readable page; fetch() callers get JSON. */
function sendError(req, res, status, value) {
  if (!String(req.headers.accept ?? '').includes('text/html')) return sendJSON(res, status, value);
  const esc = String(value.error).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);
  res.writeHead(status, { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' });
  res.end(`<!doctype html><meta charset="utf-8"><title>连不上</title><style>:root{color-scheme:light dark}body{font:15px/1.6 -apple-system,"PingFang SC",sans-serif;display:grid;place-items:center;min-height:90vh;margin:0;padding:16px}</style><p>${esc}</p>`);
}

function sendJSON(res, status, value) {
  const body = JSON.stringify(value);
  res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
  res.end(body);
}

function readBody(req, limit = MAX_PAIR_BODY) {
  return new Promise((resolve, reject) => {
    let size = 0;
    const chunks = [];
    req.on('data', c => { size += c.length; if (size > limit) { reject(new PairError('mode', 'too large')); req.destroy(); } else chunks.push(c); });
    req.on('end', () => { try { resolve(JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')); } catch { reject(new PairError('mode', 'bad json')); } });
    req.on('error', reject);
  });
}

function bearer(req) {
  const m = /^Bearer\s+(\S+)$/i.exec(String(req.headers.authorization ?? ''));
  return m === null ? undefined : m[1];
}

/** The phone's device credential from its cookie, if it sent one. */
export function cookieToken(req) {
  for (const part of String(req.headers.cookie ?? '').split(';')) {
    const i = part.indexOf('=');
    if (i > 0 && part.slice(0, i).trim() === PAIR_COOKIE) return decodeURIComponent(part.slice(i + 1).trim());
  }
  return undefined;
}

/**
 * HttpOnly + SameSite=Strict; no Secure because the tailnet carries plain http (WireGuard already
 * encrypts it). Remembered phones keep it across browser restarts, temporary ones only for the
 * browser session (or the custom length).
 */
export function pairCookie(token, device) {
  const base = `${PAIR_COOKIE}=${encodeURIComponent(token)}; Path=/; HttpOnly; SameSite=Strict`;
  if (device.mode === 'remember') return `${base}; Max-Age=${REMEMBER_COOKIE_S}`;
  if (device.expires_at !== null) return `${base}; Max-Age=${Math.max(1, Math.round((device.expires_at - device.created_at) / 1000))}`;
  return base;
}
const CLEAR_COOKIE = `${PAIR_COOKIE}=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0`;

const wantsHTML = req => req.method === 'GET' && String(req.headers.accept ?? '').includes('text/html');

/**
 * The page a phone sees at http://<this machine>:3082/. Plain on purpose (#1327 范围收窄).
 * #2183: the QR on this machine's devices page opens it as /#c=<number>; the page then pairs by
 * itself ("记住这台手机") so scanning once is all the phone does. When the phone came in by IP and
 * can also reach this machine by its .local name, it moves there first, so the remembered phone
 * keeps working after the router hands out a new IP.
 */
export function phonePairPage({ name, kicked = false, lan }) {
  const esc = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);
  const note = kicked ? '<p id="note">这台手机已被那台电脑断开。要再连，请在那台电脑上点「让手机连我」，用手机重新扫码。</p>' : '';
  return `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>连到 ${esc(name)}</title>
<style>:root{color-scheme:light dark}body{font:16px/1.6 -apple-system,"PingFang SC",sans-serif;margin:0;padding:24px 16px;max-width:420px;margin-inline:auto}input[type=text]{box-sizing:border-box;width:100%;font-size:28px;letter-spacing:6px;text-align:center;padding:10px}button,a.btn{display:block;box-sizing:border-box;text-align:center;text-decoration:none;width:100%;font-size:18px;padding:12px;margin-top:12px}#msg{min-height:1.6em;color:#c0392b}label{display:block;margin-top:12px}code{word-break:break-all}</style>
<body><h1 style="font-size:20px">连到 ${esc(name)}</h1>${note}
<div id="auto" hidden><p id="autoText">正在连接这台电脑…</p></div>
<div id="done" hidden><p>已连上 <b>${esc(name)}</b>，这台手机已被记住，以后不用再扫码。</p>
<p id="away" hidden>马上打开连接页：把它加到主屏幕，以后在家在外点图标都能连。</p>
<p id="near">以后在手机浏览器打开 <code id="addr"></code> 就能直接进；也可以现在把这一页加到主屏幕。</p><a class="btn" id="go" href="/collab">进入频道</a></div>
<form id="f"><p>在那台电脑的「手机与其他设备」页点「让手机连我」，用手机相机扫二维码；或者把显示的 6 位数字输到这里。</p>
<input id="code" type="text" inputmode="numeric" autocomplete="one-time-code" maxlength="7" placeholder="000000" required>
<label><input id="remember" type="checkbox" checked> 记住这台手机（不勾就是临时，关掉浏览器就断）</label>
<button type="submit">连接</button></form><p id="msg" role="alert"></p>
<script>
const LAN = ${JSON.stringify(lan ?? null)};
const $ = id => document.getElementById(id);
const OFFLINE = '连不上那台电脑。请确认手机和电脑连的是同一个 WiFi（访客 WiFi 不行），电脑开着、没睡眠。';
async function pair(code, remember) {
  $('msg').textContent = '';
  try {
    const r = await fetch('/collab/pair/browser', { method: 'POST', headers: { 'content-type': 'application/json' }, credentials: 'same-origin',
      body: JSON.stringify({ code, remember }) });
    const j = await r.json().catch(() => ({}));
    if (r.ok) {
      history.replaceState(null, '', '/');
      $('f').hidden = true; $('auto').hidden = true; $('done').hidden = false; $('addr').textContent = location.origin;
      // #2186: go on to the page that also works away from home; it is the one to add as an icon.
      const to = j.outside || '/collab';
      if (j.outside) { $('away').hidden = false; $('near').hidden = true; $('go').href = j.outside; }
      setTimeout(() => location.replace(to), 4000);
      return;
    }
    $('msg').textContent = j.error || ('连接失败（' + r.status + '）');
  } catch { $('msg').textContent = OFFLINE; }
  $('auto').hidden = true; $('f').hidden = false;
}
// Came in by IP but the .local name answers too: pair under the name, which survives IP changes.
async function preferName(code) {
  if (!LAN || !LAN.name || location.hostname === LAN.name) return false;
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), 1500);
  try {
    const r = await fetch('http://' + LAN.name + ':' + LAN.port + '/collab/pair/hello', { signal: ctl.signal, cache: 'no-store' });
    const j = await r.json();
    if (j && j.app === 'dsh-collab' && j.id === LAN.id) { location.replace('http://' + LAN.name + ':' + LAN.port + '/#c=' + code); return true; }
  } catch { /* the phone cannot resolve .local names: stay on the IP */ } finally { clearTimeout(t); }
  return false;
}
const scanned = /[#&]c=(\\d{6})/.exec(location.hash);
if (scanned) {
  $('f').hidden = true; $('auto').hidden = false;
  history.replaceState(null, '', '/');
  preferName(scanned[1]).then(moved => { if (!moved) pair(scanned[1], true); });
}
$('f').addEventListener('submit', e => { e.preventDefault(); pair($('code').value, $('remember').checked); });
</script></body></html>`;
}

// Added to pages a phone opens: when the host kicks it, say so in words instead of a page that
// quietly stops updating. Asks the same whoami the controller DSH asks, at its heartbeat pace.
const KICK_WATCH = `<script>(()=>{const t=setInterval(async()=>{let r;try{r=await fetch('/collab/pair/whoami',{credentials:'same-origin',cache:'no-store'})}catch{return}if(r.status!==401)return;clearInterval(t);document.body.innerHTML='<div style="font:16px/1.6 -apple-system,sans-serif;padding:24px 16px"><p>这台手机已被那台电脑断开。</p><p><a href="/">重新连接</a></p></div>'},${ALIVE_EVERY_MS})})();</script>`;

/** Append a snippet to an HTML response the route writes (only HTML; streams and JSON pass). */
function withHTMLTail(res, tail) {
  const { writeHead, write, end } = res;
  let html = false;
  const chunks = [];
  res.writeHead = function (status, ...args) {
    const headers = args.find(a => a !== null && typeof a === 'object' && !Array.isArray(a));
    const type = String(headers?.['content-type'] ?? headers?.['Content-Type'] ?? res.getHeader('content-type') ?? '');
    html = type.includes('text/html');
    if (html) { if (headers) { delete headers['content-length']; delete headers['Content-Length']; } res.removeHeader('content-length'); }
    return writeHead.call(this, status, ...args);
  };
  res.write = function (chunk, ...rest) {
    if (!html) return write.call(this, chunk, ...rest);
    chunks.push(Buffer.from(chunk));
    return true;
  };
  res.end = function (chunk, ...rest) {
    if (!html) return end.call(this, chunk, ...rest);
    if (chunk !== undefined && chunk !== null && typeof chunk !== 'function') chunks.push(Buffer.from(chunk));
    const body = Buffer.concat(chunks).toString('utf8');
    const i = body.lastIndexOf('</body>');
    return end.call(this, i < 0 ? body + tail : body.slice(0, i) + tail + body.slice(i));
  };
}

/**
 * Host listener request handler: pairing endpoints for anyone in the tailnet, everything else
 * under /collab only with a device credential, handed to the plugin's own route as the owner.
 * @param {{ host: PairHost, name: string, route: (req, res) => any, whois?: (ip: string) => Promise<string|undefined>, allowLoopback?: boolean }} deps
 */
export function hostHandler({ host, name, route, whois = whoisName, allowLoopback = false, lan, onLink = isOnLink, outside }) {
  return async (req, res) => {
    const peer = req.socket.remoteAddress;
    // #2183: phones on the same Wi-Fi come in by a private address or one in this machine's own
    // subnet (global IPv6 at home); tailnet machines as before.
    if (!isTailnetAddress(peer) && !isLANAddress(peer) && !onLink(peer) && !(allowLoopback && isLoopback(peer))) return sendJSON(res, 403, { error: 'home network or tailnet only' });
    const url = new URL(req.url ?? '/', 'http://pair.invalid');
    try {
      if (url.pathname === '/collab/pair/hello' && req.method === 'GET') {
        // Readable cross-origin: the phone page opened by IP asks the .local name whether it is
        // this same machine (lan.id) before moving there. Carries nothing a device could misuse.
        res.setHeader('access-control-allow-origin', '*');
        return sendJSON(res, 200, { app: 'dsh-collab', name, id: lan?.()?.id, waiting: host.codeLive() });
      }
      // #1327: a phone browser pairs here directly and keeps the credential as a cookie.
      if (url.pathname === '/collab/pair/browser' && req.method === 'POST') {
        const body = await readBody(req);
        const named = isTailnetAddress(peer) ? await whois(String(peer).replace(/^::ffff:/, '')) : phoneName(req.headers['user-agent']);
        const { token, device } = host.claim({ code: body?.code, mode: body?.remember === true ? 'remember' : 'temp', name: named, address: peer, kind: 'browser' });
        res.setHeader('set-cookie', pairCookie(token, device));
        // #2186: a remembered phone also gets the page it keeps as its icon, which reaches this
        // machine from outside the home Wi-Fi too.
        const away = device.mode === 'remember' ? await outside?.(token, device) : undefined;
        return sendJSON(res, 200, { ok: true, device, host_name: name, to: '/collab', outside: away ?? null });
      }
      if (url.pathname === '/collab/pair/claim' && req.method === 'POST') {
        const body = await readBody(req);
        const named = isTailnetAddress(peer) ? await whois(String(peer).replace(/^::ffff:/, '')) : undefined;
        const { token, device } = host.claim({ code: body?.code, mode: body?.mode, name: named || body?.name, address: peer, duration_ms: body?.duration_ms });
        return sendJSON(res, 200, { token, device, host_name: name });
      }
      const fromCookie = bearer(req) === undefined ? cookieToken(req) : undefined;
      const device = host.verify(bearer(req) ?? fromCookie);
      if (url.pathname === '/' && req.method === 'GET') {
        if (device !== undefined) { res.writeHead(302, { location: '/collab', 'cache-control': 'no-store' }); return res.end(); }
        // A cookie this machine no longer knows: the phone was kicked (or its time ran out).
        const headers = { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' };
        if (fromCookie !== undefined) headers['set-cookie'] = CLEAR_COOKIE;
        res.writeHead(200, headers);
        return res.end(phonePairPage({ name, kicked: fromCookie !== undefined, lan: lan?.() }));
      }
      if (url.pathname === '/collab/pair/whoami' && req.method === 'GET') {
        // Answers with the device's own view, so a controller whose link was kicked can tell
        // "revoked" from "that machine is off". Same 401 shape as every other refused request.
        if (device === undefined) {
          res.writeHead(401, { 'content-type': 'application/json; charset=utf-8', 'x-collab-pair': 'revoked' });
          return res.end(JSON.stringify({ error: 'device not paired', code: 'revoked' }));
        }
        return sendJSON(res, 200, { ok: true, device: host.view(device), host_name: name });
      }
      if (url.pathname === '/collab/pair/forget' && req.method === 'POST') {
        if (device !== undefined) host.revoke(device.id);
        return sendJSON(res, 200, { ok: true });
      }
      if (device === undefined) {
        // A phone opening a page without (or with a dead) credential goes to the number page.
        if (wantsHTML(req) && bearer(req) === undefined) { res.writeHead(302, { location: '/', 'cache-control': 'no-store' }); return res.end(); }
        res.writeHead(401, { 'content-type': 'application/json; charset=utf-8', 'x-collab-pair': 'revoked' });
        return res.end(JSON.stringify({ error: 'device not paired', code: 'revoked' }));
      }
      // The cookie rides along on any same-site request; writes must come from this origin's pages.
      if (fromCookie !== undefined && req.method !== 'GET' && req.method !== 'HEAD' && req.headers.origin !== undefined && req.headers.origin !== `http://${req.headers.host}`) {
        return sendJSON(res, 403, { error: 'cross-origin request refused' });
      }
      // Pairing management stays with the person at this machine.
      if (url.pathname.startsWith('/collab/api/pair') || url.pathname.startsWith('/collab/api/remote') || url.pathname.startsWith(`${REMOTE_PREFIX}/`) || url.pathname === '/collab/devices') {
        return sendJSON(res, 403, { error: '配对和设备管理只能在这台电脑上操作' });
      }
      if (url.pathname !== '/collab' && !url.pathname.startsWith('/collab/')) return sendJSON(res, 404, { error: 'not found' });
      if (device.guest === true) req[REMOTE_GUEST] = true;
      else req[REMOTE_OWNER] = true;
      req[REMOTE_DEVICE] = device;
      host.hold(device.id, res);
      if (fromCookie !== undefined && req.method === 'GET') withHTMLTail(res, KICK_WATCH);
      return await route(req, res);
    } catch (err) {
      if (err instanceof PairError) return sendJSON(res, PAIR_STATUS[err.code] ?? 400, { error: err.message, code: err.code });
      if (!res.headersSent) sendJSON(res, 500, { error: 'internal error' });
    }
  };
}

const ANY = new Set(['::', '0.0.0.0']);

/**
 * Starts and stops the host listener on demand: on while a number is live or a device is
 * paired, off otherwise, so an idle DSH opens no port.
 * #2183: by default it binds every interface so a phone on the same Wi-Fi reaches it without
 * Tailscale; hostHandler still refuses anyone outside the private ranges and the tailnet.
 */
export class PairListener {
  constructor({ host, handler, address = () => '::', port = PAIR_PORT, logger }) {
    this.host = host;
    this.handler = handler;
    this.address = address;
    this.port = port;
    this.logger = logger;
    this.server = undefined;
    this.bound = undefined;
  }

  /** Make sure the listener runs; returns the address it is bound to. */
  async ensure() {
    if (this.server !== undefined) return this.bound;
    let ip = await this.address();
    const listen = at => {
      const server = createServer(this.handler);
      return new Promise((resolve, reject) => {
        server.once('error', err => reject(err));
        server.listen(this.port, at, () => resolve(server));
      });
    };
    let server;
    try { server = await listen(ip); } catch (err) {
      // A machine with IPv6 turned off cannot bind '::'; every IPv4 interface is what a phone needs.
      if (ip === '::' && (err.code === 'EAFNOSUPPORT' || err.code === 'EADDRNOTAVAIL')) server = await listen(ip = '0.0.0.0').catch(e => { throw this.busy(e); });
      else throw this.busy(err);
    }
    this.server = server;
    this.bound = `${ip}:${this.port}`;
    this.logger?.info?.('conest-collab: pairing listener on %s', this.bound);
    return this.bound;
  }

  busy(err) { return err.code === 'EADDRINUSE' ? new PairError('tailnet', `端口 ${this.port} 被别的程序占着，配对用不了`) : err; }

  /** Bound to every interface (the default) rather than one address. */
  any() { return this.bound !== undefined && ANY.has(this.bound.slice(0, this.bound.lastIndexOf(':'))); }

  /** Stop when nothing is left to serve. */
  async settle() {
    if (this.server === undefined || this.host.active() || this.host.kickGrace?.() === true) return;
    await this.close();
    this.logger?.info?.('conest-collab: pairing listener stopped');
  }

  async close() {
    const s = this.server;
    this.server = undefined;
    this.bound = undefined;
    if (s === undefined) return;
    s.closeAllConnections?.();
    await new Promise(resolve => s.close(() => resolve()));
  }
}

/**
 * Owner routes on this machine's own DSH (/collab/api/pair/* host side, /collab/api/remote/*
 * controller side). The caller checks the owner first.
 */
export function pairApiRoute(req, res, url, { host, client, listener, peers = tailnetPeers, readJSON = readBody, lan, tailnet = () => tailnetAddress(), remote }) {
  const p = url.pathname.replace(/\/+$/, '');
  if (!p.startsWith('/collab/api/pair') && !p.startsWith('/collab/api/remote')) return undefined;
  const run = async () => {
    try {
      if (p === '/collab/api/pair/code' && req.method === 'POST') {
        const bound = await listener.ensure();
        const fresh = host.newCode();
        // Bound to every interface: the tailnet address (if any) is what a Tailscale phone opens.
        const tip = listener.any() ? await tailnet().catch(() => undefined) : undefined;
        const listening = listener.any() ? (tip === undefined ? null : `${tip}:${listener.port}`) : bound;
        // #2183: the QR a phone on the same Wi-Fi scans. Today's IP so the first scan always opens;
        // the phone page then moves to the .local name when the phone can resolve it.
        const l = listener.any() ? lan?.() : undefined;
        const phone = l?.ip === undefined ? null : { url: `http://${l.ip}:${listener.port}/#c=${fresh.code}`, name: l.name ?? null };
        if (phone !== null) phone.qr = renderQRSvg(phone.url);
        return sendJSON(res, 200, { ...fresh, listening, phone });
      }
      if (p === '/collab/api/pair/code' && req.method === 'DELETE') {
        host.cancelCode();
        await listener.settle();
        return sendJSON(res, 200, { ok: true });
      }
      if (p === '/collab/api/pair/code' && req.method === 'GET') {
        return sendJSON(res, 200, { waiting: host.codeLive(), expires_at: host.code?.expires_at ?? null, listening: listener.bound ?? null });
      }
      if (p === '/collab/api/pair/devices' && req.method === 'GET') return sendJSON(res, 200, { devices: host.list() });
      // #2186 多人：邀请朋友（链接经我们服务器牵线，朋友进来要主人同意，之后直连）。
      if (p === '/collab/api/pair/invite' && req.method === 'POST' && remote !== undefined) {
        // #2186 审稿 9: no link while our server can't be reached — it would not work for the friend.
        const out = await remote.invite();
        return sendJSON(res, out.error ? 503 : 200, out);
      }
      if (p === '/collab/api/pair/joins' && req.method === 'GET' && remote !== undefined) {
        // #2186 审稿 6: answers when the list changed since version `v`, so a page never spins on the same list.
        return sendJSON(res, 200, await remote.waitJoins(url.searchParams.get('wait') === '1', url.searchParams.get('v'), res));
      }
      const join = /^\/collab\/api\/pair\/joins\/([0-9a-f]{32})$/.exec(p);
      if (join !== null && req.method === 'POST' && remote !== undefined) {
        const body = await readJSON(req);
        // #2186 审稿 9: the owner learns when a yes could not be carried out (the link was used meanwhile).
        const out = remote.decide(join[1], body?.approve === true);
        return sendJSON(res, out.ok ? 200 : (out.code === 'missing' ? 404 : 409), out);
      }
      const dev = /^\/collab\/api\/pair\/devices\/([0-9a-f-]{36})$/.exec(p);
      if (dev !== null && req.method === 'DELETE') {
        // No settle() here: the other machine finds out it was kicked by asking /collab/pair/whoami,
        // and closing the port in the same breath would make that look like "host is off" — the link
        // would then stay in 「我连着的电脑」 and only fail with 502 when opened. The 60 s sweep in
        // plugin.mjs closes an idle listener instead, which leaves room for that one question.
        const ok = host.revoke(dev[1]);
        return sendJSON(res, ok ? 200 : 404, ok ? { ok: true } : { error: '没有这台设备', code: 'missing' });
      }
      if (p === '/collab/api/remote/peers' && req.method === 'GET') {
        const list = await peers();
        const probed = await Promise.all(list.map(async peer => {
          const hello = peer.online ? await client.hello(peer.ip) : undefined;
          return { ...peer, dsh: hello !== undefined, waiting: hello?.waiting === true, dsh_name: hello?.name ?? null };
        }));
        probed.sort((a, b) => Number(b.waiting) - Number(a.waiting) || Number(b.dsh) - Number(a.dsh) || Number(b.online) - Number(a.online) || a.name.localeCompare(b.name));
        return sendJSON(res, 200, { peers: probed });
      }
      if (p === '/collab/api/remote/alive' && req.method === 'POST') { client.alive(); return sendJSON(res, 200, { ok: true }); }
      if (p === '/collab/api/remote/links' && req.method === 'GET') {
        // Reading the list is the moment a kicked machine must disappear from it, before the
        // person opens that link (remoteProxyRoute drops it then, too).
        await client.refresh();
        return sendJSON(res, 200, { links: client.list() });
      }
      if (p === '/collab/api/remote/links' && req.method === 'POST') {
        const body = await readJSON(req);
        const ip = String(body?.host ?? '').trim();
        if (!isTailnetAddress(ip) && !isLoopback(ip)) throw new PairError('mode', '只能连同一个 Tailscale 网络里的电脑');
        const link = await client.connect({ host: ip, port: Number.isInteger(body?.port) ? body.port : undefined, code: body?.code, mode: body?.mode, name: body?.name, duration_ms: body?.duration_ms });
        return sendJSON(res, 200, { link });
      }
      const link = /^\/collab\/api\/remote\/links\/([0-9a-f-]{36})$/.exec(p);
      if (link !== null && req.method === 'DELETE') {
        const ok = await client.disconnect(link[1]);
        return sendJSON(res, ok ? 200 : 404, ok ? { ok: true } : { error: '没有这个连接', code: 'missing' });
      }
      return sendJSON(res, 404, { error: 'not found' });
    } catch (err) {
      if (err instanceof PairError) return sendJSON(res, PAIR_STATUS[err.code] ?? 400, { error: err.message, code: err.code });
      return sendJSON(res, 500, { error: String(err?.message ?? err) });
    }
  };
  return run();
}
