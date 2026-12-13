// #2751: a channel's work folders — one main folder plus extra folders, like a Codex project.
// The bridge runs the channel's members in the main folder and lets them also use the extras
// (cloudweb.mjs frames carry work_dir and add_dirs). This module checks a folder before it is
// bound, tells how freely the channel's members may change files, and lets the owner pick a
// folder: a native dialog on this computer, or a plain folder list for a phone.

import { execFile } from 'node:child_process';
import { readFileSync, readdirSync, realpathSync, statSync, existsSync } from 'node:fs';
import { homedir } from 'node:os';
import { basename, dirname, isAbsolute, join, parse, resolve, sep } from 'node:path';
import { AGENT_TYPES } from './bridge.mjs';
import { bridgeProjects } from './bridge-files.mjs';
import { CollabError } from './store.mjs';

/** Bridge permission mode (lower case) → how freely the member changes files. */
const MODE_LEVEL = {
  bypasspermissions: 'full', yolo: 'full', force: 'full', bypass: 'full', 'dangerously-skip-permissions': 'full',
  'danger-full-access': 'full', 'full-access': 'full',
  acceptedits: 'edit', 'auto-edit': 'edit', auto_edit: 'edit', autoedit: 'edit', 'full-auto': 'edit', auto: 'edit',
  plan: 'readonly', 'read-only': 'readonly', readonly: 'readonly',
  default: 'ask', suggest: 'ask', ask: 'ask', manual: 'ask', 'workspace-write': 'ask',
};
/** Most free first: a channel is as free as its freest member. */
const LEVEL_ORDER = ['full', 'edit', 'unknown', 'ask', 'readonly'];

/**
 * The mode a new role of this agent type gets when the config names none. Mirrors the bridge's
 * DefaultAgentYoloMode (bridge/core/setup_wizard.go): setup apply writes it into every new project.
 * @param {string} type - bridge agent type.
 */
export function defaultMode(type) {
  if (type === 'claudecode' || type === 'copilot') return 'bypassPermissions';
  if (type === 'cursor') return 'force';
  return 'yolo';
}

/** Bridge mode string → 'full' | 'edit' | 'ask' | 'readonly' | 'unknown'. */
export function modeLevel(mode) {
  return MODE_LEVEL[String(mode ?? '').trim().toLowerCase()] ?? 'unknown';
}

/** The bridge config's projects, or [] when it cannot be read. */
function readProjects(bridgeConfig) {
  try { return bridgeProjects(readFileSync(bridgeConfig, 'utf8')); } catch { return []; }
}

/** Weakest first: how much a bound folder holds a member back (bridge scope.FenceLevel). */
const FENCE_ORDER = ['off', 'remind', 'half', 'full'];
export const ACCESS_FENCES = FENCE_ORDER;

/**
 * How freely the channel's members may change files: each member's level and the channel's (its freest member's).
 * #2841: the level is the member's pick for this channel ?? the channel-wide pick ?? its own (bridge config). When the
 * bridge's access table is known, a pick shows the level and fence the bridge really applies for it.
 * @param {{ id: string, name: string, cli?: string, external?: boolean }[]} members - the channel's agent members.
 * @param {string} bridgeConfig - absolute path of the bridge config.toml.
 * @param {{ table?: Map<string, object>, choices?: { channel?: string, members: Map<string, string> } }} [opts]
 *   table: parseAccessTable(); choices: store.accessChoices(room).
 * @returns {{ level: string, choice: string | null, fence?: string, members: { id: string, name: string, mode: string, level: string,
 *   source: 'member' | 'channel' | 'config' | 'default', fence?: string, switchable: boolean }[] }}
 */
