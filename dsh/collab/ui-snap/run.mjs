// 截图回归（Issue #98 U7）。
//
// 只做测试，不改页面。重点在频道/聊天页：用临时 HTTP 宿主把频道页（plugin.mjs PAGE 外壳 +
// client-ui-discord lib/standalone 的 app.js、style.css，#2404 起替代旧 page.html）
// 喂固定状态，桌面 1440 / 手机 390 × 亮/暗各截一张，与 baseline/ 做像素差，
// 并检查横向溢出与被裁切的文字。
//
// 工作台（desk/index.html）按用户 2026-11-03 16:26 的定调只做一条冒烟：
// 能打开、不报错、关键元素在、不横向溢出；不比像素、不判裁切。
//
// 浏览器用 puppeteer-core + 本机 Chrome；没装时整条跳过。更新基准：
//   PUPPETEER_MODULE=/abs/node_modules/puppeteer-core node dsh/collab/ui-snap/run.mjs --update --reason "<页面哪里变了>"
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const COLLAB = resolve(HERE, '..');
const BASELINE = join(HERE, 'baseline');
const FIXTURE_VERSION = 1;

// 来源：U7 派活固定桌面 1440×900、手机 390×844；与 desk-e2e 的视口保持一致。
const VIEWPORTS = [
  { name: 'desktop', width: 1440, height: 900, mobile: false },
  { name: 'mobile', width: 390, height: 844, mobile: true },
];
const THEMES = ['light', 'dark'];

// 固定到 U7 开工当天下午，避免时钟、相对时间和回放默认窗口漂移。
const FIXED_NOW = Date.parse('2026-11-03T14:40:00+08:00');
const FIXED_CLOCK = '2026-11-03T14:40:00+08:00';

// 阈值来源：U7 派活要求「像素差超阈值报红」。本机 Chromium 连续三次截图实测逐像素差 0，
// 这里留 16/255 的单通道抗锯齿余量与 0.1% 像素占比；超过即报红并落 diff 图。
const PIXEL_DELTA = 16; // 来源：U7 派活要求像素差超阈值报红；本机三次截图实测逐像素差 0，留 16/255 抗锯齿余量。
const MAX_DIFF_RATIO = 0.001; // 来源：同上，0.1% 像素占比容忍字体栅格化。

