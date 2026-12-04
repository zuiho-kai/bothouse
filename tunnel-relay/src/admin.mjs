import { statSync } from "node:fs";
import { resolve } from "node:path";
import { openAdmissionAdmin } from "./admission.mjs";

const usage = "Usage: node tunnel-relay/src/admin.mjs --db <file> list | usage | block <hostId> | unblock <hostId>";

function run(args) {
  if (args.length === 1 && (args[0] === "--help" || args[0] === "-h")) {
    console.log(usage);
    return;
  }

  const [dbFlag, dbPath, command, hostId] = args;
  const readOnly = command === "list" || command === "usage";
  const changesBlock = command === "block" || command === "unblock";
  if (dbFlag !== "--db" || !dbPath || (!readOnly && !changesBlock) || args.length !== (readOnly ? 3 : 4)) {
    throw new Error(usage);
  }
  if (changesBlock && !/^[a-f0-9]{64}$/.test(hostId)) {
    throw new Error("hostId must be 64 lowercase hexadecimal characters");
  }

  const databasePath = resolve(dbPath);
  if (!statSync(databasePath).isFile()) throw new Error("Expected an existing relay database file");
  const admin = openAdmissionAdmin(databasePath, { readOnly });
  try {
    let result;
    if (command === "list") result = admin.listHosts();
    else if (command === "usage") result = admin.listUsage();
    else {
      const blocked = command === "block";
      admin.setBlocked(hostId, blocked);
      result = { host_id: hostId, blocked };
    }
    console.log(JSON.stringify(result, null, 2));
  } finally {
    admin.close();
  }
}

try {
  run(process.argv.slice(2));
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
