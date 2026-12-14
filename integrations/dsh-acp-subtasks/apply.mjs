import { readFile, writeFile, copyFile, access } from 'node:fs/promises';
import { resolve, dirname } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRequire } from 'node:module';
import { realpathSync } from 'node:fs';
import { checkPackage } from '../../dsh/runtime-patches/apply.mjs';

// Explicit installation only. Never edits a running DSH installation by itself.
export async function apply(target) {
  let pkg = resolve(target);
  try { await access(resolve(pkg, 'node_modules/@deepseek-ai/dsh-acp/package.json')); pkg = resolve(pkg, 'node_modules/@deepseek-ai/dsh-acp'); } catch {}
  const { file, rule } = checkPackage(pkg, 'subtasks');
  const original = await readFile(file, 'utf8');
  const marker = '// bothouse: native subagent lifecycle v1';
  const [hook] = rule.anchors;
  if (rule.anchors.some(anchor => original.split(anchor).length !== 2)) {
    throw new Error('ACP ownership/notification seam changed; no files modified');
  }
  if (original.includes(marker)) return false;
  const helper = resolve(dirname(fileURLToPath(import.meta.url)), 'lifecycle.mjs');
  // Under pnpm, ACP cannot import another package's private dependency by
  // name. Resolve scope through the native subagent package which owns it.
  const subagent = createRequire(resolve(pkg, 'package.json')).resolve('@deepseek-ai/dsh-subagent');
  const scope = createRequire(subagent).resolve('@deepseek-ai/dsh-scope');
  const updated = 'import { carrierKeyOf as bothouseCarrierKeyOf } from ' + JSON.stringify(pathToFileURL(scope).href) + ';\n' +
    'import { attachSubagentUpdates } from "./bothouse-subtasks.mjs";\n' +
    original.replace(hook, marker + '\n\tattachSubagentUpdates(ctx, { carrierKeyOf: bothouseCarrierKeyOf, ownedRecord, notify, agents: ctx.agents });\n' + hook);
  // Reuse an identical recovery copy after npm/pnpm replaces index.js.
  // Never overwrite a different upstream version's rollback target.
  const backup = file + '.before-bothouse-subtasks';
  try {
    const saved = await readFile(backup, 'utf8');
    if (saved !== original) {
      throw new Error('Existing bothouse subagent backup differs; review or move it manually before reinstalling');
    }
  } catch (error) {
    if (error?.code !== 'ENOENT') throw error;
    await writeFile(backup, original, { flag: 'wx' });
  }
  await copyFile(helper, resolve(pkg, 'lib/bothouse-subtasks.mjs'));
  await writeFile(file, updated);
  return true;
}

// Compare real paths: install.sh calls this through its logical (possibly symlinked) dir, e.g. /tmp on macOS.
if (process.argv[1] && realpathSync(fileURLToPath(import.meta.url)) === realpathSync(resolve(process.argv[1]))) {
  if (!process.argv[2]) throw new Error('Usage: node apply.mjs <dsh run dir or dsh-acp package dir>');
  console.log(await apply(process.argv[2]) ? 'Subagent lifecycle installed; takes effect on the next ACP process start.' : 'Already installed.');
}
