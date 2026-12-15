// The plugin is an adapter: it hosts the channels, and every channel member runs as a bothouse role
// (one bridge project per member, joined to these channels as a cloud_web bot). Team work — dispatch,
// workspaces, the task board, wakes, the rules text, memory — is the bridge's, written once there.
//
// What the plugin does here: hand the member list to the bridge's own setup (`bothouse setup apply`,
// the same entry the wizard and AI agents use), which writes the roles and the team around them; take
// out the roles of removed members (`remove_projects`); and keep the bridge running. With no bothouse
// on the machine only the DSH plugin bootstraps it. A standalone page belongs to an existing install.
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, openSync, readFileSync, statSync, watch, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { delimiter, dirname, join } from 'node:path';
import { randomBytes } from 'node:crypto';
import { defaultBridgeConfig, managementSettings } from './bridge-files.mjs';
import { dialHost } from './panel.mjs';
import { CollabError } from './store.mjs';

// 来源：仓库根 README / docs/GETTING_STARTED.md 第 1 步的一行安装命令。
/** core/user_quit.go UserQuitMarker: a tray 退出 leaves it beside the bridge config; revive leaves that bridge stopped. */
export const USER_QUIT_MARKER = 'quit-by-user';
export const INSTALL_SH = 'https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh';
export const INSTALL_PS1 = 'https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.ps1';
/** Member cli → bridge agent type (bridge config [projects.agent] type). No cli = a DSH member. */
export const AGENT_TYPES = {
  claude: 'claudecode',
  codex: 'codex',
  antigravity: 'antigravity',
  gemini: 'gemini',
  dsh: 'dsh',
  deepseek: 'dsh',
  opencode: 'opencode',
  cursor: 'cursor',
  copilot: 'copilot',
  kimi: 'kimi',
  qoder: 'qoder',
  iflow: 'iflow',
  pi: 'pi',
  devin: 'devin',
  acp: 'acp',
  tmux: 'tmux',
  reasonix: 'reasonix',
  grok: 'acp',
};
// 来源：一次 setup apply 实测几秒；装桥要下载约 40 MB，按慢网 10 分钟给。
const APPLY_TIMEOUT_MS = 120_000;
export const INSTALL_TIMEOUT_MS = 600_000;
const SYNC_DEBOUNCE_MS = 1_000;
// 来源：桥向频道主机发 team_workspace 帧等 ack 的上限是 10 秒（bridge/platform/cloud-web/workspaces.go），加命令启动的余量。
const WORKSPACE_TIMEOUT_MS = 30_000;
const TOKEN_FILE = 'bot-token';

function findBridgeRole(roles, memberId, voter) {
  const bridgeRoles = roles?.filter(role => role && role.source !== 'dsh');
  return (voter && bridgeRoles?.find(role => role.name === voter)) || bridgeRoles?.find(role => role.name === memberId);
}
// 来源：装桥后首次起后台、gate 导入 scorer、各成员拨进频道，隔离 HOME 实测一分钟内（install-walk-1119）；给 90 秒。
const CHECK_WAIT_MS = 90_000;
export const CHECK_POLL_MS = 3_000;
/** #2362: how long an item still preparing (the gate's first Python download) is followed before it is called not done. */
const PENDING_WAIT_MS = 15 * 60_000;
/** #1884: after a member's connection drops, wait this long before asking the bridge (a restart we asked for comes back). */
const REVIVE_WAIT_MS = 5_000;
/** Why the gate did not start (POST /setup/gate/start reason, bridge core/gate_proc.go), in plain words. */
/** #2362: gate reasons that clear by themselves (the item is 还在准备, not 没起来). */
const GATE_PENDING = new Set(['starting', 'python_downloading']);
const GATE_REASONS = {
  python_missing: '本机缺 Python',
  python_too_old: '本机 Python 版本太旧',
  starting: '还在启动，过一会儿再看',
  python_downloading: '正在下载它要用的 Python，下好后会自动启动',
  not_managed: '后台服务没接管它，重启一次 bothouse 再试',
};

/** #2734 新手引导「谁来接话」: the three choices, = the setup wizard's step 4 (gate-mode) and the panel's 闸门 page. */
/** A failed management call as the page shows it (the 接 API route's words). */
const bridgeError = r => r === undefined ? new CollabError('bridge-unreachable', '没连上本机的 Bothouse，请确认它在运行')
  : new CollabError('bad-request', r.error ?? `保存失败（${r.status}）`);

/**
 * #2734 走查: 谁来接话 shows up right as the second AI connects, while the bridge still applies that member (setup apply,
 * a config reload); a gate call then waited past api()'s 10 s and the page said 没连上. Wait like an apply instead.
 */
const GATE_CALL = { timeout: 60_000 };

export const GATE_MODES = ['addressed', 'smart', 'off'];

/**
 * #2734: what to tell the user after picking 判断模型自动判谁回 while the gate is not ready, in the self-check's words
 * (记忆服务还在准备 / 没起来 + GATE_REASONS) with 判断模型 as the subject; plus the bridge's own line when no judge
 * model (jev) is filled in yet. '' when it runs and has a model.
 * @param gate - GET /setup/gate's `gate` ({ running, status }); reason - POST /setup/gate/start's reason.
 */
export function gateNote(gate, reason = '', jev = undefined, jevHint = '') {
  const parts = [];
  if (gate?.running !== true) {
    const why = reason || gate?.status;
    const pending = GATE_PENDING.has(why);
    parts.push(`${pending ? '判断模型还在准备' : '判断模型没起来'}：${GATE_REASONS[why] ?? (why || '原因不明')}`);
  }
  if (jev === undefined || jev === null) parts.push(`还没填判断模型。${jevHint}`.trim());
  return { note: parts.join(' '), pending: gate?.running !== true && GATE_PENDING.has(reason || gate?.status) };
}

/**
 * The bothouse binary: BOTHOUSE_BIN, the bridge that started this page (core channelBridgeBinEnv); else on PATH,
 * else where the installer puts it (~/.local/bin). #2366: PATH first found an older bothouse (no `setup supported`),
 * so DSH CLI showed 安装 though installed and 安装 failed with "cli must be one of …".
 */
export function bridgeBinary(env = process.env, platform = process.platform, exists = existsSync) {
  const own = String(env.BOTHOUSE_BIN ?? '').trim();
  if (own && exists(own)) return own;
  const exe = platform === 'win32' ? 'bothouse.exe' : 'bothouse';
  const dirs = String(env.PATH ?? env.Path ?? '').split(platform === 'win32' ? ';' : delimiter).filter(Boolean);
  for (const dir of [...dirs, join(env.HOME || env.USERPROFILE || homedir(), '.local', 'bin')]) {
    const p = join(dir, exe);
    if (exists(p)) return p;
  }
  return undefined;
}

