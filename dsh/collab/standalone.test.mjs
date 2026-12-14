// #2185: the channel page without DSH (standalone.mjs), started the way bothouse starts it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { isMain, rejection, startStandalone } from './standalone.mjs';
import { Bridge } from './bridge.mjs';
import { pathToFileURL } from 'node:url';

test('standalone: a link from the panel on another port reaches the authentication boundary', () => {
  const nav = (site, url, extra = {}) => ({ method: 'GET', url, headers: { host: '127.0.0.1:9830', 'sec-fetch-site': site, 'sec-fetch-mode': 'navigate', 'sec-fetch-dest': 'document', ...extra } });
  assert.equal(rejection(nav('same-site', '/collab'), 9830), 401, 'the panel at 127.0.0.1:9820 links here');
  assert.equal(rejection(nav('cross-site', '/collab/'), 9830), 401, 'the panel opened as localhost');
  assert.equal(rejection(nav('same-site', '/collab/api/state'), 9830), 403, 'only the page itself');
  assert.equal(rejection(nav('same-site', '/collab', { 'sec-fetch-dest': 'iframe' }), 9830), 403, 'not in another site\'s frame');
  assert.equal(rejection({ ...nav('same-site', '/collab'), method: 'POST' }, 9830), 403);
  assert.equal(rejection(nav('same-site', '/collab', { 'sec-fetch-mode': 'cors' }), 9830), 403);
});

test('standalone: loopback and same-origin requests still require authentication', () => {
  const req = (host, origin) => ({ headers: { host, ...(origin === undefined ? {} : { origin }) } });
  assert.equal(rejection(req('127.0.0.1:9830'), 9830), 401);
  assert.equal(rejection(req('localhost:9830', 'http://localhost:9830'), 9830), 401);
  assert.equal(rejection(req('127.0.0.1:9830', 'https://evil.example'), 9830), 403, 'another site posting here');
  assert.equal(rejection(req('evil.example:9830'), 9830), 403, 'a rebound name');
  assert.equal(rejection(req('127.0.0.1:9831'), 9830), 403);
  // #2190 审查 1: a sandboxed frame / file:// page sends Origin: null; a cross-site fetch says so in Sec-Fetch-Site.
  assert.equal(rejection(req('127.0.0.1:9830', 'null'), 9830), 403, 'Origin: null is not this page');
  assert.equal(rejection(req('127.0.0.1:9830', 'https://127.0.0.1:9830'), 9830), 403, 'https is not this page');
  const site = (v, origin) => ({ headers: { host: '127.0.0.1:9830', 'sec-fetch-site': v, ...(origin ? { origin } : {}) } });
  assert.equal(rejection(site('cross-site'), 9830), 403);
  assert.equal(rejection(site('same-site'), 9830), 403);
  assert.equal(rejection(site('same-origin', 'http://127.0.0.1:9830'), 9830), 401);
  assert.equal(rejection(site('none'), 9830), 401, 'typed into the address bar');
});

test('#2190 standalone starts from a path with spaces and non-ASCII (the URL is percent-encoded)', () => {
  const dir = mkdtempSync(join(tmpdir(), 'standalone 张三 '));
  const file = join(dir, 'standalone.mjs');
  writeFileSync(file, '');
  assert.equal(isMain(file, pathToFileURL(file).href), true);
  assert.equal(isMain(join(dir, 'other.mjs'), pathToFileURL(file).href), false);
  assert.equal(isMain(undefined, pathToFileURL(file).href), false);
});

test('standalone serves the DSH ACP model catalog and persists the selection', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'standalone-models-'));
  writeFileSync(join(dir, 'default-members.json'), '{}');
  const routes = [{ provider: 'relay', name: 'Relay', models: [{ id: 'm', name: 'Model M' }] }];
  t.mock.method(Bridge.prototype, 'dshModelRoutes', async () => routes);
  t.mock.method(Bridge.prototype, 'localClis', async () => []);
  t.mock.method(Bridge.prototype, 'supportedClis', async () => []);
  t.mock.method(Bridge.prototype, 'sync', () => {});
  const host = await startStandalone({ dataDir: dir, port: 0, workspacePath: dir });
  t.after(() => host.close());
  const discovery = JSON.parse(readFileSync(join(dir, 'collab.owner.json'), 'utf8'));
  const headers = { 'x-collab-local': discovery.local.token };
  const base = `http://127.0.0.1:${host.port}/collab/api`;
  const response = await fetch(`${base}/models`, { headers });
  assert.equal(response.status, 200);
  assert.deepEqual(await response.json(), { routes });
  const model = { provider: 'relay', model: 'm' };
  const saved = await fetch(`${base}/panel/members`, {
    method: 'POST',
    headers: { ...headers, 'content-type': 'application/json' },
    body: JSON.stringify({ name: 'Writer', model }),
  });
  assert.equal(saved.status, 200);
  const members = await fetch(`${base}/panel/members`, { headers }).then(res => res.json());
  assert.deepEqual(members.members.find(member => member.name === 'Writer').model, model);
});

