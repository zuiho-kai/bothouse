// #238 其他电脑没配对时不发心跳：跑 devices.html 的页面脚本本身，数它到底发了几次 alive。
// 没连着电脑（列表为空）、只连了「记住」的电脑 → 0 次；有「直到我断开」的连接才发；断开后停。
// 页面还要把同一个答案发布给 DSH 窗口（切面板后页面没了，窗口接着跳），并且与窗口共用一个
// 租约：窗口持有租约时页面只登记不跳，页面持有租约时窗口不跳，多窗口加起来也只有一份。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const HTML = readFileSync(new URL('./devices.html', import.meta.url), 'utf8');
const SCRIPT = (() => {
  // 同 panel.test.mjs:76：不写死换行，Windows 的 core.autocrlf=true 检出（CI 的 dsh-collab-windows）
  // 会把这段切成 CRLF，硬编码 \n 会取不到脚本。
  const m = /<script>\r?\n([\s\S]*?)\r?\n<\/script>/.exec(HTML);
  assert.ok(m, 'devices.html still carries its page script');
  return m[1];
})();
// 页面发布的键名：DSH 窗口读它决定还要不要跳（dsh/packages/bothouse-embeds/build.mjs）。
const PUBLISHED = 'bothouse-dsh-devices: until-disconnect';
const LEASE = 'bothouse-dsh-devices: heartbeat';

function element(tag = '') {
  return {
    tagName: String(tag).toUpperCase(),
    hidden: false, textContent: '', innerHTML: '', value: '', src: '', className: '', onclick: undefined,
    attrs: {},
    children: [],
    listeners: {},
    dataset: {},
    classList: { add() {}, remove() {}, toggle() {} },
    style: {},
    append(...kids) {
      for (const k of kids) {
        if (typeof k === 'string') this.textContent += k;
        else this.children.push(k);
      }
    },
    replaceChildren(...kids) { this.children = []; this.append(...kids); },
    addEventListener(ev, fn) { (this.listeners[ev] ??= []).push(fn); },
    focus() {},
    setAttribute(k, v) { this.attrs[k] = v; },
  };
}

/** navigator.locks, exclusive mode; `taken` pretends a DSH window already holds it. */
function locks(taken) {
  const held = new Set(taken ? [LEASE] : []);
  return {
    held,
    request(name, options, callback) {
      const run = typeof options === 'function' ? options : callback;
      if (held.has(name) && options?.ifAvailable) return Promise.resolve(callback(undefined));
      if (held.has(name)) return new Promise(() => {});
      held.add(name);
      return Promise.resolve().then(() => run({ name })).finally(() => held.delete(name));
    },
  };
}

/** Run the page script with a fake DOM; `state.links` is what GET api/remote/links answers. */
function page(state, options = {}) {
  const els = new Map();
  const alive = [];
  const requests = [];
  const timers = [];
  const store = options.store ?? new Map();
  const navigator = { locks: options.locks ?? locks(false) };
  const localStorage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: k => { store.delete(k); },
  };
  const document = {
    getElementById: id => { if (!els.has(id)) els.set(id, element()); return els.get(id); },
    querySelectorAll: () => [],
    querySelector: () => undefined,
    createElement: tag => element(tag),
  };
  const json = (status, body) => ({ ok: status < 400, status, json: async () => body });
  const fetch = async (path, init) => {
    requests.push({ path, method: init?.method ?? 'GET' });
    const reply = options.reply?.(path, init);
    if (reply) return json(reply.status ?? 200, reply.body);
    if (path === 'api/remote/alive') { alive.push(init); return json(200, { ok: true }); }
    if (path === 'api/remote/links') return json(200, { links: state.links });
    if (path === 'api/remote/peers') return json(200, { peers: [] });
    if (path === 'api/pair/devices') return json(200, { devices: [] });
    if (path === 'api/pair/code') return json(200, { waiting: false });
    if (path === 'api/pair/invite') return json(200, { available: true });
    return json(404, { error: `unexpected ${path}` });
  };
  const setInterval = (fn, ms) => { timers.push({ fn, ms }); return timers.length; };
  const clearInterval = () => {};
  // eslint-disable-next-line no-new-func
  new Function('document', 'fetch', 'setInterval', 'clearInterval', 'confirm', 'localStorage', 'navigator', 'globalThis', 'window', SCRIPT)(
    document, fetch, setInterval, clearInterval, () => true, localStorage, navigator,
    { location: { search: options.search ?? '' } }, {});
  return {
    requests,
    alive,
    timers,
    els,
    store,
    locks: navigator.locks,
    published: () => store.get(PUBLISHED),
    /** Let the page's startup requests (api/remote/links and friends) settle. */
    settle: async () => { for (let i = 0; i < 3; i += 1) await new Promise(r => setImmediate(r)); },
    /** Fire every interval the page registered, as 3 s of wall clock would. */
    tick: async () => { for (const t of timers) t.fn(); await new Promise(r => setImmediate(r)); },
  };
}

