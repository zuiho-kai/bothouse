// #2230: one CLI, several logged-in accounts, switched in one click — Orca's account hot-swap
// (stablyai/orca docs/agents/codex-hot-swap.mdx, src/main/claude-accounts, src/main/codex-accounts):
//  - every account added here keeps its own login directory (Claude Code: CLAUDE_CONFIG_DIR, Codex: CODEX_HOME)
//    under <dataDir>/cli-accounts/<cli>/<id>/home, so adding one never logs another out;
//  - 「本机默认登录」 (Orca: System default) is the CLI's own login (~/.claude, ~/.codex), never rewritten;
//  - the rest of the default directory is shared into each account's (folders linked, a few files copied), so
//    skills, settings and conversation history are the same whichever account runs — a conversation started
//    under one account goes on under another;
//  - a switch logs nothing in again: the bridge starts the next turn of each conversation under the account
//    picked, a reply already running finishes first (bridge core/account_home.go).
import { spawn as nodeSpawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { copyFileSync, lstatSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';

const FILE = 'cli-accounts.json';

/**
 * The home folder the CLIs take, for the environment they run with (#2397): Node's os.homedir rule, which Claude
 * Code, Gemini CLI and DSH follow — %USERPROFILE% on Windows (HOME, which Git Bash sets, is not read there; checked
 * on winlocal: HOME pointed elsewhere, node still answered C:\Users\Administrator and `claude auth status` stayed
 * logged in), $HOME elsewhere. Codex is not one of them (ACCOUNT_CLIS.codex).
 */
export const userHome = (env = process.env, platform = process.platform) =>
  (platform === 'win32' ? env.USERPROFILE : env.HOME) || homedir();

/**
 * Per CLI: the variable that moves its login, its default directory, what of the default directory stays
 * private to each account (login and per-process state; Orca claude-profile-provisioning.ts
 * CLAUDE_RUNTIME_STATE_ENTRIES minus the history folders it shares, codex-managed-home-lifecycle.ts), and
 * which files are copied rather than linked (a CLI saves them by rename, which would break a link).
 */
export const ACCOUNT_CLIS = {
  claude: {
    label: 'Claude Code', agent: 'claudecode', var: 'CLAUDE_CONFIG_DIR',
    defaultDir: (env, found, platform) => env.CLAUDE_CONFIG_DIR || join(userHome(env, platform), '.claude'),
    private: new Set(['.credentials.json', '.claude.json', '.claude.json.backup', 'backups', 'cache', 'debug', 'logs',
      'statsig', 'telemetry', 'ide', 'sessions', 'daemon', 'local', 'stats-cache.json',
      'history.jsonl', 'policy-limits.json', 'remote-settings.json', 'mcp-needs-auth-cache.json', 'downloads', 'image-cache']),
  },
  // GEMINI_CLI_HOME stands for the home directory: the login is in <it>/.gemini (sub).
  gemini: {
    label: 'Gemini CLI', agent: 'gemini', var: 'GEMINI_CLI_HOME', sub: '.gemini',
    defaultDir: (env, found, platform) => env.GEMINI_CLI_HOME || userHome(env, platform),
    private: new Set(['oauth_creds.json', 'google_accounts.json', 'installation_id', 'user_id', 'mcp-oauth-tokens.json', 'antigravity-cli', 'users']),
  },
  // #2397: Codex's own directory is not always <%USERPROFILE%>/.codex: on Windows Codex takes the profile folder
  // Windows has on record, whatever the variable says (#2396). Where the bridge answers, CliAccounts passes the
  // directory it found the way Codex does (bridge internal/codexhome, `home` of GET /setup/clis) as found.
  codex: {
    label: 'Codex CLI', agent: 'codex', var: 'CODEX_HOME',
    defaultDir: (env, found, platform) => env.CODEX_HOME || found || join(userHome(env, platform), '.codex'),
    private: new Set(['auth.json', 'log', 'tmp', '.tmp', 'cache', 'history.jsonl', 'models_cache.json', 'version.json',
      'installation_id', 'shell_snapshots']),
  },
};

/** Keys of the default ~/.claude.json that are the user's own setup, not the login (Orca claude-profile-state.ts). */
const CLAUDE_SHARED_STATE = ['mcpServers', 'env', 'theme', 'autoUpdates', 'verbose', 'editorMode', 'autoCompactEnabled',
  'respectGitignore', 'bypassPermissionsModeAccepted', 'hasCompletedOnboarding'];

const isPrivate = (cli, name) => ACCOUNT_CLIS[cli].private.has(name) || name.startsWith('.') || /\.(sqlite|sqlite-wal|sqlite-shm|lock|pid)$/.test(name);

/**
 * Share the default directory into an account's: folders linked (a junction on Windows: no admin right
 * needed), files copied. What the account made itself (its login) is kept. Run again at each switch, so a
 * skill or setting added since reaches it too.
 */
export function shareDefault(cli, accountHome, env = process.env, platform = process.platform, found = undefined) {
  const sub = ACCOUNT_CLIS[cli].sub;
  const base = ACCOUNT_CLIS[cli].defaultDir(env, found, platform);
  const src = sub ? join(base, sub) : base;
  mkdirSync(accountHome, { recursive: true });
  if (sub) { mkdirSync(join(accountHome, sub), { recursive: true }); accountHome = join(accountHome, sub); }
  let names = [];
  try { names = readdirSync(src); } catch { return; }
  for (const name of names) {
    if (isPrivate(cli, name)) continue;
    const from = join(src, name);
    const to = join(accountHome, name);
    let st;
    try { st = statSync(from); } catch { continue; }
    let here;
    try { here = lstatSync(to); } catch { here = undefined; }
    if (st.isDirectory()) {
      if (here?.isSymbolicLink()) continue;
      // An empty folder the CLI made before the link (a first run): replaced by the link.
      if (here) { if (!here.isDirectory() || readdirSync(to).length) continue; rmSync(to, { recursive: true }); }
      try { symlinkSync(from, to, platform === 'win32' ? 'junction' : 'dir'); } catch {}
    } else if (st.isFile()) {
      if (here?.isSymbolicLink()) continue;
      try { copyFileSync(from, to); } catch {}
    }
  }
  if (cli === 'claude') {
    // The default login's user state sits beside ~/.claude (in it when CLAUDE_CONFIG_DIR is set).
    const stateFile = env.CLAUDE_CONFIG_DIR ? join(src, '.claude.json') : join(userHome(env, platform), '.claude.json');
    let from;
    try { from = JSON.parse(readFileSync(stateFile, 'utf8')); } catch { return; }
    const target = join(accountHome, '.claude.json');
    let mine = {};
    try { mine = JSON.parse(readFileSync(target, 'utf8')) ?? {}; } catch {}
    const next = { ...mine };
    for (const k of CLAUDE_SHARED_STATE) if (k in from) next[k] = from[k];
    if (JSON.stringify(next) !== JSON.stringify(mine)) writeFileSync(target, JSON.stringify(next, null, 2) + '\n', { mode: 0o600 });
  }
}

/** Run a CLI with a little output; resolves { code, out } (code null when it could not start). */
function runCli(spawn, platform, cmd, args, env, timeoutMs = 20_000) {
  return new Promise((resolve) => {
    let child;
    try { child = spawn(cmd, args, { stdio: ['ignore', 'pipe', 'pipe'], env, windowsHide: true, shell: platform === 'win32' }); }
    catch { resolve({ code: null, out: '' }); return; }
    let out = '';
    child.stdout?.on('data', d => { out += d; });
    child.stderr?.on('data', d => { out += d; });
    const timer = setTimeout(() => { try { child.kill(); } catch {} }, timeoutMs);
    timer.unref?.();
    child.on('error', () => { clearTimeout(timer); resolve({ code: null, out }); });
    child.on('close', code => { clearTimeout(timer); resolve({ code, out }); });
  });
}

/** The e-mail in a JWT's payload (Codex auth.json id_token). */
export function jwtEmail(token) {
  try {
    const p = JSON.parse(Buffer.from(String(token).split('.')[1], 'base64url').toString('utf8'));
    return p.email ?? p['https://api.openai.com/profile']?.email ?? '';
  } catch { return ''; }
}

export class CliAccounts {
  /**
   * @param opts.dataDir - the channel host's data dir (cli-accounts.json, the account directories).
   * @param opts.login - CliLogin: runs the CLI's own login (opens the browser's sign-in page).
   * @param opts.onChange - () => void: the list changed (the page is told).
   * @param opts.found - async (cli) => the CLI's default directory as the bridge found it (undefined: none).
   */
  constructor({ dataDir, login, env = process.env, spawn = nodeSpawn, platform = process.platform, logger, onChange, found } = {}) {
    Object.assign(this, { dataDir, login, env, spawn, platform, logger, onChange, found });
    this.file = join(dataDir, FILE);
    this.adding = new Map(); // cli → Promise of the add running
    this.data = this.#load();
  }

  #load() {
    let d = {};
    try { d = JSON.parse(readFileSync(this.file, 'utf8')) ?? {}; } catch {}
    for (const cli of Object.keys(ACCOUNT_CLIS)) {
      const c = d[cli] ?? {};
      d[cli] = { active: c.active ?? null, accounts: Array.isArray(c.accounts) ? c.accounts : [] };
      if (d[cli].active && !d[cli].accounts.some(a => a.id === d[cli].active)) d[cli].active = null;
    }
    return d;
  }

  #save() {
    mkdirSync(this.dataDir, { recursive: true });
    writeFileSync(this.file, JSON.stringify(this.data, null, 2) + '\n');
    this.onChange?.();
  }

  homeOf(cli, id) { return join(this.dataDir, 'cli-accounts', cli, id, 'home'); }

  /** The directory the CLI's members run with: the account picked, '' = the CLI's default login. */
  activeHome(cli) {
    const id = this.data[cli]?.active;
    return id ? this.homeOf(cli, id) : '';
  }

  /** For CliLogin.start: log in into the account picked (vars) and ask that account (check); {} = the default login. */
  loginHooks(cli) {
    const dir = ACCOUNT_CLIS[cli] && this.activeHome(cli);
    if (!dir) return {};
    return { vars: { [ACCOUNT_CLIS[cli].var]: dir }, check: () => this.#checkMap(cli, dir) };
  }

  async #checkMap(cli, dir) {
    return { [ACCOUNT_CLIS[cli].agent]: (await this.who(cli, dir)) ? 'logged_in' : 'not_logged_in' };
  }

  /** Is the CLI logged in in dir, and as whom: { email } or undefined. */
  async who(cli, dir) {
    const env = { ...this.env, [ACCOUNT_CLIS[cli].var]: dir };
    if (cli === 'claude') {
      const r = await runCli(this.spawn, this.platform, await this.login?.bin?.('claude') ?? 'claude', ['auth', 'status'], env);
      let st;
      try { st = JSON.parse(r.out.slice(r.out.indexOf('{'))); } catch { return undefined; }
      return st?.loggedIn ? { email: st.email ?? '', org: st.orgId ?? '' } : undefined;
    }
    if (cli === 'codex') {
      const r = await runCli(this.spawn, this.platform, await this.login?.bin?.('codex') ?? 'codex', ['login', 'status'], env);
      if (r.code !== 0) return undefined;
      let auth = {};
      try { auth = JSON.parse(readFileSync(join(dir, 'auth.json'), 'utf8')); } catch {}
      return { email: jwtEmail(auth?.tokens?.id_token), org: auth?.tokens?.account_id ?? '' };
    }
    if (cli === 'gemini') {
      // No status command: logged in with Google = its credentials file, the account in google_accounts.json.
      let creds;
      try { creds = JSON.parse(readFileSync(join(dir, '.gemini', 'oauth_creds.json'), 'utf8')); } catch { return undefined; }
      if (!creds?.refresh_token && !creds?.access_token) return undefined;
      let acct = {};
      try { acct = JSON.parse(readFileSync(join(dir, '.gemini', 'google_accounts.json'), 'utf8')); } catch {}
      return { email: acct?.active ?? '', org: '' };
    }
    return undefined;
  }

  /** What the page shows: per CLI, the accounts added, the one picked, an add running. */
  view(used = Object.keys(ACCOUNT_CLIS)) {
    return used.filter(cli => ACCOUNT_CLIS[cli]).map(cli => ({
      cli, label: ACCOUNT_CLIS[cli].label, active: this.data[cli].active, adding: this.adding.has(cli),
      accounts: this.data[cli].accounts.map(a => ({ id: a.id, email: a.email })),
    }));
  }

  /**
   * Add an account: a new directory, the CLI's own login run into it (the browser's sign-in page opens), the
   * account it logged in as saved. Not picked by itself (Orca: adding never switches). Resolves the account,
   * or throws why not (the same account added already, the login not finished).
   */
  add(cli) {
    if (!ACCOUNT_CLIS[cli]) return Promise.reject(new Error(`unknown CLI: ${cli}`));
    const going = this.adding.get(cli);
    if (going) return going;
    const p = this.#add(cli).finally(() => { this.adding.delete(cli); this.onChange?.(); });
    this.adding.set(cli, p);
    this.onChange?.();
    return p;
  }

  async #add(cli) {
    const id = randomBytes(4).toString('hex');
    const dir = this.homeOf(cli, id);
    shareDefault(cli, dir, this.env, this.platform, await this.#found(cli));
    const result = await this.login.start(cli, { vars: { [ACCOUNT_CLIS[cli].var]: dir }, check: () => this.#checkMap(cli, dir) });
    const me = result === 'logged_in' ? await this.who(cli, dir) : undefined;
    const drop = () => { try { rmSync(join(this.dataDir, 'cli-accounts', cli, id), { recursive: true, force: true }); } catch {} };
    if (!me) { drop(); throw new Error('登录没有完成'); }
    const same = this.data[cli].accounts.find(a => a.email && a.email.toLowerCase() === me.email.toLowerCase() && (!a.org || !me.org || a.org === me.org));
    if (same) { drop(); throw new Error(`${me.email} 已经加过了`); }
    const account = { id, email: me.email, org: me.org, added: new Date().toISOString() };
    this.data[cli].accounts.push(account);
    this.#save();
    this.logger?.info?.('conest-collab: %s account %s added', cli, me.email);
    return account;
  }

  async #found(cli) {
    return Promise.resolve().then(() => this.found?.(cli)).catch(() => undefined);
  }

  /** Pick the account the CLI's members run with (null = the default login). Resolves its directory. */
  async select(cli, id) {
    if (!ACCOUNT_CLIS[cli]) throw new Error(`unknown CLI: ${cli}`);
    if (id && !this.data[cli].accounts.some(a => a.id === id)) throw new Error('没有这个账号');
    const dir = id ? this.homeOf(cli, id) : '';
    if (dir) shareDefault(cli, dir, this.env, this.platform, await this.#found(cli));
    if (this.data[cli].active !== (id || null)) {
      this.data[cli].active = id || null;
      this.#save();
    }
    return dir;
  }
}
