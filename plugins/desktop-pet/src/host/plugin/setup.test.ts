import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';

import { setDefaultLogger } from '../log-file.ts';
import { createHostSetup } from './setup.ts';

test('卸载宿主时等待已开始的文件日志写入', async () => {
  const home = mkdtempSync(join(tmpdir(), 'dsh-pet-host-log-'));
  const previous = process.env.DSH_HOME;
  process.env.DSH_HOME = home;
  const effects: Array<() => void | Promise<void>> = [];
  try {
    const { log } = createHostSetup({
      effect(setup) {
        const release = setup();
        if (release) effects.push(release);
      },
      provide() {},
    });
    log.info('收尾测试');
    let finished = false;
    const pending = log.flush().then(() => {
      finished = true;
    });
    try {
      for (const release of effects.reverse()) await release();
      assert.equal(finished, true, '宿主释放时日志仍在写盘');
      assert.ok(existsSync(log.file));
    } finally {
      await pending;
    }
  } finally {
    setDefaultLogger(null);
    if (previous === undefined) delete process.env.DSH_HOME;
    else process.env.DSH_HOME = previous;
    rmSync(home, { recursive: true, force: true });
  }
});
