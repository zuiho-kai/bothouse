import assert from "node:assert/strict";
import { createPrivateKey, generateKeyPairSync, sign } from "node:crypto";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { request } from "node:http";
import { test } from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import WebSocket from "ws";
import { createRelay } from "../src/server.mjs";

const vector = JSON.parse(readFileSync(new URL("./vectors.json", import.meta.url)));
const { encryptionKey } = vector.registration;
const records = vector.response.map(({ record }) => record);
const knownIdentity = createPrivateKey({
  key: Buffer.from("302e020100300506032b657004220420" + vector.identitySeedHex, "hex"),
  format: "der",
  type: "pkcs8",
});
const body = Buffer.concat([Buffer.from("payload-private"), Buffer.from([0x00, 0xff, 0x0a])]);

async function start(t, options) {
  const relay = createRelay({ desktop: true, forward: true, ...options });
  t.after(() => relay.close());
  relay.server.listen(0, "127.0.0.1");
  await once(relay.server, "listening");
  const origin = "http://127.0.0.1:" + relay.server.address().port;
  return {
    origin,
    endpoint: origin.replace("http:", "ws:") + "/v1/host",
    key: (id = vector.hostId) => origin + "/h/" + id + "/key",
    tunnel: (id = vector.hostId) => origin + "/h/" + id + "/t",
  };
}

async function frame(ws) {
  const [raw, binary] = await once(ws, "message");
  assert.equal(binary, false);
  return JSON.parse(raw);
}

async function register(endpoint, other = false) {
  const ws = new WebSocket(endpoint);
  const { challenge } = await frame(ws);
  const keys = other ? generateKeyPairSync("ed25519") : { privateKey: knownIdentity };
  const identityKey = other ? keys.publicKey.export({ format: "jwk" }).x : vector.registration.identityKey;
  const signed = (...fields) => sign(null, Buffer.from(fields.join("\n")), keys.privateKey).toString("base64url");
  const response = frame(ws);
  ws.send(JSON.stringify({
    type: "register",
    v: 1,
    identityKey,
    encryptionKey,
    keySignature: signed("bothouse-tunnel-v1/key", encryptionKey),
    challengeSignature: signed("bothouse-tunnel-v1/register", challenge, identityKey, encryptionKey),
  }));
  const ready = await response;
  assert.equal(ready.type, "ready");
  if (!other) assert.equal(ready.hostId, vector.hostId);
  return { ws, hostId: ready.hostId };
}

function post(url, options = {}) {
  return fetch(url, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body,
    ...options,
  });
}

function send(ws, value) {
  ws.send(JSON.stringify(value));
}

async function expectError(response, status, code) {
  const res = await response;
  assert.equal(res.status, status);
  assert.equal(res.headers.get("cache-control"), "no-store");
  assert.deepEqual(await res.json(), { code });
  return res;
}

test("desktop returns the signed keys even with forwarding disabled", { timeout: 4000 }, async (t) => {
  const relay = await start(t, { forward: false });
  await register(relay.endpoint);
  const res = await fetch(relay.key());
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("cache-control"), "no-store");
  const { v, identityKey, encryptionKey, keySignature } = vector.registration;
  assert.deepEqual(await res.json(), { v, identityKey, encryptionKey, keySignature });
  await expectError(post(relay.tunnel()), 404, "not_found");
});

