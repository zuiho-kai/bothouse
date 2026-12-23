// #2404: GET /collab — the client-ui-discord ChannelsPage served as the channel page (the old page.html is gone).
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

test('#2404 a friend may open /collab and its two built files', () => {
  const hidden = () => false;
  for (const p of ['/collab', '/collab/assets/app.js', '/collab/assets/style.css']) assert.equal(guestMay('GET', p, hidden), true, p);
  assert.equal(guestMay('POST', '/collab', hidden), false);
  assert.equal(guestMay('GET', '/collab/assets/other.js', hidden), false);
  assert.equal(guestMay('GET', '/collab/next', hidden), false, 'the trial address is gone');
});

test('#2404 /collab: shell page, its script and sheet; strangers refused', { skip: process.platform === 'win32' && 'sh stand-ins' }, async () => {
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
    // #3257: browsers come through the panel proxy; the test calls as the local owner.
    const owner = { headers: { 'x-collab-local': JSON.parse(readFileSync(join(data, 'collab.owner.json'), 'utf8')).local.token } };

    const shell = await fetch(at('/collab'), owner);
    assert.equal(shell.status, 200);
    assert.match(shell.headers.get('content-type'), /^text\/html/);
    const html = await shell.text();
    assert.match(html, /<title>bothouse<\/title>/, 'the shell stays neutral until the client reads the saved language');
    assert.match(html, /<div id="root"><\/div>/);
    assert.match(html, /s\.src = 'collab\/assets\/app\.js'/, 'relative to <base>, so /dsh/collab loads /dsh/collab/assets/app.js');
    assert.doesNotMatch(html, /<textarea id="input"/, 'not the old page');
    // Prefix rule: '' direct, '/dsh' through the panel proxy.
    const rule = /var root = \(location\.pathname\.match\((.+?)\) \|\| \['', ''\]\)\[1\];/.exec(html);
    assert.ok(rule, 'the shell computes the prefix');
    const root = pathname => (pathname.match(eval(rule[1])) || ['', ''])[1];
    assert.equal(root('/collab'), '');
    assert.equal(root('/dsh/collab'), '/dsh');
    assert.equal(root('/dsh/collab/'), '/dsh');
    const remoteRule = /var remote = location\.pathname\.match\((.+?)\);/.exec(html);
    assert.ok(remoteRule, 'the shell spots another computer\'s page');
    const id = '0123abcd-0000-4000-8000-000000000000';
    assert.equal(`/collab/remote/${id}/`.match(eval(remoteRule[1]))[1], `/collab/remote/${id}`);
    assert.equal(`/dsh/collab/remote/${id}`.match(eval(remoteRule[1]))[1], `/dsh/collab/remote/${id}`);
    assert.equal('/collab'.match(eval(remoteRule[1])), null);
    assert.equal((await fetch(at('/collab/'), owner)).status, 200, 'a trailing slash is the same page');

    for (const [name, type] of [['app.js', /^text\/javascript/], ['style.css', /^text\/css/]]) {
      const res = await fetch(at(`/collab/assets/${name}`), owner);
      if (existsSync(new URL(name, LIB))) {
        assert.equal(res.status, 200, name);
        assert.match(res.headers.get('content-type'), type);
        assert.equal(await res.text(), readFileSync(new URL(name, LIB), 'utf8'), `${name} is the built file`);
      } else {
        assert.equal(res.status, 404, `${name} not built yet`);
      }
    }

    const stranger = await fetch(at('/collab'), { headers: { origin: 'https://evil.example' } });
    assert.equal(stranger.status, 401);
    assert.equal((await fetch(at('/collab/assets/app.js'), { headers: { origin: 'https://evil.example' } })).status, 401);
  } finally {
    const exited = new Promise(r => child.once('exit', r));
    child.kill('SIGTERM');
    await Promise.race([exited, new Promise(r => setTimeout(r, 5000))]); // 抄 standalone.test.mjs 的 5 秒退出等待
  }
});
