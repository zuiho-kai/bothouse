import assert from "node:assert/strict";
import { createPrivateKey, sign } from "node:crypto";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { get } from "node:http";
import { test } from "node:test";
import WebSocket from "ws";
import { createRelay } from "../src/server.mjs";

const vector = JSON.parse(readFileSync(new URL("./vectors.json", import.meta.url)));
const identity = createPrivateKey({
  key: Buffer.from("302e020100300506032b657004220420" + vector.identitySeedHex, "hex"),
  format: "der",
  type: "pkcs8",
});
const expectedReady = { type: "ready", v: 1, hostId: vector.hostId };

async function start(t, options) {
  const relay = createRelay({ desktop: true, ...options });
  t.after(() => relay.close());
  relay.server.listen(0, "127.0.0.1");
  await once(relay.server, "listening");
  const origin = `http://127.0.0.1:${relay.server.address().port}`;
  return { relay, origin, endpoint: origin.replace("http:", "ws:") + "/v1/host" };
}

async function frame(ws) {
  const [raw, binary] = await once(ws, "message");
  assert.equal(binary, false);
  return JSON.parse(raw);
}

async function connect(endpoint, options) {
  const ws = new WebSocket(endpoint, options);
  const challenge = await frame(ws);
  assert.deepEqual(challenge, { type: "challenge", v: 1, challenge: challenge.challenge });
  assert.match(challenge.challenge, /^[A-Za-z0-9_-]{43}$/);
  assert.equal(Buffer.from(challenge.challenge, "base64url").length, 32);
  return { ws, challenge: challenge.challenge };
}

function registration(challenge) {
  const { identityKey, encryptionKey } = vector.registration;
  const message = ["bothouse-tunnel-v1/register", challenge, identityKey, encryptionKey].join("\n");
  const challengeSignature = sign(null, Buffer.from(message), identity).toString("base64url");
  return { ...vector.registration, challengeSignature };
}

async function register({ ws, challenge }) {
  const ready = frame(ws);
  ws.send(JSON.stringify(registration(challenge)));
  assert.deepEqual(await ready, expectedReady);
}

async function expectRejection(ws, code, send = () => {}) {
  const response = frame(ws);
  const closed = once(ws, "close");
  send();
  assert.deepEqual(await response, { type: "reject", code });
  assert.equal((await closed)[0], 1008);
}

async function upgradeError(endpoint, options) {
  const ws = new WebSocket(endpoint, options);
  const [, res] = await once(ws, "unexpected-response");
  const body = [];
  for await (const chunk of res) body.push(chunk);
  return {
    status: res.statusCode,
    cache: res.headers["cache-control"],
    retryAfter: res.headers["retry-after"],
    body: JSON.parse(Buffer.concat(body)),
  };
}

test("desktop health and invalid host upgrades match the wire contract", { timeout: 3000 }, async (t) => {
  const { origin, endpoint } = await start(t);
  const health = await fetch(origin + "/healthz");
  assert.equal(health.status, 200);
  assert.equal(await health.text(), "");
  const plain = await fetch(origin + "/v1/host");
  assert.equal(plain.status, 400);
  assert.deepEqual(await plain.json(), { code: "invalid_upgrade" });
  const [malformed] = await once(get(origin + "/v1/host", {
    headers: {
      Connection: "Upgrade",
      Upgrade: "websocket",
      "Sec-WebSocket-Version": "13",
      "Sec-WebSocket-Key": "invalid",
    },
  }), "response");
  assert.equal(malformed.statusCode, 400);
  assert.deepEqual(JSON.parse(Buffer.concat(await malformed.toArray())), { code: "invalid_upgrade" });
  for (const origin of ["https://example.test", ""]) {
    assert.deepEqual(await upgradeError(endpoint, { headers: { Origin: origin } }), {
      status: 403, cache: "no-store", retryAfter: undefined, body: { code: "origin_forbidden" },
    });
  }
});

