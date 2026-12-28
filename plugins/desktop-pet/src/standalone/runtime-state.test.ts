import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { test } from 'node:test';

import { writeStandaloneRuntime } from './runtime-state.ts';

test('launcher runtime capability is private and only its owning process removes it', () => {
  const home = mkdtempSync(join(tmpdir(), 'pet-runtime-'));
  try {
    const details = {
      port: 31380,
      token: 'test-only-capability',
      settingsUrl: 'http://127.0.0.1:31380/standalone-ai/#token=test-only-capability',
      pluginRoot: '/test/plugin',
    };
    const release = writeStandaloneRuntime(home, details);
    const file = join(home, 'dsh-pet', 'standalone-runtime.json');
    const state = JSON.parse(readFileSync(file, 'utf8'));
    const playerUrl = 'http://127.0.0.1:31381/live?pet=main';
    const closeLive = writeStandaloneRuntime(home, {
      port: 31381,
      playerUrl,
      token: 'live-only',
      pluginRoot: details.pluginRoot,
    });
    const live = join(home, 'dsh-pet', 'live-runtime.json');
    assert.equal(JSON.parse(readFileSync(live, 'utf8')).playerUrl, playerUrl);
    closeLive();
    assert.throws(() => readFileSync(live), /ENOENT/);
    assert.deepEqual(JSON.parse(readFileSync(file, 'utf8')), state);
    assert.equal(state.name, 'dsh-pet-standalone');
    assert.equal(state.pid, process.pid);
    assert.equal(state.token, details.token);
    assert.equal(state.pluginRoot, details.pluginRoot);
    assert.equal(typeof state.startedAt, 'string');
    writeFileSync(file, JSON.stringify({ ...state, pid: process.pid + 1000 }));
    release();
    assert.equal(JSON.parse(readFileSync(file, 'utf8')).pid, process.pid + 1000);
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
});

test('runtime cleanup is idempotent and removes its own manifest', () => {
  const home = mkdtempSync(join(tmpdir(), 'pet-runtime-'));
  try {
    const release = writeStandaloneRuntime(home, {
      port: 31380,
      token: 'test-only',
      settingsUrl: 'http://127.0.0.1:31380/standalone-ai/',
      pluginRoot: '/test/plugin',
    });
    release();
    release();
    assert.throws(() => readFileSync(join(home, 'dsh-pet', 'standalone-runtime.json')), /ENOENT/);
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
});
