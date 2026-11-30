#!/usr/bin/env node
// #2185: the channel page without DSH. bothouse starts this on a fresh install (no bots configured):
// the Channels plugin (plugin.mjs) runs here in a small host of its own, its page opens in the browser,
// and the members it seeds (one per local CLI) become bothouse roles through `bothouse setup apply`, the
// same path the DSH plugin takes. Same host shape as desk-e2e/host.mjs, plus the bot WebSocket upgrade.
//
//   node standalone.mjs --data <dir> --port <port> [--workspace <dir>]
//
// Listens on 127.0.0.1 only. A request from the browser counts as the owner when its Host is this
// machine's loopback and any Origin it sends is this page's own (a web page elsewhere cannot post here).
// The state file <data>/standalone.json says which pid and port serve the page (bothouse reads it).
import { createServer } from 'node:http';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { isAbsolute, join, resolve } from 'node:path';

export const STATE_FILE = 'standalone.json';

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

/** undefined = the owner; else the HTTP status to refuse with. */
export function rejection(req, port) {
  const host = String(req.headers.host ?? '').toLowerCase();
  const name = host.replace(/:\d+$/, '');
  if (!LOOPBACK_HOSTS.has(name) || (host !== name && host !== `${name}:${port}`)) return 403;
  const origin = req.headers.origin;
  if (origin !== undefined && origin !== 'null') {
    let u;
    try { u = new URL(origin); } catch { return 403; }
    if (!LOOPBACK_HOSTS.has(u.hostname.toLowerCase().replace(/^::1$/, '[::1]')) || Number(u.port || 80) !== port) return 403;
  }
  return undefined;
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
  const server = createServer((req, res) => {
    const path = new URL(req.url ?? '/', 'http://127.0.0.1').pathname;
    if (path === '/' || path === '') {
      res.writeHead(302, { location: '/collab' });
      return res.end();
    }
    const route = routes.filter(r => path === r.path || path.startsWith(`${r.path}/`)).sort((a, b) => b.path.length - a.path.length)[0];
    if (route === undefined) {
      res.writeHead(404, { 'content-type': 'application/json; charset=utf-8' });
      return res.end(JSON.stringify({ error: 'not-found', path }));
    }
    route.handler(req, res);
  });
  server.on('upgrade', (req, socket, head) => {
    const path = new URL(req.url ?? '/', 'http://127.0.0.1').pathname;
    const route = upgrades.find(r => r.path === path);
    if (route === undefined) return socket.end('HTTP/1.1 404 Not Found\r\nConnection: close\r\nContent-Length: 0\r\n\r\n');
    route.handler(req, socket, head);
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
  writeFileSync(stateFile, JSON.stringify({ pid: process.pid, port: listenPort, url: `http://127.0.0.1:${listenPort}/collab` }) + '\n', { mode: 0o600 });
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

if (import.meta.url === `file://${process.argv[1]}` || resolve(process.argv[1] ?? '') === resolve(new URL(import.meta.url).pathname)) {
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
