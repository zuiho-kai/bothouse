// #2902: the controller side of a same-Wi-Fi link between two computers. The pairing port (3082)
// is plain http that anyone on the Wi-Fi can read, so it only carries the WebRTC offer/answer; the
// pairing number, the credential and every request then go inside the DTLS-encrypted data channel
// (the same channel and message format the phone uses from outside, remote-p2p.mjs).
//
// The answer is signed with the other computer's Ed25519 key (hostId = sha256 of the key). A
// remembered computer is known by that key, not by its IP: when the key at the old IP differs, the
// credential is not sent; when the IP changed, the computer is found again on the same Wi-Fi by its
// hostId and the new address is kept.
import { randomBytes } from 'node:crypto';
import { PassThrough, Writable } from 'node:stream';
import { PairError, requestJSON } from './pairing.mjs';
import { frames, loadDatachannel, unframer, verifyLanAnswer } from './remote-p2p.mjs';

// 连对方、等通道打开最多这么久：同 Wi-Fi 只有本地地址，正常 1 秒内；给慢机器和第一次装组件留余量。
const OPEN_MS = 10_000;
// 认证/配对回话最多等这么久（同上量级）。
const REPLY_MS = 10_000;

/** Pieces of the response a channel request gets back, shaped like http.IncomingMessage enough for remoteProxyRoute. */
class ChannelResponse extends PassThrough {
  constructor(status, headers) {
    super();
    this.statusCode = status;
    this.headers = headers ?? {};
  }
}

/**
 * One open, verified data channel to another computer. `request()` looks like http.request so the
 * proxy (pairing.mjs remoteProxyRoute) needs no second code path.
 */
export class RtcLink {
  constructor({ pc, dc, hostId, publicKey }) {
    this.pc = pc;
    this.dc = dc;
    this.hostId = hostId;
    this.publicKey = publicKey;
    this.waiting = [];
    this.streams = new Map();
    this.next = 0;
    this.fid = 0;
    this.closed = false;
    this.onClose = undefined;
    const join = unframer();
    dc.onMessage(raw => {
      let m;
      try { m = JSON.parse(String(raw)); } catch { return; }
      if (m.t === 'frag') { const whole = join(m); if (whole === undefined) return; try { m = JSON.parse(whole); } catch { return; } }
      if (m.t === 'head' || m.t === 'data' || m.t === 'end') return this.onStream(m);
      const w = this.waiting.shift();
      w?.(m);
    });
    dc.onClosed(() => this.gone());
    pc.onStateChange(state => { if (state === 'failed' || state === 'closed') this.gone(); });
  }

  gone() {
    if (this.closed) return;
    this.closed = true;
    for (const w of this.waiting.splice(0)) w({ t: 'closed' });
    for (const s of this.streams.values()) s.fail(new Error('channel closed'));
    this.streams.clear();
    try { this.pc.close(); } catch { /* gone */ }
    this.onClose?.();
  }

  close() { this.gone(); }

  send(value) {
    if (this.closed || !this.dc.isOpen()) return false;
    try { for (const f of frames(value, () => ++this.fid)) this.dc.sendMessage(f); return true; } catch { return false; }
  }

  /** Send one control message (auth, claim) and wait for the reply. */
  ask(value, ms = REPLY_MS) {
    return new Promise(resolve => {
      const done = m => { clearTimeout(t); resolve(m); };
      const t = setTimeout(() => { const i = this.waiting.indexOf(done); if (i >= 0) this.waiting.splice(i, 1); resolve({ t: 'timeout' }); }, ms);
      t.unref?.();
      this.waiting.push(done);
      if (!this.send(value)) { this.waiting.splice(this.waiting.indexOf(done), 1); clearTimeout(t); resolve({ t: 'closed' }); }
    });
  }

  onStream(m) {
    const s = this.streams.get(m.id);
    if (s === undefined) return;
    if (m.t === 'head') return s.head(m.status, m.headers);
    if (m.t === 'data') return s.data(Buffer.from(String(m.b ?? ''), 'base64'));
    this.streams.delete(m.id);
    s.end();
  }

