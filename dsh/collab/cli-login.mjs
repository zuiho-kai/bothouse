// #2228: a member's CLI is not logged in. Instead of telling the user which command to type, run the CLI's own
// login in the background: it opens the browser's sign-in page itself and ends once the user has signed in;
// then the caller asks the bridge's login check and sends the held messages again. Checked by hand on
// claude 2.1.332, codex 0.163, gemini 0.63 (all three start their sign-in page with no terminal attached).
import { spawn as nodeSpawn } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CHECK_POLL_MS } from './bridge.mjs';

/** The CLI's own login, run with no terminal. Gemini has no login subcommand: a one-shot run asks to sign in first. */
export const LOGIN_ARGS = { claude: ['auth', 'login'], codex: ['login'], gemini: ['-p', 'hi'] };
/** The same, as typed in a terminal (the fallback window). */
export const LOGIN_TYPED = { claude: 'claude auth login', codex: 'codex login', gemini: 'gemini' };
const AGENT = { claude: 'claudecode', codex: 'codex', gemini: 'gemini' };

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

/** Open a terminal window with the login command typed in (macOS Terminal, Windows cmd). false where there is none. */
export function openTerminal(command, { spawn = nodeSpawn, platform = process.platform, env = process.env } = {}) {
  let child;
  if (platform === 'darwin') {
    child = spawn('osascript', ['-e', `tell application "Terminal" to do script "${command}"`, '-e', 'tell application "Terminal" to activate'], { stdio: 'ignore', env });
  } else if (platform === 'win32') {
    child = spawn('cmd.exe', ['/d', '/c', `start "" cmd /k ${command}`], { stdio: 'ignore', env, windowsVerbatimArguments: true });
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
  constructor({ check, env = process.env, spawn = nodeSpawn, platform = process.platform, terminal = openTerminal, logger, pollMs = CHECK_POLL_MS } = {}) {
    Object.assign(this, { check, env, spawn, platform, terminal, logger, pollMs });
    this.running = new Map(); // cli → Promise<'logged_in' | 'failed'>
  }

  /**
   * Start the CLI's login (once per CLI; a call while one runs joins it). Resolves 'logged_in' once the check
   * says so (asked every pollMs and when the login ends; the login is then closed: Gemini's would go on to its
   * one-shot prompt). When the background login cannot start or ends without logging in, a terminal window with
   * the command is opened instead (hooks.onTerminal) and the check keeps being asked; 'failed' when there is
   * no terminal to open either.
   */
  start(cli, hooks = {}) {
    const going = this.running.get(cli);
    if (going) return going;
    const p = this.#run(cli, hooks).finally(() => this.running.delete(cli));
    this.running.set(cli, p);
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

  #loggedIn(cli) {
    return Promise.resolve().then(() => this.check()).catch(() => ({})).then(l => l?.[AGENT[cli]] === 'logged_in');
  }

  #run(cli, { onTerminal } = {}) {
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
      const ask = () => this.#loggedIn(cli).then(ok => { if (ok) finish('logged_in'); return ok; });
      const poll = setInterval(ask, this.pollMs);
      poll.unref?.();
      const fallBack = (why) => {
        if (fellBack || done) return;
        fellBack = true;
        this.logger?.warn?.('conest-collab: %s login in the background did not work (%s); opening a terminal', cli, why);
        if (this.terminal(LOGIN_TYPED[cli], { spawn: this.spawn, platform: this.platform, env: this.env })) onTerminal?.();
        else finish('failed');
      };
      if (cli === 'gemini') {
        try { geminiChooseGoogle(this.env.HOME || this.env.USERPROFILE); } catch {}
      }
      try {
        // Windows: the CLIs are npm .cmd shims, started through the shell (fixed arguments, nothing from the user).
        child = this.spawn(cli, LOGIN_ARGS[cli], { stdio: ['pipe', 'ignore', 'ignore'], env: this.env, windowsHide: true, shell: this.platform === 'win32' });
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
  }
}
