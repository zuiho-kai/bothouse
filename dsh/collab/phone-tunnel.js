// #2902: the browser side of HTTP over the WebRTC data channel, shared by the phone page a computer
// serves on the same Wi-Fi (pairing.mjs phoneRtcPage). Verbatim copy of tunnel-relay/public/m.html
// from "// ---- HTTP over the data channel" up to "let loaded"; lan-pair-2902.test.mjs keeps the two equal.
// ---- HTTP over the data channel -------------------------------------------------------------
const T = window.__tunnel = { dc: null, n: 0, reqs: new Map(), streams: new Set() };
// 和电脑端 remote-p2p.mjs FRAME_MAX 同一份：一条超过 12 KiB 就拆段发（#2186 审稿 3，跨浏览器 16 KiB 以内才稳）。
const FRAME_MAX = 12 * 1024;
// 发送缓冲超过 1 MiB 先等它降下来再发（#2186 审稿 3 背压），同电脑端 HIGH_WATER。
const HIGH_WATER = 1024 * 1024;
let fid = 0;
const bytes = t => new TextEncoder().encode(t).length;
function drained(dc) {
  if (dc.bufferedAmount <= HIGH_WATER) return Promise.resolve();
  dc.bufferedAmountLowThreshold = HIGH_WATER >> 2;
  // 断了也要放行，不然发到一半的 T.send 永远挂着（#2186 审稿 3）。
  return new Promise((resolve, reject) => {
    const done = () => { dc.removeEventListener('bufferedamountlow', ok); dc.removeEventListener('close', bad); dc.removeEventListener('error', bad); };
    const ok = () => { done(); resolve(); }, bad = () => { done(); reject(new TypeError('Failed to fetch')); };
    dc.addEventListener('bufferedamountlow', ok); dc.addEventListener('close', bad); dc.addEventListener('error', bad);
  });
}
T.send = async m => {
  const dc = T.dc, text = JSON.stringify(m);
  if (bytes(text) <= FRAME_MAX) { dc.send(text); return; }
  const step = FRAME_MAX >> 2, n = Math.ceil(text.length / step), f = ++fid;
  for (let i = 0; i < n; i++) { await drained(dc); dc.send(JSON.stringify({ t: 'frag', f, i, n, s: text.slice(i * step, (i + 1) * step) })); }
};
const frags = new Map();
// 同电脑端 remote-p2p.mjs FRAG_MAX_PARTS/FRAG_MAX_OPEN/FRAG_PART_MAX（#2186 二审 P1-4 小边角）。
const FRAG_MAX_PARTS = 1024, FRAG_MAX_OPEN = 16;
function unframe(m) {
  // 分片序号/总数越界、单段不是字符串或大过一段正常分片：直接丢掉，不建表、不存（#2186 二审小边角）。
  if (!Number.isInteger(m.n) || m.n < 1 || m.n > FRAG_MAX_PARTS || !Number.isInteger(m.i) || m.i < 0 || m.i >= m.n) return undefined;
  if (typeof m.s !== 'string' || bytes(m.s) > FRAME_MAX) return undefined;
  let p = frags.get(m.f);
  if (p === undefined) {
    if (frags.size >= FRAG_MAX_OPEN) return undefined;
    frags.set(m.f, p = { got: 0, n: m.n, s: [] });
  }
  if (p.n !== m.n) return undefined;
  if (p.s[m.i] === undefined) p.got++;
  p.s[m.i] = m.s;
  if (p.got < m.n) return undefined;
  frags.delete(m.f);
  return p.s.join('');
}
function b64(buf) { let s = ''; const u = new Uint8Array(buf); for (let i = 0; i < u.length; i++) s += String.fromCharCode(u[i]); return btoa(s); }
function unb64(s) { const b = atob(s); const u = new Uint8Array(b.length); for (let i = 0; i < b.length; i++) u[i] = b.charCodeAt(i); return u; }
async function encode(path, init) {
  const method = (init.method || 'GET').toUpperCase();
  const headers = {};
  new Headers(init.headers || {}).forEach((v, k) => { headers[k] = v; });
  let body;
  if (init.body !== undefined && init.body !== null) {
    // Let the browser turn FormData / Blob / string into bytes and a content-type, as fetch would.
    const r = new Request(location.origin, { method: 'POST', body: init.body, headers: init.headers });
    body = b64(await r.arrayBuffer());
    if (headers['content-type'] === undefined && r.headers.get('content-type')) headers['content-type'] = r.headers.get('content-type');
  }
  return { method, path, headers, body };
}
function open(req, handler) {
  const id = ++T.n;
  T.reqs.set(id, handler);
  T.send({ t: 'req', id, ...req }).catch(() => handler.gone());
  return id;
}
T.fetch = async (path, init = {}) => {
  if (T.dc === null || T.dc.readyState !== 'open') throw new TypeError('Failed to fetch');
  const req = await encode(path, init);
  return new Promise((resolve, reject) => {
    let head; const parts = [];
    const id = open(req, {
      head: m => { head = m; },
      data: m => parts.push(unb64(m.b)),
      // 204/205/304 不能带内容（Response 构造器会抛错）；没收到头当 502（#2186 审稿 10）。
      end: () => {
        if (head === undefined || head.status < 200 || head.status > 599) return resolve(new Response(null, { status: 502 }));
        const empty = [204, 205, 304].includes(head.status);
        resolve(new Response(empty ? null : new Blob(parts), { status: head.status, headers: head.headers || {} }));
      },
      gone: () => reject(new TypeError('Failed to fetch')),
    });
    init.signal?.addEventListener('abort', () => { T.reqs.delete(id); T.send({ t: 'cancel', id }).catch(() => {}); reject(new DOMException('Aborted', 'AbortError')); });
  });
};
T.blob = async path => {
  const r = await T.fetch(path);
  if (!r.ok) throw new Error('blob ' + r.status);
  return URL.createObjectURL(await r.blob());
};
// 浏览器 EventSource 默认重连间隔约 3 秒（HTML 标准 server-sent events「reconnection time」实现常见值）。
const SSE_RETRY_MS = 3000;
// An EventSource lookalike: opens the stream now and again after every reconnect.
T.stream = (path, es) => {
  T.streams.add(es);
  es._start = () => {
    // 只留一条流：先撤掉排着的重连和旧流（#2186 审稿 4）。
    clearTimeout(es._retry); es._retry = undefined;
    es._cancel?.(); es._cancel = undefined;
    if (es.readyState === 2 || T.dc === null || T.dc.readyState !== 'open') return;
    const dec = new TextDecoder();
    let buf = '';
    const id = open({ method: 'GET', path, headers: { accept: 'text/event-stream' } }, {
      head: m => { if (m.status === 200) { es.readyState = 1; es._emit('open', new Event('open')); } else es._emit('error', new Event('error')); },
      data: m => {
        buf += dec.decode(unb64(m.b), { stream: true });
        let i;
        while ((i = buf.indexOf('\n\n')) >= 0) {
          const block = buf.slice(0, i); buf = buf.slice(i + 2);
          const data = block.split('\n').filter(l => l.startsWith('data:')).map(l => l.slice(5).replace(/^ /, '')).join('\n');
          if (data !== '' || /^data:/m.test(block)) es._emit('message', new MessageEvent('message', { data }));
        }
      },
      // 像浏览器自带的 EventSource 一样，流断了过几秒自己重连（#2186 审稿 4）；整条直连断了由 connect() 重连后统一重开。
      end: () => { es._cancel = undefined; es.readyState = 0; es._emit('error', new Event('error')); es._retry = setTimeout(() => es._start(), SSE_RETRY_MS); },
      gone: () => { es._cancel = undefined; es.readyState = 0; es._emit('error', new Event('error')); },
    });
    es._cancel = () => { T.reqs.delete(id); try { T.send({ t: 'cancel', id }).catch(() => {}); } catch {} };
  };
  es._start();
};
function onTunnel(raw) {
  let m; try { m = JSON.parse(raw); } catch { return; }
  const h = m.t === 'frag' ? undefined : T.reqs.get(m.id);
  if (m.t === 'frag') { const whole = unframe(m); if (whole === undefined) return; return onTunnel(whole); }
  if (h === undefined) return;
  if (m.t === 'head') h.head(m);
  else if (m.t === 'data') h.data(m);
  else if (m.t === 'end') { T.reqs.delete(m.id); h.end(); }
}
function tunnelDown() {
  for (const h of T.reqs.values()) h.gone();
  T.reqs.clear();
  frags.clear();
}

