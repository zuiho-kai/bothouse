// #2228: a member's CLI not logged in: its own login runs in the background, then the held messages go to it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdtempSync, readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CliLogin, geminiChooseGoogle, typedLogin, parseDeviceCode, openTerminal } from './cli-login.mjs';

function fakeSpawn(calls, behave) {
  return (cmd, args, opts) => {
    const child = new EventEmitter();
    child.pid = 1000 + calls.length;
    child.stdin = Object.assign(new EventEmitter(), { written: '', write(s) { this.written += s; } });
    child.kill = () => {};
    calls.push({ cmd, args, opts, child });
    queueMicrotask(() => behave(child, cmd, args));
    return child;
  };
}

test('#2228: the CLI\'s own login runs with no terminal; when it ends logged in the result is logged_in', async () => {
  const calls = [];
  let logged = false;
  const login = new CliLogin({ check: () => ({ codex: logged ? 'logged_in' : 'not_logged_in' }), spawn: fakeSpawn(calls, c => { logged = true; c.emit('exit', 0); }), platform: 'darwin', terminal: () => assert.fail('no terminal') });
  assert.equal(await login.start('codex'), 'logged_in');
  assert.deepEqual([calls[0].cmd, calls[0].args], ['codex', ['login']]);
});

test('#2228: claude uses its auth login; a second call while one runs joins it (one browser page)', async () => {
  const calls = [];
  let end;
  let logged = false;
  const login = new CliLogin({ check: () => ({ claudecode: logged ? 'logged_in' : 'not_logged_in' }), spawn: fakeSpawn(calls, c => { end = () => { logged = true; c.emit('exit', 0); }; }), platform: 'darwin' });
  const a = login.start('claude');
  const b = login.start('claude');
  while (!end) await new Promise(r => setImmediate(r));
  end();
  assert.deepEqual(await Promise.all([a, b]), ['logged_in', 'logged_in']);
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].args, ['auth', 'login']);
});

test('#2228: gemini is answered Y to open its sign-in page; Windows starts the .cmd shims through the shell', async () => {
  const calls = [];
  const home = mkdtempSync(join(tmpdir(), 'gem-'));
  let logged = false;
  const login = new CliLogin({ check: () => ({ gemini: logged ? 'logged_in' : 'not_logged_in' }), env: { HOME: home, USERPROFILE: home }, spawn: fakeSpawn(calls, c => { logged = true; c.emit('exit', 0); }), platform: 'win32' });
  assert.equal(await login.start('gemini'), 'logged_in');
  assert.equal(calls[0].child.stdin.written, 'Y\n');
  assert.equal(calls[0].opts.shell, true);
  assert.equal(JSON.parse(readFileSync(join(home, '.gemini', 'settings.json'), 'utf8')).security.auth.selectedType, 'oauth-personal');
});

test('#2228: gemini settings: an auth method already chosen is left as it is', () => {
  const home = mkdtempSync(join(tmpdir(), 'gem-'));
  mkdirSync(join(home, '.gemini'));
  writeFileSync(join(home, '.gemini', 'settings.json'), JSON.stringify({ security: { auth: { selectedType: 'gemini-api-key' } }, ui: { theme: 'x' } }));
  assert.equal(geminiChooseGoogle(home), false);
  assert.equal(JSON.parse(readFileSync(join(home, '.gemini', 'settings.json'), 'utf8')).security.auth.selectedType, 'gemini-api-key');
});

test('#2228: the background login cannot start: a terminal window with the command opens, then the check is asked until logged in', async () => {
  let logged = false;
  const opened = [];
  let told = 0;
  const login = new CliLogin({
    check: () => ({ claudecode: logged ? 'logged_in' : 'not_logged_in' }),
    spawn: fakeSpawn([], c => c.emit('error', new Error('spawn claude ENOENT'))),
    platform: 'darwin', pollMs: 5,
    terminal: (cmd) => { opened.push(cmd); setTimeout(() => { logged = true; }, 20); return true; },
  });
  assert.equal(await login.start('claude', { onTerminal: () => told++ }), 'logged_in');
  assert.deepEqual(opened, ['claude auth login']);
  assert.equal(told, 1);
});

