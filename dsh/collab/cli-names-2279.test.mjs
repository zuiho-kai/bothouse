// #2279 (user 12-03「应该是codex cli和antigravity cli吧 写清楚」): CLI members carry the products' own names,
// and Antigravity CLI (command `agy`, bridge agent_type antigravity) is detected, seeded, applied and logged in.
import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { CLIS, CLI_NAMES, Roster } from './roster.mjs';
import { detectClis, CLI_BINS } from './clis.mjs';
import { AGENT_TYPES, memberRole } from './bridge.mjs';
import { CliLogin } from './cli-login.mjs';

function roster() {
  const store = new Store(':memory:'); store.ensureRoom(1, 'general');
  const hub = new Hub(store, { warn() {}, info() {} });
  const r = new Roster(hub, { putMember(m) { hub.setMember({ ...m, kind: 'dsh' }); }, dropMember(id) { hub.removeMember(id); } }, undefined);
  r.load([]);
  return { store, hub, r };
}

test('#2279 the CLI names are the products\' full names; Antigravity CLI is one of them', () => {
  assert.deepEqual(CLIS, ['claude', 'codex', 'antigravity', 'gemini']);
  assert.deepEqual(CLI_NAMES, { claude: 'Claude Code', codex: 'Codex CLI', antigravity: 'Antigravity CLI', gemini: 'Gemini CLI' });
});

test('#2279 Antigravity CLI is looked up as agy', async () => {
  assert.equal(CLI_BINS.antigravity, 'agy');
  const asked = [];
  const found = await detectClis(async name => { asked.push(name); return { agy: '/x/agy', codex: '/x/codex' }[name]; });
  assert.ok(asked.includes('agy') && !asked.includes('antigravity'));
  assert.deepEqual(found, [{ cli: 'codex', path: '/x/codex' }, { cli: 'antigravity', path: '/x/agy' }]);
});

test('#2279 first start seeds Claude Code, Codex CLI, Antigravity CLI under their full names; the apply runs antigravity', async () => {
  const { store, r } = roster();
  const added = await r.seedDefaults(join(mkdtempSync(join(tmpdir(), 'seed-')), 'd.json'),
    async () => [{ cli: 'antigravity' }, { cli: 'codex' }, { cli: 'claude' }], undefined, undefined, { dsh: false });
  assert.deepEqual(added, ['Claude Code', 'Codex CLI', 'Antigravity CLI']);
  const agy = store.members().find(m => m.cli === 'antigravity');
  assert.equal(agy.name, 'Antigravity CLI');
  assert.equal(AGENT_TYPES.antigravity, 'antigravity');
  assert.equal(memberRole({ id: agy.id, name: agy.name, cli: 'antigravity' }).agent_type, 'antigravity');
});

test('#2279 a spaced name is only a CLI product name (and its -N); a second Codex CLI is Codex CLI-2', async () => {
  const { r } = roster();
  assert.equal((await r.create({ name: 'Codex CLI', cli: 'codex', persona: '', nameCustomized: false })).name, 'Codex CLI');
  assert.equal((await r.create({ name: 'Codex CLI', cli: 'codex', persona: '', nameCustomized: false })).name, 'Codex CLI-2');
  await assert.rejects(r.create({ name: 'My Bot', cli: 'codex', persona: '' }), /without spaces/);
});

test('#2279 Antigravity CLI has no background login: a terminal opens with agy typed in, then the check is asked', async () => {
  let logged = false;
  const opened = [];
  const login = new CliLogin({
    check: () => ({ antigravity: logged ? 'logged_in' : 'not_logged_in' }),
    spawn: () => { const c = new EventEmitter(); c.kill = () => {}; return c; },
    platform: 'darwin', pollMs: 5,
    terminal: (cmd) => { opened.push(cmd); setTimeout(() => { logged = true; }, 20); return true; },
  });
  assert.equal(await login.start('antigravity'), 'logged_in');
  assert.deepEqual(opened, ['agy']);
});

test('#2279 a friend device may not re-check or log in this machine\'s CLIs', async () => {
  const { guestMay } = await import('./plugin.mjs');
  for (const p of ['/collab/api/clis/check', '/collab/api/clis/login']) assert.equal(guestMay('POST', p, () => false), false, p);
});
