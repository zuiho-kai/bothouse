// #2734 新手引导「谁来接话」: the collab side writes the mode through the bridge's /setup/gate/save, the same write as
// the setup wizard's step 4, and says what 判断模型 still waits for in the self-check's 还在准备 words.
import test from 'node:test';
import assert from 'node:assert/strict';
import { Bridge, gateNote } from './bridge.mjs';

function fakeBridge(gate, { start = { running: false, reason: 'python_downloading' }, jev } = {}) {
  const b = new Bridge({ dataDir: '/nonexistent', members: () => [], configFile: '/nonexistent/config.toml' });
  const calls = [];
  b.api = async (method, what, body) => {
    calls.push([method, what, body]);
    if (what.startsWith('setup/gate?')) return { ok: true, status: 200, data: { mode: 'smart', gate, jev, jev_hint: '不填时：被 @ 的角色照常回，判断不了该谁回的消息由主角色「A」回。', bots: [{ project: 'a' }, { project: 'b' }] } };
    if (what === 'setup/gate/save') return { ok: true, status: 200, data: { mode: body.mode, mode_current: body.mode, gate } };
    if (what === 'setup/gate/start') return { ok: true, status: 200, data: start };
    return undefined;
  };
  return { b, calls };
}

test('#2734 setGateMode writes the mode for every role through /setup/gate/save', async () => {
  const { b, calls } = fakeBridge({ running: true, status: 'running' }, { jev: { url: 'x', model: 'm', has_key: false } });
  const out = await b.setGateMode('addressed');
  assert.deepEqual(out, { mode: 'addressed', note: '', pending: false });
  const save = calls.find(c => c[1] === 'setup/gate/save');
  assert.deepEqual(save[2], { mode: 'addressed', bots: { a: true, b: true }, lang: 'zh' });
  assert.equal(calls.some(c => c[1] === 'setup/gate/start'), false);
});

test('#2734 判断模型 not up yet: starts the gate and says it is still preparing', async () => {
  const { b, calls } = fakeBridge({ running: false, status: 'starting' }, { jev: { url: 'x', model: 'm', has_key: false } });
  const out = await b.setGateMode('smart');
  assert.ok(calls.some(c => c[1] === 'setup/gate/start'));
  assert.equal(out.mode, 'smart');
  assert.equal(out.pending, true);
  assert.equal(out.note, '判断模型还在准备：正在下载它要用的 Python，下好后会自动启动');
});

test('#2734 gateNote: running with a model says nothing; no model says so; a missing Python is 没起来', () => {
  assert.deepEqual(gateNote({ running: true }, '', { model: 'm' }), { note: '', pending: false });
  assert.match(gateNote({ running: true }, '', undefined, '不填时：…').note, /^还没填判断模型。不填时/);
  assert.deepEqual(gateNote({ running: false, status: 'python_missing' }, '', { model: 'm' }), { note: '判断模型没起来：本机缺 Python', pending: false });
});

test('#2734 a bad mode or an unreachable bridge is refused with a plain error', async () => {
  const { b } = fakeBridge({ running: true });
  await assert.rejects(b.setGateMode('loud'), /mode must be one of/);
  b.api = async () => undefined;
  await assert.rejects(b.setGateMode('off'), /没连上本机的 Bothouse/);
  await assert.rejects(b.gateMode(), /没连上本机的 Bothouse/);
});