test('#2228: no terminal either: failed', async () => {
  const login = new CliLogin({ check: () => ({}), spawn: fakeSpawn([], c => c.emit('exit', 1)), platform: 'linux', terminal: () => false });
  assert.equal(await login.start('codex'), 'failed');
});

test('#2228: logged in while the login still runs (the check says so): it is closed and the result is logged_in', async () => {
  let killed = 0;
  let logged = false;
  const login = new CliLogin({
    check: () => ({ gemini: logged ? 'logged_in' : 'not_logged_in' }), env: { HOME: mkdtempSync(join(tmpdir(), 'gem-')) }, pollMs: 5, platform: 'darwin',
    spawn: fakeSpawn([], c => { c.kill = () => { killed++; }; setTimeout(() => { logged = true; }, 15); }),
  });
  assert.equal(await login.start('gemini'), 'logged_in');
  assert.equal(killed, 1);
});

test('#2228: on Windows the login is closed with its whole process tree (the CLI under cmd.exe kept port 1455)', async () => {
  const calls = [];
  let logged = false;
  const spawn = (cmd, args, opts) => {
    const child = new EventEmitter();
    child.pid = 4321;
    child.stdin = Object.assign(new EventEmitter(), { write() {} });
    child.kill = () => assert.fail('cmd.exe alone must not be the one killed');
    calls.push([cmd, args]);
    if (cmd === 'codex') setTimeout(() => { logged = true; }, 10);
    return child;
  };
  const login = new CliLogin({ check: () => ({ codex: logged ? 'logged_in' : 'not_logged_in' }), spawn, platform: 'win32', pollMs: 5 });
  assert.equal(await login.start('codex'), 'logged_in');
  assert.deepEqual(calls[1], ['taskkill', ['/pid', '4321', '/T', '/F']]);
});

test('#2384: the login runs the CLI the bridge detected (its full path), not whatever `codex` the shell finds first', async () => {
  const calls = [];
  let logged = false;
  const exe = 'C:\\Users\\a b\\AppData\\Roaming\\npm\\codex.cmd';
  const login = new CliLogin({ check: () => ({ codex: logged ? 'logged_in' : 'not_logged_in' }), locate: async cli => cli === 'codex' ? exe : undefined,
    spawn: fakeSpawn(calls, c => { logged = true; c.emit('exit', 0); }), platform: 'win32', terminal: () => assert.fail('no terminal') });
  assert.equal(await login.start('codex'), 'logged_in');
  assert.deepEqual([calls[0].cmd, calls[0].args, calls[0].opts.shell], [`"${exe}"`, ['login'], true]);
  const mac = new CliLogin({ check: () => ({ codex: 'logged_in' }), locate: async () => { throw new Error('bridge down'); },
    spawn: fakeSpawn(calls, c => c.emit('exit', 0)), platform: 'darwin' });
  assert.equal(await mac.start('codex'), 'logged_in');
});

const DEVICE_OUT = "Welcome to Codex [v\x1b[90m0.163.0\x1b[0m]\n\nFollow these steps:\n\n1. Open this link in your browser and sign in to your account\n   \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\n\n2. Enter this one-time code \x1b[90m(expires in 15 minutes)\x1b[0m\n   \x1b[94mK8U0-E3ZF3\x1b[0m\n\n";

test('#2384: parseDeviceCode takes the page and the code out of codex\'s coloured output', () => {
  assert.deepEqual(parseDeviceCode(DEVICE_OUT), { url: 'https://auth.openai.com/codex/device', code: 'K8U0-E3ZF3' });
  assert.equal(parseDeviceCode('Welcome to Codex\n'), undefined);
});