const FREEZE_CSS = '*,*::before,*::after{animation:none!important;transition:none!important;caret-color:transparent!important}html{scroll-behavior:auto!important}';
const DATE_INIT = `(() => {
  const NativeDate = Date;
  const fixed = ${FIXED_NOW};
  class FixedDate extends NativeDate {
    constructor(...args) { super(...(args.length ? args : [fixed])); }
    static now() { return fixed; }
  }
  window.Date = FixedDate;
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function json(res, body, code = 200) {
  res.writeHead(code, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
  res.end(JSON.stringify(body));
}

function loadPuppeteer() {
  const require = createRequire(import.meta.url);
  for (const spec of [process.env.PUPPETEER_MODULE, 'puppeteer-core']) {
    if (!spec) continue;
    try { const mod = require(spec); return mod.default ?? mod; } catch { /* next */ }
  }
  return undefined;
}

function findChrome() {
  const candidates = [
    process.env.CHROME_PATH,
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/Applications/Chromium.app/Contents/MacOS/Chromium',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ];
  return candidates.find((p) => p && existsSync(p));
}

/** 临时宿主：真实页面文件 + 固定的 state / 消息 / SSE，不拉插件、不碰任何产品目录。 */
async function startHost() {
  const { PAGE: channel } = await import('../plugin.mjs');
  const standalone = join(COLLAB, '../packages/client-ui-discord/lib/standalone');
  const built = { '/collab/assets/app.js': ['app.js', 'text/javascript; charset=utf-8'], '/collab/assets/style.css': ['style.css', 'text/css; charset=utf-8'] };
  for (const [name] of Object.values(built)) if (!existsSync(join(standalone, name))) throw new Error(`频道页还没构建：cd dsh/packages/client-ui-discord && pnpm run bundle（缺 ${name}）`);
  const desk = readFileSync(join(COLLAB, 'desk/index.html'));
  const avatarDir = join(COLLAB, 'avatars');
  const at = Math.floor(FIXED_NOW / 1000);
  const state = {
    me: 'owner',
    lead_id: 'lead',
    effective_lead_id: 'lead',
    rooms: [{ id: 1, name: 'general', dispatch_mode: 'mixed' }],
    thinking: { 1: ['deep'] },
    members: [
      { id: 'lead', name: '队长', kind: 'dsh', online: true, avatar: 'orange' },
      {
        id: 'deep', name: '肥鱼', kind: 'dsh', online: true, avatar: 'whale',
        busy: true, busy_since: FIXED_CLOCK, busy_task: 'U7 截图回归',
        busy_chat: '工作区1', busy_chats: ['工作区1', '工作区2'], busy_count: 3,
        busy_items: [
          { project: 'deep', chat: '工作区1', task: 'U7 截图回归', since: FIXED_CLOCK },
          { project: 'deep', chat: '工作区2', task: '频道页断点', since: FIXED_CLOCK },
          { project: 'deep', chat: null, task: 'relay 会话', since: FIXED_CLOCK },
        ],
      },
      { id: 'cursor', name: 'Cursor', kind: 'dsh', online: true, avatar: '' },
      { id: 'grok', name: 'Grok', kind: 'bot', online: false, avatar: '' },
    ],
  };
  const messages = [
    { id: 1, room_id: 1, author: 'lead', author_kind: 'role', name: '队长', text: '今天把工作台的忙闲状态接上，频道页也一起过一遍。', created_at: at - 900, card: null, from_turn: null },
    { id: 2, room_id: 1, author: 'deep', author_kind: 'role', name: '肥鱼', text: '收到，先把桌面和手机的亮暗色截图跑起来。', created_at: at - 600, card: null, from_turn: null },
    {
      id: 3, room_id: 1, author: 'lead', author_kind: 'role', from_turn: null, name: '队长',
      text: 'U7 已派给肥鱼，先做截图回归。', created_at: at - 300,
      card: JSON.stringify({ kind: 'task', state: 'working', title: '#98 U7 截图回归' }),
    },
  ];

  const sse = new Set();
  const sockets = new Set();
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://ui-snap.invalid');
    const path = url.pathname;
    if (req.method !== 'GET') return json(res, { error: 'method not allowed' }, 405);
    if (path === '/collab' || path === '/collab/') {
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
      return res.end(channel);
    }
    if (Object.hasOwn(built, path)) {
      res.writeHead(200, { 'content-type': built[path][1], 'cache-control': 'no-store' });
      return res.end(readFileSync(join(standalone, built[path][0])));
    }
    if (path === '/collab/desk') {
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
      return res.end(desk);
    }
    const avatar = /^\/collab\/avatars\/([a-z0-9_-]+\.png)$/.exec(path);
    if (avatar) {
      const file = join(avatarDir, avatar[1]);
      if (!existsSync(file)) return json(res, { error: 'not found' }, 404);
      res.writeHead(200, { 'content-type': 'image/png', 'cache-control': 'no-store' });
      return res.end(readFileSync(file));
    }
    if (path === '/collab/api/state') return json(res, state);
    if (path === '/collab/api/rooms/1/mode') return json(res, { dispatch_mode: 'mixed' });
    if (path === '/collab/api/rooms/1/messages') {
      // Like the store: after=N is the messages newer than N (the React page re-reads from after=0 on reconnect).
      if (url.searchParams.has('after')) return json(res, { messages: messages.filter(m => m.id > Number(url.searchParams.get('after'))) });
      return json(res, { messages });
    }
    if (path === '/collab/api/events') {
      res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-store', connection: 'keep-alive' });
      res.write(': connected\n\n');
      sse.add(res);
      req.on('close', () => sse.delete(res));
      return;
    }
    return json(res, { error: 'not found', path }, 404);
  });
  server.on('connection', (socket) => {
    sockets.add(socket);
    socket.on('close', () => sockets.delete(socket));
  });
  await new Promise((resolveListen) => server.listen(0, '127.0.0.1', resolveListen));
  const { port } = server.address();
  return {
    url: `http://127.0.0.1:${port}`,
    async close() {
      for (const res of sse) res.end();
      for (const socket of sockets) socket.destroy();
      await new Promise((resolveClose) => server.close(resolveClose));
    },
  };
}

