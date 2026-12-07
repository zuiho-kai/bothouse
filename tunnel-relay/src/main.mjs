// Start the relay from environment variables. Put it behind an HTTPS reverse
// proxy (Caddy, nginx, Cloudflare Tunnel); it speaks plain HTTP/WS itself.
import { mkdirSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { createAdmission } from "./admission.mjs";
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
const list = (value = "") => value.split(",").map(entry => entry.trim()).filter(Boolean);
const admissionCode = process.env.RELAY_ADMISSION_CODE ?? "";
const maxHosts = desktop ? limit("RELAY_MAX_HOSTS") : num("RELAY_MAX_HOSTS", undefined);
let admission;
if (desktop) {
  const databasePath = process.env.RELAY_DB ?? join(homedir(), ".bothouse-tunnel-relay", "relay.sqlite");
  mkdirSync(dirname(databasePath), { recursive: true });
  admission = createAdmission({
    databasePath,
    mode: process.env.RELAY_ADMISSION,
    admissionCode,
    allowlist: list(process.env.RELAY_ALLOWLIST),
    maxHosts,
    maxNewHostsPerIpPerDay: limit("RELAY_NEW_HOSTS_PER_IP_PER_DAY"),
    maxHostMonthlyBytes: limit("RELAY_HOST_MONTHLY_BYTES"),
    maxMonthlyBytes: limit("RELAY_MONTHLY_BYTES"),
  });
}
const relay = createRelay({
  maxHosts,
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
  admission,
  admissionCode,
  desktop,
  trustProxy: process.env.RELAY_TRUST_PROXY === "1",
  trustedProxyIps: desktop ? list(process.env.RELAY_TRUSTED_PROXY_IPS) : [],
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
    void relay.close().then(() => {
      admission?.close();
      process.exitCode = 0;
    });
  });
