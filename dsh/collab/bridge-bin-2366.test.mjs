// #2366 (user 12-05「我本机有 dshcli 结果还是显示安装 点了安装就报错」「点安装 dsh cli 显示安装失败 cli must be claude codex ant
// gemini」): the plugin ran its `bothouse setup …` on the first bothouse on PATH, an older one without `setup supported`,
// so the supported list stayed empty: DSH CLI was never seen installed and its 安装 was refused. The bridge that starts
// the page now names itself (BOTHOUSE_BIN) and the plugin uses that one first.
import test from 'node:test';
import assert from 'node:assert/strict';
import { bridgeBinary } from './bridge.mjs';

test('#2366 BOTHOUSE_BIN (the bridge that started the page) wins over an older bothouse on PATH', async () => {
  // PATH dirs are joined with the host's path.join (bridge.mjs), so the expected PATH hit is built the same way.
  const { join } = await import('node:path');
  const old = join('/old/bin', 'bothouse');
  const have = new Set([old, '/Apps/Bothouse.app/Contents/MacOS/bh-dev']);
  const exists = p => have.has(p);
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h', BOTHOUSE_BIN: '/Apps/Bothouse.app/Contents/MacOS/bh-dev' }, 'darwin', exists), '/Apps/Bothouse.app/Contents/MacOS/bh-dev');
  // no BOTHOUSE_BIN, or one that is gone: PATH as before
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h' }, 'darwin', exists), old);
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h', BOTHOUSE_BIN: '/gone/bothouse' }, 'darwin', exists), old);
});

// #2366 (user 12-05「点安装 dsh cli 显示安装失败 cli must be …」, Claude 安装「安装服务没有答复（HTTP 400）」 with an empty
// manual command): on Windows the plugin could not run a bothouse binary at all (EPERM inside a Codex sandbox; an older
// copy first on PATH), so the supported list stayed empty. Both lists now come from the running bridge over HTTP; no
// bothouse binary exists on PATH in this test.
test('#2366 supported list and local CLIs come from the running bridge, without a bothouse binary', async () => {
  const { createServer } = await import('node:http');
  const { mkdtempSync, writeFileSync } = await import('node:fs');
  const { tmpdir } = await import('node:os');
  const { join } = await import('node:path');
  const { Bridge } = await import('./bridge.mjs');
  const supported = [{ agent_type: 'claudecode', label: 'Claude Code', install: 'npm i -g @anthropic-ai/claude-code' }, { agent_type: 'dsh', label: 'DSH CLI', install: 'npm i -g @deepseek-ai/dsh@latest' }];
  const clis = [{ agent_type: 'dsh', login: true }];
  const srv = createServer((req, res) => {
    const send = d => { res.writeHead(200, { 'content-type': 'application/json' }); res.end(JSON.stringify({ ok: true, data: d })); };
    if (req.url === '/api/v1/setup/cli/supported') return send({ supported });
    if (req.url === '/api/v1/setup/clis') return send({ clis, supported });
    res.writeHead(404); res.end();
  });
  await new Promise(r => srv.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'bridge-2366-'));
  const configFile = join(dir, 'config.toml');
  writeFileSync(configFile, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${srv.address().port}\ntoken = "t"\n`);
  try {
    const b = new Bridge({ dataDir: dir, configFile, members: () => [], env: { PATH: dir, HOME: dir } });
    assert.deepEqual((await b.supportedClis()).map(c => c.agent_type), ['claudecode', 'dsh']);
    assert.deepEqual(await b.localClis(), clis);
    assert.deepEqual(await b.cliLogins(), { dsh: true });
  } finally { srv.close(); }
});
