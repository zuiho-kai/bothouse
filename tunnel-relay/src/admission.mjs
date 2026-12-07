import { createHmac, randomBytes, timingSafeEqual } from "node:crypto";
import { DatabaseSync } from "node:sqlite";

function quotaExceeded(retryAfter) {
  return retryAfter === undefined ? { code: "quota_exceeded" } : { code: "quota_exceeded", retryAfter };
}

function secondsUntilNextMonth(now) {
  const reset = new Date(now);
  reset.setUTCMonth(reset.getUTCMonth() + 1, 1);
  reset.setUTCHours(0, 0, 0, 0);
  return Math.ceil((reset - now) / 1000);
}

export function createAdmission({
  databasePath,
  mode = "code",
  admissionCode = "",
  allowlist = [],
  maxNewHostsPerIpPerDay = 20,
  maxHosts = 1000,
  maxHostMonthlyBytes = 1024 ** 3,
  maxMonthlyBytes = 100 * 1024 ** 3,
  now = Date.now,
}) {
  if (mode !== "code" && mode !== "allowlist" && mode !== "open") {
    throw new Error("Invalid relay admission mode");
  }
  const limits = { maxNewHostsPerIpPerDay, maxHosts, maxHostMonthlyBytes, maxMonthlyBytes };
  for (const [name, limit] of Object.entries(limits)) {
    if (!Number.isSafeInteger(limit) || limit < 0) throw new Error(`Invalid ${name}`);
  }

  const allowedHosts = new Set(allowlist);
  const operatorCode = Buffer.from(admissionCode);
  const database = new DatabaseSync(databasePath);
  try {
    database.exec(`
      CREATE TABLE IF NOT EXISTS relay_metadata (
        name TEXT PRIMARY KEY,
        value BLOB NOT NULL
      ) STRICT;
      CREATE TABLE IF NOT EXISTS relay_hosts (
        host_id TEXT PRIMARY KEY,
        registered_at INTEGER NOT NULL
      ) STRICT;
      CREATE TABLE IF NOT EXISTS relay_blocks (
        host_id TEXT PRIMARY KEY
      ) STRICT;
      CREATE TABLE IF NOT EXISTS relay_daily_registrations (
        utc_day TEXT NOT NULL,
        ip_digest BLOB NOT NULL,
        registrations INTEGER NOT NULL,
        PRIMARY KEY (utc_day, ip_digest)
      ) STRICT;
      CREATE TABLE IF NOT EXISTS relay_host_usage (
        utc_month TEXT NOT NULL,
        host_id TEXT NOT NULL REFERENCES relay_hosts(host_id),
        bytes INTEGER NOT NULL,
        PRIMARY KEY (utc_month, host_id)
      ) STRICT;
      CREATE TABLE IF NOT EXISTS relay_monthly_usage (
        utc_month TEXT PRIMARY KEY,
        bytes INTEGER NOT NULL
      ) STRICT;
    `);

    database.prepare("INSERT OR IGNORE INTO relay_metadata (name, value) VALUES ('ip_salt', ?)").run(randomBytes(32));
    const ipSalt = database.prepare("SELECT value FROM relay_metadata WHERE name = 'ip_salt'").get().value;

    const knownHost = database.prepare("SELECT 1 FROM relay_hosts WHERE host_id = ?");
    const hostCount = database.prepare("SELECT COUNT(*) AS count FROM relay_hosts");
    const insertHost = database.prepare("INSERT INTO relay_hosts (host_id, registered_at) VALUES (?, ?)");
    const findBlock = database.prepare("SELECT 1 FROM relay_blocks WHERE host_id = ?");
    const block = database.prepare("INSERT OR IGNORE INTO relay_blocks (host_id) VALUES (?)");
    const unblock = database.prepare("DELETE FROM relay_blocks WHERE host_id = ?");
    const dailyRegistrations = database.prepare(`
      SELECT registrations FROM relay_daily_registrations WHERE utc_day = ? AND ip_digest = ?
    `);
    const addRegistration = database.prepare(`
      INSERT INTO relay_daily_registrations (utc_day, ip_digest, registrations) VALUES (?, ?, 1)
      ON CONFLICT (utc_day, ip_digest) DO UPDATE SET registrations = registrations + 1
    `);
    const hostUsage = database.prepare("SELECT bytes FROM relay_host_usage WHERE utc_month = ? AND host_id = ?");
    const relayUsage = database.prepare("SELECT bytes FROM relay_monthly_usage WHERE utc_month = ?");
    const addHostUsage = database.prepare(`
      INSERT INTO relay_host_usage (utc_month, host_id, bytes) VALUES (?, ?, ?)
      ON CONFLICT (utc_month, host_id) DO UPDATE SET bytes = bytes + excluded.bytes
    `);
    const addRelayUsage = database.prepare(`
      INSERT INTO relay_monthly_usage (utc_month, bytes) VALUES (?, ?)
      ON CONFLICT (utc_month) DO UPDATE SET bytes = bytes + excluded.bytes
    `);

    function transaction(run) {
      database.exec("BEGIN IMMEDIATE");
      try {
        const result = run();
        database.exec("COMMIT");
        return result;
      } catch (error) {
        if (database.isTransaction) database.exec("ROLLBACK");
        throw error;
      }
    }

    function isBlocked(hostId) {
      return findBlock.get(hostId) !== undefined;
    }

    function remainingBytes(month, hostId) {
      return {
        host: maxHostMonthlyBytes - (hostUsage.get(month, hostId)?.bytes ?? 0),
        relay: maxMonthlyBytes - (relayUsage.get(month)?.bytes ?? 0),
      };
    }

    return {
      register({ hostId, ip, admissionCode: presentedCode }) {
        return transaction(() => {
          if (isBlocked(hostId)) return { code: "host_blocked" };
          if (mode === "allowlist" && !allowedHosts.has(hostId)) return { code: "admission_denied" };

          const known = knownHost.get(hostId) !== undefined;
          if (mode === "code" && !known) {
            const provided = typeof presentedCode === "string" ? Buffer.from(presentedCode) : Buffer.alloc(0);
            if (!operatorCode.length || provided.length !== operatorCode.length || !timingSafeEqual(provided, operatorCode)) {
              return { code: "admission_denied" };
            }
          }

          if (!known && hostCount.get().count >= maxHosts) return quotaExceeded();
          if ((!known && !maxNewHostsPerIpPerDay) || !maxHostMonthlyBytes || !maxMonthlyBytes) return quotaExceeded();

          const current = new Date(now());
          const day = current.toISOString().slice(0, 10);
          const remaining = remainingBytes(day.slice(0, 7), hostId);
          if (remaining.host <= 0 || remaining.relay <= 0) return quotaExceeded(secondsUntilNextMonth(current));
          if (known) return null;

          const ipDigest = createHmac("sha256", ipSalt).update(ip).digest();
          const registrations = dailyRegistrations.get(day, ipDigest)?.registrations ?? 0;
          if (registrations >= maxNewHostsPerIpPerDay) {
            const reset = new Date(current);
            reset.setUTCHours(24, 0, 0, 0);
            return quotaExceeded(Math.ceil((reset - current) / 1000));
          }

          insertHost.run(hostId, current.getTime());
          addRegistration.run(day, ipDigest);
          return null;
        });
      },

      isBlocked,

      setBlocked(hostId, blocked) {
        if (blocked) block.run(hostId);
        else unblock.run(hostId);
      },

      charge(hostId, bytes) {
        if (!Number.isSafeInteger(bytes) || bytes < 0) throw new Error("Invalid relay byte charge");
        return transaction(() => {
          if (isBlocked(hostId)) return { code: "host_blocked" };
          if (bytes === 0) return null;
          if (bytes > maxHostMonthlyBytes || bytes > maxMonthlyBytes) return quotaExceeded();

          const current = new Date(now());
          const month = current.toISOString().slice(0, 7);
          const remaining = remainingBytes(month, hostId);
          if (bytes > remaining.host || bytes > remaining.relay) return quotaExceeded(secondsUntilNextMonth(current));

          addHostUsage.run(month, hostId, bytes);
          addRelayUsage.run(month, bytes);
          return null;
        });
      },

      close() {
        database.close();
      },
    };
  } catch (error) {
    database.close();
    throw error;
  }
}
