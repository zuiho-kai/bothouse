#!/usr/bin/env node
// #2185: the channel page without DSH. bothouse starts this on a fresh install (no bots configured):
// the Channels plugin (plugin.mjs) runs here in a small host of its own, its page opens in the browser,
// and the members it seeds (one per local CLI) become bothouse roles through `bothouse setup apply`, the
// same path the DSH plugin takes. Same host shape as desk-e2e/host.mjs, plus the bot WebSocket upgrade.
//
//   node standalone.mjs --data <dir> --port <port> [--workspace <dir>]
//
// Listens on 127.0.0.1 only. Browsers enter through the management panel's authenticated proxy.
// Internal callers prove ownership with the private discovery credential (local-host.mjs).
// `Origin: null` (a sandboxed frame, a file:// page, the CSP-sandboxed `?view=page` attachment) is
// someone else, and so is a browser's Sec-Fetch-Site other than same-origin / none (#2190 审查 1).
// The state file <data>/standalone.json says which pid and port serve the page (bothouse reads it).
import { createServer } from 'node:http';
import { mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { isAbsolute, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { defaultBridgeConfig, managementSettings } from './bridge-files.mjs';
import { dialHost } from './panel.mjs';

export const STATE_FILE = 'standalone.json';

/**
 * The stamp of the installed plugin this process loaded (bothouse's `.version` beside collab/, core/setup_dsh_embed.go
 * dshVersionFile); '' for a checkout without one. Read once at load: the page keeps running the code it loaded, so
 * after bothouse refreshes the plugin files the stamp on disk differs from this one and bothouse restarts the page
 * (core/channel_page.go channelPageStale). Before, the page outlived every refresh and served the old member code.
 */
export function pluginStamp(url = new URL('../.version', import.meta.url)) {
  try { return readFileSync(url, 'utf8').trim(); } catch { return ''; }
}
const PLUGIN_STAMP = pluginStamp();

/** --name value pairs. */
export function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i++) {
    const m = /^--([a-z-]+)$/.exec(argv[i]);
    if (m && i + 1 < argv.length) out[m[1]] = argv[++i];
  }
  return out;
}

const LOOPBACK_HOSTS = new Set(['127.0.0.1', 'localhost', '[::1]']);

// The page's own addresses (plugin.mjs browserRoute answers them with the page shell).
const PAGE_PATHS = new Set(['/collab', '/collab/desk', '/collab/wiki-galaxy']);

/**
 * #2703: a link from the bothouse panel (127.0.0.1:<panel port>) to this page is another port of the same
 * host, so the browser sends Sec-Fetch-Site: same-site, and the page answered 「请先在同一个浏览器打开 DSH
 * 网页登录」 to every user who opened it from the panel in a browser. A top-level GET of the page itself is let
 * through like a typed address: it only loads the page shell (another site cannot read it), its later calls
 * are same-origin, and a frame (Sec-Fetch-Dest: iframe) or any other request stays refused.
 */
function pageNavigation(req) {
  if (req.method !== 'GET' && req.method !== 'HEAD') return false;
  if (req.headers['sec-fetch-mode'] !== 'navigate' || req.headers['sec-fetch-dest'] !== 'document') return false;
  let path;
  try { path = new URL(req.url ?? '/', 'http://127.0.0.1').pathname.replace(/\/+$/, ''); } catch { return false; }
  return PAGE_PATHS.has(path);
}

/** The origin fence alone never establishes an owner's identity. */
export function rejection(req, port) {
  const host = String(req.headers.host ?? '').toLowerCase();
  const name = host.replace(/:\d+$/, '');
  if (!LOOPBACK_HOSTS.has(name) || (host !== name && host !== `${name}:${port}`)) return 403;
  // 来源：Fetch Metadata（W3C）：浏览器发起的跨站/同站请求带 cross-site / same-site，本页自己的是 same-origin，地址栏直接打开是 none。
  const site = req.headers['sec-fetch-site'];
  if (site !== undefined && site !== 'same-origin' && site !== 'none' && !pageNavigation(req)) return 403;
  const origin = req.headers.origin;
  if (origin !== undefined) {
    let u;
    try { u = new URL(origin); } catch { return 403; } // 'null' lands here too
    if (u.protocol !== 'http:' || !LOOPBACK_HOSTS.has(u.hostname.toLowerCase().replace(/^::1$/, '[::1]')) || Number(u.port || 80) !== port) return 403;
  }
  return 401;
}

const consoleLogger = {
  debug() {},
  info: (...a) => console.log(fmt(a)),
  warn: (...a) => console.warn(fmt(a)),
  error: (...a) => console.error(fmt(a)),
};
function fmt([f, ...rest]) {
  let i = 0;
  return `${new Date().toISOString()} ${String(f).replace(/%[sdo]/g, () => String(rest[i++]))}`;
}

