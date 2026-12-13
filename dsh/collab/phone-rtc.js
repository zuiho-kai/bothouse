// #2902: the phone page on the same Wi-Fi (pairing.mjs phoneRtcPage). The page itself comes over
// plain http; the pairing number, the credential and every request after it go inside a WebRTC data
// channel (DTLS) to this computer. Runs after phone-tunnel.js (T, SHIM, onTunnel, tunnelDown, b64)
// and the page's own $, LAN, OFFLINE and codeInput.
// No crypto.subtle or Service Worker here: neither exists on a plain-http page.
// What this browser keeps: { hostId, t, n }. localStorage when "记住这台设备", else sessionStorage
// (gone when the browser closes, like the session cookie before).
const KEEP = 'bothouse-lan';
function kept() {
  for (const s of [localStorage, sessionStorage]) {
    try { const k = JSON.parse(s.getItem(KEEP) || 'null'); if (k && k.hostId && k.t) return k; } catch { /* storage off */ }
  }
  return null;
}
function keep(k, remember) {
  forget();
  try { (remember ? localStorage : sessionStorage).setItem(KEEP, JSON.stringify(k)); } catch { /* storage off: this visit only */ }
}
function forget() {
  for (const s of [localStorage, sessionStorage]) { try { s.removeItem(KEEP); } catch { /* storage off */ } }
}
// Bound into the computer's signed answer.
// 来源：remote-p2p.mjs lanAnswer 只收 16–128 个 [A-Za-z0-9_-]；24 字节 base64url 正好 32 个。
const nonce = () => b64(crypto.getRandomValues(new Uint8Array(24))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

// 来源：沿用 tunnel-relay/public/m.html 的 GATHER_MAX_MS / OPEN_MAX_MS（#2186 走查实测）。
const GATHER_MAX_MS = 5000, OPEN_MAX_MS = 20000; // 来源：同上，m.html 原值
// 来源：沿用旧手机页 pair() 配上后 4 秒再进频道。
const DONE_SHOW_MS = 4000;
const within = (pr, ms, ok) => Promise.race([pr, new Promise((resolve, reject) => setTimeout(() => ok ? resolve() : reject(new Error('p2p')), ms))]);
function iceDone(p) {
  return new Promise(resolve => {
    if (p.iceGatheringState === 'complete') return resolve();
    p.addEventListener('icegatheringstatechange', () => { if (p.iceGatheringState === 'complete') resolve(); });
  });
}
function opened(p, dc) {
  return new Promise((resolve, reject) => {
    dc.onopen = () => resolve();
    const bad = () => { if (['failed', 'closed'].includes(p.connectionState) || ['failed', 'closed'].includes(p.iceConnectionState)) reject(new Error('p2p')); };
    p.addEventListener('connectionstatechange', bad);
    p.addEventListener('iceconnectionstatechange', bad);
  });
}
// The first answer inside the channel: auth-ok / auth-fail / claimed / claim-fail.
function reply(dc) {
  return new Promise((resolve, reject) => {
    dc.onmessage = e => { try { resolve(JSON.parse(e.data)); } catch { reject(new Error('p2p')); } };
    dc.onclose = () => reject(new Error('p2p'));
  });
}

let pc = null, busy = false;
/**
 * Open the encrypted channel to this computer. Signalling goes over plain http and carries nothing
 * secret; `first` is what goes inside once it is open, built only after the answer came from the
 * computer this browser remembers (a remembered credential is never sent to another one).
 */
async function channel(first) {
  try { pc?.close(); } catch { /* gone */ }
  // Same Wi-Fi: host addresses are enough, no STUN.
  const p = pc = new RTCPeerConnection({ iceServers: [] });
  const dc = p.createDataChannel('dsh', { ordered: true });
  try {
    await p.setLocalDescription(await p.createOffer());
    await within(iceDone(p), GATHER_MAX_MS, true);
    let r;
    try {
      r = await fetch('/collab/pair/rtc', { method: 'POST', headers: { 'content-type': 'application/json' }, cache: 'no-store',
        body: JSON.stringify({ sdp: p.localDescription.sdp, nonce: nonce() }) });
    } catch { throw new Error('offline'); }
    const j = await r.json().catch(() => ({}));
    if (!r.ok || typeof j.sdp !== 'string') { const e = new Error('refused'); e.text = j.error || ('连接失败（' + r.status + '）'); throw e; }
    const msg = first(j.hostId);
    if (msg === undefined) throw new Error('other');
    await p.setRemoteDescription({ type: 'answer', sdp: j.sdp });
    await within(opened(p, dc), OPEN_MAX_MS);
    const got = within(reply(dc), OPEN_MAX_MS);
    dc.send(JSON.stringify(msg));
    return { p, dc, hostId: j.hostId, m: await got };
  } catch (err) {
    try { p.close(); } catch { /* gone */ }
    throw err;
  }
}

function fail(err) {
  const m = String(err && err.message);
  if (m === 'refused') return err.text;
  if (m === 'other') { $('other').hidden = false; return ''; }
  return OFFLINE;
}
function showForm(text) {
  $('auto').hidden = true; $('done').hidden = true; $('f').hidden = false;
  $('msg').textContent = text || '';
}

async function pair(code, remember) {
  if (busy) return;
  busy = true;
  $('msg').textContent = '';
  const btn = $('submitBtn');
  if (btn) { btn.disabled = true; btn.textContent = '正在连接…'; }
  try {
    const c = await channel(() => ({ t: 'claim', kind: 'browser', code, remember, ua: navigator.userAgent }));
    if (c.m.t !== 'claimed') { try { c.p.close(); } catch { /* gone */ } busy = false; return showForm(c.m.error || '配对失败'); }
    keep({ hostId: c.hostId, t: c.m.token, n: c.m.host_name || '' }, remember);
    for (const id of ['note', 'upgraded', 'other']) $(id).hidden = true;
    history.replaceState(null, '', '/');
    $('f').hidden = true; $('auto').hidden = true; $('done').hidden = false; $('addr').textContent = location.origin;
    $('near').hidden = !remember;
    // #2186: a remembered phone also gets the page that works away from home; that is the one to add as an icon.
    if (c.m.outside) {
      try { c.p.close(); } catch { /* gone */ }
      $('away').hidden = false; $('near').hidden = true; $('go').href = c.m.outside;
      busy = false;
      setTimeout(() => location.replace(c.m.outside), DONE_SHOW_MS);
      return;
    }
    up(c);
    busy = false;
    $('go').onclick = e => { e.preventDefault(); showApp(); };
    setTimeout(showApp, DONE_SHOW_MS);
  } catch (err) {
    busy = false;
    showForm(fail(err));
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = '连接电脑'; }
  }
}