test('#238: no paired computer means zero alive requests', async () => {
  const p = page({ links: [] });
  await p.settle();
  assert.deepEqual(p.alive, [], 'page load with no links must not beat');
  await p.tick(); await p.tick(); await p.tick();
  assert.deepEqual(p.alive, [], 'the 3 s beat must stay silent while nothing is connected');
  assert.equal(p.published(), '0', 'the window is told there is nothing to keep alive');
});

test('embedded devices opens without generating a pairing code', async () => {
  const p = page({ links: [] }, { search: '?embed=desktop' });
  await p.settle();
  assert.equal(p.requests.filter(r => r.path === 'api/pair/code' && r.method === 'POST').length, 0);
  assert.doesNotMatch(HTML, /qr-placeholder/);
});

test('scan failures retain their cause and show an empty host list', async () => {
  const p = page({ links: [] }, { reply: path => path === 'api/remote/peers'
    ? { status: 503, body: { error: 'Tailscale is not running' } } : undefined });
  await p.settle();
  assert.match(p.els.get('ctlErr').textContent, /Tailscale is not running/);
  assert.match(p.els.get('peers').innerHTML, /主机/);
  assert.match(HTML, /先.*选择.*主机.*6 位/);
});

test('unavailable invitations disable the button with a nearby explanation', async () => {
  const p = page({ links: [] }, { reply: path => path === 'api/pair/invite'
    ? { body: { available: false, error: '缺少直连组件，请安装完整版。' } } : undefined });
  await p.settle();
  assert.equal(p.els.get('newInvite').disabled, true);
  assert.match(p.els.get('inviteErr').textContent, /缺少直连组件/);
});

test('invitation generation errors stay next to the invitation button', async () => {
  const p = page({ links: [] }, { reply: (path, init) => path === 'api/pair/invite' && init?.method === 'POST'
    ? { status: 503, body: { error: 'relay unavailable' } } : undefined });
  await p.settle();
  await p.els.get('newInvite').onclick();
  assert.equal(p.els.get('inviteErr').textContent, 'relay unavailable');
  assert.notEqual(p.els.get('hostErr')?.textContent, 'relay unavailable');
});

test('#238: a 「记住」 link needs no beat either', async () => {
  const p = page({ links: [{ id: 'a', name: 'mini', mode: 'remember', created_at: 0, expires_at: null }] });
  await p.settle();
  await p.tick();
  assert.deepEqual(p.alive, [], 'remember links never lapse, so a beat would only add requests');
  assert.equal(p.published(), '0', 'remember links never lapse, so the window must not beat for them');
});

test('#238: an 「直到我断开」 link beats while the page is open, and stops after disconnect', async () => {
  const state = { links: [{ id: 'a', name: 'mini', mode: 'temp', created_at: 0, expires_at: null }] };
  const p = page(state);
  await p.settle();
  assert.ok(p.alive.length >= 1, 'an until-disconnect link must be kept alive');
  assert.equal(p.alive[0].method, 'POST');
  assert.equal(p.published(), '1', 'the window is told to keep beating once this page is gone');
  const before = p.alive.length;
  await p.tick();
  assert.equal(p.alive.length, before + 1, 'one beat per interval');
  // The person clicks 断开: the page reloads the list, which is now empty.
  state.links = [];
  p.els.get('back').onclick();
  await p.settle();
  const after = p.alive.length;
  await p.tick(); await p.tick();
  assert.equal(p.alive.length, after, 'after disconnect nothing is left to keep alive');
  assert.equal(p.published(), '0', 'and the window is told to stop as well');
});