/** The cloud_web bot token: the configured one, else one kept in the data directory (made once). */
export function botToken(configured, dataDir) {
  if (configured) return configured;
  const file = join(dataDir, TOKEN_FILE);
  try {
    const saved = readFileSync(file, 'utf8').trim();
    if (saved) return saved;
  } catch { /* first start */ }
  const token = randomBytes(24).toString('hex');
  mkdirSync(dataDir, { recursive: true });
  writeFileSync(file, token + '\n', { mode: 0o600 });
  return token;
}

/** One stored member → a `setup apply` role (project = member id, so the bot it becomes keeps the id). */
export function memberRole(m) {
  const role = { project: m.id, name: m.name, agent_type: m.cli ? (AGENT_TYPES[m.cli] ?? m.cli) : 'dsh', persona: m.persona ?? '', edit_persona: true };
  if (m.nameCustomized !== undefined) role.name_customized = m.nameCustomized;
  if (typeof m.model === 'string' && m.model) role.model = m.model;
  // DSH's ACP names a model as the JSON pair it lists in its model option: ["<provider route>","<model>"].
  else if (m.model?.provider && m.model?.model) role.model = JSON.stringify([m.model.provider, m.model.model]);
  else if ((!m.cli || m.cli === 'dsh') && m.source === 'ui') role.model = ''; // Clear a previous selection when the member follows DSH's default.
  if (m.avatar && !m.avatar.startsWith('upload:')) role.avatar = m.avatar;
  return role;
}

/** The whole `setup apply` request for this channel host. */
export function applyRequest(members, { url, token, lead, remove = [] }) {
  const req = { platform: 'cloud_web', cloud_web: { url, token }, allow_from: 'owner', roles: members.map(memberRole) };
  if (lead) req.fallback_role = lead;
  if (remove.length) req.remove_projects = remove;
  return req;
}

/**
 * What went wrong with the memory wiki in a `setup apply` answer's steps ('' = nothing): a failed
 * "wiki" / "role N wiki" / "memory index" step, or a skip because there is no main wiki and none could be
 * made (core/setup_wiki.go applyWizardWiki, core/rolewiki.go applyRoleWikis). The bridge makes the wiki
 * when there is none, so a skip means it could not.
 */
export function wikiProblem(steps) {
  for (const st of steps ?? []) {
    const name = String(st?.step ?? '');
    if (!/wiki|memory/i.test(name)) continue;
    const detail = String(st?.detail ?? '');
    if (st?.ok === false) return detail || name;
    if (/^(skipped: no main wiki|跳过：没有主 wiki|スキップ：メイン wiki がな)/.test(detail)) return detail;
  }
  return '';
}

/** How to log in each local CLI, in plain words (the bridge's own fix text is long and points at bothouse commands). */
const LOGIN_HINTS = {
  // #2228: the plugin opens their login itself (cli-login.mjs) when one is called.
  claude: '首次 @ 它时会自动打开登录页，请在浏览器中确认账号。',
  codex: '首次 @ 它时会自动打开登录页，请在浏览器中确认账号。',
  gemini: '首次 @ 它时会自动打开登录页，请在浏览器中确认账号。',
  // agy has no login subcommand: its own window asks to sign in (cli-login.mjs opens a terminal with it).
  antigravity: '首次 @ 它时会打开终端窗口并填入登录命令，请按提示登录。',
  dsh: '请在新手引导里 DSH CLI 那一行点「接 API」，填 DeepSeek 官方 Key 或中转站地址加 Key。',
};

/**
 * #1798: the `setup apply` warnings marked blocking (a member's CLI not logged in…: the role is written but
 * cannot answer) as self-check items, in plain words. members: the stored members (warning.project = member id).
 */
export function blockingItems(warnings, members = []) {
  const items = [];
  for (const w of warnings ?? []) {
    if (w?.blocking !== true) continue;
    // The bridge's fix up to its first sentence: the rest is about bothouse commands.
    const fix = String(w.fix ?? '').split(/[；。]/)[0].trim();
    if (w.code === 'agent_not_logged_in') {
      // One warning per CLI; project = the display names of the members on it, joined by commas
      // (core/setup_wizard_warnings.go warnAgentLogins). member + hint: the member list shows 需登录 (hub.setLogin).
      for (const who of String(w.project ?? '').split(',').map(s => s.trim()).filter(Boolean)) {
        const m = members.find(x => x.id === who || x.name === who);
        const hint = (m && LOGIN_HINTS[m.cli || 'dsh']) || fix || '请按它自己的说明登录';
        items.push({ key: `blocking:${w.code}:${m?.id ?? who}`, ok: false, why: `${m?.name ?? who} 尚未登录：${hint}`, member: m?.id, hint });
      }
      continue;
    }
    items.push({ key: `blocking:${w.code ?? ''}:${w.project ?? ''}`, ok: false, why: `${String(w.message ?? w.code ?? '').replace(/[。.]\s*$/, '')}${fix ? `：${fix}` : ''}` });
  }
  return items;
}

/** #2362: nothing failed, only things still preparing are left. */
function pendingOnly(result) {
  return !result.ok && result.items.every(i => i.ok || i.pending);
}

/** selfCheck()'s result as the one line said in the channel. */
export function checkText(result) {
  if (result.ok) return `安装完成，${result.members.join('、')} 已在线。在消息里 @ 成员即可让它处理任务。`;
  const failed = result.items.filter(i => !i.ok && !i.pending).map(i => `- ${i.why}`);
  const pending = result.items.filter(i => !i.ok && i.pending).map(i => `- ${i.why}`);
  // #2362: only things still preparing (they finish by themselves): the members can be used now; this message is
  // edited when they are done (checkPoster).
  if (failed.length === 0) return `${result.members.join('、')} 已在线，可以开始用了。以下还在后台准备，好了会自动更新这条：\n${pending.join('\n')}`;
  return `以下几项尚未完成：\n${failed.join('\n')}${pending.length ? `\n还在后台准备：\n${pending.join('\n')}` : ''}`;
}

/** Bridge.onProgress's stages in plain words (the one progress message in #general, edited in place). */
const PREP_STAGES = {
  install: '正在安装后台程序（首次需下载，网络较慢时约需 1–2 分钟）',
  apply: '正在创建成员和知识库',
  service: '正在启动后台服务',
  gate: '正在启动记忆服务',
};

/**
 * #1798: the first-start progress line. p: { stage, online?, total?, seconds?, ok?, noKey? } (Bridge.onProgress).
 */