test("desktop streams 100 records and forwards original request bytes without logging them", { timeout: 5000 }, async (t) => {
  const logs = [];
  const relay = await start(t, { log: (...args) => logs.push(args) });
  const { ws } = await register(relay.endpoint);
  const incoming = frame(ws);
  const visitor = post(relay.tunnel());
  const envelope = await incoming;
  assert.equal(Buffer.from(envelope.id, "base64url").length, 16);
  assert.deepEqual(envelope, { type: "request", id: envelope.id, payload: body.toString("base64url") });

  const chunks = Array.from({ length: 100 }, (_, seq) => ({ ...records[0], seq }));
  send(ws, { type: "chunk", id: envelope.id, record: chunks[0] });
  const res = await visitor;
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("content-type"), "application/x-ndjson");
  assert.equal(res.headers.get("cache-control"), "no-store, no-transform");
  assert.equal(res.headers.get("x-accel-buffering"), "no");
  const reader = res.body.getReader();
  let firstLine = "";
  while (!firstLine.endsWith("\n")) {
    const first = await reader.read();
    assert.equal(first.done, false);
    firstLine += Buffer.from(first.value).toString();
  }
  assert.equal(firstLine, JSON.stringify(chunks[0]) + "\n");

  const reading = (async () => {
    const portions = [];
    for (let part = await reader.read(); !part.done; part = await reader.read()) portions.push(part.value);
    return Buffer.concat(portions).toString();
  })();
  for (const record of chunks.slice(1)) {
    await delay(3);
    send(ws, { type: "chunk", id: envelope.id, record });
  }
  send(ws, { type: "done", id: envelope.id });
  assert.equal(await reading, chunks.slice(1).map((record) => JSON.stringify(record) + "\n").join(""));
  assert.ok(logs.some(([event]) => event === "forward"));
  assert.doesNotMatch(JSON.stringify(logs), /payload-private/);
  assert.ok(!JSON.stringify(logs).includes(envelope.payload));
});

test("desktop enforces routes, methods, media type and declared or streamed request size", { timeout: 5000 }, async (t) => {
  const relay = await start(t, { maxBody: 64 });
  await expectError(fetch(relay.key()), 503, "host_offline");
  await expectError(post(relay.tunnel()), 503, "host_offline");
  await expectError(fetch(relay.key("bad-id")), 404, "not_found");
  const wrongKeyMethod = await expectError(post(relay.key()), 405, "method_not_allowed");
  assert.equal(wrongKeyMethod.headers.get("allow"), "GET");
  const wrongTunnelMethod = await expectError(fetch(relay.tunnel()), 405, "method_not_allowed");
  assert.equal(wrongTunnelMethod.headers.get("allow"), "POST");
  await register(relay.endpoint);
  await expectError(post(relay.tunnel(), { headers: { "content-type": "text/plain" } }), 415, "unsupported_media_type");
  await expectError(post(relay.tunnel(), { body: Buffer.alloc(65) }), 413, "request_too_large");
  const upload = request(relay.tunnel(), { method: "POST", headers: { "content-type": "application/json" } });
  const response = once(upload, "response");
  upload.write(Buffer.alloc(40));
  upload.end(Buffer.alloc(25));
  const [res] = await response;
  assert.equal(res.statusCode, 413);
  assert.deepEqual(JSON.parse(Buffer.concat(await res.toArray())), { code: "request_too_large" });
});

test("desktop rejects excess HTTP requests with the remaining rate-limit time", { timeout: 4000 }, async (t) => {
  const relay = await start(t, { httpPerMinute: 1 });
  await expectError(fetch(relay.key()), 503, "host_offline");
  const res = await expectError(fetch(relay.key()), 429, "rate_limited");
  assert.ok(Number(res.headers.get("retry-after")) > 0 && Number(res.headers.get("retry-after")) <= 60);
});

test("desktop counts pending requests against per-host and relay-wide limits", { timeout: 5000 }, async (t) => {
  const relay = await start(t, { maxPerHost: 1, maxPending: 2 });
  const first = await register(relay.endpoint);
  const second = await register(relay.endpoint, true);
  const third = await register(relay.endpoint, true);
  const firstIncoming = frame(first.ws);
  const visitorA = post(relay.tunnel());
  const a = await firstIncoming;
  const concurrency = await expectError(post(relay.tunnel()), 429, "rate_limited");
  assert.equal(concurrency.headers.get("retry-after"), null);
  const secondIncoming = frame(second.ws);
  const visitorB = post(relay.tunnel(second.hostId));
  const b = await secondIncoming;
  await expectError(post(relay.tunnel(third.hostId)), 429, "rate_limited");

  send(first.ws, { type: "done", id: a.id });
  send(second.ws, { type: "done", id: b.id });
  await expectError(visitorA, 502, "host_error");
  await expectError(visitorB, 502, "host_error");
  const next = frame(first.ws);
  const visitorC = post(relay.tunnel());
  send(first.ws, { type: "done", id: (await next).id });
  await expectError(visitorC, 502, "host_error");
});

