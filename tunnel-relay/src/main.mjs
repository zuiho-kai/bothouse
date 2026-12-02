// Start the relay from environment variables. Put it behind an HTTPS reverse
// proxy (Caddy, nginx, Cloudflare Tunnel); it speaks plain HTTP/WS itself.
import { createRelay } from "./server.mjs";

const num = (name, fallback) => (process.env[name] ? Number(process.env[name]) : fallback);
const desktop = process.env.RELAY_DESKTOP === "1";
const limit = (name, max = Number.MAX_SAFE_INTEGER) => {
  const value = num(name, undefined);
  if (value !== undefined && (!Number.isSafeInteger(value) || value < 1 || value > max)) {
    throw new Error(name + " must be a positive integer no greater than " + max);
  }
  return value;
};
const firstRecordSeconds = desktop ? limit("RELAY_FIRST_RECORD_TIMEOUT_SECONDS", 2147483) : undefined;
const relay = createRelay({
  maxHosts: num("RELAY_MAX_HOSTS", undefined),
  ...(desktop ? {
    maxBody: limit("RELAY_MAX_REQUEST_BYTES") ?? limit("RELAY_MAX_BODY"),
    httpPerMinute: limit("RELAY_REQUESTS_PER_IP_PER_MINUTE"),
    upgradesPerMinute: limit("RELAY_HANDSHAKES_PER_IP_PER_MINUTE"),
    maxPending: limit("RELAY_MAX_INFLIGHT"),
    maxPerHost: limit("RELAY_MAX_INFLIGHT_PER_HOST"),
    maxPendingResponseBytes: limit("RELAY_MAX_PENDING_RESPONSE_BYTES"),
    firstRecordTimeoutMs: firstRecordSeconds === undefined ? undefined : firstRecordSeconds * 1000,
  } : {
    maxBody: num("RELAY_MAX_BODY", undefined),
  }),
  admissionCode: process.env.RELAY_ADMISSION_CODE ?? "",
  desktop,
  trustProxy: process.env.RELAY_TRUST_PROXY === "1",
  forward: process.env.RELAY_FORWARD === "1",
  log: (event, fields) => console.log(JSON.stringify({ t: new Date().toISOString(), event, ...fields })),
});
const port = num("PORT", 4321);
const bind = process.env.RELAY_BIND ?? "127.0.0.1";
relay.server.listen(port, bind, () => console.log(`bothouse tunnel relay listening on ${bind}:${port}`));
let stopping = false;
for (const signal of ["SIGINT", "SIGTERM"])
  process.on(signal, () => {
    if (stopping) return;
    stopping = true;
    void relay.close().then(() => (process.exitCode = 0));
  });
