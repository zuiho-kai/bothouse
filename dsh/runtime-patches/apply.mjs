import { createHash } from 'node:crypto';
import { constants, copyFileSync, readFileSync, realpathSync, renameSync, statSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const catalog = JSON.parse(readFileSync(new URL('manifest.json', import.meta.url), 'utf8'));

export function checkPackage(pkg, feature) {
  const { name, version } = JSON.parse(readFileSync(join(pkg, 'package.json'), 'utf8'));
  const rule = catalog[feature];
  if (name !== catalog.package || !rule.versions.includes(version)) {
    throw new Error(`Unsupported ${name}@${version} for ${feature}, expected ${catalog.package} ${rule.versions.join(', ')}`);
  }
  return { file: join(pkg, catalog.file), rule };
}

export function steer(pkg) {
  const { file, rule } = checkPackage(pkg, 'steer');
  const patch = readFileSync(new URL(rule.patch, import.meta.url), 'utf8').replaceAll('\r\n', '\n');
  if (createHash('sha256').update(patch).digest('hex') !== rule.patch_sha256) throw new Error('steer patch sha256 mismatch');
  const original = readFileSync(file, 'utf8');
  const installed = original.includes('"dsh/steer"');
  let result = original;
  for (const hunk of patch.split(/^@@ .*@@\n/m).slice(1)) {
    const lines = hunk.split('\n').filter(Boolean);
    const side = sign => lines.filter(line => line[0] !== sign).map(line => line.slice(1) + '\n').join('');
    const before = side('+'), after = side('-');
    const expected = installed ? after : before;
    if (result.split(expected).length !== 2) throw new Error('dsh-acp content mismatch or ambiguous context');
    result = result.replace(expected, () => after);
  }
  if (installed) return false;
  const backup = file + '.bak-presteer';
  try { copyFileSync(file, backup, constants.COPYFILE_EXCL); }
  catch (error) { if (error.code !== 'EEXIST' || readFileSync(backup, 'utf8') !== original) throw error; }
  const tmp = `${file}.${process.pid}.steer-tmp`;
  writeFileSync(tmp, result, { flag: 'wx', mode: statSync(file).mode });
  renameSync(tmp, file);
  return true;
}

// Compare real paths: install.sh calls this through its logical (possibly symlinked) dir, e.g. /tmp on macOS.
if (process.argv[1] && realpathSync(fileURLToPath(import.meta.url)) === realpathSync(resolve(process.argv[1]))) {
  try { console.log(steer(process.argv[2]) ? 'dsh-acp patched for steer' : 'dsh-acp steer already installed'); }
  catch (error) { console.warn(`Skipping steer (busy messages will queue): ${error.message}`); }
}