test("desktop cancels pending work when the visitor disconnects", { timeout: 4000 }, async (t) => {
  const relay = await start(t, { maxPerHost: 1 });
  const { ws } = await register(relay.endpoint);
  const controller = new AbortController();
  const incoming = frame(ws);
  const visitor = post(relay.tunnel(), { signal: controller.signal });
  const canceledVisitor = assert.rejects(visitor, { name: "AbortError" });
  const { id } = await incoming;
  const cancel = frame(ws);
  controller.abort();
  await canceledVisitor;
  assert.deepEqual(await cancel, { type: "cancel", id });
  const next = frame(ws);
  const followingVisitor = post(relay.tunnel());
  send(ws, { type: "done", id: (await next).id });
  await expectError(followingVisitor, 502, "host_error");
});

test("desktop applies the timeout only until the first response record", { timeout: 5000 }, async (t) => {
  const relay = await start(t, { firstRecordTimeoutMs: 250 });
  const { ws } = await register(relay.endpoint);
  const incoming = frame(ws);
  const visitor = post(relay.tunnel());
  const { id } = await incoming;
  const cancel = frame(ws);
  await expectError(visitor, 504, "host_timeout");
  assert.deepEqual(await cancel, { type: "cancel", id });

  const next = frame(ws);
  const followingVisitor = post(relay.tunnel());
  const nextId = (await next).id;
  send(ws, { type: "chunk", id: nextId, record: records[0] });
  const streaming = await followingVisitor;
  await delay(325);
  send(ws, { type: "done", id: nextId });
  assert.equal(await streaming.text(), JSON.stringify(records[0]) + "\n");
});

test("desktop ignores cross-host frames and reports abort and disconnect before streaming", { timeout: 5000 }, async (t) => {
  const relay = await start(t);
  const { ws } = await register(relay.endpoint);
  const other = await register(relay.endpoint, true);
  let incoming = frame(ws);
  const visitor = post(relay.tunnel());
  const { id } = await incoming;
  send(other.ws, { type: "done", id });
  const barrier = once(other.ws, "pong");
  other.ws.ping();
  await barrier;
  send(ws, { type: "abort", id, code: "invalid_envelope" });
  await expectError(visitor, 400, "invalid_envelope");

  incoming = frame(ws);
  const followingVisitor = post(relay.tunnel());
  const nextId = (await incoming).id;
  send(ws, { type: "abort", id: nextId, code: "host_error" });
  await expectError(followingVisitor, 502, "host_error");

  incoming = frame(ws);
  const offlineVisitor = post(relay.tunnel());
  await incoming;
  ws.close();
  await expectError(offlineVisitor, 503, "host_offline");
});

test("desktop aborts an already-started stream on host abort or disconnect", { timeout: 4000 }, async (t) => {
  const relay = await start(t);
  const { ws } = await register(relay.endpoint);
  for (const end of [(id) => send(ws, { type: "abort", id, code: "host_error" }), () => ws.close()]) {
    const incoming = frame(ws);
    const visitor = post(relay.tunnel());
    const { id } = await incoming;
    send(ws, { type: "chunk", id, record: records[0] });
    const res = await visitor;
    assert.equal(res.status, 200);
    const reading = assert.rejects(res.text());
    end(id);
    await reading;
  }
});

test("desktop cancels a response that exceeds the pending-response cap", { timeout: 4000 }, async (t) => {
  const relay = await start(t, { maxPendingResponseBytes: 160 });
  const { ws } = await register(relay.endpoint);
  const incoming = frame(ws);
  const visitor = post(relay.tunnel());
  const { id } = await incoming;
  send(ws, { type: "chunk", id, record: records[1] });
  const res = await visitor;
  assert.equal(res.status, 200);
  const cancel = frame(ws);
  const reading = assert.rejects(res.text());
  const oversizedRecord = { ...records[1], seq: 2, sealed: Buffer.alloc(256).toString("base64url") };
  send(ws, { type: "chunk", id, record: oversizedRecord });
  assert.deepEqual(await cancel, { type: "cancel", id });
  await reading;
});
