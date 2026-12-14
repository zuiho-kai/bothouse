import { strict as assert } from "node:assert";
import { randomUUID } from "node:crypto";
import { readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { createAdmission } from "../src/admission.mjs";

const hostId = (number) => number.toString(16).padStart(64, "0");
const ip = "203.0.113.27";
const code = "local-test-admission-code";
const denied = { code: "admission_denied" };
const blocked = { code: "host_blocked" };
const capped = { code: "quota_exceeded" };
const cappedUntilBoundary = { ...capped, retryAfter: 1 };

function admission(t, options = {}) {
  const policy = createAdmission({ databasePath: ":memory:", mode: "open", ...options });
  t.after(() => policy.close());
  return policy;
}

test("code mode requires an operator code on first registration", (t) => {
  const policy = admission(t, { mode: "code", admissionCode: code });
  const host = { hostId: hostId(1), ip };
  assert.deepEqual(policy.register(host), denied);
  assert.deepEqual(policy.register({ ...host, admissionCode: "incorrect-operator-code" }), denied);
  assert.equal(policy.register({ ...host, admissionCode: code }), null);
  assert.equal(policy.register(host), null);
  assert.deepEqual(policy.register({ ...host, hostId: hostId(2) }), denied);

  const unconfigured = admission(t, { mode: "code" });
  assert.deepEqual(unconfigured.register({ ...host, admissionCode: "" }), denied);
});

test("allowlist only admits listed host IDs", (t) => {
  const policy = admission(t, { mode: "allowlist", allowlist: [hostId(2)], admissionCode: code });
  assert.deepEqual(policy.register({ hostId: hostId(1), ip, admissionCode: code }), denied);
  assert.equal(policy.register({ hostId: hostId(2), ip }), null);
});

test("open mode allows hosts without a credential and honors operator blocks", (t) => {
  const policy = admission(t);
  const first = { hostId: hostId(1), ip };
  const second = { hostId: hostId(2), ip };
  assert.equal(policy.register(first), null);
  policy.setBlocked(first.hostId, true);
  policy.setBlocked(second.hostId, true);
  assert.equal(policy.isBlocked(first.hostId), true);
  assert.deepEqual(policy.register(first), blocked);
  assert.deepEqual(policy.charge(first.hostId, 2), blocked);
  assert.deepEqual(policy.register(second), blocked);

  policy.setBlocked(first.hostId, false);
  assert.equal(policy.isBlocked(first.hostId), false);
  assert.equal(policy.register(first), null);
  assert.equal(policy.charge(first.hostId, 2), null);
});

test("the 21st new host from one IP waits until the next UTC day", (t) => {
  let now = Date.parse("2026-11-17T23:59:59.375Z");
  const policy = admission(t, { now: () => now });
  for (let index = 1; index <= 20; index++) {
    assert.equal(policy.register({ hostId: hostId(index), ip }), null);
  }
  const next = { hostId: hostId(21), ip };
  assert.deepEqual(policy.register(next), cappedUntilBoundary);
  assert.equal(policy.register({ hostId: hostId(1), ip }), null);
  assert.equal(policy.register({ hostId: hostId(22), ip: "203.0.113.28" }), null);
  now = Date.parse("2026-11-18T00:00:00.000Z");
  assert.equal(policy.register(next), null);
});

test("the registry cap leaves known hosts able to reconnect", (t) => {
  const policy = admission(t, { maxHosts: 1 });
  const first = { hostId: hostId(1), ip };
  const second = { hostId: hostId(2), ip };
  policy.setBlocked(second.hostId, true);
  assert.equal(policy.register(first), null);
  policy.setBlocked(second.hostId, false);
  assert.deepEqual(policy.register(second), capped);
  assert.equal(policy.register(first), null);
});

test("host monthly charges are atomic and allow registration after UTC rollover", (t) => {
  let now = Date.parse("2026-12-31T23:59:59.375Z");
  const policy = admission(t, { maxHostMonthlyBytes: 10, now: () => now });
  const first = { hostId: hostId(1), ip };
  assert.equal(policy.register(first), null);
  assert.equal(policy.charge(first.hostId, 6), null);
  assert.deepEqual(policy.charge(first.hostId, 11), capped);
  assert.deepEqual(policy.charge(first.hostId, 5), cappedUntilBoundary);
  assert.equal(policy.charge(first.hostId, 4), null);
  assert.deepEqual(policy.charge(first.hostId, 1), cappedUntilBoundary);
  assert.deepEqual(policy.register(first), cappedUntilBoundary);
  assert.equal(policy.register({ hostId: hostId(2), ip }), null);

  now = Date.parse("2027-01-01T00:00:00.000Z");
  assert.equal(policy.register(first), null);
  assert.equal(policy.charge(first.hostId, 10), null);
});

test("relay monthly quotas count all hosts and leave both balances unchanged on rejection", (t) => {
  let now = Date.parse("2026-11-30T23:59:59.375Z");
  const policy = admission(t, {
    mode: "code", admissionCode: code, maxHostMonthlyBytes: 10, maxMonthlyBytes: 12, now: () => now,
  });
  const first = { hostId: hostId(1), ip, admissionCode: code };
  const second = { ...first, hostId: hostId(2) };
  const third = { ...first, hostId: hostId(3) };
  assert.equal(policy.register(first), null);
  assert.equal(policy.register(second), null);
  assert.equal(policy.charge(first.hostId, 8), null);
  assert.deepEqual(policy.charge(second.hostId, 7), cappedUntilBoundary);
  assert.equal(policy.charge(second.hostId, 4), null);
  assert.deepEqual(policy.charge(first.hostId, 1), cappedUntilBoundary);
  assert.deepEqual(policy.register(second), cappedUntilBoundary);
  assert.deepEqual(policy.register(third), cappedUntilBoundary);

  now = Date.parse("2026-12-01T00:00:00.000Z");
  assert.deepEqual(policy.register({ ...third, admissionCode: undefined }), denied);
  assert.equal(policy.register(third), null);
  assert.equal(policy.charge(third.hostId, 10), null);
});

test("daily registrations, host quota, and block state survive a restart without storing raw IPs or codes", (t) => {
  const databasePath = join(tmpdir(), `relay-admission-${randomUUID()}.sqlite`);
  t.after(() => rmSync(databasePath, { force: true }));
  const options = {
    databasePath, mode: "code", admissionCode: code, maxNewHostsPerIpPerDay: 1, maxHostMonthlyBytes: 10,
    now: () => Date.parse("2026-11-17T23:59:59.375Z"),
  };
  const first = { hostId: hostId(1), ip };
  const second = { hostId: hostId(2), ip };
  const initial = createAdmission(options);
  try {
    assert.equal(initial.register({ ...first, admissionCode: code }), null);
    assert.equal(initial.charge(first.hostId, 8), null);
    initial.setBlocked(second.hostId, true);
  } finally {
    initial.close();
  }

  const reopened = createAdmission(options);
  try {
    assert.equal(reopened.register(first), null);
    const quota = reopened.charge(first.hostId, 3);
    assert.equal(quota?.code, capped.code);
    assert.ok(quota.retryAfter > 0);
    assert.equal(reopened.charge(first.hostId, 2), null);
    assert.equal(reopened.isBlocked(second.hostId), true);
    assert.deepEqual(reopened.register(second), blocked);
    reopened.setBlocked(second.hostId, false);
    assert.deepEqual(reopened.register({ ...second, admissionCode: code }), cappedUntilBoundary);
  } finally {
    reopened.close();
  }

  const bytes = readFileSync(databasePath);
  assert.equal(bytes.includes(ip), false);
  assert.equal(bytes.includes(code), false);
});