/** Start the host; resolves once the page answers. */
export async function startStandalone({ dataDir, port, workspacePath, logger = consoleLogger }) {
  mkdirSync(dataDir, { recursive: true, mode: 0o700 });
  const routes = [];
  const upgrades = [];
  const disposers = [];
  let listenPort = port;
  // #2190 审查 13: a bad URL or a handler that throws answers 400/500 instead of taking the page down.
  const fail = (res, status, error) => {
    logger.warn('channel page: %s', error?.stack ?? error);
    if (res.headersSent) return res.destroy();
    res.writeHead(status, { 'content-type': 'application/json; charset=utf-8' });
    res.end(JSON.stringify({ error: status === 400 ? 'bad request' : 'internal error' }));
  };
  const pathOf = (req) => { try { return new URL(req.url ?? '/', 'http://127.0.0.1').pathname; } catch { return undefined; } };
  const server = createServer((req, res) => {
    const path = pathOf(req);
    if (path === undefined) return fail(res, 400, `bad url ${req.url}`);
    if (path === '/' || path === '') {
      res.writeHead(302, { location: '/collab' });
      return res.end();
    }
    const pageRequest = PAGE_PATHS.has(path.replace(/\/+$/, '')) ||
      (path.startsWith('/collab/') && req.headers['sec-fetch-mode'] === 'navigate' && req.headers['sec-fetch-dest'] === 'document');
    if (pageRequest && (req.method === 'GET' || req.method === 'HEAD')
      && req.headers['x-collab-local'] === undefined && rejection(req, listenPort) !== 403) {
      let settings;
      try { settings = managementSettings(readFileSync(defaultBridgeConfig(), 'utf8')); } catch {}
      if (!settings?.enabled) {
        res.writeHead(503, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
        return res.end(JSON.stringify({ error: 'management sign-in unavailable' }));
      }
      const next = new URL(req.url, 'http://127.0.0.1');
      next.searchParams.delete('token');
      res.writeHead(303, { location: `http://${dialHost(settings.host)}:${settings.port}/dsh${next.pathname}${next.search}`,
        'cache-control': 'no-store', 'referrer-policy': 'no-referrer' });
      return res.end();
    }
    const route = routes.filter(r => path === r.path || path.startsWith(`${r.path}/`)).sort((a, b) => b.path.length - a.path.length)[0];
    if (route === undefined) {
      res.writeHead(404, { 'content-type': 'application/json; charset=utf-8' });
      return res.end(JSON.stringify({ error: 'not-found', path }));
    }
    try {
      Promise.resolve(route.handler(req, res)).catch(error => fail(res, 500, error));
    } catch (error) { fail(res, 500, error); }
  });
  server.on('upgrade', (req, socket, head) => {
    const path = pathOf(req);
    const route = path === undefined ? undefined : upgrades.find(r => r.path === path);
    if (route === undefined) return socket.end('HTTP/1.1 404 Not Found\r\nConnection: close\r\nContent-Length: 0\r\n\r\n');
    try {
      Promise.resolve(route.handler(req, socket, head)).catch(error => { logger.warn('channel page: upgrade: %s', error?.stack ?? error); socket.destroy(); });
    } catch (error) { logger.warn('channel page: upgrade: %s', error?.stack ?? error); socket.destroy(); }
  });
  // Listen first: the plugin records this origin for bothouse (collab.owner.json) while it starts.
  await new Promise((ok, fail) => {
    server.once('error', fail);
    server.listen(port, '127.0.0.1', ok);
  });
  listenPort = server.address().port;
  const ctx = {
    logger,
    effect(fn) {
      const dispose = fn();
      if (typeof dispose === 'function') disposers.push(dispose);
      return dispose;
    },
    get: () => undefined, // no DSH plugin manager: the page migration and the npm self-update skip
    webServer: {
      getOrigin: () => `http://127.0.0.1:${listenPort}`,
      register(route) {
        routes.push(route);
        return () => { const i = routes.indexOf(route); if (i >= 0) routes.splice(i, 1); };
      },
      registerUpgrade(route) {
        upgrades.push(route);
        return () => { const i = upgrades.indexOf(route); if (i >= 0) upgrades.splice(i, 1); };
      },
    },
    connection: { requestRejection: req => rejection(req, listenPort) },
    llm: { listProviders: () => [], listModels: async () => [] }, // no DSH models: members are local CLIs
  };
  const plugin = await import(new URL('./plugin.mjs', import.meta.url).href);
  await plugin.apply(ctx, { dataDir, workspacePath, standalone: true });
  const stateFile = join(dataDir, STATE_FILE);
  writeFileSync(stateFile, JSON.stringify({ pid: process.pid, port: listenPort, url: `http://127.0.0.1:${listenPort}/collab`, plugin: PLUGIN_STAMP }) + '\n', { mode: 0o600 });
  return {
    port: listenPort,
    async close() {
      for (const d of disposers.reverse()) { try { await d(); } catch { /* closing */ } }
      server.closeAllConnections(); // the page's event streams and the bots' sockets would hold close() open
      await new Promise(r => server.close(r));
      rmSync(stateFile, { force: true });
    },
  };
}

// #2190 审查 2: compare file paths, not URLs — a URL percent-encodes spaces and non-ASCII (/Users/张三),
// and on Windows its pathname is /C:/…; either way the page never started.
export function isMain(argv1, metaUrl) {
  if (!argv1) return false;
  const here = fileURLToPath(metaUrl);
  const real = p => { try { return realpathSync(p); } catch { return resolve(p); } }; // node runs a symlinked script by its real path
  const norm = p => process.platform === 'win32' ? real(p).toLowerCase() : real(p);
  return norm(argv1) === norm(here);
}

if (isMain(process.argv[1], import.meta.url)) {
  const a = parseArgs(process.argv.slice(2));
  const dataDir = a.data;
  if (!dataDir || !isAbsolute(dataDir)) {
    console.error('usage: node standalone.mjs --data <absolute dir> [--port <port>] [--workspace <dir>]');
    process.exit(2);
  }
  const host = await startStandalone({ dataDir, port: Number(a.port ?? 0), workspacePath: a.workspace || homedir() });
  console.log(`${new Date().toISOString()} channel page: http://127.0.0.1:${host.port}/collab`);
  const stop = () => { host.close().finally(() => process.exit(0)); };
  process.on('SIGTERM', stop);
  process.on('SIGINT', stop);
}
