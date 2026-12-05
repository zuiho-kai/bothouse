// #2228: a member's CLI not logged in: its own login runs in the background, then the held messages go to it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdtempSync, readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CliLogin, geminiChooseGoogle } from './cli-login.mjs';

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
  const login = new CliLogin({ check: () => ({ claudecode: 'logged_in' }), spawn: fakeSpawn(calls, c => { end = () => c.emit('exit', 0); }), platform: 'darwin' });
  const a = login.start('claude');
  const b = login.start('claude');
  await new Promise(r => setImmediate(r));
  end();
  assert.deepEqual(await Promise.all([a, b]), ['logged_in', 'logged_in']);
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].args, ['auth', 'login']);
});

test('#2228: gemini is answered Y to open its sign-in page; Windows starts the .cmd shims through the shell', async () => {
  const calls = [];
  const home = mkdtempSync(join(tmpdir(), 'gem-'));
  const login = new CliLogin({ check: () => ({ gemini: 'logged_in' }), env: { HOME: home }, spawn: fakeSpawn(calls, c => c.emit('exit', 0)), platform: 'win32' });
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