  /** http.request-shaped: a writable for the body; `cb(res)` once the head arrives. */
  request({ method = 'GET', path, headers = {} }, cb) {
    const id = ++this.next;
    const link = this;
    const chunks = [];
    let res;
    const req = new Writable({
      // Not destroyed when the body is done: destroy() means "cancel this request" (like http.request).
      autoDestroy: false,
      write(c, _enc, next) { chunks.push(Buffer.from(c)); next(); },
      final(next) {
        const body = chunks.length === 0 ? undefined : Buffer.concat(chunks).toString('base64');
        const h = {};
        for (const [k, v] of Object.entries(headers)) if (k !== 'authorization' && k !== 'content-length' && v !== undefined) h[k] = String(v);
        if (!link.send({ t: 'req', id, method, path, headers: h, ...(body !== undefined ? { body } : {}) })) { next(); req.destroy(new Error('channel closed')); return; }
        next();
      },
      destroy(err, done) {
        if (link.streams.has(id)) { link.streams.delete(id); link.send({ t: 'cancel', id }); }
        if (res !== undefined && !res.writableEnded) res.destroy();
        done(err);
      },
    });
    this.streams.set(id, {
      head: (status, h) => { res = new ChannelResponse(status, h); cb(res); },
      data: b => res?.write(b),
      end: () => res?.end(),
      fail: err => { if (res === undefined) req.destroy(err); else res.destroy(err); },
    });
    return req;
  }

  /** Small JSON request over the channel (whoami, forget). */
  json({ path, method = 'GET', body, timeout = REPLY_MS }) {
    return new Promise((resolve, reject) => {
      const payload = body === undefined ? undefined : JSON.stringify(body);
      const req = this.request({ method, path, headers: { accept: 'application/json', ...(payload ? { 'content-type': 'application/json' } : {}) } }, res => {
        const got = [];
        res.on('data', c => got.push(c));
        res.on('end', () => {
          clearTimeout(t);
          let value;
          try { value = JSON.parse(Buffer.concat(got).toString('utf8') || 'null'); } catch { value = undefined; }
          resolve({ status: res.statusCode, body: value, headers: res.headers });
        });
        res.on('error', err => { clearTimeout(t); reject(err); });
      });
      const t = setTimeout(() => { req.destroy(new Error('timeout')); reject(new Error('timeout')); }, timeout);
      t.unref?.();
      req.on('error', err => { clearTimeout(t); reject(err); });
      req.end(payload);
    });
  }
}

/**
 * Open a verified channel to the computer at host:port. With `hostId` (a remembered computer) the
 * answer must be signed by that key, else PairError 'mismatch' and nothing secret was sent.
 */
export async function dialLan({ host, port, hostId, rtc = () => loadDatachannel(), request = requestJSON, openMs = OPEN_MS }) {
  const ndc = await rtc();
  const PeerConnection = ndc.PeerConnection ?? ndc.default?.PeerConnection;
  const pc = new PeerConnection('lan-ctl', { iceServers: [] });
  let ok = false;
  try {
    const dc = pc.createDataChannel('dsh');
    const opened = new Promise(resolve => { dc.onOpen(() => resolve(true)); });
    // Same Wi-Fi: host candidates only, gathering ends at once.
    await new Promise(resolve => {
      if (pc.gatheringState() === 'complete') return resolve();
      const t = setTimeout(resolve, openMs);
      t.unref?.();
      pc.onGatheringStateChange(s => { if (s === 'complete') { clearTimeout(t); resolve(); } });
    });
    const offer = pc.localDescription()?.sdp;
    if (offer === undefined) throw new PairError('unreachable', 'no offer');
    const nonce = randomBytes(24).toString('base64url');
    let r;
    try {
      r = await request({ host, port, path: '/collab/pair/rtc', method: 'POST', body: { sdp: offer, nonce }, timeout: openMs });
    } catch { throw new PairError('unreachable', 'unreachable'); }
    if (r.status === 404) throw new PairError('old', '那台电脑的 bothouse 版本太旧，不支持加密直连：请先把它升级到最新版');
    if (r.status !== 200 || typeof r.body?.sdp !== 'string') throw new PairError(r.body?.code ?? 'refused', r.body?.error ?? '那台电脑拒绝了连接');
    const a = r.body;
    if (!verifyLanAnswer({ hostId: a.hostId, publicKey: a.publicKey, nonce, offer, sdp: a.sdp, sig: a.sig })) throw new PairError('mismatch', '那台电脑的身份校验没通过');
    if (hostId !== undefined && a.hostId !== hostId) throw new PairError('mismatch', '这个地址上现在是另一台电脑');
    pc.setRemoteDescription(a.sdp, 'answer');
    const t = new Promise(resolve => { const x = setTimeout(() => resolve(false), openMs); x.unref?.(); });
    if (!await Promise.race([opened, t])) throw new PairError('unreachable', 'channel did not open');
    ok = true;
    return new RtcLink({ pc, dc, hostId: a.hostId, publicKey: a.publicKey });
  } finally {
    if (!ok) { try { pc.close(); } catch { /* gone */ } }
  }
}