export function prepText(p) {
  if (p.stage === 'done') {
    if (p.ok !== false) return `准备完成（用时 ${p.seconds} 秒）`;
    // #2362: only things still preparing left (pending): ready to use, not 「未完成」.
    return p.pending ? `准备完成（用时 ${p.seconds} 秒），还有几项在后台准备，详见下一条。` : `准备结束（用时 ${p.seconds} 秒），部分项目未完成，详见下一条。`;
  }
  if (p.stage === 'stopped') return p.noKey ? '准备已暂停：尚未填写模型密钥。请在「设置 → 模型」中填写 DeepSeek API Key，保存后将自动继续。' : '准备已暂停，原因详见下一条。';
  const now = p.stage === 'members' ? `成员上线 ${p.online}/${p.total}` : PREP_STAGES[p.stage];
  return `首次启动准备中（约 1 分钟）：${now}…\n期间发送的消息会在准备完成后处理。`;
}

/**
 * onCheck for the plugin: post selfCheck()'s result in room roomId() as a system message, once per state
 * (all good, or the same failing items); the last state said is kept in stateFile across restarts.
 * force: progress was shown this time (the first start), so the result is said even when it was said before.
 */
export function checkPoster(hub, roomId, stateFile) {
  // #2362: the message that said 「还在后台准备」; the next result (done, or not) edits it instead of a new message.
  let waiting;
  return (result, force = false) => {
    const state = result.ok ? 'ok' : result.items.filter(i => !i.ok).map(i => `${i.key}:${i.why}`).join('|');
    let last, saved;
    try { saved = JSON.parse(readFileSync(stateFile, 'utf8')); last = saved.state; } catch { last = undefined; }
    if (state === last && !force) return false;
    // #2380: the 「还在后台准备」 message of a run that ended before it was done (DSH closed or restarted) is edited
    // by the next start's result too, not followed by a second 「以下几项尚未完成」.
    if (waiting === undefined && saved?.waiting != null) waiting = { id: saved.waiting };
    const text = checkText(result);
    const edited = waiting === undefined ? undefined : hub.edit?.(waiting.id, 'system', 'system', text);
    const said = edited ?? hub.post(roomId(), { authorKind: 'system', author: 'system', name: '系统', text })?.message;
    waiting = result.items.some(i => !i.ok && i.pending) ? said : undefined;
    writeFileSync(stateFile, JSON.stringify({ state, at: new Date().toISOString(), ...(waiting ? { waiting: waiting.id } : {}) }) + '\n', { mode: 0o600 });
    return true;
  };
}

function run(cmd, args, { input, timeout, log, env, stdoutOnly = false }) {
  return new Promise((resolve) => {
    const child = spawn(cmd, args, { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true, env });
    let out = '';
    let err = '';
    let timedOut = false;
    const timer = setTimeout(() => { timedOut = true; child.kill(); }, timeout);
    child.stdout.on('data', d => { out += d; });
    child.stderr.on('data', d => { if (stdoutOnly) err += d; else out += d; });
    child.on('error', error => { clearTimeout(timer); resolve({ code: -1, out: String(error?.message ?? error) }); });
    child.on('close', code => { clearTimeout(timer); if (log) writeFileSync(log, out, { mode: 0o600 }); resolve({ code, out, err, timedOut }); });
    // A child that exits before reading its input breaks the pipe; its exit code and output still tell the result.
    child.stdin.on('error', () => {});
    child.stdin.end(input ?? '');
  });
}

/** The bridge's GET /api/v1/access answer → Map(project name → entry); undefined when it has no usable list. */
export function parseAccessTable(data) {
  if (!Array.isArray(data?.projects)) return undefined;
  return new Map(data.projects.filter(p => p && typeof p.project === 'string').map(p => [p.project, p]));
}

export class Bridge {
  /**
   * @param opts.dataDir - channel data directory (logs, the bot token).
   * @param opts.origin - () => this DSH's http origin (where the bots dial in), or undefined before it is known.
   * @param opts.token - cloud_web bot token.
   * @param opts.members - () => the stored members (roster rows as members).
   * @param opts.lead - () => the selected primary role id, if any.
   */
  constructor({ dataDir, origin, token, members, standalone = false, lead = () => undefined, online = () => false, logger, env = process.env, configFile = defaultBridgeConfig(env), checkWait = CHECK_WAIT_MS, checkPoll = CHECK_POLL_MS, reviveWait = REVIVE_WAIT_MS, pendingWait = PENDING_WAIT_MS }) {
    Object.assign(this, { dataDir, origin, token, members, standalone, lead, online, logger, env, configFile, checkWait, checkPoll, reviveWait, pendingWait });
    // #1997: the bridge picks ./config.toml from its working directory before the data directory, so a
    // bridge started from DSH's directory could load another config than the one this plugin reads and
    // writes. Every bridge command names the plugin's file, and agents it starts get the same data dir.
    if (String(env.BOTHOUSE_DATA_DIR ?? '').trim() === '') this.env = { ...env, BOTHOUSE_DATA_DIR: dirname(configFile) };
    /** #1798: called with selfCheck()'s result after each successful apply (the plugin posts it in #general). */
    this.onCheck = undefined;
    /** #1798: called with each first-start progress step ({ stage, … }, prepText) while preparing is true. */
    this.onProgress = undefined;
    /** #1798: called with blockingItems() after each successful apply (the plugin marks members 需登录). */
    this.onBlocking = undefined;
    /** #1798: the first start is still being prepared (no bridge was running before the first apply). */
    this.preparing = false;
    this.prepStarted = 0;
    this.checkRun = 0;
    this.removed = new Set();
    /** #2841: the bridge's per-project permission levels (GET /api/v1/access) as a Map by project; undefined = none known. */
    this.accessTable = undefined;
    this.accessAt = 0;
    this.accessLoading = undefined;
    /** #2800: member id → the heartbeat switched on before its role runs. */
    this.wantedHeartbeats = new Map();
    this.changed = false;
    this.first = true;
    this.timer = undefined;
    this.running = Promise.resolve();
    this.personaCache = new Map();
    /** #1797: 'no-key' = the last setup apply was refused because DSH has no model key yet. */
    this.noKey = false;
    this.keyWatch = undefined;
    this.reviving = undefined;
    this.closed = false;
  }

  /** #3495: a standalone page can outlive its owner. Neither apply nor personas may reinstall it. */
  binary() {
    const bin = bridgeBinary(this.env);
    if (bin !== undefined || this.standalone) return Promise.resolve(bin);
    this.installing ??= this.install().finally(() => { this.installing = undefined; });
    return this.installing;
  }

