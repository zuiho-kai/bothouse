// #2404: GET /collab/next — the client-ui-discord ChannelsPage served without DSH, next to the old /collab.
import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { guestMay } from './plugin.mjs';

const LIB = new URL('../packages/client-ui-discord/lib/standalone/', import.meta.url);

async function until(f, ms = 20000) { // 抄 standalone.test.mjs until()
  for (const end = Date.now() + ms; Date.now() < end; await new Promise(r => setTimeout(r, 100))) { // 同上，100ms 一查
    const v = await f();
    if (v) return v;
  }
  throw Error('timed out');
}

test('#2404 a friend may open /collab/next exactly as /collab', () => {
  const hidden = () => false;
  for (const p of ['/collab', '/collab/next', '/collab/next/app.js', '/collab/next/style.css']) assert.equal(guestMay('GET', p, hidden), true, p);
  assert.equal(guestMay('POST', '/collab/next', hidden), false);
  assert.equal(guestMay('GET', '/collab/next/other.js', hidden), false);
});

test('#2404 /collab/next: shell page, its script and sheet; /collab unchanged; strangers refused', { skip: process.platform === 'win32' && 'sh stand-ins' }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'collab-next-'));
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  symlinkSync(process.execPath, join(bin, 'node'));
  writeFileSync(join(bin, 'bothouse'), `#!/bin/sh\nif [ "$3" = setup ]; then cat > /dev/null; echo '{"saved":true}'; fi\n`);
  chmodSync(join(bin, 'bothouse'), 0o755); // 抄 standalone.test.mjs 的可执行位
  const data = join(dir, 'data');
  const child = spawn(process.execPath, [new URL('./standalone.mjs', import.meta.url).pathname, '--data', data, '--port', '0'],
    { env: { HOME: join(dir, 'home'), PATH: `${bin}:/usr/bin:/bin` }, stdio: 'ignore' });
  try {
    const state = await until(() => existsSync(join(data, 'standalone.json')) && JSON.parse(readFileSync(join(data, 'standalone.json'), 'utf8')));
    const at = p => `http://127.0.0.1:${state.port}${p}`;

    const shell = await fetch(at('/collab/next'));
    assert.equal(shell.status, 200);
    assert.match(shell.headers.get('content-type'), /^text\/html/);
    const html = await shell.text();
    assert.match(html, /<title>bothouse 频道<\/title>/);
    assert.match(html, /<div id="root"><\/div>/);
    assert.match(html, /<script src="collab\/next\/app\.js"><\/script>/, 'relative to <base>, so /dsh/collab/next loads /dsh/collab/next/app.js');
    // Same prefix rule as page.html ROOT: '' direct, '/dsh' through the panel proxy.
    const rule = /var root = \(location\.pathname\.match\((.+?)\) \|\| \['', ''\]\)\[1\];/.exec(html);
    assert.ok(rule, 'the shell computes the prefix');
    const root = pathname => (pathname.match(eval(rule[1])) || ['', ''])[1];
    assert.equal(root('/collab/next'), '');
    assert.equal(root('/dsh/collab/next'), '/dsh');
    assert.equal(root('/dsh/collab/next/'), '/dsh');
    assert.equal((await fetch(at('/collab/next/'))).status, 200, 'a trailing slash is the same page');

    for (const [name, type] of [['app.js', /^text\/javascript/], ['style.css', /^text\/css/]]) {
      const res = await fetch(at(`/collab/next/${name}`));
      if (existsSync(new URL(name, LIB))) {
        assert.equal(res.status, 200, name);
        assert.match(res.headers.get('content-type'), type);
        assert.equal(await res.text(), readFileSync(new URL(name, LIB), 'utf8'), `${name} is the built file`);
      } else {
        assert.equal(res.status, 404, `${name} not built yet`);
      }
    }

    const old = await fetch(at('/collab'));
    assert.equal(old.status, 200);
    assert.match(await old.text(), /<textarea id="input"/, 'the old page still serves');

    const stranger = await fetch(at('/collab/next'), { headers: { origin: 'https://evil.example' } });
    assert.equal(stranger.status, 401);
    assert.equal((await fetch(at('/collab/next/app.js'), { headers: { origin: 'https://evil.example' } })).status, 401);
  } finally {
    const exited = new Promise(r => child.once('exit', r));
    child.kill('SIGTERM');
    await Promise.race([exited, new Promise(r => setTimeout(r, 5000))]); // 抄 standalone.test.mjs 的 5 秒退出等待
  }
});