/** 页面内检查：横向溢出 + 被 overflow:hidden/clip 祖先切掉的文字。 */
function collectChecks(page, pageName) {
  return page.evaluate((kind) => {
    // 越界部分若已被页面内层 overflow:hidden/clip 的容器（右界在视口内）切掉，就画不到视口外，
    // 也不会撑出横向滚动（例：工作台台灯的装饰光晕被房间 .stage 切掉）。body/html 不算内层：
    // 被它们切掉正是要抓的内容出界。position:fixed 不受祖先 overflow 裁切，遇到即停。
    const clippedInside = (el) => {
      for (let p = el.parentElement; p && p !== document.body && p !== document.documentElement; p = p.parentElement) {
        const ps = getComputedStyle(p);
        if ((ps.overflowX === 'hidden' || ps.overflowX === 'clip') && p.getBoundingClientRect().right <= winW + 2) return true;
        if (ps.position === 'fixed') return false;
      }
      return false;
    };
    const overflow = [];
    const docW = document.documentElement.scrollWidth;
    const winW = window.innerWidth;
    if (docW > winW + 1) overflow.push(`document ${docW}px > viewport ${winW}px`);
    for (const el of document.querySelectorAll('body *')) {
      const r = el.getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0) continue;
      const s = getComputedStyle(el);
      if (s.display === 'none' || s.visibility === 'hidden' || s.position === 'fixed') continue;
      if (r.right > winW + 2 && r.left < winW && !clippedInside(el)) {
        overflow.push(`${el.tagName.toLowerCase()}${el.id ? '#' + el.id : ''}${el.classList.length ? '.' + [...el.classList].join('.') : ''} right=${Math.round(r.right)}`);
      }
      if (overflow.length >= 8) break;
    }

    const clipped = [];
    const seen = new Set();
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
        const el = node.parentElement;
        if (!el) return NodeFilter.FILTER_REJECT;
        const s = getComputedStyle(el);
        if (s.display === 'none' || s.visibility === 'hidden') return NodeFilter.FILTER_REJECT;
        return NodeFilter.FILTER_ACCEPT;
      },
    });
    let node;
    while ((node = walker.nextNode())) {
      const start = node.parentElement;
      const range = document.createRange();
      range.selectNodeContents(node);
      const rects = [...range.getClientRects()];
      if (!rects.length) continue;
      let parent = start;
      while (parent && parent !== document.documentElement) {
        const s = getComputedStyle(parent);
        const pr = parent.getBoundingClientRect();
        const clipX = s.overflowX === 'hidden' || s.overflowX === 'clip';
        const clipY = s.overflowY === 'hidden' || s.overflowY === 'clip';
        if (!clipX && !clipY) {
          if (s.position === 'fixed') break;
          parent = parent.parentElement;
          continue;
        }
        // 省略号/行截断是显式设计，不算破裂裁切。
        if (s.textOverflow === 'ellipsis' || (s.webkitLineClamp && s.webkitLineClamp !== 'none')) break;
        for (const rect of rects) {
          const hitX = clipX && (rect.right > pr.right + 2 || rect.left < pr.left - 2);
          const hitY = clipY && (rect.bottom > pr.bottom + 2 || rect.top < pr.top - 2);
          if (!hitX && !hitY) continue;
          const text = node.nodeValue.trim().slice(0, 24);
          const key = `${parent.tagName}.${parent.className}|${text}`;
          if (seen.has(key)) break;
          seen.add(key);
          clipped.push({
            text,
            parent: `${parent.tagName.toLowerCase()}${parent.id ? '#' + parent.id : ''}${parent.classList.length ? '.' + [...parent.classList].join('.') : ''}`,
            axis: hitX ? 'x' : 'y',
          });
          break;
        }
        if (clipped.length >= 8) break;
        // position:fixed 的包含块是视口，祖先的 overflow 裁不到它（例：手机端收起的侧栏抽屉）。
        if (s.position === 'fixed') break;
        parent = parent.parentElement;
      }
      if (clipped.length >= 8) break;
    }
    // #2404: the React page has hashed class names; check by the fixture's own text.
    const body = document.body.innerText;
    const channelMessages = ['今天把工作台的忙闲状态接上', '收到，先把桌面和手机', 'U7 已派给肥鱼'].filter(t => body.includes(t)).length;
    // Members may be shown only as avatars (collapsed member pane, phone width): their names are then in title/aria-label/alt.
    const labels = [...document.querySelectorAll('[title],[aria-label],img[alt]')].map(e => `${e.getAttribute('title') ?? ''} ${e.getAttribute('aria-label') ?? ''} ${e.getAttribute('alt') ?? ''}`).join(' ');
    const channelMembers = ['队长', '肥鱼', 'Cursor', 'Grok'].filter(t => body.includes(t) || labels.includes(t)).length;
    const title = body.includes('general') ? 'general' : '';
    const seats = document.querySelectorAll('#seats .seat').length;
    const dom = kind === 'channel'
      ? { ok: channelMessages >= 3 && channelMembers >= 4 && title.includes('general'),
          detail: `消息 ${channelMessages}（期望≥3）、成员 ${channelMembers}（期望≥4）、标题「${title}」` }
      : { ok: seats >= 4 && document.querySelector('#empty')?.hidden === true && document.querySelector('#replayBar')?.hidden === true,
          detail: `工位 ${seats}（期望≥4）、空态隐藏 ${document.querySelector('#empty')?.hidden}、回放条隐藏 ${document.querySelector('#replayBar')?.hidden}` };
    return { overflow, clipped, docW, winW, dom };
  }, pageName);
}