  /**
   * #2190 审查 4: which local CLIs are logged in, from the bridge's own check (`bothouse setup clis`, the same
   * one setup apply warns with): { claudecode: 'logged_in' | 'not_logged_in' | 'unknown', … }. {} when there is
   * no bothouse yet or it does not answer (the CLIs are then taken in their usual order).
   */
  /** #2230: run a member's role with the login in dir ('' = the CLI's default login); true when the bridge took it. */
  async accountHome(memberId, dir) {
    const r = await this.api('POST', `projects/${encodeURIComponent(memberId)}/account-home`, { home: dir });
    return r?.ok === true;
  }

  /**
   * #2800: a member's heartbeat as the bridge has it (GET/PUT /api/v1/projects/<id>/heartbeat; change undefined = read).
   * null = no such role (an external bot); a problem 'unreachable' = the bridge does not answer; 'starting' = switched
   * on for a member whose role is not running yet (just added). Throws the bridge's reason when a change is refused.
   */
  async heartbeat(memberId, change, voter) {
    if (change?.enabled === false) this.wantedHeartbeats.delete(memberId);
    const wanted = this.wantedHeartbeats.get(memberId);
    if (wanted !== undefined && change === undefined) return { ...wanted, problem: 'starting' };
    const ask = id => this.api(change === undefined ? 'GET' : 'PUT', `projects/${encodeURIComponent(id)}/heartbeat`, change);
    let r = await ask(memberId);
    if (r?.status === 404 && voter && voter !== memberId) r = await ask(voter);
    if (r?.ok) {
      this.wantedHeartbeats.delete(memberId);
      return { ...r.data, enabled: r.data.enabled === true && r.data.paused !== true };
    }
    const ours = this.members().some(m => m.id === memberId);
    if (change?.enabled && ours && (r === undefined || r.status === 404)) {
      this.wantedHeartbeats.set(memberId, { ...wanted, ...change });
      this.startHeartbeats().catch(() => {});
      return { ...wanted, ...change, problem: 'starting' };
    }
    if (r?.status === 404) return ours ? { enabled: false } : null;
    if (r === undefined || change === undefined) return { enabled: false, problem: 'unreachable' };
    throw new Error(r.error ?? `HTTP ${r.status}`);
  }

  /** #2800: switch on the heartbeats of members just added once their roles run (tried again after each apply). */
  async startHeartbeats() {
    const deadline = Date.now() + this.checkWait;
    while (this.wantedHeartbeats.size > 0 && !this.closed) {
      for (const [id, want] of this.wantedHeartbeats) {
        if (!this.members().some(m => m.id === id)) { this.wantedHeartbeats.delete(id); continue; }
        const r = await this.api('PUT', `projects/${encodeURIComponent(id)}/heartbeat`, want);
        if (r?.ok && this.wantedHeartbeats.get(id) === want) this.wantedHeartbeats.delete(id);
        else if (r?.ok !== true && Date.now() >= deadline) this.logger?.warn?.('conest-collab: heartbeat of %s not on yet: %s', id, r?.error ?? 'no answer');
      }
      if (Date.now() >= deadline) return;
      if (this.wantedHeartbeats.size > 0) await new Promise(resolve => setTimeout(resolve, this.checkPoll).unref?.());
    }
  }

  /** The model shown on the team page, preferring the active conversation over the configured default. */
  async roleModel(memberId, voter) {
    const r = await this.api('GET', 'roles');
    const role = r?.ok ? findBridgeRole(r.data?.roles, memberId, voter) : undefined;
    return role?.conversation_model || role?.model || null;
  }

  /** Subscription windows or the current API account balance; undefined when unavailable. */
  async roleQuota(memberId, voter) {
    return (await this.roleQuotas([{ id: memberId, voter }]))?.[memberId] ?? undefined;
  }

  /** Read the role list once and share the balance lookup when members resolve to the same role. */
  async roleQuotas(members) {
    const r = await this.api('GET', 'roles');
    if (!r?.ok) return undefined;
    const balances = new Map();
    return Object.fromEntries(await Promise.all(members.map(async ({ id, voter }) => {
      const role = findBridgeRole(r.data?.roles, id, voter);
      if (role?.quota?.kind !== 'api') return [id, role?.quota?.windows?.length ? role.quota : null];
      if (!balances.has(role.name)) {
        const path = 'roles/' + encodeURIComponent(role.name) + '/balance';
        balances.set(role.name, this.api('GET', path).then(balance => balance?.ok ? balance.data?.quota ?? null : { kind: 'api' }));
      }
      return [id, await balances.get(role.name)];
    })));
  }

  /**
   * #2404: the bridge's team task board (GET /team/board?done=1, bridge/core/management_team_board.go): open items
   * with the chats they show in and their board state, plus today's finished ones. undefined = no answer.
   */
  async teamBoard() {
    const r = await this.api('GET', 'team/board?done=1');
    return r?.ok && Array.isArray(r.data?.items) ? r.data.items : undefined;
  }

  /**
   * #2841: read the bridge's permission levels per member (GET /access) into this.accessTable. A bridge that is not
   * reachable or has no such endpoint leaves no table, so callers fall back to the config's modes and show no fence.
   * Runs one request at a time; returns the table.
   */
  refreshAccess() {
    this.accessLoading ??= (async () => {
      try {
        const r = await this.api('GET', 'access');
        this.accessTable = r?.ok ? parseAccessTable(r.data) : undefined;
      } catch { this.accessTable = undefined; }
      this.accessAt = Date.now();
      return this.accessTable;
    })().finally(() => { this.accessLoading = undefined; });
    return this.accessLoading;
  }

  /** #2841: start a background refresh when the table is older than `maxAge` ms (default 30 s). */
  touchAccess(maxAge = 30_000) {
    if (this.closed || Date.now() - this.accessAt < maxAge) return;
    this.refreshAccess().catch(() => {});
  }

  /** `bothouse setup clis`: the agent CLIs installed on this machine, as the bridge detects them (undefined = no answer). */
  async localClis() {
    // #2366: the running bridge answers first (GET /setup/clis, same core.DetectLocalCLIs); a binary is spawned only when
    // it has no answer. Spawning one failed on Windows (an older bothouse first on PATH; EPERM inside a Codex sandbox),
    // and the page then said 安装 for a CLI that is installed.
    const h = await this.api('GET', 'setup/clis').catch(() => undefined);
    if (h?.ok && Array.isArray(h.data?.clis)) return h.data.clis;
    const bin = bridgeBinary(this.env);
    if (bin === undefined) return undefined;
    const r = await run(bin, this.cli(['setup', 'clis']), { timeout: APPLY_TIMEOUT_MS, env: this.env, stdoutOnly: true });
    let list;
    try { list = JSON.parse(r.out); } catch { list = undefined; }
    return Array.isArray(list) ? list : undefined;
  }

