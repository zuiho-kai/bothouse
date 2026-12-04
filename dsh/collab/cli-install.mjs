// #2348: the welcome page's 安装 for a CLI this machine does not have. Instead of a command to copy into a
// terminal, the plugin runs the CLI's own official install in the background and the page shows its progress;
// when it ends the page runs 重新检测 (which adds the new CLI as a member). A failed install keeps the command
// to type, so the user can still do it by hand.
// Install commands: Claude Code, Codex CLI and Gemini CLI are npm packages (the same ones the setup wizard
// lists, bridge/web/src/pages/Setup/SetupWizard.tsx); Antigravity CLI is a native binary installed by its own
// script (https://antigravity.google/cli/install.sh, which puts agy in ~/.local/bin) or winget on Windows.
import { spawn as nodeSpawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { posix, win32 } from 'node:path';

/** Path rules of the platform asked about, not of the machine running this (tests pass darwin on Windows CI). */
const pathOf = platform => (platform === 'win32' ? win32 : posix);
// 沿用已有配置：插件自己装 bothouse 用的同一个上限（bridge.mjs）。
import { INSTALL_TIMEOUT_MS } from './bridge.mjs';

export const NPM_PACKAGES = { claude: '@anthropic-ai/claude-code', codex: '@openai/codex', gemini: '@google/gemini-cli' };
export const AGY_INSTALL_SH = 'https://antigravity.google/cli/install.sh';
const AGY_WINGET = ['install', '-e', '--id', 'Google.AntigravityCLI', '--accept-source-agreements', '--accept-package-agreements'];

/** The install as typed in a terminal: what the page shows when the install in the background failed. */
export function typedInstall(cli, platform = process.platform, hint) {
  if (hint && !NPM_PACKAGES[cli] && cli !== 'antigravity') return hint;
  if (NPM_PACKAGES[cli]) return `npm i -g ${NPM_PACKAGES[cli]}`;
  if (cli === 'antigravity') return platform === 'win32' ? `winget ${AGY_WINGET.join(' ')}` : `curl -fsSL ${AGY_INSTALL_SH} | bash`;
  return undefined;
}

/** npm: on PATH, else next to the node running this plugin (npm ships with node). */
export function findNpm(env = process.env, platform = process.platform, exists = existsSync, execPath = process.execPath) {
  const win = platform === 'win32';
  const { delimiter, dirname, join } = pathOf(platform);
  const names = win ? ['npm.cmd', 'npm.exe'] : ['npm'];
  const dirs = [...String(env.PATH ?? env.Path ?? '').split(delimiter).filter(Boolean), dirname(execPath)];
  for (const dir of dirs) for (const n of names) if (exists(join(dir, n))) return join(dir, n);
  return undefined;
}

/**
 * What to run for the install: { cmd, args, env } or { error } when it cannot run here.
 * npm's own folder is put first on PATH, since npm starts with `#!/usr/bin/env node`.
 */
export function installCommand(cli, { env = process.env, platform = process.platform, npm = findNpm(env, platform), hint } = {}) {
  const win = platform === 'win32';
  // #2351: a CLI outside the four above installs as the bridge's own list says (core.SupportedCLIs install):
  // "npm i -g <packages>" runs through npm, "curl … | bash" through bash (not on Windows).
  const pkgs = NPM_PACKAGES[cli] ? [NPM_PACKAGES[cli]] : cli !== 'antigravity' && /^npm i -g /.test(hint ?? '') ? hint.slice('npm i -g '.length).split(/\s+/).filter(Boolean) : undefined;
  if (!pkgs && cli !== 'antigravity' && /\|\s*(ba)?sh\s*$/.test(hint ?? '')) {
    return win ? { error: '这个命令行没有 Windows 一键安装，请按官方说明安装' } : { cmd: '/bin/bash', args: ['-c', hint], env };
  }
  if (pkgs) {
    if (!npm) return { error: '这台电脑上没找到 npm（装 Node.js 时自带）' };
    const { delimiter, dirname } = pathOf(platform);
    const path = [dirname(npm), env.PATH ?? env.Path ?? ''].filter(Boolean).join(delimiter);
    const args = ['i', '-g', ...pkgs, '--no-fund', '--no-audit', '--loglevel=http'];
    // A .cmd cannot be spawned directly on Windows (EINVAL since node 18.20): through cmd.exe.
    return win
      ? { cmd: 'cmd.exe', args: ['/d', '/s', '/c', `"${npm}" ${args.join(' ')}`], env: { ...env, PATH: path }, verbatim: true }
      : { cmd: npm, args, env: { ...env, PATH: path } };
  }
  if (cli === 'antigravity') {
    return win ? { cmd: 'winget', args: AGY_WINGET, env } : { cmd: '/bin/bash', args: ['-c', `curl -fsSL ${AGY_INSTALL_SH} | bash`], env };
  }
  return { error: `${cli} 不能在这里安装` };
}

export class CliInstall {
  /**
   * @param opts.env - the environment the install runs in (the bridge's: HOME and PATH of the user).
   * @param opts.onDone - (cli, view) => void, after an install ended (ok or not).
   */
  constructor({ env = process.env, logger, onDone = () => {}, spawn = nodeSpawn, platform = process.platform, npm, timeout = INSTALL_TIMEOUT_MS, now = Date.now, hints = () => undefined } = {}) {
    Object.assign(this, { env, logger, onDone, spawn, platform, npm, timeout, now, hints });
    this.jobs = new Map(); // cli → { state: 'running' | 'done' | 'failed', started, ended, lines, error }
  }

  /** The job as the page sees it: state, seconds so far, the newest output line, why it failed, the command to type. */
  view(cli) {
    const j = this.jobs.get(cli);
    const typed = typedInstall(cli, this.platform, this.hints(cli));
    if (!j) return { cli, state: 'none', typed };
    return { cli, state: j.state, elapsed_s: Math.round(((j.ended ?? this.now()) - j.started) / 1000), line: j.lines.at(-1) ?? '', error: j.error ?? null, typed };
  }

  /** Start the install of cli; one at a time per CLI (a second click returns the running one). */
  start(cli) {
    if (this.jobs.get(cli)?.state === 'running') return this.view(cli);
    const job = { state: 'running', started: this.now(), lines: [] };
    this.jobs.set(cli, job);
    const how = installCommand(cli, { env: this.env, platform: this.platform, hint: this.hints(cli), ...(this.npm !== undefined ? { npm: this.npm } : {}) });
    const finish = (state, error) => {
      if (job.state !== 'running') return;
      Object.assign(job, { state, ended: this.now(), error });
      this.logger?.info?.('conest-collab: install %s %s%s', cli, state, error ? `: ${error}` : '');
      try { this.onDone(cli, this.view(cli)); } catch {}
    };
    if (how.error) { finish('failed', how.error); return this.view(cli); }
    this.logger?.info?.('conest-collab: installing %s (%s %s)', cli, how.cmd, how.args.join(' '));
    let child;
    try { child = this.spawn(how.cmd, how.args, { stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true, env: how.env, windowsVerbatimArguments: !!how.verbatim }); }
    catch (e) { finish('failed', String(e?.message ?? e)); return this.view(cli); }
    const take = (d) => {
      for (const raw of String(d).split(/\r?\n|\r/)) {
        const l = raw.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '').trim(); // drop terminal colour/cursor codes
        if (l) job.lines.push(l);
      }
    };
    child.stdout?.on('data', take);
    child.stderr?.on('data', take);
    const timer = setTimeout(() => { child.kill(); finish('failed', '等了太久还没装完，已停下'); }, this.timeout);
    timer.unref?.(); // the install's own process keeps running; this timer alone must not hold the plugin open
    child.on('error', e => { clearTimeout(timer); finish('failed', e?.code === 'ENOENT' ? `这台电脑上没有 ${how.cmd}` : String(e?.message ?? e)); });
    child.on('close', code => {
      clearTimeout(timer);
      if (code === 0) finish('done');
      else finish('failed', whyFailed(job.lines) || `安装命令退出码 ${code}`);
    });
    return this.view(cli);
  }
}

/** The line that says why it failed: a permission / network error, else npm's first "npm error", the script's [ERROR], else the last line. */
export function whyFailed(lines) {
  const bad = lines.filter(l => /\berror\b|ERR!|\[ERROR\]/i.test(l) && !/A complete log of this run|^npm (error|ERR!)\s*$/.test(l));
  return bad.find(l => /EACCES|EPERM|ENOTFOUND|ETIMEDOUT|\[ERROR\]/.test(l)) ?? bad[0] ?? lines.at(-1) ?? '';
}
