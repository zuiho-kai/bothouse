// #2348 (user 12-04「当新人的机器没装 cli 的时候 你现在显示的是复制命令。为什么不搞成点击安装？」): the page's 安装 runs
// the CLI's official install in the background, reports progress, and on failure keeps the command to type.
// #2353: the install itself is the bridge's (core/setup_cli_install.go, with its own Go tests); here the plugin only
// asks it, maps the answer for the page, and adds the CLI as a member when it ended well.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Bridge } from './bridge.mjs';
import { CliInstall, pageView, NO_BRIDGE } from './cli-install.mjs';
import { inExtraDirs } from './clis.mjs';

/** A bridge that answers each call with the next entry of `answers` (undefined = not reachable). */
function fakeBridge(answers) {
  const calls = [];
  const api = async (method, what, body) => { calls.push([method, what, body]); const a = answers.shift(); return a === undefined ? undefined : { ok: a.status === undefined, status: a.status ?? 200, data: a.data }; };
  return { api, calls };
}

test('#2353 the page reads the bridge answer in the same field names; idle is none', () => {
  assert.deepEqual(pageView('codex', { state: 'idle', typed: 'npm i -g @openai/codex' }), { cli: 'codex', state: 'none', elapsed_s: 0, line: '', error: null, typed: 'npm i -g @openai/codex' });
  const v = pageView('claude', { state: 'running', elapsed_s: 5, line: 'npm http fetch GET 200', error: '', typed: 'npm i -g x' });
  assert.deepEqual([v.state, v.elapsed_s, v.line, v.error], ['running', 5, 'npm http fetch GET 200', null]);
  assert.equal(pageView('claude', undefined).error, NO_BRIDGE);
});

test('#2353 start asks the bridge with its agent type (claude is claudecode there), and a failure keeps the reason and the command to type', async () => {
  const b = fakeBridge([{ data: { state: 'failed', error: 'npm error code EACCES', typed: 'npm i -g @anthropic-ai/claude-code', elapsed_s: 1, line: 'x' } }]);
  const done = [];
  const inst = new CliInstall({ api: b.api, agentType: c => (c === 'claude' ? 'claudecode' : c), onDone: (c, v) => done.push([c, v.state]) });
  const v = await inst.start('claude');
  assert.deepEqual(b.calls[0], ['POST', 'setup/cli/install', { agent_type: 'claudecode' }]);
  assert.equal(v.state, 'failed'); assert.match(v.error, /EACCES/); assert.equal(v.typed, 'npm i -g @anthropic-ai/claude-code');
  assert.deepEqual(done, [['claude', 'failed']]);
  const g = fakeBridge([{ data: { state: 'running', elapsed_s: 5, line: 'npm http fetch GET 200 x' } }]);
  const r = await new CliInstall({ api: g.api, agentType: () => 'codex' }).view('codex');
  assert.deepEqual(g.calls[0], ['GET', 'setup/cli/install?agent_type=codex', undefined]);
  assert.deepEqual([r.state, r.elapsed_s, r.line], ['running', 5, 'npm http fetch GET 200 x']);
});

test('#2353 a running install is watched until it ends, then onDone runs once (adds the member even with the page closed)', async () => {
  const b = fakeBridge([{ data: { state: 'running' } }, { data: { state: 'running', elapsed_s: 2 } }, { data: { state: 'done', elapsed_s: 4 } }]);
  const done = [];
  const inst = new CliInstall({ api: b.api, pollMs: 5, onDone: (c, v) => done.push([c, v.state]) });
  assert.equal((await inst.start('codex')).state, 'running');
  for (let i = 0; i < 100 && !done.length; i++) await new Promise(r => setTimeout(r, 10));
  assert.deepEqual(done, [['codex', 'done']]);
  assert.deepEqual(b.calls.map(c => c[0]), ['POST', 'GET', 'GET']);
});

