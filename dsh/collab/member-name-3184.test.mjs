// #3184 (issue: 「同一种 CLI 可以加第二个成员：默认名重名时自动给一个不冲突的名字」): the automatic name must skip
// ids as well as names, since the clash check matches both and a renamed member keeps its old id.
import test from 'node:test';
import assert from 'node:assert/strict';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { Roster } from './roster.mjs';

function roster() {
  const store = new Store(':memory:'); store.ensureRoom(1, 'general');
  const hub = new Hub(store, { warn() {}, info() {} });
  const r = new Roster(hub, { putMember(m) { hub.setMember({ ...m, kind: 'dsh' }); }, dropMember(id) { hub.removeMember(id); } }, undefined);
  r.load([]);
  return r;
}

test('#3184 a second automatic Codex gets Codex-2', async () => {
  const r = roster();
  assert.equal((await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] })).name, 'Codex');
  assert.equal((await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] })).name, 'Codex-2');
});

test('#3184 after the first Codex is renamed, its id `codex` still blocks the name: the new one moves past it', async () => {
  const r = roster();
  const first = await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] });
  await r.update(first.id, { name: 'Coder', nameCustomized: true });
  const second = await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] });
  assert.notEqual(second.name.toLowerCase(), first.id);
  assert.match(second.name, /^Codex-\d+$/);
});

test('#3184 a name the person typed themselves still gets the clash error', async () => {
  const r = roster();
  await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] });
  await assert.rejects(r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: true, rooms: [1] }), err => err.code === 'conflict');
});
