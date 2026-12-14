// #3218: a first apply that only adds a member must hot-load it, not restart — a restart stops the management
// API under the channel page that is still using it. An edited member still needs the restart.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import childProcess from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { Bridge } from './bridge.mjs';

const WINDOWS = process.platform === 'win32';

/**
 * Windows runs no shebang script, and Node refuses to spawn a .cmd without a shell. There the bridge still finds
 * bothouse.exe on PATH (a placeholder file), and the spawn of it is turned into node running the same stand-in script,
 * so the apply goes through a real child process on every platform.
 */
function onWindowsRunScript(script) {
  if (!WINDOWS) return () => {};
  const real = childProcess.spawn;
  childProcess.spawn = (cmd, args, opts) => basename(String(cmd)).toLowerCase() === 'bothouse.exe'
    ? real(process.execPath, [script, ...args], opts)
    : real(cmd, args, opts);
  syncBuiltinESMExports();
  return () => { childProcess.spawn = real; syncBuiltinESMExports(); };
}

/** A stand-in bothouse: reads the apply request, then writes the change the real one would. */
function fakeBinary(dir) {
  const script = join(dir, 'fake-bothouse.cjs');
  writeFileSync(script, `const fs = require('fs');
let input = '';
process.stdin.on('data', c => { input += c; });
process.stdin.on('end', () => {
  const file = process.env.FAKE_CONFIG;
  let text = fs.readFileSync(file, 'utf8');
  if (process.env.FAKE_MODE === 'append') text += '\\n[[projects]]\\n  name = "m-new"\\n';
  else text = text.replace('name = "m-old"', 'name = "m-old"\\n  model = "changed"');
  fs.writeFileSync(file, text);
  process.stdout.write(JSON.stringify({ saved: true, steps: [], warnings: [] }));
});
`);
  if (WINDOWS) writeFileSync(join(dir, 'bothouse.exe'), '');
  else writeFileSync(join(dir, 'bothouse'), `#!${process.execPath}\nrequire(${JSON.stringify(script)});\n`, { mode: 0o755 });
  return script;
}

/** A stand-in management API; records every POST, answers status. */
async function fakeManagement() {
  const calls = [];
  const srv = createServer((req, res) => {
    calls.push(`${req.method} ${req.url.split('?')[0]}`);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ ok: true, data: { version: 'x', projects_count: 1 } }));
  });
  await new Promise(r => srv.listen(0, '127.0.0.1', r));
  return { calls, url: `http://127.0.0.1:${srv.address().port}`, close: () => srv.close() };
}

async function applyWith(mode) {
  const dir = mkdtempSync(join(tmpdir(), 'apply-3218-'));
  const configFile = join(dir, 'config.toml');
  const api = await fakeManagement();
  const port = new URL(api.url).port;
  writeFileSync(configFile, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${port}\ntoken = "t"\n\n[[projects]]\n  name = "m-old"\n`);
  const restoreSpawn = onWindowsRunScript(fakeBinary(dir));
  const b = new Bridge({
    dataDir: dir, configFile, origin: () => api.url, token: 't',
    members: () => [{ id: 'm-old', name: 'Old' }, { id: 'm-new', name: 'New' }],
    online: () => true, env: { PATH: dir, HOME: dir, FAKE_CONFIG: configFile, FAKE_MODE: mode },
    checkWait: 0, checkPoll: 1,
  });
  const started = [];
  b.start = () => started.push('start');
  b.startHeartbeats = () => Promise.resolve();
  try {
    await b.apply();
  } finally {
    restoreSpawn();
    api.close();
  }
  return { calls: api.calls, started, config: readFileSync(configFile, 'utf8') };
}

test('#3218 a first apply that only adds a member reloads (hot-load), it does not restart', async () => {
  const { calls, started } = await applyWith('append');
  assert.ok(calls.includes('POST /api/v1/reload'), `reload was not used: ${calls.join(', ')}`);
  assert.ok(!calls.includes('POST /api/v1/restart'), `a restart stopped the management API: ${calls.join(', ')}`);
  assert.deepEqual(started, [], 'the running bridge was used, no second start');
});

test('#3218 an existing member whose role changed still restarts', async () => {
  const { calls } = await applyWith('edit');
  assert.ok(calls.includes('POST /api/v1/restart'), `the edit was hot-loaded and never took effect: ${calls.join(', ')}`);
  assert.ok(!calls.includes('POST /api/v1/reload'), `reload was used for an edited member: ${calls.join(', ')}`);
});

test('#3218 projectBlocks reads one block per project, ignoring the rest of the file', () => {
  const b = new Bridge({ dataDir: '/tmp', configFile: '/tmp/none-3218.toml', members: () => [], env: {} });
  const blocks = b.projectBlocks(`data_dir = "/d"\n[management]\nport = 9820\n\n[[projects]]\n  name = "a"\n  model = "x"\n\n[projects.agent]\n  type = "dsh"\n\n[[projects]]\n  name = "b"\n`);
  assert.deepEqual([...blocks.keys()], ['a', 'b']);
  assert.match(blocks.get('a'), /name = "a"[\s\S]*type = "dsh"/);
  assert.doesNotMatch(blocks.get('b'), /type = "dsh"/);
});