// Runs inside the frame before the channel page's own script.
const SHIM = `<script>(()=>{const T=parent.__tunnel;
window.fetch=(i,o)=>T.fetch(typeof i==='string'?i:String(i.url||i),o||{});
window.EventSource=class{constructor(u){this.url=String(u);this.readyState=0;this.onopen=null;this.onmessage=null;this.onerror=null;this._l={};T.stream(this.url,this)}
addEventListener(t,f){(this._l[t]||(this._l[t]=[])).push(f)}removeEventListener(t,f){this._l[t]=(this._l[t]||[]).filter(x=>x!==f)}
_emit(t,e){try{this['on'+t]&&this['on'+t](e)}catch(x){console.warn(x)}for(const f of this._l[t]||[])f(e)}close(){this.readyState=2;T.streams.delete(this);clearTimeout(this._retry);this._retry=undefined;this._cancel&&this._cancel()}};
const d=Object.getOwnPropertyDescriptor(HTMLImageElement.prototype,'src');const sa=Element.prototype.setAttribute;
const load=(n,s)=>{T.blob(s).then(u=>{const f=()=>setTimeout(()=>URL.revokeObjectURL(u),60000);n.addEventListener('load',f,{once:true});n.addEventListener('error',f,{once:true});d.set.call(n,u)}).catch(()=>{n.dispatchEvent(new Event('error'))})};
Object.defineProperty(HTMLImageElement.prototype,'src',{configurable:true,get(){return d.get.call(this)},set(v){const s=String(v);if(s.startsWith('/collab/'))load(this,s);else d.set.call(this,v)}});
Element.prototype.setAttribute=function(k,v){if(this instanceof HTMLImageElement&&String(k).toLowerCase()==='src'&&String(v).startsWith('/collab/'))return load(this,String(v));return sa.call(this,k,v)};
const fix=n=>{if(n.tagName!=='IMG')return;const s=n.getAttribute('src');if(!s||!s.startsWith('/collab/'))return;n.removeAttribute('src');load(n,s)};
new MutationObserver(ms=>{for(const m of ms)for(const n of m.addedNodes){if(n.nodeType!==1)continue;fix(n);n.querySelectorAll&&n.querySelectorAll('img').forEach(fix)}}).observe(document,{subtree:true,childList:true});
document.addEventListener('click',e=>{const a=e.target.closest&&e.target.closest('a[href^="/collab/"]');if(!a)return;e.preventDefault();const w=a.getAttribute('download');
// 先同步开窗保住点击手势（#2186 二审小边角：带 download 的非图片附件也一样）；拿到 blob 后
// 普通链接直接导航过去，附件在那个手势开出的窗口里用 download 锚点触发，文件名不丢。
const win=window.open('','_blank');
T.fetch(a.getAttribute('href')).then(r=>{if(!r.ok)throw 0;return r.blob()}).then(b=>{const u=URL.createObjectURL(b);if(w===null){if(win)win.location.href=u;else{const x=document.createElement('a');x.href=u;x.target='_blank';document.body.append(x);x.click();x.remove()}}else{const d=win&&win.document&&win.document.body?win.document:document;const x=d.createElement('a');x.href=u;x.download=w||'';d.body.append(x);x.click();x.remove();if(win)setTimeout(()=>{try{win.close()}catch(_){}},1000)}setTimeout(()=>URL.revokeObjectURL(u),60000)}).catch(()=>{try{win&&win.close()}catch(_){}alert('打开失败')})},true);
})()<\/script>`;
