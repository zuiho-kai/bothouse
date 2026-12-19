// #3184: a second member of the same CLI gets a free automatic name even when an earlier one was renamed
// and still holds the plain id (codex), which the name check also refuses.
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

test('#3184 a new Codex skips a renamed member\'s id and is named Codex-2', async () => {
  const r = roster();
  const first = await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false });
  assert.equal(first.id, 'codex');
  await r.update('codex', { name: 'Coder', nameCustomized: true });
  const second = await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false });
  assert.equal(second.name, 'Codex-2');
});

test('#3184 a name the user typed is still refused when it equals another member\'s id', async () => {
  const r = roster();
  await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false });
  await r.update('codex', { name: 'Coder', nameCustomized: true });
  await assert.rejects(r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: true }), /已被 Coder 使用/);
});

test('#3184 a name the person typed themselves still gets the clash error', async () => {
  const r = roster();
  await r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: false, rooms: [1] });
  await assert.rejects(r.create({ name: 'Codex', cli: 'codex', persona: '', nameCustomized: true, rooms: [1] }), err => err.code === 'conflict');
});
