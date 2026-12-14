// #2228: a member's CLI is not logged in. Instead of telling the user which command to type, run the CLI's own
// login in the background: it opens the browser's sign-in page itself and ends once the user has signed in;
// then the caller asks the bridge's login check and sends the held messages again. Checked by hand on
// claude 2.1.332, codex 0.163, gemini 0.63 (all three start their sign-in page with no terminal attached).
import { spawn as nodeSpawn } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CHECK_POLL_MS } from './bridge.mjs';
import { userHome } from './cli-accounts.mjs';

/** The CLI's own login, run with no terminal. Gemini has no login subcommand: a one-shot run asks to sign in first. */
export const LOGIN_ARGS = { claude: ['auth', 'login'], codex: ['login'], gemini: ['-p', 'hi'] };
/** The same, as typed in a terminal (the fallback window). */
export const LOGIN_TYPED = { claude: 'claude auth login', codex: 'codex login', gemini: 'gemini', antigravity: 'agy' };
export const AGENT = { claude: 'claudecode', codex: 'codex', gemini: 'gemini', antigravity: 'antigravity' };

/**
 * Gemini CLI with no auth method chosen refuses to start ("Please set an Auth method"); signing in with Google
 * (oauth-personal, the CLI's own default choice in its picker) is set when none is, nothing else is touched.
 */
export function geminiChooseGoogle(home) {
  const dir = join(home, '.gemini');
  const file = join(dir, 'settings.json');
  let s = {};
  if (existsSync(file)) {
    try { s = JSON.parse(readFileSync(file, 'utf8')) ?? {}; } catch { return false; }
  }
  if (s.selectedAuthType || s.security?.auth?.selectedType) return false;
  s.security = { ...s.security, auth: { ...s.security?.auth, selectedType: 'oauth-personal' } };
  mkdirSync(dir, { recursive: true });
  writeFileSync(file, JSON.stringify(s, null, 2) + '\n');
  return true;
}

/**
 * The login command as typed in a terminal. #2230: an added account logs in into its own directory (vars:
 * CLAUDE_CONFIG_DIR / CODEX_HOME), set in front of the command since the window's shell does not inherit ours.
 */
export function typedLogin(cli, vars = {}, platform = process.platform, path) {
  const sets = Object.entries(vars).map(([k, v]) => platform === 'win32' ? `set "${k}=${v}" && ` : `${k}='${String(v).replace(/'/g, `'\\''`)}' `);
  // #2384: the CLI as the bridge detected it (full path), not whatever the new window's PATH finds first.
  let cmd = LOGIN_TYPED[cli];
  if (path) cmd = binQuote(path, platform) + cmd.slice(cmd.search(/\s|$/));
  return sets.join('') + cmd;
}

/** A path as one shell word: Windows cmd takes "double quotes", a POSIX shell 'single quotes'; no space, no quotes. */
export function binQuote(path, platform = process.platform) {
  if (!/[\s'"]/.test(path)) return path;
  return platform === 'win32' ? `"${path}"` : `'${path.replace(/'/g, `'\\''`)}'`;
}