test("desktop handshake rate limiting returns 429", { timeout: 3000 }, async (t) => {
  const { endpoint } = await start(t, { upgradesPerMinute: 1 });
  await connect(endpoint);
  const { status, cache, retryAfter, body } = await upgradeError(endpoint);
  assert.equal(status, 429);
  assert.equal(cache, "no-store");
  assert.ok(Number(retryAfter) >= 1 && Number(retryAfter) <= 60);
  assert.deepEqual(body, { code: "rate_limited" });
});

test("registration matches the accepted vector and stores the signed keys", { timeout: 3000 }, async (t) => {
  assert.deepEqual(registration(vector.challenge), vector.registration);
  const { relay, endpoint } = await start(t);
  await register(await connect(endpoint));
  const { identityKey, encryptionKey, keySignature } = vector.registration;
  assert.deepEqual(relay.hosts.get(vector.hostId).keys, { v: 1, identityKey, encryptionKey, keySignature });
});

test("registration rejects invalid signatures, noncanonical encoding, and duplicate fields", { timeout: 3000 }, async (t) => {
  const { endpoint, relay } = await start(t);
  const corrupt = [
    (reg) => JSON.stringify({ ...reg, challengeSignature: vector.registration.challengeSignature }),
    (reg) => JSON.stringify({ ...reg, keySignature: reg.challengeSignature }),
    (reg) => JSON.stringify({ ...reg, encryptionKey: reg.encryptionKey + "=" }),
    (reg) => '{"\\u0074ype":"other",' + JSON.stringify(reg).slice(1),
  ];
  for (const mutate of corrupt) {
    const { ws, challenge } = await connect(endpoint);
    await expectRejection(ws, "invalid_registration", () => ws.send(mutate(registration(challenge))));
  }
  assert.equal(relay.hosts.size, 0);
});

test("unsupported registration version and wrong configured admission code get distinct rejections", { timeout: 3000 }, async (t) => {
  const { endpoint, relay } = await start(t, { admissionCode: vector.registration.admissionCode });
  for (const [change, code] of [[{ v: 2 }, "unsupported_version"], [{ admissionCode: "wrong" }, "admission_denied"]]) {
    const { ws, challenge } = await connect(endpoint);
    await expectRejection(ws, code, () => ws.send(JSON.stringify({ ...registration(challenge), ...change })));
  }
  await register(await connect(endpoint));
  assert.equal(relay.hosts.size, 1);
});

test("an unauthenticated connection gets a timeout rejection", { timeout: 3000 }, async (t) => {
  const { endpoint, relay } = await start(t, { authTimeoutMs: 100 });
  const { ws } = await connect(endpoint);
  await expectRejection(ws, "registration_timeout");
  assert.equal(relay.hosts.size, 0);
});

test("a replacement closes the old socket without deleting the new registration", { timeout: 3000 }, async (t) => {
  const { endpoint, relay } = await start(t, { maxHosts: 1 });
  const first = await connect(endpoint);
  await register(first);
  const original = relay.hosts.get(vector.hostId);
  const firstClosed = once(first.ws, "close");
  const second = await connect(endpoint);
  assert.notEqual(first.challenge, second.challenge);
  await register(second);
  assert.equal((await firstClosed)[0], 1000);
  const replacement = relay.hosts.get(vector.hostId);
  assert.ok(replacement);
  assert.notEqual(replacement, original);
  assert.equal(replacement.ws.readyState, WebSocket.OPEN);
});

test("a ready host that misses a Pong is removed", { timeout: 3000 }, async (t) => {
  const { endpoint, relay } = await start(t, { heartbeatMs: 100 });
  const host = await connect(endpoint, { autoPong: false });
  await register(host);
  const serverClosed = once(relay.hosts.get(vector.hostId).ws, "close");
  await once(host.ws, "ping");
  await serverClosed;
  assert.equal(relay.hosts.has(vector.hostId), false);
});

test("duplicate registration and binary frames close a ready connection", { timeout: 3000 }, async (t) => {
  const { endpoint } = await start(t);
  for (const invalidFrame of [(challenge) => JSON.stringify(registration(challenge)), () => Buffer.from("binary")]) {
    const host = await connect(endpoint);
    await register(host);
    const closed = once(host.ws, "close");
    host.ws.send(invalidFrame(host.challenge));
    assert.equal((await closed)[0], 1008);
  }
});
