// #2366 (user 12-05「我本机有 dshcli 结果还是显示安装 点了安装就报错」「点安装 dsh cli 显示安装失败 cli must be claude codex ant
// gemini」): the plugin ran its `bothouse setup …` on the first bothouse on PATH, an older one without `setup supported`,
// so the supported list stayed empty: DSH CLI was never seen installed and its 安装 was refused. The bridge that starts
// the page now names itself (BOTHOUSE_BIN) and the plugin uses that one first.
import test from 'node:test';
import assert from 'node:assert/strict';
import { bridgeBinary } from './bridge.mjs';

test('#2366 BOTHOUSE_BIN (the bridge that started the page) wins over an older bothouse on PATH', () => {
  const have = new Set(['/old/bin/bothouse', '/Apps/Bothouse.app/Contents/MacOS/bh-dev']);
  const exists = p => have.has(p);
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h', BOTHOUSE_BIN: '/Apps/Bothouse.app/Contents/MacOS/bh-dev' }, 'darwin', exists), '/Apps/Bothouse.app/Contents/MacOS/bh-dev');
  // no BOTHOUSE_BIN, or one that is gone: PATH as before
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h' }, 'darwin', exists), '/old/bin/bothouse');
  assert.equal(bridgeBinary({ PATH: '/old/bin', HOME: '/h', BOTHOUSE_BIN: '/gone/bothouse' }, 'darwin', exists), '/old/bin/bothouse');
});
