// #2353 (user 12-04「聊天页和管理页共用同一份CLI名单和叫法，不各改各的」/ #2348「为什么不搞成点击安装？」):
// the channel page's 安装 for a CLI this machine does not have. The install itself is the bridge's one implementation
// (core/setup_cli_install.go, POST/GET /setup/cli/install): the list of CLIs, the install line, Windows npm.cmd /
// winget, Antigravity, why it failed and the command to type are all there, the same for the admin setup wizard.
// This file only asks the bridge, gives the page the answer in the shape it reads, and adds the CLI as a member
// when the install ended well (what 重新检测 does), even when the page was closed meanwhile.
// No bridge to ask = an error that says so; there is no second way to install here.

export const NO_BRIDGE = '连不上 bothouse 后台，暂时不能一键安装。请确认 bothouse 已启动后重试';

/** The page's view of the bridge's answer: { cli, state: 'none' | 'running' | 'done' | 'failed', elapsed_s, line, error, typed }. */
export const pageView = (cli, d) => (d && typeof d.state === 'string'
  ? { cli, state: d.state === 'idle' ? 'none' : d.state, elapsed_s: d.elapsed_s ?? 0, line: d.line ?? '', error: d.error || null, typed: d.typed || undefined }
  : { cli, state: 'failed', error: NO_BRIDGE });

export class CliInstall {
  /**
   * @param opts.api - bridge.api: (method, what, body) → { ok, status, data } | undefined (not reachable).
   * @param opts.agentType - cli → the bridge's agent type (claude → claudecode), undefined when unknown.
   * @param opts.hint - cli → the install line of the bridge's list, only to show as the command to type when the bridge is out of reach.
   * @param opts.onDone - (cli, view) => void, once, when an install ended (ok or not).
   */
  constructor({ api, agentType = cli => cli, hint = () => undefined, onDone = () => {}, logger, pollMs = 2000, giveUpMs = 12 * 60_000, now = Date.now } = {}) {
    Object.assign(this, { api, agentType, hint, onDone, logger, pollMs, giveUpMs, now });
    this.watching = new Map();
  }

  async ask(cli, method, body) {
    const t = this.agentType(cli) ?? cli;
    const what = 'setup/cli/install' + (method === 'GET' ? `?agent_type=${encodeURIComponent(t)}` : '');
    const r = await this.api(method, what, body === undefined ? undefined : { agent_type: t });
    const watch = method === 'GET' ? this.watching.get(cli) : undefined;
    if (r?.ok && r.data) {
      const view = pageView(cli, r.data);
      if (watch && view.state === 'running') watch.progress = view;
      return view;
    }
    // A missed status check says nothing about an install the bridge already started.
    const retryableStatus = r?.status === 408 || r?.status === 429 || r?.status >= 500;
    if (watch && this.now() < watch.until && (!r || retryableStatus)) return watch.progress;
    const v = pageView(cli, undefined);
    return { ...v, ...(r ? { error: '安装服务没有答复（HTTP ' + r.status + '）' } : {}), typed: this.hint(cli) || undefined };
  }

  view(cli) { return this.ask(cli, 'GET'); }

  /** Start the install of cli; a second click returns the running one (the bridge keeps one per CLI). */
  async start(cli) {
    const v = await this.ask(cli, 'POST', {});
    this.logger?.info?.('conest-collab: install %s asked of the bridge: %s%s', cli, v.state, v.error ? ` (${v.error})` : '');
    if (v.state === 'running') this.watch(cli, v);
    else if (v.state !== 'none') this.finish(cli, v);
    return v;
  }

  /** Look until it ends, whether or not the page does, so the new CLI joins as a member. */
  watch(cli, progress) {
    if (this.watching.has(cli)) return;
    const watch = { progress, until: this.now() + this.giveUpMs };
    this.watching.set(cli, watch);
    const tick = async () => {
      const v = await this.view(cli).catch(() => undefined);
      if ((!v || v.state === 'running') && this.now() < watch.until) return schedule();
      this.watching.delete(cli);
      if (v && v.state !== 'running') this.finish(cli, v);
    };
    const schedule = () => { const t = setTimeout(tick, this.pollMs); t.unref?.(); };
    schedule();
  }

  finish(cli, v) {
    this.logger?.info?.('conest-collab: install %s %s%s', cli, v.state, v.error ? `: ${v.error}` : '');
    try { this.onDone(cli, v); } catch {}
  }
}
