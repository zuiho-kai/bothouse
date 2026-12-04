// #2348 (user 12-04「当新人的机器没装 cli 的时候 你现在显示的是复制命令。为什么不搞成点击安装？」): the page's 安装 runs
// the CLI's official install in the background, reports progress, and on failure keeps the command to type.
import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { CliInstall, installCommand, typedInstall, findNpm, whyFailed } from './cli-install.mjs';
import { inExtraDirs } from './clis.mjs';

function fakeChild() {
  const c = new EventEmitter();
  c.stdout = new EventEmitter(); c.stderr = new EventEmitter();
  c.kill = () => { c.killed = true; };
  return c;
}

test('#2348 npm CLIs install with npm -g; Antigravity CLI with its own script (winget on Windows)', () => {
  const env = { PATH: '/usr/bin', HOME: '/h' };
  const npm = installCommand('codex', { env, platform: 'darwin', npm: '/opt/node/bin/npm' });
  assert.equal(npm.cmd, '/opt/node/bin/npm');
  assert.deepEqual(npm.args.slice(0, 3), ['i', '-g', '@openai/codex']);
  assert.ok(npm.env.PATH.startsWith('/opt/node/bin:'), 'npm needs node next to it on PATH');
  const agy = installCommand('antigravity', { env, platform: 'darwin' });
  assert.deepEqual([agy.cmd, agy.args], ['/bin/bash', ['-c', 'curl -fsSL https://antigravity.google/cli/install.sh | bash']]);
  assert.equal(installCommand('antigravity', { env, platform: 'win32' }).cmd, 'winget');
  assert.match(installCommand('claude', { env, platform: 'darwin', npm: null }).error, /npm/);
  assert.equal(typedInstall('claude', 'darwin'), 'npm i -g @anthropic-ai/claude-code');
  assert.equal(typedInstall('antigravity', 'darwin'), 'curl -fsSL https://antigravity.google/cli/install.sh | bash');
});

test('#2348 npm is found on PATH, else next to the running node', () => {
  const have = new Set(['/a/npm', '/node/bin/npm']);
  assert.equal(findNpm({ PATH: '/x:/a' }, 'darwin', p => have.has(p), '/node/bin/node'), '/a/npm');
  assert.equal(findNpm({ PATH: '/x' }, 'darwin', p => have.has(p), '/node/bin/node'), '/node/bin/npm');
  assert.equal(findNpm({ PATH: '/x' }, 'darwin', () => false, '/node/bin/node'), undefined);
});

test('#2348 an install shows its newest line while running, and calls onDone once it ends well', async () => {
  const child = fakeChild(); let t = 1000; const done = [];
  const inst = new CliInstall({ platform: 'darwin', npm: '/n/npm', spawn: () => child, now: () => t, onDone: (cli, v) => done.push([cli, v.state]) });
  assert.equal(inst.view('codex').state, 'none');
  assert.equal(inst.start('codex').state, 'running');
  child.stderr.emit('data', 'npm http fetch GET 200 https://registry.npmjs.org/@openai%2fcodex 120ms\n');
  t = 6000;
  const v = inst.view('codex');
  assert.equal(v.elapsed_s, 5);
  assert.match(v.line, /npm http fetch GET 200/);
  assert.equal(inst.start('codex').state, 'running', 'a second click returns the running install');
  child.emit('close', 0);
  assert.equal(inst.view('codex').state, 'done');
  assert.deepEqual(done, [['codex', 'done']]);
});

test('#2348 a failed install says why and keeps the command to type', () => {
  const child = fakeChild();
  const inst = new CliInstall({ platform: 'darwin', npm: '/n/npm', spawn: () => child });
  inst.start('claude');
  child.stderr.emit('data', 'npm error code EACCES\nnpm error syscall mkdir\nnpm error path /usr/local/lib/node_modules/@anthropic-ai\nnpm error A complete log of this run can be found in: /x.log\n');
  child.emit('close', 243);
  const v = inst.view('claude');
  assert.equal(v.state, 'failed');
  assert.match(v.error, /EACCES/);
  assert.equal(v.typed, 'npm i -g @anthropic-ai/claude-code');
  // and the next click starts it again
  const again = fakeChild();
  inst.spawn = () => again;
  assert.equal(inst.start('claude').state, 'running');
});

test('#2348 no npm, or the command missing, fails at once instead of hanging', () => {
  const inst = new CliInstall({ platform: 'darwin', npm: null, spawn: () => { throw new Error('not called'); } });
  const v = inst.start('gemini');
  assert.equal(v.state, 'failed'); assert.match(v.error, /npm/);
  const child = fakeChild();
  const agy = new CliInstall({ platform: 'win32', spawn: () => child });
  agy.start('antigravity');
  child.emit('error', Object.assign(new Error('spawn winget ENOENT'), { code: 'ENOENT' }));
  assert.match(agy.view('antigravity').error, /winget/);
});

test('#2348 whyFailed prefers the permission/network line', () => {
  assert.match(whyFailed(['npm http fetch GET 200 x', 'npm error code ENOTFOUND', 'npm error A complete log of this run can be found in: /x']), /ENOTFOUND/);
  assert.equal(whyFailed(['[ERROR] Download failed']), '[ERROR] Download failed');
});

test('#2348 detection also looks in the install dirs the bridge looks in (agy lands in ~/.local/bin)', () => {
  const have = new Set(['/h/.local/bin/agy']);
  assert.equal(inExtraDirs('agy', 'darwin', p => have.has(p), ['/h/.local/bin', '/opt/homebrew/bin']), '/h/.local/bin/agy');
  assert.equal(inExtraDirs('codex', 'darwin', p => have.has(p), ['/h/.local/bin']), undefined);
});

test('#2351 a CLI outside the four installs as the bridge list says: npm packages through npm, a curl script through bash', () => {
  const env = { PATH: '/usr/bin', HOME: '/h' };
  const dsh = installCommand('dsh', { env, platform: 'darwin', npm: '/opt/node/bin/npm', hint: 'npm i -g @deepseek-ai/dsh@latest @deepseek-ai/dsh-hooks-claude-code' });
  assert.deepEqual(dsh.args.slice(0, 4), ['i', '-g', '@deepseek-ai/dsh@latest', '@deepseek-ai/dsh-hooks-claude-code']);
  const cursor = installCommand('cursor', { env, platform: 'darwin', hint: 'curl https://cursor.com/install -fsS | bash' });
  assert.deepEqual([cursor.cmd, cursor.args], ['/bin/bash', ['-c', 'curl https://cursor.com/install -fsS | bash']]);
  assert.match(installCommand('cursor', { env, platform: 'win32', hint: 'curl https://cursor.com/install -fsS | bash' }).error, /Windows/);
  assert.match(installCommand('nothing', { env, platform: 'darwin' }).error, /不能在这里安装/);
  assert.equal(typedInstall('dsh', 'darwin', 'npm i -g @deepseek-ai/dsh@latest'), 'npm i -g @deepseek-ai/dsh@latest');
});