/** 用浏览器 canvas 解码两张 PNG 并算差异；不额外引入图像库。 */
async function comparePng(browser, baseline, actual) {
  const page = await browser.newPage();
  try {
    return await page.evaluate(async ({ a, b, delta }) => {
      const load = (src) => new Promise((ok, fail) => {
        const img = new Image();
        img.onload = () => ok(img);
        img.onerror = fail;
        img.src = 'data:image/png;base64,' + src;
      });
      const [ia, ib] = await Promise.all([load(a), load(b)]);
      if (ia.width !== ib.width || ia.height !== ib.height) {
        return { size: true, baseline: [ia.width, ia.height], actual: [ib.width, ib.height] };
      }
      const w = ia.width, h = ia.height;
      const ca = document.createElement('canvas'); ca.width = w; ca.height = h;
      const cb = document.createElement('canvas'); cb.width = w; cb.height = h;
      const xa = ca.getContext('2d', { willReadFrequently: true });
      const xb = cb.getContext('2d', { willReadFrequently: true });
      xa.drawImage(ia, 0, 0); xb.drawImage(ib, 0, 0);
      const da = xa.getImageData(0, 0, w, h).data;
      const db = xb.getImageData(0, 0, w, h).data;
      let changed = 0, maxDelta = 0;
      let minX = w, minY = h, maxX = 0, maxY = 0;
      const out = xa.createImageData(w, h);
      for (let i = 0; i < da.length; i += 4) {
        const d = Math.max(Math.abs(da[i] - db[i]), Math.abs(da[i + 1] - db[i + 1]), Math.abs(da[i + 2] - db[i + 2]), Math.abs(da[i + 3] - db[i + 3]));
        if (d > maxDelta) maxDelta = d;
        if (d > delta) {
          changed++;
          const p = i / 4, x = p % w, y = Math.floor(p / w);
          if (x < minX) minX = x; if (x > maxX) maxX = x;
          if (y < minY) minY = y; if (y > maxY) maxY = y;
          out.data[i] = 255; out.data[i + 1] = 0; out.data[i + 2] = 0; out.data[i + 3] = 255;
        } else {
          out.data[i] = da[i]; out.data[i + 1] = da[i + 1]; out.data[i + 2] = da[i + 2]; out.data[i + 3] = 255;
        }
      }
      const ratio = changed / (w * h);
      let diffUrl = '';
      if (changed) {
        const dc = document.createElement('canvas'); dc.width = w; dc.height = h;
        dc.getContext('2d').putImageData(out, 0, 0);
        diffUrl = dc.toDataURL('image/png');
      }
      return {
        size: false, w, h, changed, ratio, maxDelta,
        bbox: changed ? { x: minX, y: minY, w: maxX - minX + 1, h: maxY - minY + 1 } : null,
        diffUrl,
      };
    }, {
      a: baseline.toString('base64'),
      b: actual.toString('base64'),
      delta: PIXEL_DELTA,
    });
  } finally {
    await page.close();
  }
}

