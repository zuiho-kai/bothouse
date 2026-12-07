import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

test("the one-command desktop relay demo streams its greeting and exits successfully", async () => {
  const demo = fileURLToPath(new URL("../scripts/demo.mjs", import.meta.url));
  const { stdout } = await promisify(execFile)(process.execPath, [demo], {
    timeout: 15_000,
    windowsHide: true,
  });
  const lines = stdout.trim().split(/\r?\n/);
  assert.deepEqual(lines.slice(-5), [
    "[demo] visitor received response record 0",
    "[demo] visitor received response record 1",
    "[demo] visitor received response record 2",
    "[demo] visitor got hello from host",
    "OK",
  ]);
});