  async cliLogins() {
    const list = await this.localClis();
    return list ? Object.fromEntries(list.filter(c => c?.agent_type).map(c => [c.agent_type, c.login])) : {};
  }

  /** Model routes advertised by the same local DSH ACP profile that runs standalone members. */
  async dshModelRoutes() {
    if (this.dshModelsPending) return this.dshModelsPending;
    this.dshModelsPending = (async () => {
      const bin = bridgeBinary(this.env);
      if (bin === undefined) return [];
      // Let the bridge's 12 s ACP deadline terminate the probe before timing out its caller.
      const result = await run(bin, this.cli(['setup', 'dsh-models']), { timeout: 15_000, env: this.env, stdoutOnly: true });
      if (result.timedOut) throw new Error('bothouse setup dsh-models timed out');
      if (result.code !== 0) throw new Error((result.err || result.out || `exit ${result.code}`).trim());
      let routes;
      try { routes = JSON.parse(result.out); } catch (error) {
        throw new Error(`invalid dsh-models JSON: ${error?.message ?? error}`);
      }
      if (!Array.isArray(routes)) throw new Error('dsh-models did not return an array');
      return routes;
    })().finally(() => { this.dshModelsPending = undefined; });
    return this.dshModelsPending;
  }

  /** #2351: `bothouse setup supported`: every agent CLI the bridge has an adapter for, with its install command. */
  async supportedClis() {
    // #2366: from the running bridge first (GET /setup/cli/supported), like localClis. An empty list made DSH's 安装
    // fail with「cli must be one of …」, sent Claude's 安装 as `claude` (400) and left the manual command empty.
    const h = await this.api('GET', 'setup/cli/supported').catch(() => undefined);
    if (h?.ok && Array.isArray(h.data?.supported) && h.data.supported.length) return h.data.supported.filter(c => c?.agent_type && c?.label);
    const bin = bridgeBinary(this.env);
    if (bin === undefined) return [];
    const r = await run(bin, this.cli(['setup', 'supported']), { timeout: APPLY_TIMEOUT_MS, env: this.env, stdoutOnly: true });
    let list;
    try { list = JSON.parse(r.out); } catch { list = undefined; }
    return Array.isArray(list) ? list.filter(c => c?.agent_type && c?.label) : [];
  }

  /**
   * The bridge's persona presets (`bothouse setup personas`, core/persona_presets.go) in the shape the
   * add-member picker reads: { slug, name, intro, avatar, text }. #1662: the catalog is the bridge's,
   * not a copy in the plugin.
   */
  async personas(lang = 'zh') {
    const key = String(lang).toLowerCase().startsWith('zh') ? 'zh' : 'en';
    if (this.personaCache.has(key)) return this.personaCache.get(key);
    const bin = await this.binary();
    if (bin === undefined) return [];
    const r = await run(bin, ['setup', 'personas', '--lang', key], { timeout: APPLY_TIMEOUT_MS, env: this.env });
    let list;
    try { list = JSON.parse(r.out.slice(r.out.indexOf('['))); } catch { list = undefined; }
    if (!Array.isArray(list)) {
      this.logger?.warn?.('conest-collab: bothouse setup personas failed: %s', r.out.slice(-300));
      return [];
    }
    const out = list.map(({ id, ...rest }) => ({ slug: id, ...rest }));
    this.personaCache.set(key, out);
    return out;
  }

  /**
   * Re-apply the member list soon (several edits in a row become one apply). removedId: a member taken out;
   * changed: an existing member was edited (its role's model or persona only take effect after a bridge restart).
   */
  sync(removedId, changed = false) {
    if (removedId) this.removed.add(removedId);
    if (changed) this.changed = true;
    clearTimeout(this.timer);
    this.timer = setTimeout(() => { this.running = this.running.then(() => this.apply()).catch(() => {}).then(() => this.touchAccess(0)); }, SYNC_DEBOUNCE_MS);
    this.timer.unref?.();
  }

  close() { this.closed = true; clearTimeout(this.timer); this.keyWatch?.close(); }

  /**
   * #1884 (user「后台挂了插件自己拉起来」): a member's connection dropped. When the bridge itself no longer answers
   * (killed, crashed), start it again and wait for it; the roles dial back in on their own. When it does not come
   * up, say why in #general (onCheck). Nothing to do while the first start or a missing key is in charge.
   * Returns the running revive (tests await it).
   */
  revive() {
    if (this.reviving !== undefined || this.preparing || this.noKey || this.first || this.closed) return this.reviving;
    this.reviving = (async () => {
      await new Promise(resolve => setTimeout(resolve, this.reviveWait).unref?.());
      if (this.closed || (await this.api('GET', 'status'))?.ok === true) return;
      // #3061: the user quit Bothouse from the tray (core/user_quit.go writes this marker next to the config):
      // that bridge stays stopped. Its next start removes the marker.
      if (this.userQuit()) {
        this.logger?.info?.('conest-collab: bothouse was quit by the user; not starting it again');
        return;
      }
      const bin = bridgeBinary(this.env);
      if (bin === undefined) return;
      this.logger?.warn?.('conest-collab: bothouse stopped answering; starting it again');
      const log = join(this.dataDir, 'bothouse.log');
      let from = 0;
      try { from = statSync(log).size; } catch { from = 0; }
      const exited = this.start(bin);
      const deadline = Date.now() + this.checkWait;
      let exit;
      for (;;) {
        if ((await this.api('GET', 'status'))?.ok === true) return;
        exit = await Promise.race([exited, new Promise(resolve => setTimeout(resolve, this.checkPoll))]);
        if (exit !== undefined || Date.now() >= deadline || this.closed) break;
      }
      if (this.closed) return;
      // Only what this start wrote: the lines before are the stopped bridge's own goodbye.
      let tail = '';
      try { tail = readFileSync(log).subarray(from).toString('utf8').trim().split('\n').slice(-3).join(' ').slice(-300); } catch { tail = ''; }
      const how = exit !== undefined ? `重新启动后马上退出了（退出码 ${exit}）` : `重新启动后 ${Math.round(this.checkWait / 1000)} 秒还没响应`;
      this.onCheck?.({ ok: false, items: [{ key: 'service', ok: false, why: `后台服务停了，自动${how}：${tail || '日志里没有内容'}（日志 ${log}）` }], members: [] });
    })().catch(error => this.logger?.warn?.('conest-collab: restarting bothouse failed: %s', error?.message ?? error))
      .finally(() => { this.reviving = undefined; });
    return this.reviving;
  }