async function shoot(browser, url, viewport, theme, path, pageName) {
  const page = await browser.newPage();
  try {
    await page.setViewport({ width: viewport.width, height: viewport.height, deviceScaleFactor: 1, isMobile: viewport.mobile, hasTouch: viewport.mobile });
    await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: theme }]);
    if (typeof page.emulateTimezone === 'function') await page.emulateTimezone('Asia/Shanghai');
    await page.evaluateOnNewDocument(DATE_INIT);
    // #2404: the React page is white by default and keeps its own light/dark switch in localStorage (client/scheme.ts SCHEME_KEY).
    await page.evaluateOnNewDocument((t) => { try { localStorage.setItem('dsh-channels-scheme', t); } catch { /* no storage: default */ } }, theme);
    await page.goto(url, { waitUntil: 'load' });
    await page.addStyleTag({ content: FREEZE_CSS });
    await page.evaluate(() => document.fonts.ready);
    await page.waitForFunction(() => [...document.images].every((img) => img.complete), { timeout: 2000 }).catch(() => {});
    await sleep(500);
    const checks = await collectChecks(page, pageName);
    await page.screenshot({ path, fullPage: true });
    return checks;
  } finally {
    await page.close();
  }
}

/** 工作台冒烟：能打开、不报错、关键元素在、不横向溢出；不比像素、不判裁切。 */
async function smokeDesk(browser, url, viewport) {
  const page = await browser.newPage();
  const errors = [];
  const onConsole = (msg) => {
    if (msg.type() === 'error') errors.push('console: ' + msg.text().slice(0, 200));
  };
  const onPageError = (err) => errors.push('pageerror: ' + String(err).slice(0, 200));
  page.on('console', onConsole);
  page.on('pageerror', onPageError);
  try {
    await page.setViewport({ width: viewport.width, height: viewport.height, deviceScaleFactor: 1, isMobile: viewport.mobile, hasTouch: viewport.mobile });
    await page.evaluateOnNewDocument(DATE_INIT);
    await page.goto(url, { waitUntil: 'load' });
    await page.evaluate(() => document.fonts.ready);
    await sleep(300);
    const checks = await collectChecks(page, 'desk');
    return { errors, overflow: checks.overflow, dom: checks.dom };
  } finally {
    page.off('console', onConsole);
    page.off('pageerror', onPageError);
    await page.close();
  }
}

