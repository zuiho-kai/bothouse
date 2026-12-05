// #2230: accounts per CLI, each in its own login directory (cli-accounts.mjs).
import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CliAccounts, jwtEmail, shareDefault, userHome } from './cli-accounts.mjs';
import { typedLogin } from './cli-login.mjs';

const tmp = () => mkdtempSync(join(tmpdir(), 'acct-'));

test('shareDefault links folders, copies files, leaves the login and the default dir alone', () => {
  const home = tmp();
  const def = join(home, '.claude');
  mkdirSync(join(def, 'projects', 'p'), { recursive: true });
  mkdirSync(join(def, 'skills'), { recursive: true });
  writeFileSync(join(def, 'settings.json'), '{"a":1}');
  writeFileSync(join(def, '.credentials.json'), 'SECRET');
  writeFileSync(join(home, '.claude.json'), JSON.stringify({ mcpServers: { x: {} }, oauthAccount: { emailAddress: 'me@x' } }));
  const acct = join(home, 'acct');
  shareDefault('claude', acct, { HOME: home }, 'darwin');
  assert.ok(lstatSync(join(acct, 'projects')).isSymbolicLink());
  assert.equal(readlinkSync(join(acct, 'skills')), join(def, 'skills'));
  assert.equal(readFileSync(join(acct, 'settings.json'), 'utf8'), '{"a":1}');
  assert.ok(!existsSync(join(acct, '.credentials.json')));
  const st = JSON.parse(readFileSync(join(acct, '.claude.json'), 'utf8'));
  assert.deepEqual(st.mcpServers, { x: {} });
  assert.equal(st.oauthAccount, undefined); // the login is not shared
  shareDefault('claude', acct, { HOME: home }, 'darwin'); // again: nothing breaks
  assert.ok(lstatSync(join(acct, 'projects')).isSymbolicLink());
});

test('typedLogin sets the account directory before the command', () => {
  assert.equal(typedLogin('claude', { CLAUDE_CONFIG_DIR: "/a b/it's" }, 'darwin'), "CLAUDE_CONFIG_DIR='/a b/it'\\''s' claude auth login");
  assert.equal(typedLogin('codex', { CODEX_HOME: 'C:\\x y' }, 'win32'), 'set "CODEX_HOME=C:\\x y" && codex login');
  assert.equal(typedLogin('codex', {}, 'darwin'), 'codex login');
});

test('jwtEmail reads the e-mail of a Codex id_token', () => {
  const tok = ['x', Buffer.from(JSON.stringify({ email: 'a@b.c' })).toString('base64url'), 'y'].join('.');
  assert.equal(jwtEmail(tok), 'a@b.c');
  assert.equal(jwtEmail('bad'), '');
});

// A fake `claude auth status`: logged in as the e-mail written in <CLAUDE_CONFIG_DIR>/who.
const fakeSpawn = (cmd, args, opts) => {
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter();
  setImmediate(() => {
    const f = join(opts.env.CLAUDE_CONFIG_DIR ?? '/nonexistent', 'who');
    const email = existsSync(f) ? readFileSync(f, 'utf8') : '';
    child.stdout.emit('data', JSON.stringify(email ? { loggedIn: true, email, orgId: 'o' } : { loggedIn: false }));
    child.emit('close', email ? 0 : 1);
  });
  return child;
};

test('add logs in into a new directory, refuses the same account twice; select picks it', async () => {
  const home = tmp();
  const data = join(home, 'data');
  let next = 'b@x';
  const starts = [];
  const login = { start: async (cli, hooks) => {
    starts.push(hooks.vars);
    writeFileSync(join(hooks.vars.CLAUDE_CONFIG_DIR, 'who'), next);
    return (await hooks.check()).claudecode === 'logged_in' ? 'logged_in' : 'failed';
  } };
  let changes = 0;
  const acc = new CliAccounts({ dataDir: data, login, env: { HOME: home }, spawn: fakeSpawn, platform: 'darwin', onChange: () => changes++ });
  const a = await acc.add('claude');
  assert.equal(a.email, 'b@x');
  assert.ok(starts[0].CLAUDE_CONFIG_DIR.startsWith(join(data, 'cli-accounts', 'claude')));
  assert.equal(acc.activeHome('claude'), ''); // adding does not switch
  await assert.rejects(acc.add('claude'), /已经加过了/);
  assert.equal(acc.view(['claude'])[0].accounts.length, 1);
  assert.equal(await acc.select('claude', a.id), acc.homeOf('claude', a.id));
  assert.equal(acc.loginHooks('claude').vars.CLAUDE_CONFIG_DIR, acc.homeOf('claude', a.id));
  // kept across a restart
  const again = new CliAccounts({ dataDir: data, login, env: { HOME: home }, spawn: fakeSpawn, platform: 'darwin' });
  assert.equal(again.view(['claude'])[0].active, a.id);
  assert.equal(await again.select('claude', null), '');
  assert.deepEqual(again.loginHooks('claude'), {});
  assert.ok(changes > 0);
});

test('add fails cleanly when the login does not finish', async () => {
  const home = tmp();
  const data = join(home, 'data');
  const acc = new CliAccounts({ dataDir: data, login: { start: async () => 'failed' }, env: { HOME: home }, spawn: fakeSpawn, platform: 'darwin' });
  await assert.rejects(acc.add('claude'), /登录没有完成/);
  assert.equal(acc.view(['claude'])[0].accounts.length, 0);
});