  /** #3061: the bridge was quit from the tray (marker USER_QUIT_MARKER beside its config, core/user_quit.go). */
  userQuit() { return existsSync(join(dirname(this.configFile), USER_QUIT_MARKER)); }

  /**
   * #1797: the key is saved in DSH (Settings → Models writes $DSH_HOME/.credentials.yaml; a key can also be
   * in $DSH_HOME/.env): apply again then, so the roles are written and the bridge starts without reopening DSH.
   */
  watchKey() {
    if (this.keyWatch !== undefined) return;
    const dir = this.env.DSH_HOME || join(this.env.HOME || this.env.USERPROFILE || homedir(), '.dsh');
    try {
      this.keyWatch = watch(dir, (_event, name) => {
        if (name == null || /^\.(credentials|env)/.test(String(name))) this.sync();
      });
    } catch (error) {
      this.logger?.warn?.('conest-collab: cannot watch %s for the model key: %s', dir, error?.message ?? error);
    }
  }

  /** No bothouse yet: the official installer puts it in ~/.local/bin. Returns the binary or undefined. */
  async install() {
    const win = process.platform === 'win32';
    this.logger?.info?.('conest-collab: no bothouse on this machine; installing it (%s)', win ? INSTALL_PS1 : INSTALL_SH);
    const r = win
      ? await run('powershell.exe', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-Command', `irm ${INSTALL_PS1} | iex`], { timeout: INSTALL_TIMEOUT_MS, log: join(this.dataDir, 'bothouse-install.log'), env: this.env })
      : await run('/bin/sh', ['-c', `curl -fsSL ${INSTALL_SH} | sh`], { timeout: INSTALL_TIMEOUT_MS, log: join(this.dataDir, 'bothouse-install.log'), env: this.env });
    const bin = bridgeBinary(this.env);
    if (r.code !== 0 || bin === undefined) this.logger?.warn?.('conest-collab: installing bothouse failed (exit %s), see %s', r.code, join(this.dataDir, 'bothouse-install.log'));
    return bin;
  }

  /** #1798: say the next first-start step (only while preparing). */
  progress(p) {
    if (this.preparing) this.onProgress?.(p);
  }

  /** #1798: the first start is over (a self-check result, a refused apply, no key): say it and stop reporting. */
  endPrep(p) {
    if (!this.preparing) return false;
    this.onProgress?.({ ...p, seconds: Math.round((Date.now() - this.prepStarted) / 1000) });
    this.preparing = false;
    return true;
  }

  /** Bridge arguments with the plugin's config file in front (a root flag every subcommand honours, #1384). */
  cli(args) {
    return ['--config', this.configFile, ...args];
  }

  /** Write the roles (setup apply), then have the running bridge load them, or start it. */
  async apply() {
    const url = this.origin();
    if (url === undefined) return;
    // #1798 (user「点一下就能直接用」): the first start with no bridge running takes about a minute (install, roles,
    // the bridge, the gate, members dialling in); say each step in #general instead of a silent minute.
    // #2185: a bridge still in setup mode (no roles yet, projects_count 0) answers status too; it is not ready either,
    // and a message sent meanwhile was dropped with no member online instead of held.
    // No member yet (the default one is still being added, or this machine has no CLI): nothing to hand over;
    // setup apply refuses an empty list. Checked before preparing starts (#2190 审查 9: preparing set here and
    // never ended held every later message on 「还在准备」).
    if (this.members().length === 0 && this.removed.size === 0) return;
    const status = this.first && !this.preparing ? await this.api('GET', 'status') : undefined;
    if (this.first && !this.preparing && (status?.ok !== true || status.data?.projects_count === 0)) {
      this.preparing = true;
      this.prepStarted = Date.now();
    }
    if (!this.standalone && bridgeBinary(this.env) === undefined) this.progress({ stage: 'install' });
    const bin = await this.binary();
    if (bin === undefined) {
      this.endPrep({ stage: 'stopped' });
      this.onCheck?.({ ok: false, items: [{ key: 'service', ok: false, why: '未找到 bothouse，已暂停成员同步。' }], members: [] });
      return;
    }
    const remove = [...this.removed];
    const members = this.members();
    if (members.length === 0 && remove.length === 0) { this.endPrep({ stage: 'stopped' }); return; }
    if (this.ensureSupported && members.some(m => m.cli && !AGENT_TYPES[m.cli])) {
      await this.ensureSupported();
    }
    this.progress({ stage: 'apply' });
    const before = this.configText();
    const applyOnce = async (list) => {
      const lead = this.lead(), req = applyRequest(list, { url, token: this.token, lead: list.some(m => m.id === lead) ? lead : undefined, remove });
      const r = await run(bin, this.cli(['setup', 'apply', '--json', '-']), { input: JSON.stringify(req), timeout: APPLY_TIMEOUT_MS, log: join(this.dataDir, 'bothouse-apply.log'), env: this.env });
      let res;
      try { res = JSON.parse(r.out.slice(r.out.indexOf('{'))); } catch { res = undefined; }
      return { r, res };
    };
    let { r, res } = await applyOnce(members);
    // #2380: DSH CLI joins by itself now (like Gemini CLI); with no DeepSeek key the bridge refuses the whole apply,
    // which left every other member unwritten. The others are written without it, and it shows 需登录 like a CLI not
    // logged in (blockingItems); the key watch applies again with it once the key is there.
    this.keyless = new Set();
    const keyless = members.filter(m => m.cli === 'dsh'), rest = members.filter(m => m.cli !== 'dsh');
    if (res?.saved !== true && res?.error_code === 'dsh_no_key' && keyless.length && rest.length) {
      ({ r, res } = await applyOnce(rest));
      if (res?.saved === true) {
        this.keyless = new Set(keyless.map(m => m.id));
        res.warnings = [...(res.warnings ?? []), { blocking: true, code: 'agent_not_logged_in', project: keyless.map(m => m.id).join(','), message: `${keyless.map(m => m.name).join('、')} 尚未填写 DeepSeek API Key` }];
        this.watchKey();
      }
    }
    // saved = the roles are written; its warnings (a CLI not logged in…) are for the user, the roles still run.
    if (res?.saved !== true) {
      this.logger?.warn?.('conest-collab: bothouse setup apply failed: %s', res?.error ?? r.out.slice(-500));
      this.noKey = res?.error_code === 'dsh_no_key';
      this.endPrep({ stage: 'stopped', noKey: this.noKey });
      if (this.noKey) this.watchKey();
      // No key has its own card (plugin.mjs onOfflineMember); any other refusal is said in the channel.
      else this.onCheck?.({ ok: false, items: [{ key: 'apply', ok: false, why: `成员没写进后台：${String(res?.error ?? r.out.trim().slice(-200)) || (r.timedOut ? `${APPLY_TIMEOUT_MS / 1000} 秒没回应，已停下` : `没有输出，退出码 ${r.code}`)}（日志 \`${join(this.dataDir, 'bothouse-apply.log')}\`）` }], members: [] });
      return;
    }
    this.noKey = false;
    this.keyWatch?.close();
    this.keyWatch = undefined;
    for (const w of res.warnings ?? []) this.logger?.warn?.('conest-collab: bothouse: %s', w.message);
    for (const id of remove) this.removed.delete(id);
    this.onBlocking?.(blockingItems(res.warnings ?? [], members));
    // New roles hot-load; a removed or edited one keeps its old setup until the bridge restarts, and so does
    // one edited while this DSH was closed (the first apply after a start that changed the config).
    // #3218: a member added for the first time only adds a [[projects]] block — a reload hot-loads it, while a
    // restart stops the management API under the channel page that is still using it. Compare the blocks of the
    // projects that already existed: a changed block still needs the restart, a new one never does.
    const after = this.projectBlocks();
    const edited = [...this.projectBlocks(before)].some(([name, text]) => after.get(name) !== text);
    const restart = remove.length > 0 || this.changed || edited;
    this.changed = false;
    this.first = false;
    this.progress({ stage: 'service' });
    const asked = await this.api('POST', restart ? 'restart' : 'reload');
    if (asked?.ok !== true) {
      // #2185: say why the running bridge was not used (a start then meets its lock and exits).
      this.logger?.info?.('conest-collab: bothouse %s not taken (%s); starting it', restart ? 'restart' : 'reload', asked === undefined ? 'no management API' : `HTTP ${asked.status}`);
      this.start(bin);
    }
    this.startHeartbeats().catch(error => this.logger?.warn?.('conest-collab: heartbeats failed: %s', error?.message ?? error));
    // In the background: the next apply must not wait for the bridge to come up.
    if (this.onCheck !== undefined) {
      const run = ++this.checkRun;
      this.selfCheck(res.steps ?? [], run, res.warnings ?? []).then(async result => {
        if (result === undefined) return;
        // The result is said even when it was said before: the progress line points at it.
        const prepared = this.endPrep({ stage: 'done', ok: result.ok, pending: pendingOnly(result) });
        this.onCheck?.(result, prepared);
        await this.followPending(result, res.steps ?? [], run, res.warnings ?? []);
      })
        .catch(error => this.logger?.warn?.('conest-collab: self-check failed: %s', error?.message ?? error));
    }
  }

  /**
   * #1798 (user 11-19「之前有人反应没装一些必备的东西导致没上下文啥的，这个也得强制装上」): after an apply, check
   * the things a member needs, starting what can be started: the bridge answers (GET /status), the gate runs
   * (GET /setup/gate; not running → POST /setup/gate/start), the memory wiki was made (the apply's wiki
   * steps), every member is connected. Waits up to checkWait for things still coming up. Returns
   * { ok, items: [{ key, ok, why }], members: [names] }; undefined when a newer apply's check took over.
   * warnings: the apply's warnings; the blocking ones (a CLI not logged in) are items too, so「装好了」is not
   * said while a member cannot answer (blockingItems).
   */
  /**
   * #2362: an item still preparing (the gate while its first-run Python downloads) finishes by itself; check again
   * until it has and say each new state (onCheck edits the 「还在后台准备」 message). After pendingWait it counts
   * as not done.
   */
  async followPending(result, steps, run, warnings) {
    const until = Date.now() + this.pendingWait;
    while (result.items.some(i => !i.ok && i.pending)) {
      await new Promise(resolve => setTimeout(resolve, this.checkPoll));
      if (run !== this.checkRun) return;
      const next = await this.selfCheck(steps, run, warnings);
      if (next === undefined) return;
      if (Date.now() >= until) for (const i of next.items) i.pending = false;
      this.onCheck?.(next);
      result = next;
    }
  }

  async selfCheck(steps, run = this.checkRun, warnings = []) {
    const wiki = wikiProblem(steps);
    const blocking = blockingItems(warnings, this.members());
    const deadline = Date.now() + this.checkWait;
    let items;
    for (;;) {
      if (run !== this.checkRun) return undefined;
      items = [];
      const status = await this.api('GET', 'status');
      items.push({ key: 'service', ok: status?.ok === true, why: status?.ok === true ? '' : `后台服务没起来：连不上 bothouse（日志 ${join(this.dataDir, 'bothouse.log')}）` });
      if (status?.ok === true) {
        let gate = (await this.api('GET', 'setup/gate'))?.data?.gate;
        let reason = '';
        if (gate?.running !== true) {
          const started = await this.api('POST', 'setup/gate/start');
          reason = started?.data?.reason ?? '';
          if (started?.data?.running === true || started?.data?.started === true) gate = { running: true };
          else gate = (await this.api('GET', 'setup/gate'))?.data?.gate;
        }
        const why = reason || gate?.status;
        // #2362: three states, not two: running, still preparing (comes up by itself), not up.
        const pending = gate?.running !== true && GATE_PENDING.has(why);
        items.push({ key: 'gate', ok: gate?.running === true, pending, why: gate?.running === true ? '' : `${pending ? '记忆服务还在准备' : '记忆服务没起来'}：${GATE_REASONS[why] ?? (why || '原因不明')}` });
      }
      items.push({ key: 'wiki', ok: wiki === '', why: wiki === '' ? '' : `记忆 wiki 没建好：${wiki}` });
      const offline = this.members().filter(m => !this.online(m.id) && !this.keyless?.has(m.id)).map(m => m.name); // #2380: left out for no key: 需登录, not 没连上
      items.push({ key: 'members', ok: offline.length === 0, why: offline.length === 0 ? '' : `成员没连上：${offline.join('、')}` });
      // The wiki and the blocking warnings are what the apply found; waiting does not change them.
      // #2362: an item still preparing does not hold the members back; followPending waits for it.
      if (items.every(i => i.ok || i.pending || i.key === 'wiki') || Date.now() >= deadline) { items.push(...blocking); break; }
      const stuck = items.find(i => !i.ok && i.key !== 'wiki')?.key;
      this.progress(stuck === 'members' ? { stage: 'members', online: this.members().length - offline.length, total: this.members().length } : { stage: stuck });
      await new Promise(resolve => setTimeout(resolve, this.checkPoll));
    }
    return { ok: items.every(i => i.ok), items, members: this.members().map(m => m.name) };
  }

  /**
   * #1904: have the bridge delete workspace `workspace` ("room-<id>"). The bridge keeps the tasks, so it
   * decides whether the workspace is idle (`bothouse workspace delete`) and has the room removed through
   * its own team_workspace frame. Answers the bridge's { deleted, reason?, error? }; reason 'unreachable'
   * when there is no running bridge to ask.
   */
  async deleteWorkspace(workspace) {
    const bin = bridgeBinary(this.env);
    if (bin === undefined) return { deleted: false, reason: 'unreachable', error: 'bothouse is not installed' };
    const r = await run(bin, this.cli(['workspace', 'delete', workspace, '--session-key', `cloud_web:${workspace}`, '--json']), { timeout: WORKSPACE_TIMEOUT_MS, env: this.env });
    let res;
    try { res = JSON.parse(r.out.slice(r.out.indexOf('{'))); } catch { res = undefined; }
    if (typeof res?.deleted !== 'boolean') return { deleted: false, reason: 'unreachable', error: r.out.trim().slice(-300) };
    return res;
  }

  configText() {
    try { return readFileSync(this.configFile, 'utf8'); } catch { return ''; }
  }

  /**
   * #3218: the config's `[[projects]]` blocks, keyed by project name. `setup apply` rewrites the whole file, so
   * the text around a block changes on every save; comparing blocks tells a member added for the first time
   * (a name that was not there before, hot-loadable) from one whose settings changed (needs a restart).
   */
  projectBlocks(text = this.configText()) {
    const blocks = new Map();
    let name, lines;
    for (const line of String(text).split('\n')) {
      if (/^\s*\[\[projects\]\]\s*$/.test(line)) {
        if (name !== undefined) blocks.set(name, lines.join('\n').trim());
        name = undefined;
        lines = [];
        continue;
      }
      if (lines === undefined) continue;
      lines.push(line);
      const m = /^\s*name\s*=\s*"((?:[^"\\]|\\.)*)"\s*$/.exec(line);
      if (m !== null && name === undefined) name = m[1];
    }
    if (name !== undefined) blocks.set(name, lines.join('\n').trim());
    return blocks;
  }

  /** POST /api/v1/<what> on the running bridge's management server. false = not reachable. */
  async manage(what) {
    return (await this.api('POST', what))?.ok === true;
  }

  /**
   * #2734 新手引导「谁来接话」: the mode the roles use now (GET /setup/gate: smart | addressed | off, '' = they differ),
   * and for 判断模型 what it still waits for (gateNote), so the line stays after a reload. Throws when the bridge does not answer.
   */
  async gateMode() {
    const r = await this.api('GET', 'setup/gate?lang=zh', undefined, GATE_CALL);
    if (r?.ok !== true) throw bridgeError(r);
    const mode = r.data?.mode ?? '';
    return { mode, note: '', pending: false, ...(mode === 'smart' ? gateNote(r.data?.gate, '', r.data?.jev, r.data?.jev_hint ?? '') : {}) };
  }

  /**
   * #2734: write the mode the user picked for every role, the same write as the wizard's step 4 and the 闸门 page
   * (POST /setup/gate/save: config.toml gate_url / group_reply_all + conest-setup.json gate_modes). For 判断模型
   * it starts the gate when it is not running and says what is still missing (gateNote).
   */
  async setGateMode(mode) {
    if (!GATE_MODES.includes(mode)) throw new CollabError('bad-request', `mode must be one of ${GATE_MODES.join(', ')}`);
    const now = await this.api('GET', 'setup/gate?lang=zh', undefined, GATE_CALL);
    if (now?.ok !== true) throw bridgeError(now);
    const bots = Object.fromEntries((now.data?.bots ?? []).map(b => [b.project, true]));
    if (Object.keys(bots).length === 0) throw new CollabError('bad-request', '还没有接上聊天的角色');
    const saved = await this.api('POST', 'setup/gate/save', { mode, bots, lang: 'zh' }, GATE_CALL);
    if (saved?.ok !== true) throw bridgeError(saved);
    const out = { mode: saved.data?.mode_current ?? mode, note: '', pending: false };
    if (mode !== 'smart') return out;
    let gate = saved.data?.gate;
    let reason = '';
    if (gate?.running !== true) {
      const started = await this.api('POST', 'setup/gate/start', undefined, GATE_CALL);
      reason = started?.data?.reason ?? '';
      if (started?.data?.running === true || started?.data?.started === true) gate = { running: true };
    }
    const after = await this.api('GET', 'setup/gate?lang=zh', undefined, GATE_CALL);
    if (gate?.running !== true && after?.data?.gate !== undefined) gate = after.data.gate;
    return { ...out, ...gateNote(gate, reason, after?.data?.jev, after?.data?.jev_hint ?? '') };
  }

  /**
   * <method> /api/v1/<what> on the running bridge's management server: { ok, status, data } (data: the
   * answer's "data", mgmtJSON), or undefined when it is not configured or not reachable.
   */
  async api(method, what, body, { timeout = 10_000 } = {}) {
    let s;
    try { s = managementSettings(readFileSync(this.configFile, 'utf8')); } catch { return undefined; }
    if (!s.enabled) return undefined;
    const headers = s.token ? { authorization: `Bearer ${s.token}` } : {};
    if (body !== undefined) headers['content-type'] = 'application/json';
    try {
      const res = await fetch(`http://${dialHost(s.host)}:${s.port}/api/v1/${what}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(timeout) });
      let answer;
      try { answer = await res.json(); } catch { answer = undefined; }
      return { ok: res.ok, status: res.status, data: answer?.data, error: answer?.error };
    } catch {
      return undefined;
    }
  }

  /**
   * Start the bridge in the background; it outlives this DSH. A second start while one runs exits on its lock.
   * Returns a promise of its exit code (or the spawn error), for revive.
   */
  start(bin) {
    const log = openSync(join(this.dataDir, 'bothouse.log'), 'a', 0o600);
    const child = spawn(bin, this.cli(['--headless']), { detached: true, stdio: ['ignore', log, log], windowsHide: true, env: this.env });
    const exited = new Promise(resolve => {
      child.on('error', error => { this.logger?.warn?.('conest-collab: starting bothouse failed: %s', error?.message ?? error); resolve(String(error?.message ?? error)); });
      child.on('exit', code => resolve(code));
    });
    child.unref();
    this.logger?.info?.('conest-collab: started bothouse (pid %d)', child.pid);
    return exited;
  }
}
