// Exercise desktop registration, key lookup, and forwarding with mock records.
import assert from "node:assert/strict";
import { createHash, createPublicKey, generateKeyPairSync, randomBytes, sign, verify } from "node:crypto";
import { once } from "node:events";
import WebSocket from "ws";
import { createRelay } from "../src/server.mjs";

const step = (message) => console.log("[demo]", message);
const fingerprint = (key) => createHash("sha256").update(Buffer.from(key, "base64url")).digest("hex");
const keyProof = (key) => Buffer.from(`bothouse-tunnel-v1/key\n${key}`);
const send = (ws, frame) => ws.send(JSON.stringify(frame));

async function receive(ws, signal) {
  const [raw] = await once(ws, "message", { signal });
  const frame = JSON.parse(raw);
  if (frame.type === "reject") throw new Error(`Host registration rejected (${frame.code})`);
  return frame;
}

async function greetVisitor(ws, signal, firstRecordRead) {
  const request = await receive(ws, signal);
  assert.equal(request.type, "request");
  const { message } = JSON.parse(Buffer.from(request.payload, "base64url"));
  assert.equal(message, "hello");
  step("relay forwarded the request to the mock host");

  const responseId = randomBytes(16).toString("base64url");
  // Demo fixtures occupy the sealed field so the relay exercises the real frame shape.
  const chunk = (seq, demoText) => send(ws, {
    type: "chunk", id: request.id, record: {
      responseId, seq, sealed: Buffer.from(JSON.stringify({ demoText })).toString("base64url"),
    },
  });
  chunk(0, message);
  await firstRecordRead;
  chunk(1, " from host");
  chunk(2, null);
  send(ws, { type: "done", id: request.id });
}

async function readGreeting(response, onFirstRecord) {
  assert.equal(response.headers.get("content-type"), "application/x-ndjson");
  let buffer = "", responseId, seq = 0;
  const parts = [];
  for await (const bytes of response.body) {
    buffer += Buffer.from(bytes).toString("utf8");
    const lines = buffer.split("\n");
    buffer = lines.pop();
    for (const line of lines) {
      const record = JSON.parse(line);
      responseId ??= record.responseId;
      assert.equal(record.responseId, responseId);
      assert.equal(record.seq, seq++);
      const { demoText } = JSON.parse(Buffer.from(record.sealed, "base64url"));
      parts.push(demoText);
      step(`visitor received response record ${record.seq}`);
      if (record.seq === 0) onFirstRecord();
    }
  }
  assert.equal(buffer, "");
  assert.deepEqual(parts, ["hello", " from host", null]);
  step("visitor got hello from host");
}

let relay, host;
const lifecycle = new AbortController();
const signal = AbortSignal.any([lifecycle.signal, AbortSignal.timeout(10_000)]);
try {
  let origin;
  if (process.argv[2]) {
    const url = new URL(process.argv[2]);
    const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
    assert.ok(url.protocol === "https:" || (url.protocol === "http:" && loopback),
      "Use an HTTPS relay origin, or HTTP for loopback");
    assert.equal(url.href, url.origin + "/", "Provide only the relay origin");
    origin = url.origin;
  } else {
    relay = createRelay({ desktop: true, forward: true });
    relay.server.listen(0, "127.0.0.1");
    await once(relay.server, "listening", { signal });
    origin = `http://127.0.0.1:${relay.server.address().port}`;
  }
  step(`connecting to desktop relay at ${origin}`);
  const request = (path, options) => fetch(origin + path, { ...options, signal, redirect: "error" });
  const health = await request("/healthz");
  assert.equal(health.status, 200, "Relay health check failed");
  assert.equal(await health.text(), "", "Expected a desktop relay health response");

  const identity = generateKeyPairSync("ed25519");
  const identityKey = identity.publicKey.export({ format: "jwk" }).x;
  const encryptionKey = generateKeyPairSync("x25519").publicKey.export({ format: "jwk" }).x;
  host = new WebSocket(origin.replace(/^http/, "ws") + "/v1/host");
  host.on("error", (error) => lifecycle.abort(error));
  host.on("close", () => lifecycle.abort(new Error("Host WebSocket closed")));
  const { type, v, challenge } = await receive(host, signal);
  assert.equal(type, "challenge");
  assert.equal(v, 1);
  step("mock host received the relay challenge");
  const proof = (data) => sign(null, data, identity.privateKey).toString("base64url");
  const ready = receive(host, signal);
  send(host, {
    type: "register", v: 1, identityKey, encryptionKey,
    keySignature: proof(keyProof(encryptionKey)),
    challengeSignature: proof(Buffer.from(`bothouse-tunnel-v1/register\n${challenge}\n${identityKey}\n${encryptionKey}`)),
    admissionCode: relay ? undefined : process.env.RELAY_ADMISSION_CODE,
  });
  step("mock host signed the challenge and requested registration");
  const hostId = fingerprint(identityKey);
  assert.deepEqual(await ready, { type: "ready", v: 1, hostId });
  step("relay registered the mock host");

  const lookup = await request(`/h/${hostId}/key`);
  assert.equal(lookup.status, 200, "Host key lookup failed");
  const keys = await lookup.json();
  assert.equal(fingerprint(keys.identityKey), hostId, "Host fingerprint mismatch");
  const publicKey = createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x: keys.identityKey }, format: "jwk" });
  assert.ok(verify(null, keyProof(keys.encryptionKey), publicKey, Buffer.from(keys.keySignature, "base64url")),
    "Invalid host encryption-key signature");
  step("visitor verified the host's signed keys");

  const firstRecord = Promise.withResolvers();
  const visitor = (async () => {
    step("visitor POST hello");
    const response = await request(`/h/${hostId}/t`, {
      method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ message: "hello" }),
    });
    assert.equal(response.status, 200, `Forwarding failed with HTTP ${response.status}`);
    await readGreeting(response, firstRecord.resolve);
  })();
  await Promise.all([greetVisitor(host, signal, firstRecord.promise), visitor]);
  console.log("OK");
} catch (error) {
  console.error("[demo]", (signal.aborted ? signal.reason : error).message);
  process.exitCode = 1;
} finally {
  lifecycle.abort();
  host?.terminate();
  await relay?.close();
}