test('gemini: its home holds .gemini; the login stays private, chats and settings shared', async () => {
  const home = tmp();
  const g = join(home, '.gemini');
  mkdirSync(join(g, 'tmp'), { recursive: true });
  writeFileSync(join(g, 'settings.json'), '{}');
  writeFileSync(join(g, 'oauth_creds.json'), 'SECRET');
  const acct = join(home, 'acct');
  shareDefault('gemini', acct, { HOME: home }, 'darwin');
  assert.ok(lstatSync(join(acct, '.gemini', 'tmp')).isSymbolicLink());
  assert.ok(existsSync(join(acct, '.gemini', 'settings.json')));
  assert.ok(!existsSync(join(acct, '.gemini', 'oauth_creds.json')));
  const acc = new CliAccounts({ dataDir: join(home, 'd'), env: { HOME: home }, platform: 'darwin' });
  assert.equal(await acc.who('gemini', acct), undefined);
  writeFileSync(join(acct, '.gemini', 'oauth_creds.json'), JSON.stringify({ refresh_token: 'r' }));
  writeFileSync(join(acct, '.gemini', 'google_accounts.json'), JSON.stringify({ active: 'g@x' }));
  assert.deepEqual(await acc.who('gemini', acct), { email: 'g@x', org: '' });
});

test('#2384: who() asks the CLI the bridge detected (full path), the bare name when there is none', async () => {
  const home = tmp();
  const seen = [];
  const spawn = (cmd, args) => {
    seen.push(cmd);
    const c = new EventEmitter();
    c.stdout = new EventEmitter(); c.stderr = new EventEmitter(); c.kill = () => {};
    queueMicrotask(() => { c.stdout.emit('data', '{"loggedIn":true,"email":"a@x"}'); c.emit('close', 0); });
    return c;
  };
  const login = { bin: async cli => cli === 'claude' ? '/opt/my tools/claude' : cli };
  const acc = new CliAccounts({ dataDir: join(home, 'd'), login, env: { HOME: home }, spawn, platform: 'darwin' });
  assert.equal((await acc.who('claude', join(home, 'a'))).email, 'a@x');
  await acc.who('codex', join(home, 'a'));
  assert.deepEqual(seen, ['/opt/my tools/claude', 'codex']);
  const bare = new CliAccounts({ dataDir: join(home, 'd2'), env: { HOME: home }, spawn, platform: 'darwin' });
  seen.length = 0;
  await bare.who('claude', join(home, 'a'));
  assert.deepEqual(seen, ['claude']);
});

test('#2397 codex: shares from the directory the bridge found the way Codex does, not <HOME>/.codex; its login untouched', async () => {
  const home = tmp();
  const wrong = join(home, '.codex'); // where %USERPROFILE% points, which Codex on Windows does not use
  mkdirSync(join(wrong, 'skills', 'stale'), { recursive: true });
  const real = join(home, 'profile', '.codex');
  mkdirSync(join(real, 'skills', 'mine'), { recursive: true });
  writeFileSync(join(real, 'config.toml'), 'model = "x"\n');
  writeFileSync(join(real, 'auth.json'), 'DESKTOP-LOGIN');
  const data = join(home, 'data');
  const seen = [];
  const login = { start: async (cli, hooks) => { seen.push(readlinkSync(join(hooks.vars.CODEX_HOME, 'skills'))); return 'failed'; } };
  const acc = new CliAccounts({ dataDir: data, login, env: { HOME: home }, spawn: fakeSpawn, platform: 'darwin', found: async cli => cli === 'codex' ? real : undefined });
  await assert.rejects(acc.add('codex'), /登录没有完成/);
  assert.deepEqual(seen, [join(real, 'skills')]); // the add shared the real directory into the new account's
  const acct = join(home, 'acct');
  shareDefault('codex', acct, { HOME: home }, 'darwin', real);
  assert.equal(readlinkSync(join(acct, 'skills')), join(real, 'skills'));
  assert.equal(readFileSync(join(acct, 'config.toml'), 'utf8'), 'model = "x"\n');
  assert.ok(!existsSync(join(acct, 'auth.json')));
  assert.equal(readFileSync(join(real, 'auth.json'), 'utf8'), 'DESKTOP-LOGIN');
  // CODEX_HOME, when set for the CLIs, still comes first (Codex's own order)
  const acct2 = join(home, 'acct2');
  shareDefault('codex', acct2, { HOME: home, CODEX_HOME: wrong }, 'darwin', real);
  assert.equal(readlinkSync(join(acct2, 'skills')), join(wrong, 'skills'));
});

test('#2397 Windows: the home the CLIs take is %USERPROFILE%, not HOME (Node os.homedir, which Claude Code and Gemini CLI follow)', () => {
  const root = tmp();
  const real = join(root, 'real'), gitBashHome = join(root, 'msys');
  mkdirSync(join(real, '.claude', 'skills'), { recursive: true });
  mkdirSync(join(gitBashHome, '.claude', 'skills'), { recursive: true });
  const env = { HOME: gitBashHome, USERPROFILE: real };
  assert.equal(userHome(env, 'win32'), real);
  assert.equal(userHome(env, 'darwin'), gitBashHome);
  const acct = join(root, 'acct');
  shareDefault('claude', acct, env, 'win32');
  assert.equal(readlinkSync(join(acct, 'skills')).replace(/[\\/]$/, ''), join(real, '.claude', 'skills'));
});