test('temporary status errors keep the current install visible and watched', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const b = fakeBridge([
    { data: { state: 'running', elapsed_s: 3 } },
    { data: { state: 'running', elapsed_s: 5, line: 'extracting' } },
    { status: 503 },
    undefined,
    { status: 429 },
    { status: 408 },
    { data: { state: 'done', elapsed_s: 8 } },
  ]);
  const done = [];
  const inst = new CliInstall({ api: b.api, pollMs: 10, onDone: (cli, view) => done.push([cli, view.state]) });
  await inst.start('codex');
  const progress = await inst.view('codex');
  assert.equal(progress.line, 'extracting');
  assert.deepEqual(await inst.view('codex'), progress, 'the page keeps the last progress after HTTP 503');

  t.mock.timers.tick(10);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(done, [], 'an unreachable bridge does not end the background watch');

  for (const status of [429, 408]) {
    t.mock.timers.tick(10);
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(done, [], `HTTP ${status} does not end the background watch`);
  }

  t.mock.timers.tick(10);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(done, [['codex', 'done']]);
  assert.deepEqual(b.calls.map(([method]) => method), ['POST', 'GET', 'GET', 'GET', 'GET', 'GET', 'GET']);
});

test('the install status recovers from a management HTTP 503', { timeout: 5000 }, async t => {
  let status = { state: 'running', elapsed_s: 4, line: 'unpacking' };
  const server = createServer((_req, res) => {
    res.writeHead(status ? 200 : 503, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ data: status }));
  });
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  t.after(async () => {
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
  });

  const dir = mkdtempSync(join(tmpdir(), 'bothouse-cli-install-http-'));
  const configFile = join(dir, 'config.toml');
  writeFileSync(configFile, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${server.address().port}\n`);
  const bridge = new Bridge({ dataDir: dir, configFile, members: () => [] });
  const done = Promise.withResolvers();
  const install = new CliInstall({ api: (...args) => bridge.api(...args), pollMs: 25, onDone: (_cli, view) => done.resolve(view) });

  assert.equal((await install.start('codex')).state, 'running');
  const progress = await install.view('codex');
  assert.equal(progress.line, 'unpacking');
  status = undefined;
  assert.deepEqual(await install.view('codex'), progress, 'the page keeps its latest progress during HTTP 503');
  status = { state: 'done', elapsed_s: 6 };
  assert.equal((await install.view('codex')).state, 'done');
  assert.equal((await done.promise).state, 'done');
});

test('an unreachable status ends the watch at the existing deadline', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] });
  const b = fakeBridge([{ data: { state: 'running' } }]);
  const done = [];
  const inst = new CliInstall({ api: b.api, pollMs: 10, giveUpMs: 20, onDone: (_cli, view) => done.push(view) });
  await inst.start('codex');

  t.mock.timers.tick(10);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(done, []);

  t.mock.timers.tick(10);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(done.map(view => view.error), [NO_BRIDGE]);
  t.mock.timers.tick(30);
  assert.deepEqual(b.calls.map(([method]) => method), ['POST', 'GET', 'GET']);
});

test('#2353 no bridge to ask: a clear error and the command to type, no install of its own', async () => {
  const inst = new CliInstall({ api: async () => undefined, hint: () => 'npm i -g @google/gemini-cli' });
  const v = await inst.start('gemini');
  assert.equal(v.state, 'failed'); assert.equal(v.error, NO_BRIDGE); assert.equal(v.typed, 'npm i -g @google/gemini-cli');
  const refused = await new CliInstall({ api: async () => ({ ok: false, status: 400, data: undefined }) }).start('nope');
  assert.match(refused.error, /400/);
});

test('#2348 detection also looks in the install dirs the bridge looks in (agy lands in ~/.local/bin)', () => {
  const have = new Set(['/h/.local/bin/agy']);
  assert.equal(inExtraDirs('agy', 'darwin', p => have.has(p), ['/h/.local/bin', '/opt/homebrew/bin']), '/h/.local/bin/agy');
  assert.equal(inExtraDirs('codex', 'darwin', p => have.has(p), ['/h/.local/bin']), undefined);
});

