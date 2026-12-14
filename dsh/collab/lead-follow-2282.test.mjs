// #2282 (#2278 设计): a removed CLI is not added back.
import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { LeadState } from './lead-state.mjs';

test('#2282 a CLI member the user removed is listed so detection does not add it back', async () => {
  const { Store } = await import('./store.mjs');
  const { Hub } = await import('./hub.mjs');
  const { Roster } = await import('./roster.mjs');
  const store = new Store(':memory:'); const hub = new Hub(store, { warn() {}, info() {} });
  const roster = new Roster(hub, { putMember() {}, dropMember() {} }, { resolveModelInfo: async () => {} });
  const m = await roster.create({ name: 'Claude Code', cli: 'claude', persona: '' });
  await roster.create({ name: 'Codex CLI', cli: 'codex', persona: '' });
  assert.deepEqual([...roster.removedClis()], []);
  roster.remove(m.id);
  assert.deepEqual([...roster.removedClis()], ['claude']);
});

test('#2353 an install pick writes no "at" (the bridge reads "at" as a switch and briefs a handoff); the user\'s pick does', async () => {
  const { readFileSync } = await import('node:fs');
  const path = join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json');
  const ls = new LeadState(path);
  ls.set('claude-code', 'Claude Code', { auto: true });
  assert.deepEqual(JSON.parse(readFileSync(path, 'utf8')), { lead: 'claude-code', name: 'Claude Code', auto: true });
  ls.set('codex-cli', 'Codex CLI');
  const v = JSON.parse(readFileSync(path, 'utf8'));
  assert.equal(v.auto, undefined);
  assert.ok(v.at);
});

test('#2731 picked(): an install pick is not the user\'s pick; the guide\'s 选主 bot is', async () => {
  const path = join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json');
  const ls = new LeadState(path);
  assert.equal(ls.picked(), false);
  ls.set('codex-cli', 'Codex CLI', { auto: true });
  assert.equal(ls.picked(), false);
  ls.set('dsh-cli', 'DSH CLI');
  assert.equal(ls.picked(), true);
  assert.equal(ls.selected(), 'dsh-cli');
});