/** A kept credential: prove it inside the channel, then show the channel page. */
async function resume() {
  const k = kept();
  if (k === null || busy) return;
  busy = true;
  if (!loaded) { $('f').hidden = true; $('auto').hidden = false; $('autoText').textContent = '正在连接 ' + (k.n || '这台电脑') + '…'; }
  try {
    const c = await channel(hostId => hostId === k.hostId ? { t: 'auth', token: k.t } : undefined);
    busy = false;
    if (c.m.t !== 'auth-ok') {
      // Kicked or its time ran out: this credential is dead.
      try { c.p.close(); } catch { /* gone */ }
      forget();
      back();
      $('note').hidden = false;
      return showForm();
    }
    up(c);
    await showApp();
  } catch (err) {
    busy = false;
    back();
    showForm(fail(err));
  }
}

function up(c) {
  const dc = c.dc;
  dc.onmessage = e => onTunnel(e.data);
  dc.onclose = () => { if (T.dc === dc) { T.dc = null; tunnelDown(); resume(); } };
  T.dc = dc;
}
function back() {
  $('app').hidden = true;
  document.querySelector('.shell').hidden = false;
}

// The channel page asks with paths relative to its <base> ('collab/api/...'): the channel takes
// absolute ones ('/collab/api/...'), same origin only.
const norm = u => { try { const x = new URL(String(u), location.origin + '/'); return x.origin === location.origin ? x.pathname + x.search : String(u); } catch { return String(u); } };
const rawFetch = T.fetch, rawStream = T.stream;
T.fetch = (path, init) => rawFetch(norm(path), init || {});
T.stream = (path, es) => rawStream(norm(path), es);
// After SHIM: relative 'collab/...' images and links go through the channel too, not over plain http.
const FIX = '<script>(()=>{const r=v=>{const s=String(v);return s.startsWith("collab/")?"/"+s:v};'
  + 'const d=Object.getOwnPropertyDescriptor(HTMLImageElement.prototype,"src");'
  + 'Object.defineProperty(HTMLImageElement.prototype,"src",{configurable:true,get(){return d.get.call(this)},set(v){d.set.call(this,r(v))}});'
  + 'const sa=Element.prototype.setAttribute;Element.prototype.setAttribute=function(k,v){return sa.call(this,k,this instanceof HTMLImageElement&&String(k).toLowerCase()==="src"?r(v):v)};'
  + 'window.addEventListener("click",e=>{const a=e.target.closest&&e.target.closest("a[href^=\\"collab/\\"]");if(a)a.setAttribute("href","/"+a.getAttribute("href"))},true);'
  + '})()<\/script>';
// The channel page loads its script and style by URL (plugin.mjs PAGE); those come through the channel as blobs.
const ASSETS = [['collab/assets/app.js', 'text/javascript'], ['collab/assets/style.css', 'text/css']];
async function blobOf(path, type) {
  const r = await T.fetch(path);
  if (!r.ok) throw new Error('asset ' + r.status);
  return URL.createObjectURL(new Blob([await r.arrayBuffer()], { type }));
}

let loaded = false;
async function showApp() {
  if (T.dc === null) return resume();
  document.querySelector('.shell').hidden = true;
  if (loaded) { $('app').hidden = false; for (const es of T.streams) es._start(); return; }
  loaded = true;
  try {
    const r = await T.fetch('/collab', { headers: { accept: 'text/html' } });
    if (!r.ok) throw new Error('page ' + r.status);
    let html = await r.text();
    for (const [path, type] of ASSETS) {
      if (html.includes("'" + path + "'")) html = html.replace("'" + path + "'", JSON.stringify(await blobOf(path, type)));
    }
    const i = html.indexOf('<head>');
    $('app').srcdoc = i < 0 ? SHIM + FIX + html : html.slice(0, i + 6) + SHIM + FIX + html.slice(i + 6);
    $('app').hidden = false;
  } catch {
    loaded = false;
    back();
    showForm(OFFLINE);
  }
}
// Back from the lock screen or another app: reconnect if the channel dropped meanwhile.
document.addEventListener('visibilitychange', () => { if (!document.hidden && loaded && (T.dc === null || T.dc.readyState !== 'open')) resume(); });
