// #2282 (#2278 设计): the install's primary role follows the first member that can answer; a removed CLI is not added back.
import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { LeadState } from './lead-state.mjs';
import { nextAutoLead } from './plugin.mjs';

const hubOf = members => ({ members: new Map(members.map(m => [m.id, m])), routable: () => members.filter(m => m.kind !== 'human') });
const claude = { id: 'claude-code', name: 'Claude Code', cli: 'claude', login: '发消息叫它时会自动打开登录页' };
const codex = { id: 'codex-cli', name: 'Codex CLI', cli: 'codex' };

test('#2282 an auto primary role that needs login moves to the first member that can answer', () => {
  const ls = new LeadState(join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json'));
  ls.set('claude-code', 'Claude Code', { auto: true });
  assert.equal(nextAutoLead(hubOf([claude, codex]), ls)?.id, 'codex-cli');
});

test('#2282 the user\'s own pick stays even while it needs login', () => {
  const ls = new LeadState(join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json'));
  ls.set('claude-code', 'Claude Code');
  assert.equal(ls.auto(), false);
  assert.equal(nextAutoLead(hubOf([claude, codex]), ls), undefined);
});

test('#2282 a removed primary role (even the user\'s pick) hands over to the next usable member', () => {
  const ls = new LeadState(join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json'));
  ls.set('claude-code', 'Claude Code');
  assert.equal(nextAutoLead(hubOf([codex]), ls)?.id, 'codex-cli');
});

test('#2282 nobody can answer yet: the auto pick stays', () => {
  const ls = new LeadState(join(mkdtempSync(join(tmpdir(), 'lead-')), 'lead.json'));
  ls.set('claude-code', 'Claude Code', { auto: true });
  assert.equal(nextAutoLead(hubOf([claude, { ...codex, login: 'x' }]), ls), undefined);
});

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
