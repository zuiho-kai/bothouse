import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { createAdmission } from "../src/admission.mjs";

const run = promisify(execFile);
const script = fileURLToPath(new URL("../src/admin.mjs", import.meta.url));
const first = "a".repeat(64);
const second = "b".repeat(64);
const third = "c".repeat(64);
const ip = "192.0.2.10";

function databaseFile(t) {
  const file = join(tmpdir(), `relay-admin-${randomUUID()}.sqlite`);
  t.after(() => rmSync(file, { force: true }));
  return file;
}

function admin(file, ...args) {
  return run(process.execPath, [script, "--db", file, ...args], { timeout: 10_000, windowsHide: true });
}

test("list reports registration times and block status for registered hosts", async (t) => {
  const file = databaseFile(t);
  const registeredAt = "2026-11-28T18:30:00.000Z";
  const policy = createAdmission({ databasePath: file, mode: "open", now: () => Date.parse(registeredAt) });
  try {
    assert.equal(policy.register({ hostId: first, ip }), null);
    assert.equal(policy.register({ hostId: second, ip }), null);
    policy.setBlocked(second, true);
    policy.setBlocked(third, true);
  } finally {
    policy.close();
  }

  const { stdout } = await admin(file, "list");
  assert.deepEqual(JSON.parse(stdout), [
    { host_id: first, registered_at: registeredAt, blocked: false },
    { host_id: second, registered_at: registeredAt, blocked: true },
  ]);
});

test("usage reports bytes in the current UTC month for each registered host", async (t) => {
  const file = databaseFile(t);
  const current = new Date();
  let now = Date.UTC(current.getUTCFullYear(), current.getUTCMonth() - 1, 15);
  const policy = createAdmission({ databasePath: file, mode: "open", now: () => now });
  try {
    assert.equal(policy.register({ hostId: first, ip }), null);
    assert.equal(policy.register({ hostId: second, ip }), null);
    assert.equal(policy.charge(first, 500), null);
    assert.equal(policy.charge(second, 300), null);
    now = current.getTime();
    assert.equal(policy.charge(second, 12), null);
  } finally {
    policy.close();
  }

  const { stdout } = await admin(file, "usage");
  assert.deepEqual(JSON.parse(stdout), {
    utc_month: current.toISOString().slice(0, 7),
    hosts: [{ host_id: second, bytes: 12 }, { host_id: first, bytes: 0 }],
  });
});

test("RELAY_DB provides the path and --db overrides it", async (t) => {
  const configured = databaseFile(t);
  const override = databaseFile(t);
  const firstPolicy = createAdmission({ databasePath: configured, mode: "open" });
  const secondPolicy = createAdmission({ databasePath: override, mode: "open" });
  try {
    assert.equal(firstPolicy.register({ hostId: first, ip }), null);
    assert.equal(secondPolicy.register({ hostId: second, ip }), null);
  } finally {
    firstPolicy.close();
    secondPolicy.close();
  }

  const options = {
    timeout: 10_000, windowsHide: true, env: { ...process.env, RELAY_DB: configured },
  };
  const withEnv = await run(process.execPath, [script, "list"], options);
  assert.deepEqual(JSON.parse(withEnv.stdout).map(host => host.host_id), [first]);
  const withFlag = await run(process.execPath, [script, "--db", override, "list"], options);
  assert.deepEqual(JSON.parse(withFlag.stdout).map(host => host.host_id), [second]);
});

test("invalid arguments or a missing database fail without creating a file", async (t) => {
  const file = databaseFile(t);
  await assert.rejects(admin(file, "block", "bad-host-id"), { code: 1, stderr: /hostId/ });
  await assert.rejects(admin(file, "list", first), { code: 1, stderr: /Usage:/ });
  await assert.rejects(admin(file, "block", first), { code: 1, stderr: /ENOENT/ });
  assert.equal(existsSync(file), false);
});
