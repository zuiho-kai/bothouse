import test from "node:test";
import assert from "node:assert/strict";
import { Bridge } from "./bridge.mjs";

test('roleModel uses the same active model as the team page and falls back to the configured model', async () => {
  const roles = [
    { name: 'member', model: 'wrong-role' },
    { name: 'relay-role', source: 'dsh', model: 'stale-roster-value' },
    { name: 'relay-role', model: 'role-default', conversation_model: 'active-model' },
    { name: 'idle-role', model: 'configured-model' },
  ];
  const bridge = { api: async (method, path) => {
    assert.deepEqual([method, path], ['GET', 'roles']);
    return { ok: true, data: { roles } };
  } };
  assert.equal(await Bridge.prototype.roleModel.call(bridge, 'member', 'relay-role'), 'active-model');
  assert.equal(await Bridge.prototype.roleModel.call(bridge, 'idle-role'), 'configured-model');
  assert.equal(await Bridge.prototype.roleModel.call(bridge, 'unknown'), null);
});

for (const balance of [{ amount: 12.34, currency: "USD" }, { amount: 0, currency: "CNY" }, undefined]) {
  test("roleQuota preserves balance " + JSON.stringify(balance), async () => {
    const quota = { kind: "api", ...(balance ? { balance } : {}) };
    const paths = [];
    const bridge = { api: async (method, path) => {
      paths.push(path);
      return { ok: true, data: path === "roles" ? { roles: [{ name: "a/b", quota: { kind: "api" } }] } : { quota } };
    } };
    assert.deepEqual(await Bridge.prototype.roleQuota.call(bridge, "a/b"), quota);
    assert.deepEqual(paths, ["roles", "roles/a%2Fb/balance"]);
  });
}

test("unavailable API balance is unknown; subscription retains windows", async () => {
  const bridge = { api: async (method, path) => path === "roles" ? { ok: true, data: { roles: [{ name: "api", quota: { kind: "api" } }] } } : { ok: false } };
  assert.deepEqual(await Bridge.prototype.roleQuota.call(bridge, "api"), { kind: "api" });
  const quota = { windows: [{ name: "5h", remaining_percent: 36 }] };
  bridge.api = async () => ({ ok: true, data: { roles: [{ name: "sub", quota }] } });
  assert.deepEqual(await Bridge.prototype.roleQuota.call(bridge, "sub"), quota);
});

test("roleQuota resolves mapped members before requesting their balance", async () => {
  const quota = { kind: "api", balance: { amount: 12.34, currency: "USD" } };
  const paths = [];
  const bridge = { api: async (method, path) => {
    paths.push(path);
    return { ok: true, data: path === "roles" ? { roles: [{ name: "mapped/role", quota: { kind: "api" } }] } : { quota } };
  } };
  assert.deepEqual(await Bridge.prototype.roleQuota.call(bridge, "member", "mapped/role"), quota);
  assert.deepEqual(paths, ["roles", "roles/mapped%2Frole/balance"]);
});