const ANSI = /\x1b\[[0-9;?]*[A-Za-z]/g;
/** codex login --device-auth prints (with colour codes) the page and a one-time code like K8U0-E3ZF3. */
export function parseDeviceCode(text) {
  const t = String(text).replace(ANSI, '');
  const url = /https:\/\/[^\s]+/.exec(t)?.[0];
  const code = /\b[A-Z0-9]{4,}-[A-Z0-9]{4,}\b/.exec(t.slice(url ? t.indexOf(url) : 0))?.[0];
  return url && code ? { url, code } : undefined;
}

/** Open a terminal window with the login command typed in (macOS Terminal, Windows cmd). false where there is none. */
export function openTerminal(command, { spawn = nodeSpawn, platform = process.platform, env = process.env } = {}) {
  let child;
  if (platform === 'darwin') {
    const script = command.replace(/\\/g, '\\\\').replace(/"/g, '\\"');
    child = spawn('osascript', ['-e', `tell application "Terminal" to do script "${script}"`, '-e', 'tell application "Terminal" to activate'], { stdio: 'ignore', env });
  } else if (platform === 'win32') {
    child = spawn('cmd.exe', ['/d', '/c', `start "" cmd /k "${command}"`], { stdio: 'ignore', env, windowsVerbatimArguments: true });
  } else return false;
  child.on('error', () => {});
  child.unref?.();
  return true;
}

export class CliLogin {
  /**
   * @param opts.check - () => { claudecode: 'logged_in' | …, … } (Bridge.cliLogins, the bridge's own check).
   * @param opts.env - the environment the CLIs run in (HOME: where they keep the login).
   */
  // pollMs: how often the bridge's login check is asked while a login runs; 来源：沿用 bridge.mjs CHECK_POLL_MS。
  // locate: (cli) => the CLI's full path as the bridge's own detection found it (the one whose login it checks),
  // or undefined; then the bare name is run. #2384: a bare `codex` goes by the shell's PATH, which can find another
  // program first (on Windows the Codex desktop app's codex), and its login is not the one the check reads.
  constructor({ check, env = process.env, spawn = nodeSpawn, platform = process.platform, terminal = openTerminal, logger, pollMs = CHECK_POLL_MS, locate } = {}) {
    Object.assign(this, { check, env, spawn, platform, terminal, logger, pollMs, locate });
    this.running = new Map(); // cli → Promise<'logged_in' | 'failed'>
  }

  /** The CLI as the bridge detected it (what the login check reads), as one shell word; the bare name when none. */
  async bin(cli) {
    const path = await Promise.resolve().then(() => this.locate?.(cli)).catch(() => undefined);
    return path ? (this.platform === 'win32' && /\s/.test(path) ? `"${path}"` : path) : cli;
  }

  /**
   * Start the CLI's login (once per CLI; a call while one runs joins it). Resolves 'logged_in' once the check
   * says so (asked every pollMs and when the login ends; the login is then closed: Gemini's would go on to its
   * one-shot prompt). When the background login cannot start or ends without logging in, a terminal window with
   * the command is opened instead (hooks.onTerminal) and the check keeps being asked; 'failed' when there is
   * no terminal to open either.
   */
  start(cli, hooks = {}) {
    // #2230 hooks.vars: log in into an added account's own directory (CLAUDE_CONFIG_DIR / CODEX_HOME), with
    // hooks.check asking that account; one login per CLI and directory.
    const key = `${cli}\0${JSON.stringify(hooks.vars ?? {})}`;
    const going = this.running.get(key);
    if (going) return going;
    const p = this.#run(cli, hooks).finally(() => this.running.delete(key));
    this.running.set(key, p);
    return p;
  }

  // Windows: child is the cmd.exe the shell started; killing it leaves the CLI under it running (and codex
  // holding its callback port 1455, seen on winlocal #2228), so the whole tree goes.
  #stop(child) {
    if (child?.pid === undefined) return;
    try {
      if (this.platform === 'win32') this.spawn('taskkill', ['/pid', String(child.pid), '/T', '/F'], { stdio: 'ignore', windowsHide: true }).on('error', () => {});
      else child.kill();
    } catch {}
  }

  #loggedIn(cli, check = this.check) {
    return Promise.resolve().then(() => check()).catch(() => ({})).then(l => l?.[AGENT[cli]] === 'logged_in');
  }

  #run(cli, { onTerminal, onDeviceCode, onManual, vars, check } = {}) {
    const env = vars ? { ...this.env, ...vars } : this.env;
    return new Promise((resolve) => {
      let child;
      let done = false;
      let fellBack = false;
      const finish = (result) => {
        if (done) return;
        done = true;
        clearInterval(poll);
        this.#stop(child);
        resolve(result);
      };
      const ask = () => this.#loggedIn(cli, check).then(ok => { if (ok) finish('logged_in'); return ok; });
      const poll = setInterval(ask, this.pollMs);
      poll.unref?.();
      const located = Promise.resolve().then(() => this.locate?.(cli)).catch(() => undefined);
      // #2384: no window to open (no graphic terminal): codex shows its device-code page and code in the channel
      // (hooks.onDeviceCode); any other CLI gets the command to run by hand (hooks.onManual); the check goes on
      // being asked either way. No hook given: 'failed'.
      const noTerminal = async (path, bin) => {
        if (cli === 'codex' && onDeviceCode) {
          let text = '';
          let sent = false;
          const dev = this.spawn(bin, ['login', '--device-auth'], { stdio: ['ignore', 'pipe', 'pipe'], env, windowsHide: true, shell: this.platform === 'win32' });
          child = dev;
          const read = d => {
            text += d;
            const found = !sent && parseDeviceCode(text);
            if (found) { sent = true; onDeviceCode(found); }
          };
          dev.stdout?.on('data', read);
          dev.stderr?.on('data', read);
          dev.on('error', () => { if (!done) finish('failed'); });
          dev.on('exit', () => { if (!done) ask().then(ok => { if (!ok && !done) finish('failed'); }); });
          return;
        }
        if (onManual) { onManual(typedLogin(cli, vars, this.platform, path)); return; }
        finish('failed');
      };
      const fallBack = async (why) => {
        if (fellBack || done) return;
        fellBack = true;
        this.logger?.warn?.('conest-collab: %s login in the background did not work (%s); opening a terminal', cli, why);
        const path = await located;
        if (done) return;
        if (this.terminal(typedLogin(cli, vars, this.platform, path), { spawn: this.spawn, platform: this.platform, env })) onTerminal?.();
        else await noTerminal(path, path ? binQuote(path, this.platform) : cli).catch(() => finish('failed'));
      };
      // #2279: Antigravity CLI (agy) has no login to run in the background: its own window asks to sign in.
      if (!LOGIN_ARGS[cli]) { fallBack('no background login'); return; }
      if (cli === 'gemini') {
        try { geminiChooseGoogle(env.GEMINI_CLI_HOME || userHome(env, this.platform)); } catch {} // #2397: the home Gemini CLI reads
      }
      // #2396: Codex CLI and the Codex desktop app share one login (the same auth.json in Codex's own folder): a
      // login run while one is there replaces the desktop app's. Already logged in: nothing to run.
      Promise.all([located, this.#loggedIn(cli, check)]).then(([path, already]) => {
        if (done) return;
        if (already) { finish('logged_in'); return; }
        // Windows: the CLIs are npm .cmd shims, started through the shell (fixed arguments, nothing from the user);
        // the shell splits an unquoted path at its spaces.
        const win = this.platform === 'win32';
        const bin = path ? (win && /\s/.test(path) ? `"${path}"` : path) : cli;
        try {
          child = this.spawn(bin, LOGIN_ARGS[cli], { stdio: ['pipe', 'ignore', 'ignore'], env, windowsHide: true, shell: win });
        } catch (error) {
          fallBack(error?.message ?? error);
          return;
        }
        child.on('error', error => fallBack(error?.message ?? error));
        // Gemini asks "Opening authentication page in your browser. Do you want to continue? [Y/n]".
        child.stdin?.on('error', () => {});
        if (cli === 'gemini') child.stdin?.write('Y\n');
        // Ended: logged in (the check says so), or it gave up without (no browser…): the terminal instead.
        child.on('exit', (code) => { if (!done) ask().then(ok => { if (!ok) fallBack(`exit ${code}`); }); });
      });
    });
  }
}