export function accessOf(members, bridgeConfig, { table, choices } = {}) {
  const projects = new Map(readProjects(bridgeConfig).map(p => [p.name, p]));
  const list = [];
  for (const m of members) {
    if (m.external) continue;
    const project = projects.get(m.id);
    const entry = table?.get(m.id);
    const type = project?.type || (m.cli ? (AGENT_TYPES[m.cli] ?? m.cli) : 'dsh');
    const switchable = entry?.levels !== undefined && entry.levels !== null && typeof entry.levels === 'object';
    const own = project?.mode || defaultMode(type);
    const ownSource = project?.mode ? 'config' : 'default';
    const pick = choices?.members.get(m.id);
    const picked = pick ?? choices?.channel;
    const applied = switchable && picked ? entry.levels[picked] : undefined;
    if (applied) {
      list.push({ id: m.id, name: m.name, mode: String(applied.mode ?? ''), level: applied.level ?? modeLevel(applied.mode),
        source: pick ? 'member' : 'channel', ...(applied.fence ? { fence: applied.fence } : {}), switchable });
      continue;
    }
    const mode = entry?.own?.mode || own;
    list.push({ id: m.id, name: m.name, mode, level: entry?.own?.level || modeLevel(mode), source: ownSource,
      ...(entry?.own?.fence ? { fence: entry.own.fence } : {}), switchable });
  }
  const level = LEVEL_ORDER.find(l => list.some(m => m.level === l)) ?? 'unknown';
  // The channel-wide pick shows as chosen only while no member was set apart from it.
  const apart = choices && [...choices.members.entries()].some(([id, l]) => l !== choices.channel && list.some(m => m.id === id));
  const choice = choices?.channel && !apart ? choices.channel : null;
  const fences = list.filter(m => m.level !== 'full' && m.fence).map(m => FENCE_ORDER.indexOf(m.fence)).filter(i => i >= 0);
  return { level, choice, ...(fences.length ? { fence: FENCE_ORDER[Math.min(...fences)] } : {}), members: list };
}

/** Real path when it resolves, else the resolved path; lower case where the file system ignores case. */
function canonical(path) {
  let out;
  try { out = realpathSync.native(path); } catch { out = resolve(path); }
  return process.platform === 'darwin' || process.platform === 'win32' ? out.toLowerCase() : out;
}

/** True when `path` is `dir` or inside it (both canonical). */
function within(path, dir) {
  return path === dir || path.startsWith(dir.endsWith(sep) ? dir : dir + sep);
}

/**
 * Folders that belong to members themselves (persona, rules, sessions): each project's work_dir in the
 * bridge config and the default role folder `<bridge data dir>/roles/<member id>`.
 * @returns {{ path: string, member: string }[]}
 */
export function memberDirs(members, bridgeConfig) {
  const names = new Map(members.map(m => [m.id, m.name]));
  const out = [];
  for (const p of readProjects(bridgeConfig)) if (p.workDir && isAbsolute(p.workDir)) out.push({ path: p.workDir, member: names.get(p.name) ?? p.name });
  const roles = join(dirname(bridgeConfig), 'roles');
  for (const m of members) out.push({ path: join(roles, m.id), member: m.name });
  return out;
}

/**
 * Throws a CollabError('invalid') in plain Chinese when `path` cannot be a channel folder: not absolute,
 * missing, not a folder, a member's own folder (or inside one), or the bothouse data folder (or inside it).
 * Parents of those (for example the home folder) are allowed.
 * @param {string} path
 * @param {{ members: { id: string, name: string }[], bridgeConfig: string }} ctx
 * @returns {string} the path as given, without a trailing separator.
 */
export function checkFolder(path, { members, bridgeConfig }) {
  if (typeof path !== 'string' || !path.trim()) throw new CollabError('invalid', '文件夹路径不能为空');
  let p = path.trim();
  if (!isAbsolute(p)) throw new CollabError('invalid', `「${p}」不是完整路径，请从电脑上选一个文件夹`);
  if (p.length > parse(p).root.length) p = p.replace(/[\\/]+$/, '');
  let st;
  try { st = statSync(p); } catch { throw new CollabError('invalid', `文件夹「${p}」不存在或打不开`); }
  if (!st.isDirectory()) throw new CollabError('invalid', `「${p}」是文件，不是文件夹`);
  const real = canonical(p);
  for (const d of memberDirs(members, bridgeConfig)) {
    if (within(real, canonical(d.path))) throw new CollabError('invalid', `这是成员 ${d.member} 自己的目录，里面放着它的人设和规则，不能当频道文件夹`);
  }
  const data = dirname(bridgeConfig);
  if (within(real, canonical(data))) throw new CollabError('invalid', `「${p}」是 bothouse 自己的数据目录，不能当频道文件夹`);
  return p;
}

let picking = false;

/** Runs a dialog command; resolves { code, stdout } (code 0 = chose), rejects only when the command is missing. */
function runDialog(file, args, env) {
  return new Promise((resolveRun, reject) => {
    execFile(file, args, { timeout: 10 * 60_000, windowsHide: false, env: env ?? process.env, encoding: 'utf8' }, (err, stdout, stderr) => {
      if (err?.code === 'ENOENT') { reject(err); return; }
      resolveRun({ code: err ? (typeof err.code === 'number' ? err.code : 1) : 0, stdout: String(stdout ?? ''), stderr: String(stderr ?? '') });
    });
  });
}

