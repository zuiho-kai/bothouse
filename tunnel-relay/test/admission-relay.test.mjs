import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { generateKeyPairSync, randomUUID, sign } from "node:crypto";
import { once } from "node:events";
import { readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import WebSocket from "ws";
import { createAdmission } from "../src/admission.mjs";
import { createRelay } from "../src/server.mjs";

const vector = JSON.parse(readFileSync(new URL("./vectors.json", import.meta.url)));
const record = vector.response[0].record;
const line = JSON.stringify(record) + "\n";
const monthRetry = 31 * 24 * 60 * 60;

async function start(t, { policy, ...options } = {}) {
  const admission = createAdmission({
    databasePath: ":memory:",
    mode: "open",
    now: () => Date.UTC(2026, 11, 1),
    ...policy,
  });
  const relay = createRelay({ desktop: true, forward: true, admission, ...options });
  t.after(async () => {
    await relay.close();
    admission.close();
  });
  relay.server.listen(0, "127.0.0.1");
  await once(relay.server, "listening");
  const address = `127.0.0.1:${relay.server.address().port}`;
  return { admission, origin: `http://${address}`, endpoint: `ws://${address}/v1/host` };
}

async function frame(ws) {
  const [raw] = await once(ws, "message");
  return JSON.parse(raw);
}

function identity() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  return { identityKey: publicKey.export({ format: "jwk" }).x, privateKey };
}

async function register(endpoint, { keys = identity(), code, forwardedFor } = {}) {
  const ws = new WebSocket(endpoint, forwardedFor ? { headers: { "x-forwarded-for": forwardedFor } } : {});
  const { challenge } = await frame(ws);
  const { identityKey, privateKey } = keys;
  const { encryptionKey } = vector.registration;
  const signature = (...fields) => sign(null, Buffer.from(fields.join("\n")), privateKey).toString("base64url");
  const reply = frame(ws);
  ws.send(JSON.stringify({
    type: "register",
    v: 1,
    identityKey,
    encryptionKey,
    keySignature: signature("bothouse-tunnel-v1/key", encryptionKey),
    challengeSignature: signature("bothouse-tunnel-v1/register", challenge, identityKey, encryptionKey),
    admissionCode: code,
  }));
  return { ws, keys, reply: await reply };
}

const visit = (origin, id, body) => fetch(`${origin}/h/${id}/t`, {
  method: "POST",
  headers: { "content-type": "application/json" },
  body,
});

async function assertError(response, status, code, retryAfter) {
  assert.equal(response.status, status);
  assert.deepEqual(await response.json(), { code });
  if (retryAfter !== undefined) assert.equal(response.headers.get("retry-after"), String(retryAfter));
}

test("the relay admits an authenticated known identity without its initial operator code", { timeout: 5000 }, async (t) => {
  const { endpoint } = await start(t, { policy: { mode: "code", admissionCode: "operator-code" } });
  assert.deepEqual((await register(endpoint)).reply, { type: "reject", code: "admission_denied" });
  const first = await register(endpoint, { code: "operator-code" });
  assert.equal(first.reply.type, "ready");
  const replacement = await register(endpoint, { keys: first.keys });
  assert.deepEqual(replacement.reply, first.reply);
});

test("the admin CLI blocks an online host until it is unblocked", { timeout: 5000 }, async (t) => {
  const databasePath = join(tmpdir(), `relay-admin-live-${randomUUID()}.sqlite`);
  const { origin, endpoint } = await start(t, { heartbeatMs: 100, policy: { databasePath } });
  t.after(() => rmSync(databasePath, { force: true }));
  const script = fileURLToPath(new URL("../src/admin.mjs", import.meta.url));
  const run = promisify(execFile);
  const { ws, keys, reply } = await register(endpoint);
  assert.equal(reply.type, "ready");
  async function changeBlock(command, blocked) {
    const { stdout } = await run(process.execPath, [script, command, reply.hostId], {
      timeout: 4000,
      windowsHide: true,
      env: { ...process.env, RELAY_DB: databasePath },
    });
    assert.deepEqual(JSON.parse(stdout), { host_id: reply.hostId, blocked });
  }
  const closed = once(ws, "close");
  await changeBlock("block", true);
  await assertError(await fetch(`${origin}/h/${reply.hostId}/key`), 403, "host_blocked");
  await assertError(await visit(origin, reply.hostId, "{}"), 403, "host_blocked");
  const [closeCode, reason] = await closed;
  assert.equal(closeCode, 1008);
  assert.equal(reason.toString(), "host_blocked");
  assert.deepEqual((await register(endpoint, { keys })).reply, { type: "reject", code: "host_blocked" });

  await changeBlock("unblock", false);
  assert.deepEqual((await register(endpoint, { keys })).reply, reply);
});

test("the relay charges exact POST and streamed NDJSON bytes once", { timeout: 5000 }, async (t) => {
  const body = '{"label":"caf\u00e9"}';
  const { endpoint, origin } = await start(t, {
    policy: { maxHostMonthlyBytes: Buffer.byteLength(body) + Buffer.byteLength(line) },
  });
  const { ws, reply: { hostId } } = await register(endpoint);
  const request = frame(ws);
  const response = visit(origin, hostId, body);
  const { id, payload } = await request;
  assert.equal(Buffer.from(payload, "base64url").toString("utf8"), body);
  ws.send(JSON.stringify({ type: "chunk", id, record }));
  ws.send(JSON.stringify({ type: "done", id }));
  assert.equal(await (await response).text(), line);

  await assertError(await visit(origin, hostId, "{}"), 429, "quota_exceeded", monthRetry);
});

test("the relay cancels an open stream before writing a record over quota", { timeout: 5000 }, async (t) => {
  const body = "{}";
  const { endpoint, origin } = await start(t, {
    policy: { maxMonthlyBytes: Buffer.byteLength(body) + Buffer.byteLength(line) },
  });
  const { ws, reply: { hostId } } = await register(endpoint);
  const request = frame(ws);
  const response = visit(origin, hostId, body);
  const { id } = await request;
  ws.send(JSON.stringify({ type: "chunk", id, record }));
  const reader = (await response).body.getReader();
  assert.equal(Buffer.from((await reader.read()).value).toString("utf8"), line);

  const cancellation = frame(ws);
  ws.send(JSON.stringify({ type: "chunk", id, record: { ...record, seq: 1 } }));
  assert.deepEqual(await cancellation, { type: "cancel", id });
  await assert.rejects(reader.read());
});

test("only a configured proxy can supply the admission IP", { timeout: 5000 }, async (t) => {
  const policy = { maxNewHostsPerIpPerDay: 1 };
  const untrusted = await start(t, { policy });
  assert.equal((await register(untrusted.endpoint, { forwardedFor: "198.51.100.1" })).reply.type, "ready");
  assert.deepEqual((await register(untrusted.endpoint, { forwardedFor: "198.51.100.2" })).reply, {
    type: "reject", code: "quota_exceeded", retryAfter: 24 * 60 * 60,
  });

  const trusted = await start(t, { policy, trustedProxyIps: ["127.0.0.1"] });
  assert.equal((await register(trusted.endpoint, { forwardedFor: "198.51.100.1" })).reply.type, "ready");
  assert.equal((await register(trusted.endpoint, { forwardedFor: "198.51.100.2" })).reply.type, "ready");
});