test('#2384: no graphic terminal: codex runs login --device-auth, the page and code go to onDeviceCode, polling goes on', async () => {
  const calls = [];
  let logged = false;
  const codes = [];
  const spawn = (cmd, args, opts) => {
    const child = new EventEmitter();
    child.pid = 2000 + calls.length;
    child.stdin = Object.assign(new EventEmitter(), { write() {} });
    child.stdout = new EventEmitter(); child.stderr = new EventEmitter();
    child.kill = () => {};
    calls.push({ cmd, args });
    queueMicrotask(() => {
      if (calls.length === 1) child.emit('exit', 1); // the plain login cannot open a browser
      else { child.stdout.emit('data', DEVICE_OUT.slice(0, 60)); child.stdout.emit('data', DEVICE_OUT.slice(60)); setTimeout(() => { logged = true; }, 20); }
    });
    return child;
  };
  const login = new CliLogin({ check: () => ({ codex: logged ? 'logged_in' : 'not_logged_in' }), spawn, platform: 'linux', terminal: () => false, pollMs: 10, locate: () => '/x/codex' });
  const result = await login.start('codex', { onDeviceCode: c => codes.push(c), onTerminal: () => assert.fail('no terminal') });
  assert.equal(result, 'logged_in');
  assert.deepEqual(calls.map(c => [c.cmd, c.args]), [['/x/codex', ['login']], ['/x/codex', ['login', '--device-auth']]]);
  assert.deepEqual(codes, [{ url: 'https://auth.openai.com/codex/device', code: 'K8U0-E3ZF3' }]);
});

test('#2384: no graphic terminal: another CLI gets the command to run by hand (with the detected path), polling goes on; no hook = failed', async () => {
  let logged = false;
  const spawn = () => { const c = new EventEmitter(); c.stdin = new EventEmitter(); c.kill = () => {}; queueMicrotask(() => c.emit('exit', 1)); return c; };
  const mk = () => new CliLogin({ check: () => ({ claudecode: logged ? 'logged_in' : 'no' }), spawn, platform: 'linux', terminal: () => false, pollMs: 10, locate: () => '/opt/my tools/claude' });
  const cmds = [];
  const p = mk().start('claude', { onManual: c => { cmds.push(c); setTimeout(() => { logged = true; }, 20); } });
  assert.equal(await p, 'logged_in');
  assert.deepEqual(cmds, ["'/opt/my tools/claude' auth login"]);
  logged = false;
  assert.equal(await mk().start('claude'), 'failed');
});

test('#2384: typedLogin puts the detected path in front; Windows opens the window with the command inside quotes', () => {
  assert.equal(typedLogin('codex', {}, 'win32', 'C:\\Program Files\\nodejs\\codex.cmd'), '"C:\\Program Files\\nodejs\\codex.cmd" login');
  assert.equal(typedLogin('claude', { CLAUDE_CONFIG_DIR: '/a' }, 'darwin', '/u/claude'), "CLAUDE_CONFIG_DIR='/a' /u/claude auth login");
  assert.equal(typedLogin('antigravity', {}, 'darwin', '/u/agy'), '/u/agy');
  const seen = [];
  assert.equal(openTerminal('set "X=1" && codex login', { spawn: (c, a, o) => { seen.push([c, a, o]); return new EventEmitter(); }, platform: 'win32' }), true);
  assert.deepEqual(seen[0][1], ['/d', '/c', 'start "" cmd /k "set "X=1" && codex login"']);
});

test('#2384: an agy window is opened with the detected path in its command', async () => {
  const typed = [];
  const login = new CliLogin({ check: () => ({}), terminal: c => { typed.push(c); return true; }, platform: 'darwin', pollMs: 10, locate: () => '/u/agy' });
  let opened = false;
  login.start('antigravity', { onTerminal: () => { opened = true; } });
  await new Promise(r => setTimeout(r, 30));
  assert.equal(opened, true);
  assert.deepEqual(typed, ['/u/agy']);
});

test('#2396: already logged in (e.g. by the Codex desktop app, same auth.json): no login is run, so the desktop app keeps its login', async () => {
  const calls = [];
  const login = new CliLogin({ check: () => ({ codex: 'logged_in' }), spawn: fakeSpawn(calls, () => assert.fail('no login')), platform: 'win32', terminal: () => assert.fail('no terminal') });
  assert.equal(await login.start('codex'), 'logged_in');
  assert.equal(calls.length, 0);
});