export async function runSnapshots({ update = false, reason = '' } = {}) {
  const puppeteer = loadPuppeteer();
  const executablePath = findChrome();
  if (!puppeteer) return { skip: '没装 puppeteer-core；设置 PUPPETEER_MODULE 指向已安装的 puppeteer-core 目录后重跑。' };
  if (!executablePath) return { skip: '没找到 Chrome/Chromium；设置 CHROME_PATH 后重跑。' };
  if (!update && !existsSync(join(BASELINE, 'manifest.json'))) {
    return { failures: [{ case: 'baseline', message: '缺基准图；先跑 node dsh/collab/ui-snap/run.mjs --update' }], results: [] };
  }

  const artifacts = mkdtempSync(join(tmpdir(), 'ui-snap-'));
  const host = await startHost();
  // 宿主先起；浏览器启动失败或关闭失败都要关宿主，否则监听句柄留着，node --test 不会自然退出。
  let browser;
  try {
    browser = await puppeteer.launch({
      executablePath,
      headless: true,
      // --no-sandbox / --disable-dev-shm-usage：本机与 CI 容器里渲染进程没有命名空间权限，
      // 不带这两项时 newPage 之后 setViewport 直接 Session closed（实测 Chrome 156）。
      args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu', '--no-first-run', '--hide-scrollbars', '--lang=zh-CN', '--font-render-hinting=none'],
      env: { ...process.env, TZ: 'Asia/Shanghai', LANG: 'zh_CN.UTF-8' },
    });
  } catch (err) {
    await host.close();
    throw err;
  }
  const failures = [];
  const results = [];
  try {
    if (update) mkdirSync(BASELINE, { recursive: true });
    // 像素回归只覆盖频道/聊天页（用户 2026-11-03 16:26 定：工作台只留冒烟）。
    for (const viewport of VIEWPORTS) {
      for (const theme of THEMES) {
        const pageName = 'channel';
        const name = `${pageName}-${viewport.name}-${theme}`;
        const actualPath = update ? join(BASELINE, `${name}.png`) : join(artifacts, `${name}.png`);
        const checks = await shoot(browser, `${host.url}/collab`, viewport, theme, actualPath, pageName);
        const record = { case: name, checks, diff: null };
        if (!checks.dom.ok) failures.push({ case: name, message: '页面没渲染出预期内容：' + checks.dom.detail });
        if (checks.overflow.length) failures.push({ case: name, message: '横向溢出：' + checks.overflow.join('；') });
        if (checks.clipped.length) failures.push({ case: name, message: '文字被裁切：' + checks.clipped.map((c) => `${c.text} @ ${c.parent}(${c.axis})`).join('；') });
        if (!update) {
          const baselinePath = join(BASELINE, `${name}.png`);
          const diff = await comparePng(browser, readFileSync(baselinePath), readFileSync(actualPath));
          record.diff = diff;
          if (diff.size) {
            failures.push({ case: name, message: `尺寸变了：基准 ${diff.baseline.join('×')}，实际 ${diff.actual.join('×')}` });
          } else if (diff.ratio > MAX_DIFF_RATIO) {
            let diffFile = '';
            if (diff.diffUrl) {
              diffFile = join(artifacts, `${name}-diff.png`);
              writeFileSync(diffFile, Buffer.from(diff.diffUrl.split(',')[1], 'base64'));
            }
            failures.push({
              case: name,
              message: `像素差 ${(diff.ratio * 100).toFixed(3)}% > ${(MAX_DIFF_RATIO * 100).toFixed(1)}%（${diff.changed} 像素，最大通道差 ${diff.maxDelta}${diff.bbox ? `，bbox ${diff.bbox.w}×${diff.bbox.h}` : ''}）${diffFile ? `；diff ${diffFile}` : ''}`,
            });
          }
        }
        results.push(record);
      }
    }

    // 工作台只冒烟：能打开、不抛错、关键元素在、不横向溢出，不比像素（用户 2026-11-03 16:26 定）。
    for (const viewport of VIEWPORTS) {
      const name = `desk-${viewport.name}-smoke`;
      const smoke = await smokeDesk(browser, `${host.url}/collab/desk`, viewport);
      results.push({ case: name, checks: { dom: smoke.dom, overflow: smoke.overflow, clipped: [] }, errors: smoke.errors, diff: null });
      if (!smoke.dom.ok) failures.push({ case: name, message: '工作台没渲染出预期内容：' + smoke.dom.detail });
      if (smoke.overflow.length) failures.push({ case: name, message: '工作台横向溢出：' + smoke.overflow.join('；') });
      if (smoke.errors.length) failures.push({ case: name, message: '工作台报错：' + smoke.errors.join('；') });
    }

    if (update) {
      const version = await browser.version();
      writeFileSync(join(BASELINE, 'manifest.json'), JSON.stringify({
        version: 1, fixtureVersion: FIXTURE_VERSION, generatedAt: new Date().toISOString(),
        platform: process.platform, arch: process.arch, browser: version,
        fixedClock: FIXED_CLOCK, viewports: VIEWPORTS.map((v) => v.name), themes: THEMES,
        pixelPages: ['channel'], smokePages: ['desk'],
        pixelDelta: PIXEL_DELTA, maxDiffRatio: MAX_DIFF_RATIO,
        reason,
      }, null, 2) + '\n');
    }
  } finally {
    try {
      await browser.close();
    } finally {
      await host.close();
    }
  }
  return { skip: undefined, failures, results, artifacts };
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  const update = process.argv.includes('--update');
  const reasonAt = process.argv.indexOf('--reason');
  const reason = reasonAt > 0 ? process.argv[reasonAt + 1] ?? '' : '';
  if (update && !reason) {
    console.error('--update 需要 --reason "<页面哪里变了、为什么换基准>"，写进 manifest。');
    process.exit(2);
  }
  const result = await runSnapshots({ update, reason });
  if (result.skip) {
    console.log('SKIP ' + result.skip);
  } else {
    for (const record of result.results) {
      const diff = record.diff && !record.diff.size ? `像素差 ${(record.diff.ratio * 100).toFixed(3)}%` : '';
      const bad = !record.checks.dom.ok || record.checks.overflow.length || record.checks.clipped.length
        || (record.errors && record.errors.length)
        || (record.diff && (record.diff.size || record.diff.ratio > MAX_DIFF_RATIO));
      console.log(`${bad ? 'FAIL' : 'PASS'} ${record.case}${diff ? ' — ' + diff : ''}`);
    }
    for (const failure of result.failures) console.log(`FAIL ${failure.case} — ${failure.message}`);
    console.log(`artifacts: ${result.artifacts}`);
    if (update) console.log(`baseline: ${BASELINE}`);
    process.exitCode = result.failures.length ? 1 : 0;
  }
}
