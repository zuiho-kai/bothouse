// GET /collab/api/clis: which local CLI agents this machine can run as members.
// Route registration lives in plugin.mjs and is wired separately.
import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, posix, win32 } from 'node:path';
import { CLIS } from './roster.mjs';

/**
 * Default lookup: `which <name>` → absolute path, or undefined when absent. Windows has no `which`:
 * `where.exe` lists every match (CRLF), including npm's extensionless sh shim next to the .cmd, so the
 * first one Windows can start (PATHEXT) is taken.
 */
export function which(name, platform = process.platform) {
  const win = platform === 'win32';
  return new Promise((resolve) => {
    execFile(win ? 'where.exe' : 'which', [name], (error, stdout) => {
      const lines = String(stdout ?? '').split(/\r?\n/).map(l => l.trim()).filter(Boolean);
      const exts = String(process.env.PATHEXT || '.COM;.EXE;.BAT;.CMD').toLowerCase().split(';').filter(Boolean);
      const path = win ? (lines.find(l => exts.some(e => l.toLowerCase().endsWith(e))) ?? lines[0]) : lines[0];
      resolve(error || !path ? inExtraDirs(name, platform) : path);
    });
  });
}

/**
 * #2348: the install dirs the bridge also looks in after PATH (bridge core/setup_detect.go extraBinDirs, same
 * list): a service's PATH often lacks them, and Antigravity's installer puts agy in ~/.local/bin, so a CLI just
 * installed from the page is found without restarting anything.
 */
export function extraBinDirs(platform = process.platform, env = process.env, home = homedir()) {
  if (platform === 'win32') {
    return [...(env.APPDATA ? [join(env.APPDATA, 'npm')] : []), join(home, '.local', 'bin'), join(home, '.bun', 'bin'), join(home, '.cargo', 'bin'), join(home, 'go', 'bin')];
  }
  return [join(home, '.local', 'bin'), '/opt/homebrew/bin', '/usr/local/bin', join(home, '.npm-global', 'bin'),
    join(home, '.bun', 'bin'), join(home, '.cargo', 'bin'), join(home, 'go', 'bin'), join(home, '.claude', 'local')];
}
export function inExtraDirs(name, platform = process.platform, exists = existsSync, dirs = extraBinDirs(platform)) {
  const names = platform === 'win32' ? ['.cmd', '.exe', ''].map(e => name + e) : [name];
  const { join } = platform === 'win32' ? win32 : posix;
  for (const d of dirs) for (const n of names) if (exists(join(d, n))) return join(d, n);
  return undefined;
}

/** The command each CLI is started as, where it is not the CLI's own id (bridge core/setup_detect.go: antigravity → agy). */
export const CLI_BINS = { antigravity: 'agy' };

/** Installed CLIs, in CLIS order: [{ cli, path }]. */
export async function detectClis(lookup = which) {
  const found = await Promise.all(CLIS.map(async cli => ({ cli, path: await lookup(CLI_BINS[cli] ?? cli) })));
  return found.filter(c => c.path);
}

/** HTTP handler for GET /collab/api/clis. */
export async function handler(req, res, lookup = which) {
  if (req.method !== 'GET') {
    res.writeHead(405, { 'content-type': 'application/json; charset=utf-8', allow: 'GET' });
    return res.end(JSON.stringify({ error: 'method not allowed' }));
  }
  const body = JSON.stringify(await detectClis(lookup));
  res.writeHead(200, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
  res.end(body);
}