async function until(f, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await new Promise(r => setTimeout(r, 100))) {
    const v = await f();
    if (v) return v;
  }
  throw Error('timed out');
}

// The CLI and bothouse stand-ins are sh scripts.
test('standalone: page up, one member per local CLI (no DSH member), handed to bothouse; stops clean', { skip: process.platform === 'win32' && 'sh stand-ins' }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'standalone-'));
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  symlinkSync(process.execPath, join(bin, 'node'));
  writeFileSync(join(bin, 'codex'), '#!/bin/sh\n');
  // bothouse stand-in: records the setup apply it is asked for and says it saved
  writeFileSync(join(bin, 'bothouse'), `#!/bin/sh\nif [ "$3" = setup ]; then cat > "${dir}/apply.json"; echo '{"saved":true}'; fi\n`);
  for (const f of ['codex', 'bothouse']) chmodSync(join(bin, f), 0o755);
  const data = join(dir, 'data');
  const config = join(dir, 'config.toml');
  const child = spawn(process.execPath, [new URL('./standalone.mjs', import.meta.url).pathname, '--data', data, '--port', '0'],
    { env: { HOME: join(dir, 'home'), PATH: `${bin}:/usr/bin:/bin`, BOTHOUSE_CONFIG: config }, stdio: 'ignore' });
  try {
    const state = await until(() => existsSync(join(data, 'standalone.json')) && JSON.parse(readFileSync(join(data, 'standalone.json'), 'utf8')));
    assert.equal(state.pid, child.pid);
    assert.equal((await fetch(state.url, { redirect: 'manual' })).status, 503, 'no panel fails closed');
    writeFileSync(config, '[management]\nenabled = true\nhost = "127.0.0.1"\nport = 9820\n');
    const redirect = await fetch(`${state.url}?room=1&token=discard`, { redirect: 'manual' });
    assert.equal(redirect.status, 303);
    assert.equal(redirect.headers.get('location'), 'http://127.0.0.1:9820/dsh/collab?room=1');
    for (const path of ['/collab/api/state', '/collab/api/rooms/1/messages', '/api/rooms/1/messages']) {
      assert.equal((await fetch(new URL(path, state.url))).status, 401, path);
    }
    assert.equal((await fetch(new URL('/collab/api/state', state.url), { headers: { 'x-collab-local': 'forged' } })).status, 401);
    const discovery = JSON.parse(readFileSync(join(data, 'collab.owner.json'), 'utf8'));
    const headers = { 'x-collab-local': discovery.local.token };
    const page = await fetch(state.url, { headers });
    assert.equal(page.status, 200);
    // #2404: /collab is the React page's shell; its script comes from /collab/assets/app.js.
    assert.match(await page.text(), /<div id="root"><\/div>[\s\S]*collab\/assets\/app\.js/);
    const app = await fetch(`http://127.0.0.1:${state.port}/collab/assets/app.js`, { headers });
    assert.equal(app.status, 200);
    assert.match(app.headers.get('content-type'), /javascript/);
    assert.equal((await fetch(`http://127.0.0.1:${state.port}/collab/api/state`, { headers: { origin: 'https://evil.example' } })).status, 401);
    const apply = await until(() => existsSync(join(dir, 'apply.json')) && readFileSync(join(dir, 'apply.json'), 'utf8').trim() && JSON.parse(readFileSync(join(dir, 'apply.json'), 'utf8')));
    assert.deepEqual(apply.roles.map(r => [r.name, r.agent_type]), [['Codex CLI', 'codex']]);
    assert.equal(apply.cloud_web.url, `http://127.0.0.1:${state.port}`);
  } finally {
    const exited = new Promise(r => child.once('exit', r));
    child.kill('SIGTERM');
    assert.equal(await Promise.race([exited, new Promise(r => setTimeout(() => r('still running'), 5000))]), 0);
  }
  assert.equal(existsSync(join(data, 'standalone.json')), false, 'the state file goes with the page');
});