/**
 * Opens this computer's own "choose folder" dialog and waits for the owner.
 * @returns {Promise<{ path: string } | { cancelled: true }>}
 */
export async function pickFolder({ platform = process.platform, run = runDialog } = {}) {
  if (picking) throw new CollabError('conflict', '电脑上已经开着一个选文件夹的窗口，先在那边选完或取消');
  picking = true;
  try {
    let out;
    if (platform === 'darwin') {
      out = await run('osascript', ['-e', 'activate', '-e', 'POSIX path of (choose folder with prompt "选这个频道干活的文件夹")']);
    } else if (platform === 'win32') {
      const script = [
        '[Console]::OutputEncoding = [System.Text.Encoding]::UTF8',
        'Add-Type -AssemblyName System.Windows.Forms',
        '$owner = New-Object System.Windows.Forms.Form -Property @{ TopMost = $true; ShowInTaskbar = $false }',
        '$d = New-Object System.Windows.Forms.FolderBrowserDialog',
        "$d.Description = '选这个频道干活的文件夹'",
        '$d.ShowNewFolderButton = $true',
        "if ($d.ShowDialog($owner) -eq 'OK') { Write-Output $d.SelectedPath; exit 0 } else { exit 1 }",
      ].join('; ');
      out = await run('powershell.exe', ['-NoProfile', '-STA', '-ExecutionPolicy', 'Bypass', '-Command', script]);
    } else {
      out = await run('zenity', ['--file-selection', '--directory', '--title=选这个频道干活的文件夹']);
    }
    const path = out.stdout.trim().split(/\r?\n/).at(-1)?.trim() ?? '';
    if (out.code !== 0 || !path) return { cancelled: true };
    return { path: path.length > parse(path).root.length ? path.replace(/[\\/]+$/, '') : path };
  } catch (err) {
    if (err?.code === 'ENOENT') throw new CollabError('unsupported', '这台电脑打不开选文件夹的窗口，请用「浏览」一层层点进去');
    throw err;
  } finally {
    picking = false;
  }
}

/** Windows drive roots that exist (C:\, D:\…). */
function driveRoots() {
  const out = [];
  for (let c = 67; c <= 90; c++) { const root = `${String.fromCharCode(c)}:\\`; if (existsSync(root)) out.push({ name: root, path: root }); }
  return out;
}

/**
 * One level of folders under `path` (default: the home folder), for picking a folder from a phone.
 * Hidden folders (name starting with a dot) are left out. Files are never listed.
 * @returns {{ path: string, parent: string | null, home: string, dirs: { name: string, path: string }[], roots?: { name: string, path: string }[] }}
 */
export function listFolder(path, { platform = process.platform } = {}) {
  const home = homedir();
  const p = typeof path === 'string' && path.trim() ? path.trim() : home;
  if (!isAbsolute(p)) throw new CollabError('invalid', `「${p}」不是完整路径`);
  let entries;
  try { entries = readdirSync(p, { withFileTypes: true }); } catch { throw new CollabError('invalid', `文件夹「${p}」不存在或打不开`); }
  const dirs = [];
  for (const e of entries) {
    if (e.name.startsWith('.')) continue;
    const full = join(p, e.name);
    let dir = e.isDirectory();
    if (!dir && e.isSymbolicLink()) { try { dir = statSync(full).isDirectory(); } catch { dir = false; } }
    if (dir) dirs.push({ name: e.name, path: full });
  }
  dirs.sort((a, b) => a.name.localeCompare(b.name, 'zh'));
  const up = dirname(p);
  return { path: p, parent: up === p ? null : up, home, dirs: dirs.slice(0, 1000), ...(platform === 'win32' ? { roots: driveRoots() } : {}) };
}

/**
 * Folders channels already use, newest binding first is not tracked, so main folders first then extras;
 * each with the channels that use it. Folders that no longer exist are left out.
 * @param {{ room_id: number, name: string, path: string, main: boolean }[]} bound - store.boundFolders().
 */
export function recentFolders(bound) {
  const byPath = new Map();
  for (const b of [...bound.filter(b => b.main), ...bound.filter(b => !b.main)]) {
    const entry = byPath.get(b.path) ?? { path: b.path, name: basename(b.path) || b.path, rooms: [] };
    if (!entry.rooms.includes(b.name)) entry.rooms.push(b.name);
    byPath.set(b.path, entry);
  }
  return [...byPath.values()].filter(f => { try { return statSync(f.path).isDirectory(); } catch { return false; } });
}