// 只一份的一半：窗口已经拿着租约时，开着的页面也退让（另一半在 build.test.mjs 里数两个窗口）。
test('#238: the page stands down while a DSH window holds the beat lease', async () => {
  const shared = locks(true);
  const p = page({ links: [{ id: 'a', name: 'mini', mode: 'temp', created_at: 0, expires_at: null }] }, { locks: shared });
  await p.settle();
  await p.tick(); await p.tick();
  assert.deepEqual(p.timers.map(t => t.ms), [3000], 'the page keeps polling for the lease without starting a second beat');
  assert.deepEqual(p.alive, [], 'and must not send a beat of its own');
  assert.equal(p.published(), '1', 'it still publishes, so a closing window hands the beat back');
});

test('phone QR badge and hint distinguish LAN from tailnet fallback', async () => {
  let via = 'tailnet';
  const p = page({ links: [] }, {
    reply: (path, init) => {
      if (path === 'api/pair/code' && init?.method === 'POST') {
        return {
          body: via === 'tailnet'
            ? { code: '123456', expires_at: Date.now() + 60_000, phone: { url: 'http://100.64.0.9:3082/#c=123456', name: null, via: 'tailnet', qr: '<svg/>' } }
            : { code: '654321', expires_at: Date.now() + 60_000, phone: { url: 'http://192.168.31.42:3082/#c=654321', name: 'mac.local', via: 'lan', qr: '<svg/>' } },
        };
      }
      return undefined;
    },
  });
  await p.settle();
  await p.els.get('newPhone').onclick();
  assert.equal(p.els.get('lanPill').textContent, 'Tailscale 地址 100.64.0.9');
  assert.match(p.els.get('phoneName').textContent, /Tailscale/);
  assert.equal(p.els.get('phoneUrlVal').textContent, 'http://100.64.0.9:3082/#c=123456');

  via = 'lan';
  await p.els.get('refreshCode').onclick();
  assert.equal(p.els.get('lanPill').textContent, '本机局域网 192.168.31.42');
  assert.match(p.els.get('phoneName').textContent, /同一个 Wi-Fi/);
  assert.match(p.els.get('phoneName').textContent, /mac\.local:3082/);
  assert.equal(p.els.get('phoneUrlVal').textContent, 'http://192.168.31.42:3082/#c=654321');
});

test('discovered hosts show one status pill and an explicit connect button', async () => {
  const peers = [
    { name: 'mac-mini', ip: '192.168.31.10', os: 'macOS', via: 'lan', online: true, dsh: true, waiting: false },
    { name: 'win-box', ip: '192.168.31.11', os: 'Windows', via: 'lan', online: true, dsh: false, waiting: true },
    { name: 'off-box', ip: '192.168.31.12', os: 'Linux', via: 'lan', online: false, dsh: false, waiting: false },
  ];
  const p = page({ links: [] }, {
    reply: path => (path === 'api/remote/peers' ? { body: { peers } } : undefined),
  });
  await p.settle();
  const rows = p.els.get('peers').children;
  assert.equal(rows.length, 3);

  const onlineBtn = rows[0].children[1];
  assert.equal(onlineBtn.tagName, 'BUTTON');
  assert.equal(onlineBtn.textContent, '连接');
  assert.equal(rows[0].children[0].children[1].textContent, '在线');

  const waitingBtn = rows[1].children[1];
  assert.equal(waitingBtn.tagName, 'BUTTON');
  assert.equal(waitingBtn.textContent, '一键配对');
  assert.equal(rows[1].children[0].children[1].textContent, '待配对');

  assert.equal(rows[2].children.length, 1);
  assert.equal(rows[2].children[0].children[1].textContent, '离线');

  p.els.get('connect').hidden = true;
  waitingBtn.listeners.click[0]({ stopPropagation() {} });
  assert.equal(p.els.get('connect').hidden, false);
  assert.equal(p.els.get('selName').textContent, 'win-box');
});
