// CoNest collab: Discord-style channels inside a DSH Web host. Load it by
// absolute path from a --patch overlay (see dsh/README.md):
//   - insert:
//       - id: conest-collab
//         name: /abs/path/dsh/collab/plugin.mjs
//         config: { dataDir, workspacePath, leadFile?, fallbackLead?, botTokenEnv?, botPort?, ownerName?, rooms?, dshMembers?, maxRelay?, boardDir?, teamStatusDir?, wikiDir?, bridgeConfig? }
import { randomUUID } from 'node:crypto';
import { createRequire } from 'node:module';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';
import { Store, CollabError, ACCESS_LEVELS, MAX_TEXT, publicMessage } from './store.mjs';
import { accessOf, checkFolder, listFolder, pickFolder, recentFolders } from './folders.mjs';
import { LOCK_FILE, acquireLockWithOwner, clearLockOwner } from './instance-lock.mjs';
import { localConnection, isLocalOwner, mountSharedHost, refuse, ownerRejection } from './local-host.mjs';
import { startBotPort } from './bot-port.mjs';
import { Hub } from './hub.mjs';
import { runtimeTeamDir, runtimeWikiDir, teamRuntime } from './team-runtime.mjs';
import { CloudWebGateway, WS_PATH, roomKey } from './cloudweb.mjs';
import { AGENT_TYPES, Bridge, botToken, checkPoster, prepText } from './bridge.mjs';
import { AGENT, CliLogin, LOGIN_ARGS, LOGIN_TYPED } from './cli-login.mjs';
import { CliInstall } from './cli-install.mjs';
import { ACCOUNT_CLIS, CliAccounts } from './cli-accounts.mjs';
import { selfUpdate } from './update.mjs';
import { AUTO_CLIS, CLIS, CLI_NAMES, Roster, SUPPORTED, isCli, rowToMember, supportedName } from './roster.mjs';
import { managementMembers, managementCreate, managementUpdate, managementDelete, managementOptions } from './member-management.mjs';
import { avatarImage, checkAvatar } from './avatars.mjs';
import { AvatarUploads } from './avatar-uploads.mjs';
import { detectClis, handler as clisHandler } from './clis.mjs';
import { LeadState } from './lead-state.mjs';
import { Attachments, DEFAULT_MAX_UPLOAD_BYTES, INLINE_IMAGE, MAX_BOT_ATTACHMENT_BYTES, formatBytes } from './attachments.mjs';
import { DeskEvents, DESK_NAMES_FILE, deskRoute } from './desk.mjs';
import { chatTasks } from './bridge-tasks.mjs';
import { wikiGalaxyRoute } from './wiki-galaxy.mjs';
import { defaultBridgeConfig, leadFile as bridgeLeadFile } from './bridge-files.mjs';
import { panelRoute } from './panel.mjs';
import { TeamStatus } from './team-status.mjs';
import { ALIVE_EVERY_MS, PairClient, PairHost, PairListener, PAIR_PORT, REMOTE_DEVICE, REMOTE_GUEST, REMOTE_OWNER, computerName, hostHandler, isLoopback, lanAddress, lanCandidates, lanName, pairApiRoute, remoteProxyRoute } from './pairing.mjs';
import { DEFAULT_RELAY, PhoneRemote, loadDatachannel, outsideURL } from './remote-p2p.mjs';
import { dialLan } from './lan-link.mjs';
import { homedir, hostname } from 'node:os';
import { migratePageRows } from './pages-migrate.mjs';

export const name = 'conest-collab';
export const inject = [
  'attachments', 'webServer', 'connection', 'llm', 'agents', 'agentDefaultModel', 'agentPresets', 'permissionPresets', 'sessionTitle', 'workspaceRegistry',
  'sessionPersistence',
];

// #131: 「其他电脑」page — pair this DSH with another one by a one-time number.
const DEVICES_PAGE = readFileSync(new URL('./devices.html', import.meta.url), 'utf8');
// #2404: the channel page (/collab) is client-ui-discord's ChannelsPage built as one browser script
// (tsdown.config.ts third entry); the old hand-written page.html is gone. The shell sets <base> to the prefix
// the page sits under ('' direct, '/dsh' through the panel proxy) so app.js's relative 'collab/api/...' calls and the two
// files below resolve either way. The files are read per request: a checkout that has not built lib/ yet
// still serves /collab, and a rebuild shows up without a restart.
const NEXT_DIR = new URL('../packages/client-ui-discord/lib/standalone/', import.meta.url);
const NEXT_FILES = { '/collab/assets/app.js': ['app.js', 'text/javascript; charset=utf-8'], '/collab/assets/style.css': ['style.css', 'text/css; charset=utf-8'] };
export const PAGE = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>bothouse 频道</title>
<script>
(function () {
  var root = (location.pathname.match(/^(.*?)\\/collab(?:\\/|$)/) || ['', ''])[1];
  // Another computer's page driven from here (pairing.mjs remoteProxyRoute): its 'collab/...' calls go
  // through the mount, which forwards '<mount>/collab/...' as the other side's '/collab/...'.
  var remote = location.pathname.match(/^(.*?\\/collab\\/remote\\/[0-9a-f-]{36})(?:\\/|$)/);
  var base = document.createElement('base');
  base.href = (remote ? remote[1] : root) + '/';
  document.head.appendChild(base);
  var link = document.createElement('link');
  link.rel = 'stylesheet';
  link.href = 'collab/assets/style.css';
  document.head.appendChild(link);
})();
</script>
<style>html, body, #root { height: 100%; margin: 0; }</style>
</head>
<body>
<div id="root"></div>
<!-- Added by script, not <script src>: the preload scanner would fetch a static src against the page URL
     (/collab/collab/assets/app.js, 404) before the <base> above exists. -->
<script>var s = document.createElement('script'); s.src = 'collab/assets/app.js'; document.body.appendChild(s);</script>
</body>
</html>
`;

function nextFile(res, path) {
  const [name, type] = NEXT_FILES[path];
  let body;
  try { body = readFileSync(new URL(name, NEXT_DIR)); } catch {
    return text(res, 404, 'text/plain; charset=utf-8', `${name} 还没构建：cd dsh/packages/client-ui-discord && pnpm run bundle`);
  }
  return text(res, 200, type, body);
}
const MAX_BODY = 256 * 1024;
// #144: a message POST may carry base64 attachments. Same cap as the bot WebSocket
// maxPayload below (8 MiB), so a message that is accepted here still fits in the frame
// that forwards it to a bot.
const MAX_MESSAGE_BODY = 8 * 1024 * 1024;
const OWNER = 'owner';
/** #2186: how a friend's device signs messages (never 'owner'). */
const guestAuthor = d => `guest-${d.id.slice(0, 8)}`;
/** Validate the overlay config; misconfiguration fails at load. */
export function resolveConfig(config, env = process.env) {
  const c = config ?? {};
  for (const field of ['dataDir', 'workspacePath']) {
    if (typeof c[field] !== 'string' || !isAbsolute(c[field])) throw Error(`conest-collab: ${field} must be an absolute path`);
  }
  const rooms = c.rooms ?? [{ id: 1, name: 'general' }];
  if (!Array.isArray(rooms) || rooms.length === 0 || rooms.some(r => !Number.isSafeInteger(r?.id) || r.id <= 0 || typeof r.name !== 'string' || !r.name.trim())) {
    throw Error('conest-collab: rooms must be [{ id: positive integer, name }]');
  }
  for (const room of rooms) {
    if (room.workspacePath != null && room.workspacePath !== '' && (typeof room.workspacePath !== 'string' || !isAbsolute(room.workspacePath))) {
      throw Error('conest-collab: rooms[].workspacePath must be an absolute path or empty');
    }
  }
  const members = c.dshMembers ?? [];
  const ids = new Set();
  for (const m of members) {
    if (typeof m?.id !== 'string' || !/^[a-z0-9][a-z0-9_-]{0,31}$/.test(m.id) || ['user', 'system', OWNER].includes(m.id) || ids.has(m.id)) {
      throw Error(`conest-collab: dshMembers id ${JSON.stringify(m?.id)} must be unique lowercase [a-z0-9_-]`);
    }
    if (typeof m.name !== 'string' || !m.name.trim()) throw Error(`conest-collab: dshMembers ${m.id} needs a name`);
    if (m.model !== undefined && (m.cli === 'claude' ? typeof m.model !== 'string' || !m.model.trim()
      : typeof m.model?.provider !== 'string' || typeof m.model?.model !== 'string')) {
      throw Error(`conest-collab: dshMembers ${m.id} model must be ${m.cli === 'claude' ? 'a non-empty model id' : '{ provider, model }'}`);
    }
    if (m.rooms !== undefined && (!Array.isArray(m.rooms) || m.rooms.some(id => !rooms.some(r => r.id === id)))) {
      throw Error(`conest-collab: dshMembers ${m.id} rooms must contain configured chat channel ids`);
    }
    if (m.persona !== undefined && typeof m.persona !== 'string') throw Error(`conest-collab: dshMembers ${m.id} persona must be text`);
    try { checkAvatar(m.avatar); } catch (error) { throw Error(`conest-collab: dshMembers ${m.id} ${error.message}`); }
    ids.add(m.id);
  }
  const maxRelay = c.maxRelay ?? 6;
  if (!Number.isSafeInteger(maxRelay) || maxRelay < 0) throw Error('conest-collab: maxRelay must be a non-negative integer');
  // #197: the cap of one streamed channel upload, in bytes. The overlay's maxUploadBytes
  // (README) wins so a slower machine or a small disk can lower it; otherwise the
  // measured default in attachments.mjs applies (#228's 8 MiB only fit a ~6 MB file).
  const maxUploadBytes = c.maxUploadBytes ?? DEFAULT_MAX_UPLOAD_BYTES;
  if (!Number.isSafeInteger(maxUploadBytes) || maxUploadBytes <= 0) throw Error('conest-collab: maxUploadBytes must be a positive integer');
  const botTokenEnv = c.botTokenEnv ?? 'CONEST_COLLAB_BOT_TOKEN';
  const botToken = env[botTokenEnv] ?? '';
  // #142 桌面版宿主端口每次随机：给一个固定端口另开 bot 接入（bot-port.mjs）。配置或 CONEST_COLLAB_BOT_PORT，都没给就不开。
  const botPortRaw = c.botPort ?? (String(env.CONEST_COLLAB_BOT_PORT ?? '').trim() || undefined);
  const botPort = botPortRaw === undefined ? undefined : Number(botPortRaw);
  if (botPort !== undefined && !(Number.isSafeInteger(botPort) && botPort > 0 && botPort < 65536)) throw Error('conest-collab: botPort must be a TCP port number');
  const leadFile = c.leadFile ?? bridgeLeadFile(env);
  if (!isAbsolute(leadFile)) throw Error('conest-collab: leadFile must be an absolute path');
  const fallbackLead = String(c.fallbackLead ?? env.CONEST_FALLBACK_LEAD ?? '').trim();
  // #876: board events sit next to board.jsonl; BOARD_DIR is the same switch gate/board.py reads,
  // and an explicit config value wins so tests never point at the live board.
  // #3041: then the team dir of the bridge's runtime scope (CC_TEAM_RUNTIME), the one its roles use.
  const runtime = teamRuntime(env);
  const boardDir = String(c.boardDir ?? (String(env.BOARD_DIR ?? '').trim() || runtimeTeamDir(runtime)) ?? '').trim() || undefined;
  if (boardDir !== undefined && !isAbsolute(boardDir)) throw Error('conest-collab: boardDir must be an absolute path');
  // #876 K: busy/idle and board events share one team directory; an explicit value or
  // CONEST_TEAM_STATUS_DIR wins, and boardDir is the fallback so one setting covers both.
  const teamStatusRaw = c.teamStatusDir ?? (String(env.CONEST_TEAM_STATUS_DIR ?? '').trim() || boardDir);
  const teamStatusDir = teamStatusRaw == null ? undefined : String(teamStatusRaw).trim() || undefined;
  if (teamStatusDir !== undefined && !isAbsolute(teamStatusDir)) throw Error('conest-collab: teamStatusDir must be an absolute path');
  // Wiki 星河读的 wiki 目录：配置或 CONEST_WIKI_DIR；再是桥运行时契约里主角色记忆索引所在的 wiki（#3041）；都没有就是 ~/wiki（只读）。
  const wikiDir = String(c.wikiDir ?? (String(env.CONEST_WIKI_DIR ?? '').trim() || runtimeWikiDir(runtime)) ?? '').trim() || join(env.HOME || homedir(), 'wiki');
  if (wikiDir !== undefined && !isAbsolute(wikiDir)) throw Error('conest-collab: wikiDir must be an absolute path');
  // #105 侧栏「bothouse」：读这份主桥配置的 [management] 段，在服务端转发管理面板（令牌不进浏览器）。
  const bridgeConfig = String(c.bridgeConfig ?? '').trim() || defaultBridgeConfig(env);
  if (!isAbsolute(bridgeConfig)) throw Error('conest-collab: bridgeConfig must be an absolute path');
  return { dataDir: c.dataDir, workspacePath: c.workspacePath, leadFile, fallbackLead, boardDir, teamStatusDir, wikiDir, bridgeConfig, rooms, dshMembers: members, maxRelay, maxUploadBytes, botTokenEnv, botToken, botPort, ownerName: c.ownerName ?? '我',
    // #2185: run by standalone.mjs (no DSH): no DSH member, the members are local CLIs only.
    standalone: c.standalone === true };
}

export async function apply(ctx, rawConfig) {
  const config = resolveConfig(rawConfig);
  // ws is declared by this package and resolved from this file, so the server never borrows a
  // transitive copy from the surrounding DSH runtime. It is CommonJS; its WebSocketServer is
  // not a statically detectable named export.
  const { WebSocketServer } = createRequire(import.meta.url)('ws');
  if (typeof WebSocketServer !== 'function') throw Error('conest-collab: unsupported DSH runtime');

  // #1019: a second DSH on the same data directory refuses to start the plugin instead of
  // sharing collab.sqlite3 (the panel's 「打开 DSH」 used to start one beside a running host).
  const lockPath = join(config.dataDir, LOCK_FILE);
  // #216: the holder records who it is, so a second DSH can repeat the truth instead of
  // telling the user to go and configure a service that is in fact running.
  // #227: taking the lock and writing that record are one step: if the record cannot be
  // written the lock is released before the error travels on. This DSH stays alive with the
  // plugin stopped, and a lock nobody releases would shut the data directory to every later
  // DSH while its page says "another DSH is using it".
  const local = localConnection(ctx.webServer);
  const lock = acquireLockWithOwner(lockPath, { pid: process.pid, startedAt: Date.now(), dataDir: config.dataDir, host: hostname(), local });
  if (lock === undefined) {
    // #216: this instance is a client of the holder, not a second data writer. Keep scoped
    // routes alive rather than throwing out of apply; unloading the plugin removes them.
    // #227: the two routes live in local-host.mjs so this branch can be tested without the
    // DSH runtime (审稿 F2: nothing ever called it in a test).
    mountSharedHost(ctx, lockPath);
    ctx.logger.info('conest-collab: using the existing channel host for %s', config.dataDir);
    return;
  }
  // Teardown is registered before anything is opened, so a startup that fails half-way still
  // stops whatever it started; the lock is released last, after the store and the background
  // writers are closed, so no second host gets in while this one can still write.
  const r = {};
  ctx.effect(() => async () => {
    r.teamStatus?.stop();
    r.desk?.stop();
    r.bridge?.close();
    r.gateway?.closeAll();
    clearInterval(r.pairSweep);
    clearInterval(r.seedAgain);
    clearInterval(r.aliveSweep);
    await r.pairListener?.close();
    await r.phoneRemote?.stop();
    for (const end of r.streams ?? []) end();
    r.wss?.close();
    r.store?.close();
    lock.release();
    // #216: the record goes with the lock, so a DSH that opens later is not told about a
    // holder that already quit.
    clearLockOwner(lockPath);
  }, 'conest-collab: teardown');

  // #1044: an install from before had the desk, panel and other-computers pages; checked before Store creates the file.
  const collabExisted = existsSync(join(config.dataDir, 'collab.sqlite3'));
  // #445: the instance maxRelay stays the default for channels that never set their own cap.
  const store = r.store = new Store(join(config.dataDir, 'collab.sqlite3'), { maxRelay: config.maxRelay });
  for (const room of config.rooms) {
    store.ensureRoom(room.id, store.room(room.id)?.name ?? room.name.trim(), room.workspacePath);
    store.ensureRoomSettings(room.id);
  }
  store.migrateMemberRooms();
  const leadState = new LeadState(config.leadFile, ctx.logger);
  const hub = new Hub(store, ctx.logger, leadState, config.fallbackLead);
  hub.workspacePath = config.workspacePath;
  hub.setMember({ id: OWNER, name: config.ownerName, kind: 'human', online: true });
  const files = new Attachments(join(config.dataDir, 'attachments'));
  // #1662: every member is a bothouse role dialling in here, so the gateway is always on.
  const token = botToken(config.botToken, config.dataDir);
  const gateway = r.gateway = new CloudWebGateway(hub, { token, logger: ctx.logger, files });
  const bridge = r.bridge = new Bridge({ dataDir: config.dataDir, standalone: config.standalone, token, logger: ctx.logger,
    origin: () => ctx.webServer.getOrigin(), members: () => store.members().map(rowToMember), lead: () => leadState.selected(),
    online: id => gateway.bots.has(id) });
  // #1798: after each apply the bridge checks what a member needs (bridge, gate, memory wiki, members online) and
  // the result is said once in #general; the same state is not said again (kept across restarts).
  // #2380 (用户截图里「准备结束…部分项目未完成」03:22、03:24 连出两遍): every start with the bridge not running yet
  // counts as preparing (it holds messages until members are up), and a prepared start said its result again even
  // when unchanged. Only the real first start of this data directory says its steps and result; a later start
  // (self-check.json already written) prepares quietly and says the result only when it changed.
  const checkFile = join(config.dataDir, 'self-check.json');
  const saidBefore = existsSync(checkFile);
  const postCheck = checkPoster(hub, () => config.rooms[0]?.id ?? 1, checkFile);
  bridge.onCheck = (result, force = false) => postCheck(result, force && !saidBefore);
  // #1798: the first start (about a minute) says its steps in #general: one system message, edited in place.
  // Messages sent meanwhile to a room with no member online yet are held and delivered when it is over.
  let prep;
  bridge.onProgress = (p) => {
    const text = prepText(p);
    if (saidBefore && p.stage !== 'stopped') { /* #2380: a later start: no steps in the channel (a stop still says why) */ }
    else if (prep === undefined) prep = hub.post(config.rooms[0]?.id ?? 1, { authorKind: 'system', author: 'system', name: '系统', text }).message;
    else if (prep.text !== text) prep = hub.edit(prep.id, 'system', 'system', text) ?? prep;
    gateway.releaseOnAdmit = false; // preparing: held messages wait for its end
    if (p.stage === 'done' || p.stage === 'stopped') { prep = undefined; gateway.release(); }
    // #2190 审查 8: waiting for the rest of the members (up to the self-check's 90 s): the bridge has been
    // (re)started by now, so a member already online answers the held messages instead of waiting with them.
    else if (p.stage === 'members' && p.online > 0) gateway.release();
    else gateway.hold();
  };
  const clearLogin = (id) => {
    hub.setLogin(id, undefined);
    gateway.approvals.expireWhere(p => p.meta?.gateway === gateway && p.meta?.bot === id && p.meta?.loginConsent);
  };
  // #1798: a member whose CLI is not logged in shows 需登录, not online (the apply's blocking warnings).
  bridge.onBlocking = (items) => {
    for (const m of store.members()) {
      // #2230: the bridge checked the default login; a member on an added account is asked about that one.
      const hooks = ACCOUNT_CLIS[m.cli] ? accounts.loginHooks(m.cli) : {};
      if (hooks.check) hooks.check().then(l => l[AGENT_TYPES[m.cli]] === 'logged_in' ? clearLogin(m.id) : hub.setLogin(m.id, '请先在新手引导中登录；点名后确认也可登录并回复')).catch(() => {});
      else {
        const hint = items.find(i => i.member === m.id)?.hint;
        if (hint) hub.setLogin(m.id, hint); else clearLogin(m.id);
      }
    }
  };
  // #1797: someone called a member whose role is not connected: apply again (starts a stopped bridge, picks up
  // a key saved since) and say in the channel what is missing; the card's 重试 sends the message again.
  gateway.onOfflineMember = (m, msg) => {
    // The first start is still going: the member comes online at its end (the progress line says so).
    if (bridge.preparing) return;
    // #2384: a DSH CLI with no API connected never starts, so it is offline, not "called while 需登录": the same
    // guide line and wait as onLoginNeeded gives (接 API saved → the message goes to it), not "retry in 15 s".
    if (m.cli === 'dsh' && hub.members.get(m.id)?.login) { holdForApi(m, msg); return; }
    bridge.sync();
    const text = bridge.noKey
      ? `${m.name} 暂时无法回复：尚未填写模型密钥。请在「设置 → 模型」中填写 DeepSeek API Key，保存后点击「重试」。`
      : `${m.name} 暂时离线：后台服务未运行，正在重新启动，请约 15 秒后点击「重试」。`;
    hub.post(msg.room_id, { authorKind: 'system', author: 'system', name: '系统', text,
      card: JSON.stringify({ title: '成员出错', state: 'failed', ...(bridge.noKey ? { action: 'configure-model' } : {}), member_id: m.id, trigger_id: msg.id }) });
  };
  // #2226: someone called a member whose CLI is not logged in (需登录). Ask the CLI again first (the user may
  // have logged in since the last apply): logged in now, the message goes to it.
  const loggedInNow = async (m) => {
    const hooks = ACCOUNT_CLIS[m.cli] ? accounts.loginHooks(m.cli) : {};
    const logins = await (hooks.check ?? (() => bridge.cliLogins()))().catch(() => ({}));
    // #2282: only a CLI known to be logged out is held; an unknown login (a relay's key, a check that failed)
    // gets the message, and its own error says what is wrong.
    if (logins[AGENT_TYPES[m.cli]] === 'not_logged_in') return false;
    clearLogin(m.id);
    bridge.sync();
    return true;
  };
  // #2282 (#2278 设计一·检测常驻): a CLI installed since is added as a member (as the first start's seedDefaults
  // does), except one whose member the user removed. Used at every start and by the page's 重新检测.
  const addNewClis = async (found) => {
    const removed = roster.removedClis();
    const added = [];
    for (const c of found) {
      if (removed.has(c.cli)) continue;
      try {
        const { member, created } = await roster.ensureCli(c.cli);
        if (created) added.push(member.name);
      }
      catch (error) { ctx.logger.warn('conest-collab: member for %s not added: %s', c.cli, error?.message ?? error); }
    }
    return added;
  };
  // The CLI's own login opens only after the owner requests it.
  const cliLogin = new CliLogin({ check: () => bridge.cliLogins(), env: bridge.env, logger: ctx.logger,
    locate: async cli => (await bridge.localClis())?.find(c => c?.agent_type === AGENT[cli])?.path || undefined });
  // #2351: the CLIs bothouse can drive come from the bridge itself (`bothouse setup supported`), not from a copy
  // here: each one gets a cli id (Claude Code keeps its id claude, the others use the bridge's agent type), the
  // name its member gets, and what the login / check code needs to know about it.
  const applySupported = (list) => {
    for (const s of list) {
      const cli = s.agent_type === 'claudecode' ? 'claude' : s.agent_type;
      SUPPORTED.set(cli, { agent_type: s.agent_type, label: s.label, bins: s.bins ?? [], install: s.install ?? '' });
      if (!CLIS.includes(cli)) {
        CLI_NAMES[cli] = supportedName(cli, s.display ?? s.label); // s.display: the bridge's one display name (core SupportedCLI.Display)
        AGENT_TYPES[cli] = s.agent_type;
        AGENT[cli] = s.agent_type;
        LOGIN_TYPED[cli] ??= cli === 'opencode' ? 'opencode auth login' : (s.bins?.[0] ?? cli);
      }
    }
  };
  // #2366: an empty list (no bridge answered) is not kept: the next click asks again instead of every CLI outside
  // the four staying unknown until a restart.
  const loadSupported = () => (r.supported ??= bridge.supportedClis().then(l => { if (!l.length) r.supported = undefined; applySupported(l); return l; }).catch(() => { r.supported = undefined; return []; }));
  bridge.ensureSupported = loadSupported;
  // #2841: the gateway states each member's chosen level on every chat frame, and tells pages when a permission card
  // switches the channel to full access.
  gateway.access = { table: () => bridge.accessTable, touch: () => bridge.touchAccess() };
  gateway.onAccessChanged = roomId => hub.emit({ type: 'room-settings', room_id: store.settingsRoom(roomId),
    ...roomSettingsView({ store, hub, workspacePath: config.workspacePath, bridgeConfig: config.bridgeConfig, bridge }, roomId) });
  const cliChoices = () => [...new Set([...CLIS, ...SUPPORTED.keys()])].join(', ');
  loadSupported();
  // #2348: the page's 安装 for a CLI not on this machine: the CLI's own install runs in the background; once it
  // ends well the new CLI joins as a member (what 重新检测 does), even when the page was closed meanwhile.
  const cliInstall = new CliInstall({ api: (m, w, b) => bridge.api(m, w, b), logger: ctx.logger, agentType: cli => SUPPORTED.get(cli)?.agent_type, hint: cli => SUPPORTED.get(cli)?.install, onDone: (cli, v) => {
    if (v.state === 'done') detectWithLogin().then(addNewClis).then(added => { if (added.length) ctx.logger.info('conest-collab: added installed CLI %s', added.join(', ')); }).catch(() => {});
  } });
  // #2230: more than one account per CLI, one picked per CLI (its members all run with it).
  const accounts = r.accounts = new CliAccounts({ dataDir: config.dataDir, login: cliLogin, env: bridge.env, logger: ctx.logger,
    found: async cli => (await bridge.localClis())?.find(c => c?.agent_type === AGENT[cli])?.home || undefined,
    onChange: () => hub.emit({ type: 'accounts' }) });
  const pushAccount = (m) => { if (ACCOUNT_CLIS[m.cli]) bridge.accountHome(m.id, accounts.activeHome(m.cli)).catch(() => {}); };
  gateway.onAdmit = (m) => { if (m.kind === 'dsh' || m.kind === undefined) { const row = store.members().find(x => x.id === m.id); if (row) pushAccount(row); } };
  const usedClis = () => [...new Set(store.members().map(x => x.cli).filter(c => ACCOUNT_CLIS[c]))];
  const loginWaiting = new Map(); // member id → messages waiting for its login
  const sendHeld = (m, held) => {
    for (const x of held) {
      hub.setThinking(x.room_id, m.id, true);
      if (!gateway.retry(m.id, x)) hub.setThinking(x.room_id, m.id, false);
    }
  };
  const loginLine = (room, text, line) => line === undefined
    ? hub.post(room, { authorKind: 'system', author: 'system', name: '系统', text }).message
    : (hub.edit(line.id, 'system', 'system', text) ?? line);
  const DSH_API_LINE = 'DSH CLI 还没接 API，这条消息先等着：打开新手引导里 DSH CLI 那一行点「接 API」，填 DeepSeek 官方 Key 或中转站地址加 Key，保存后自动交给它。';
  // #2384: the bridge starts DSH once its API is saved: the member connects some seconds later (gateway.retry
  // gives nothing to a member not connected); the held messages go as soon as it is, or the channel says so.
  const handOver = (m, held, waitMs = 90_000, stepMs = 1_000) => {
    const t0 = Date.now();
    const step = () => {
      if (gateway.bots.has(m.id)) return sendHeld(m, held);
      if (Date.now() - t0 < waitMs) { setTimeout(step, stepMs).unref?.(); return; }
      loginLine(held[0].room_id, `${m.name} 的 API 已保存，但它还没连上，刚才那条消息没交给它：连上后重发一次就行。`);
    };
    step();
  };
  const holdForApi = (m, msg) => {
    const waiting = loginWaiting.get(m.id);
    if (waiting) { waiting.push(msg); return; }
    loginWaiting.set(m.id, [msg]);
    loginLine(msg.room_id, DSH_API_LINE);
  };
  // #2384: no graphic terminal on this machine: the channel line carries what the user needs to sign in by hand.
  const noTerminalHooks = (name, room, getLine, setLine) => ({
    onDeviceCode: ({ url, code }) => setLine(loginLine(room, `${name} 登录：在任意设备的浏览器打开 ${url} ，输入验证码 ${code}（15 分钟内有效），登录后自动继续。`, getLine())),
    onManual: (command) => setLine(loginLine(room, `这台机器没有图形终端，请在这台机器的命令行运行：${command} ，登录后自动继续。`, getLine())),
  });
  gateway.onLoginNeeded = (m, msg) => {
    const waiting = loginWaiting.get(m.id);
    if (waiting) { waiting.push(msg); return; }
    loginWaiting.set(m.id, [msg]);
    loggedInNow(m).then(async ok => {
      if (ok) { sendHeld(m, loginWaiting.get(m.id) ?? []); loginWaiting.delete(m.id); return; }
      // #2384: DSH has no sign-in to run (most people use DeepSeek's own API or a relay): the line says where to
      // connect it; the message stays in loginWaiting and goes to it once 接 API is saved (/collab/api/clis/dsh-api).
      if (m.cli === 'dsh') { loginLine(msg.room_id, DSH_API_LINE); return; }
      const { decision } = gateway.approvals.open({
        room: msg.room_id, author: m,
        meta: { gateway, bot: m.id, loginConsent: true },
        text: `${m.name} 尚未登录。是否打开登录页？发给它的消息会暂存，登录成功后自动回复；取消则不交给它。`,
        actions: [{ decision: 'allow', label: '登录并回复' }, { decision: 'deny', label: '取消' }],
        mapDecision: choice => choice === 'allow' ? 'allow' : 'deny',
      });
      if (await decision !== 'allow') { loginWaiting.delete(m.id); return; }
      let line = loginLine(msg.room_id, `${m.name} 尚未登录：已在浏览器中打开登录页，确认账号后将自动回复这条消息。`);
      cliLogin.start(m.cli, {
        ...(ACCOUNT_CLIS[m.cli] ? accounts.loginHooks(m.cli) : {}),
        onTerminal: () => { line = loginLine(msg.room_id, `未能自动打开 ${m.name} 的登录页，已打开终端窗口并填入登录命令，请按提示登录，完成后将自动回复。`, line); },
        ...noTerminalHooks(m.name, msg.room_id, () => line, l => { line = l; }),
      }).then(result => {
        const held = loginWaiting.get(m.id) ?? [];
        loginWaiting.delete(m.id);
        if (result !== 'logged_in') {
          line = loginLine(msg.room_id, `${m.name} 的登录没能自动打开，这条消息没交给它。`, line);
          return;
        }
        clearLogin(m.id);
        bridge.sync();
        line = loginLine(msg.room_id, `${m.name} 已登录，接着回刚才的消息。`, line);
        sendHeld(m, held);
      });
    });
  };
  // #1884: a member's connection dropped: when the bridge is gone (killed, crashed), start it again.
  gateway.onMemberLost = () => { bridge.revive(); };
  const avatarUploads = new AvatarUploads(join(config.dataDir, 'avatars'));
  // A stored member (kind 'dsh': defined in this channel host) is shown at once, offline until its bothouse
  // role connects, and handed to the bridge.
  const members = {
    putMember: (m, opts) => { const edited = hub.members.has(m.id) && !opts?.avatarOnly; hub.setMember({ ...m, kind: 'dsh', online: gateway.bots.has(m.id) }); bridge.sync(undefined, edited); },
    dropMember: (id) => { hub.removeMember(id); bridge.sync(id); },
    // #321: an external chat bot is a member of the channel only; no bothouse role stands behind it, so the bridge is not told.
    putExternal: (m) => hub.setMember({ ...m, online: gateway.bots.has(m.id) }),
    dropConnection: (id) => gateway.disconnect(id, 'credential replaced'),
    dropExternal: (id) => { gateway.disconnect(id, 'member removed'); hub.removeMember(id); },
  };
  const roster = new Roster(hub, members, ctx.llm, avatarUploads, config.standalone ? () => bridge.dshModelRoutes() : undefined);
  roster.load(config.dshMembers);
  const wizard = await roster.importWizard(join(config.dataDir, 'wizard-members.json'), ctx.logger);
  if (wizard.length) ctx.logger.info('conest-collab: added wizard members %s', wizard.join(', '));
  // #2185: a fresh install has no member yet (they are being added, then dial in): a message sent before
  // then waits for the first one online instead of reaching no one.
  if (store.members().length === 0) { gateway.hold(); gateway.releaseOnAdmit = true; }
  bridge.sync();
  // First start of a plugin-only install: a DSH member plus one per local CLI found (in the background).
  // #2190 审查 4: with the login state of each CLI, so a logged-in one becomes the primary role.
  // #2380: DSH CLI is in the bridge's own detection (localClis), not a PATH lookup; found there it joins like the four.
  // Inside DSH (not standalone) the channel already has its DSH member, so DSH CLI is not added again.
  const detectWithLogin = async () => {
    const [found, local] = await Promise.all([detectClis(), bridge.localClis().catch(() => undefined), loadSupported()]);
    const logins = Object.fromEntries((local ?? []).filter(c => c?.agent_type).map(c => [c.agent_type, c.login]));
    const dsh = config.standalone && SUPPORTED.has('dsh') ? local?.find(c => c?.agent_type === SUPPORTED.get('dsh').agent_type) : undefined;
    return [...found.map(c => ({ ...c, login: logins[AGENT_TYPES[c.cli]] })), ...(dsh ? [{ cli: 'dsh', path: dsh.path, login: dsh.login }] : [])];
  };
  const seed = () => roster.seedDefaults(join(config.dataDir, 'default-members.json'), detectWithLogin, ctx.logger, leadState, { dsh: !config.standalone });
  seed()
    .then(seeded => {
      if (seeded.length) ctx.logger.info('conest-collab: added default members %s', seeded.join(', '));
      // #2282: not the first start: a CLI installed since then joins now, not only after 重新检测.
      else if (store.members().length > 0) detectWithLogin().then(addNewClis).then(added => { if (added.length) ctx.logger.info('conest-collab: added newly installed CLIs %s', added.join(', ')); }).catch(() => {});
      // #2185: without DSH a member is a local CLI; with none on this machine nobody can answer yet.
      else if (config.standalone && store.members().length === 0) {
        hub.post(config.rooms[0]?.id ?? 1, { authorKind: 'system', author: 'system', name: '系统',
          text: '本机未检测到可用的命令行工具（Claude Code、Codex CLI、Antigravity CLI 等），暂无成员可以回复。请在上方引导中点击「安装」，安装并登录后约 1 分钟内会自动加入。' });
        // #2190 审查 9: the page has no add-member form: look again until one is installed.
        // 来源：与配对清理 pairSweep 同一节奏（每分钟一次）。
        const again = r.seedAgain = setInterval(() => {
          if (store.members().length > 0) { clearInterval(again); return; }
          seed().then(added => {
            if (!added.length) return;
            clearInterval(again);
            ctx.logger.info('conest-collab: added default members %s', added.join(', '));
            hub.post(config.rooms[0]?.id ?? 1, { authorKind: 'system', author: 'system', name: '系统', text: `已检测到 ${added.join('、')} 并加入为成员，上线后即可对话。` });
          }).catch(() => {});
        }, 60_000);
        again.unref?.();
      }
    })
    .catch(error => ctx.logger.warn('conest-collab: default members not added: %s', error?.message ?? error));
  // #876: only the plugin's own tail touches board-events.jsonl; board.py writes it.
  const desk = r.desk = new DeskEvents(hub, { boardDir: config.boardDir, logger: ctx.logger });
  desk.start();
  // #876 K: read-only busy/idle from the shared team directory; no bridge change.
  const teamStatus = r.teamStatus = config.teamStatusDir === undefined ? undefined : new TeamStatus(hub, config.teamStatusDir, { logger: ctx.logger });
  teamStatus?.start();

  // #131: a request the tailnet pairing listener authenticated with a device credential acts as
  // the owner; everything else still needs this DSH's own sign-in.
  // #2186 多人：朋友（主人邀请进来的设备）发的消息署朋友自己的名字，不显示成主人。
  const speaker = req => {
    const d = req[REMOTE_DEVICE];
    return d?.guest === true ? { author: guestAuthor(d), name: d.name } : { author: OWNER, name: config.ownerName };
  };
  // #2186 审稿 10: friends show in the member list (online = their page holds an open stream here).
  const guestsView = () => [...pairHost.devices.values()].filter(d => d.guest === true)
    .map(d => ({ id: guestAuthor(d), name: d.name, kind: 'human', online: pairHost.open.has(d.id) }));
  // #2186 审稿 P0-1: a friend's device is never the owner, whatever else the request carries.
  const requestRejection = ownerRejection(ctx);
  const owner = req => req[REMOTE_GUEST] !== true && (req[REMOTE_OWNER] === true || isLocalOwner(req, local) || requestRejection(req) === undefined);
  const guest = req => req[REMOTE_GUEST] === true;
  const isDm = roomId => store.dmMember(roomId) !== undefined;
  // #2186 二审 P1-3: rooms a friend never sees — private chats with a role and the owner's workspaces
  // (task handoffs, paths, command output). One predicate for state, routes and the event stream.
  const guestHidden = roomId => isDm(roomId) || store.room(Number(roomId))?.kind === 'workspace';
  // Test-only overrides (same-machine two-instance check): address and port of the pairing listener.
  const pairAddr = String(process.env.CONEST_COLLAB_PAIR_ADDR ?? '').trim();
  const pairPort = Number(process.env.CONEST_COLLAB_PAIR_PORT) || PAIR_PORT;
  const pairHost = new PairHost({ file: join(config.dataDir, 'pair-devices.json') });
  // #2186 二审 P2-2: a friend let in, kicked, coming online or leaving shows in every open member list at once.
  pairHost.onChange = () => hub.emit({ type: 'guests', guests: guestsView() });
  // #2902: same-Wi-Fi links run inside an encrypted WebRTC data channel; a remembered computer is
  // known by its key and found again on the Wi-Fi when its IP changed.
  const pairClient = new PairClient({ file: join(config.dataDir, 'pair-links.json'), port: pairPort, near: lanCandidates,
    dial: o => dialLan({ ...o, rtc: () => loadDatachannel({ logger: ctx.logger }) }) });
  // #2183: how a phone on the same Wi-Fi finds this machine — today's IP for the QR, the .local
  // name it can keep using after the IP changes, and a per-run id the phone page checks so it only
  // moves to a .local name that answers as this very DSH.
  const lanId = randomUUID();
  let lanHost;
  const lan = () => ({ ip: lanAddress(), name: lanHost ??= lanName() ?? null, port: pairPort, id: lanId });
  const pairListener = r.pairListener = new PairListener({
    host: pairHost, port: pairPort, logger: ctx.logger,
    // Default: every interface (Wi-Fi and Tailscale); hostHandler refuses public addresses.
    address: pairAddr === '' ? () => '::' : async () => pairAddr,
    handler: hostHandler({ host: pairHost, name: computerName(), route: (req, res) => browserRoute(req, res), allowLoopback: isLoopback(pairAddr), lan, outside: (token, device) => phoneOutside(token, device),
      // #2902: same-Wi-Fi signalling for the encrypted channel, answered and signed by phoneRemote's key.
      rtc: (body, peer) => phoneRemote.lanAnswer(body, { address: peer }), hostKey: () => ({ hostId: phoneRemote.hostId }) }),
  });
  // #2186: remembered phones reach this machine from outside the home Wi-Fi: our server only
  // introduces them, the chat runs phone <-> computer directly (remote-p2p.mjs).
  const phoneRelay = String(process.env.CONEST_COLLAB_PHONE_RELAY ?? '').trim() || DEFAULT_RELAY;
  const phoneRemote = r.phoneRemote = new PhoneRemote({
    host: pairHost, relay: phoneRelay, identityFile: join(config.dataDir, 'phone-remote.json'), logger: ctx.logger, name: computerName(),
    handler: hostHandler({ host: pairHost, name: computerName(), route: (req, res) => browserRoute(req, res), allowLoopback: true, lan }),
  });
  // #2186 审稿 11: only send a freshly paired phone to the outside page when our server answers;
  // otherwise it stays on the home-Wi-Fi page that already works. 等多久：沿用 pairing.mjs 手机页探 .local 名的量级。
  const phoneOutside = async (token, device) => {
    phoneRemote.check();
    if (!await phoneRemote.whenReady(3000)) return undefined;
    return outsideURL({ relay: phoneRelay, hostId: phoneRemote.hostId, device, token, name: computerName() });
  };
  pairHost.onDrop = id => phoneRemote.dropDevice(id);
  // #2902: a phone that paired inside the channel gets its outside link there too.
  phoneRemote.outside = phoneOutside;
  // #2186 审稿 7: a friend asking to join shows on the channel page too, not only on 「其他电脑」.
  phoneRemote.onJoins = joins => hub.emit({ type: 'joins', joins });
  phoneRemote.check();
  if (pairHost.list().length > 0) pairListener.ensure().catch(err => ctx.logger.warn('conest-collab: pairing listener: %s', err.message));
  // 来源：码有效期按分钟计（pairing.mjs CODE_TTL_MS），每分钟收一次没人用的配对监听。
  const pairSweep = r.pairSweep = setInterval(() => { pairListener.settle().catch(() => {}); phoneRemote.check(); }, 60_000);
  pairSweep.unref?.();
  // 「直到我断开」: drop links whose DSH window stopped beating (same cadence as the beat).
  const aliveSweep = r.aliveSweep = setInterval(() => { pairClient.sweep().catch(() => {}); }, ALIVE_EVERY_MS);
  aliveSweep.unref?.();
  const wss = r.wss = new WebSocketServer({ noServer: true, maxPayload: BOT_WS_MAX_PAYLOAD });
  const streams = r.streams = new Set();

  // DSH 0.3 (upgrade guide connection-page-peer): routes require a signed-in Peer unless they say otherwise, which
  // would refuse friends' devices and the bots before these handlers run. The plugin checks every caller itself
  // (owner, guestMay, bot tokens), as it did on 0.2, where the webServer had no such check; 0.2 ignores `auth`.
  ctx.effect(() => ctx.webServer.register({ kind: 'prefix', path: '/collab', auth: 'anonymous', handler: (req, res) => browserRoute(req, res) }), 'conest-collab: /collab');
  ctx.effect(() => ctx.webServer.register({ kind: 'prefix', path: '/api/rooms', auth: 'anonymous', handler: (req, res) => historyRoute(req, res) }), 'conest-collab: /api/rooms');
  // #1044: keep the pages an existing install had (once). Deferred: the plugin manager reloads rows,
  // which must not run inside this plugin's own activation.
  const pagesTimer = setTimeout(() => {
    migratePageRows(ctx.get('pluginManager'), { markerFile: join(config.dataDir, 'pages-migrated-1044'), beforeFile: join(config.dataDir, 'pages-before-1044.json'), existed: collabExisted, logger: ctx.logger })
      .catch(err => ctx.logger.warn('conest-collab: keep pages: %s', err.message));
  }, 3000);
  ctx.effect(() => () => clearTimeout(pagesTimer), 'conest-collab: keep pages');
  // #1798: an npm install behind the registry's latest updates itself (pnpm's minimumReleaseAge held it back).
  // Deferred like the pages above: the plugin manager swaps this very plugin, which must not happen inside its activation.
  const updateTimer = setTimeout(() => {
    const say = text => hub.post(config.rooms[0]?.id ?? 1, { authorKind: 'system', author: 'system', name: '系统', text });
    selfUpdate({ pm: ctx.get('pluginManager'), markerFile: join(config.dataDir, 'self-update.json'), say, logger: ctx.logger })
      .then(state => ctx.logger.info('conest-collab: self-update: %s', state))
      .catch(err => ctx.logger.warn('conest-collab: self-update: %s', err?.message ?? err));
  }, 5000);
  ctx.effect(() => () => clearTimeout(updateTimer), 'conest-collab: self-update');
  const botUpgrade = (req, socket, head) => {
    const url = new URL(req.url ?? '/', 'http://collab.invalid');
    const auth = gateway.authorize(req, url);
    if (auth === undefined) {
      socket.end('HTTP/1.1 401 Unauthorized\r\nConnection: close\r\nContent-Length: 0\r\n\r\n');
      return;
    }
    wss.handleUpgrade(req, socket, head, ws => gateway.accept(ws, url, auth));
  };
  ctx.effect(() => ctx.webServer.registerUpgrade({ path: WS_PATH, auth: 'anonymous', handler: botUpgrade }), 'conest-collab: cloud-web upgrade');
  if (config.botPort !== undefined) {
    const listening = startBotPort({ port: config.botPort, path: WS_PATH, upgrade: botUpgrade, history: (req, res) => historyRoute(req, res), logger: ctx.logger })
      .then(l => { ctx.logger.info('conest-collab: bot port 127.0.0.1:%d', l.port); return l; },
        err => { ctx.logger.warn('conest-collab: bot port %d not opened: %s', config.botPort, err.message); return undefined; });
    ctx.effect(() => async () => { (await listening)?.close(); }, 'conest-collab: bot port');
  }

  ctx.logger.info('conest-collab: %d room(s), %d member(s)', config.rooms.length, store.members().length);

  /** cc-connect ChannelHistory: GET /api/rooms/{id}/messages?before=&limit= (bot token or owner). */
  function historyRoute(req, res) {
    const url = new URL(req.url ?? '/', 'http://collab.invalid');
    const m = /^\/api\/rooms\/(\d+)\/messages$/.exec(url.pathname);
    if (req.method !== 'GET' || m === null) return json(res, 404, { error: 'not found' });
    const auth = gateway.authorize(req, url);
    if (auth === undefined && !owner(req)) return json(res, 401, { error: 'unauthorized' });
    if (store.room(Number(m[1])) === undefined) return json(res, 404, { error: 'room not found' });
    // #321: an external member reads only its own channel.
    if (auth?.member !== undefined && !JSON.parse(auth.member.rooms).includes(store.settingsRoom(Number(m[1])))) return json(res, 404, { error: 'room not found' });
    const before = url.searchParams.get('before');
    const rows = store.page(Number(m[1]), before === null ? undefined : Number(before), url.searchParams.get('limit'));
    const messages = rows.map(row => {
      const message = publicMessage(row, store);
      message.name = hub.messageAuthorName(row);
      const quote = message.reply_to;
      if (quote && !quote.deleted) quote.name = hub.messageAuthorName(quote);
      return message;
    });
    return json(res, 200, { messages });
  }

  async function browserRoute(req, res) {
    const url = new URL(req.url ?? '/', 'http://collab.invalid');
    const path = url.pathname.replace(/\/+$/, '');
    if (guest(req)) {
      if (!guestMay(req.method, path, guestHidden)) return json(res, 403, { error: '朋友只能看频道、发消息、撤回自己的消息' });
    } else if (!owner(req)) {
      if ((path === '/collab' || path === '/collab/desk' || path === '/collab/wiki-galaxy') && req.method === 'GET') return text(res, 401, 'text/plain; charset=utf-8', '请先在同一个浏览器打开 DSH 网页登录，再回到 /collab。');
      return refuse(req, res);
    }
    // #876 P: 回放里的 @ 用 hub 的成员表解析（routable = 真实角色，不含主人）。
    const deskHandled = deskRoute(req, res, url, { store, boardDir: config.boardDir, members: hub.routable(), namesFile: join(config.dataDir, DESK_NAMES_FILE) });
    if (deskHandled !== undefined) return deskHandled;
    const galaxyHandled = wikiGalaxyRoute(req, res, url, { wikiDir: config.wikiDir });
    if (galaxyHandled !== undefined) return galaxyHandled;
    const panelHandled = panelRoute(req, res, url, { bridgeConfig: config.bridgeConfig });
    if (panelHandled !== undefined) return panelHandled;
    // #131: pairing (this machine lets others in) and remote links (this machine drives others).
    if (!req[REMOTE_OWNER]) {
      if (path === '/collab/devices' && req.method === 'GET') return text(res, 200, 'text/html; charset=utf-8', DEVICES_PAGE);
      const paired = pairApiRoute(req, res, url, { host: pairHost, client: pairClient, listener: pairListener, lan, remote: phoneRemote, near: lanCandidates });
      if (paired !== undefined) return paired;
      const remote = remoteProxyRoute(req, res, url, { client: pairClient });
      if (remote !== undefined) return remote;
    }
    const folderHandled = folderRoute(req, res, url, { store });
    if (folderHandled !== undefined) return folderHandled;
    if (path === '/collab' && req.method === 'GET') return text(res, 200, 'text/html; charset=utf-8', PAGE);
    if (Object.hasOwn(NEXT_FILES, path) && req.method === 'GET') return nextFile(res, path);
    // #2404: the channel's task board, the bridge's own board (GET /team/board) placed and stated by the bridge.
    // Not in guestMay: a guest gets 403. The bridge down or off = an empty board, not an error.
    const tasksOf = /^\/collab\/api\/rooms\/([1-9]\d*)\/tasks$/.exec(path);
    if (tasksOf !== null && req.method === 'GET') {
      const roomId = Number(tasksOf[1]);
      if (store.room(roomId) === undefined) return json(res, 404, { error: '频道不存在' });
      const chatId = store.settingsRoom(roomId);
      const chatOf = id => (store.room(id) === undefined ? undefined : store.settingsRoom(id));
      return r.bridge.teamBoard().then(items => json(res, 200, { chat_id: chatId,
        tasks: chatTasks(items, { chatId, chatOf, members: hub.memberView() }) }));
    }
    if (path === '/collab/api/personas' && req.method === 'GET') return r.bridge.personas(url.searchParams.get('lang') ?? 'zh').then(list => json(res, 200, list));
    if (path === '/collab/api/state' && req.method === 'GET') {
      if (guest(req)) {
        return json(res, 200, { me: speaker(req).author, guest: true, lead_id: null, effective_lead_id: null,
          rooms: store.roomsView().filter(r => !guestHidden(r.id)).map(guestRoom),
          members: hub.memberView().map(guestMember), guests: guestsView(), thinking: Object.fromEntries([...hub.thinking].filter(([k]) => !guestHidden(Number(k))).map(([k, v]) => [k, [...v]])),
          queued: {}, max_upload_bytes: config.maxUploadBytes, max_text_chars: MAX_TEXT });
      }
      return json(res, 200, { me: speaker(req).author, lead_id: hub.selectedPrimaryMember()?.id ?? null,
        effective_lead_id: hub.primaryMember()?.id ?? null,
        // #2731: the guide's 选主 bot step is done once the user picked one (an install's auto pick is not a pick).
        lead_picked: leadState.picked(),
        rooms: store.roomsView().map(r => ({ ...r, lead_id: store.leadId(r.id), effective_lead_id: hub.defaultReplyIn(r.id)?.id ?? null,
          ...store.folderView(r.id, config.workspacePath) })), members: hub.memberView(),
        thinking: Object.fromEntries([...hub.thinking].map(([k, v]) => [k, [...v]])),
        queued: Object.fromEntries([...hub.queued.keys()].map(r => [r, hub.queueView(r)])),
        max_upload_bytes: config.maxUploadBytes,
        // #1445: the text cap in the unit the store compares (characters), so the panel checks a
        // typed message against the same number instead of keeping a second copy of it.
        max_text_chars: MAX_TEXT, guests: guestsView(),
        // #2185: run without DSH (standalone.mjs): the page does not label members DSH and is called bothouse.
        standalone: config.standalone,
        // #2186 审稿 11: the page at this machine links to 「其他电脑」 (invite, phones); a remote phone can not open it.
        local: !req[REMOTE_OWNER],
        // #2186 审稿 7: friends waiting for the owner's yes (only this machine's own page can answer).
        joins: req[REMOTE_OWNER] ? [] : phoneRemote.joinList() });
    }
    // #2186 二审 P2-3: only this machine's own page can approve a friend, so a remote owner's phone gets no joins.
    if (path === '/collab/api/events' && req.method === 'GET') return events(req, res, guest(req) ? guestEvent(guestHidden) : req[REMOTE_OWNER] ? e => (e?.type === 'joins' ? undefined : e) : e => e);
    if (path === '/collab/api/lead' && req.method === 'GET') {
      return json(res, 200, { lead_id: hub.selectedPrimaryMember()?.id ?? null,
        effective_lead_id: hub.primaryMember()?.id ?? null });
    }
    if (path === '/collab/api/lead' && req.method === 'PATCH') {
      return withBody(req, res, body => {
        const id = String(body?.lead_id ?? '').trim();
        const member = hub.members.get(id);
        if (member === undefined || member.kind === 'human') throw new CollabError('member-missing', `member ${id} is not a routable role`);
        const before = leadState.selected();
        leadState.set(id, member.name);
        // #2731: the channels the old primary held as their own (the first start gives each chat channel the
        // auto-picked one, roster.seedDefaults) follow the new pick, or 选主 bot would change nothing there.
        if (before !== undefined && before !== id) {
          for (const room of store.rooms()) {
            if (room.kind !== 'chat' || store.leadId(room.id) !== before || !hub.routableIn(room.id).some(m => m.id === id)) continue;
            store.setLead(room.id, id);
            hub.emit({ type: 'room-settings', room_id: room.id, lead_id: id, effective_lead_id: hub.defaultReplyIn(room.id)?.id ?? null,
              workspace_path: store.workspacePath(room.id, config.workspacePath), max_relay: store.relaySetting(room.id).max_relay });
          }
        }
        bridge.sync();
        hub.emit({ type: 'lead', lead_id: id, effective_lead_id: hub.primaryMember()?.id ?? null, lead_picked: true });
        return { lead_id: id, effective_lead_id: hub.primaryMember()?.id ?? null, lead_picked: true };
      });
    }
    // #2734 新手引导「谁来接话」: read and write the gate mode the setup wizard's step 4 writes (bridge /setup/gate).
    if (path === '/collab/api/gate' && req.method === 'GET') return withBody(req, res, () => bridge.gateMode(), false);
    if (path === '/collab/api/gate' && req.method === 'POST') return withBody(req, res, body => bridge.setGateMode(String(body?.mode ?? '')));
    // #197: one attachment streams straight to disk instead of riding base64 in the
    // message JSON, so its cap no longer comes from MAX_MESSAGE_BODY. The bytes are
    // the raw request body; the name and type travel in the query string because a
    // header can not carry 中文. The browser posts the message with the returned
    // metadata once every file of that message has arrived.
    const streamed = streamUploadRoute(req, res, url, { files, maxBytes: config.maxUploadBytes });
    if (streamed !== undefined) return streamed;
    const att = /^\/collab\/api\/attachments\/([0-9a-f-]{36})$/.exec(path);
    if (att !== null && req.method === 'GET') {
      const row = store.attachmentMeta(att[1]);
      const bytes = row === undefined ? undefined : files.read(att[1]);
      if (bytes === undefined) return json(res, 404, { error: 'attachment not found' });
      return sendAttachment(req, res, row, bytes);
    }
    const uploaded = /^\/collab\/avatars\/uploads\/([a-z0-9-]+\.png)$/.exec(path);
    if (uploaded !== null && req.method === 'GET') {
      const png = avatarUploads.read(uploaded[1]);
      if (png === undefined) return json(res, 404, { error: 'avatar not found' });
      res.writeHead(200, { 'content-type': 'image/png', 'cache-control': 'no-store' });
      return res.end(png);
    }
    const av = /^\/collab\/avatars\/([a-z0-9_-]+)\.png$/.exec(path);
    if (av !== null && req.method === 'GET') {
      const png = avatarImage(av[1]);
      if (png === undefined) return json(res, 404, { error: 'avatar not found' });
      res.writeHead(200, { 'content-type': 'image/png', 'cache-control': 'max-age=86400' });
      return res.end(png);
    }
    const m = /^\/collab\/api\/rooms\/(\d+)\/messages$/.exec(path);
    if (m !== null && req.method === 'GET') {
      const roomId = Number(m[1]);
      if (store.room(roomId) === undefined) return json(res, 404, { error: 'room not found' });
      const after = url.searchParams.get('after');
      const before = url.searchParams.get('before');
      const rows = after !== null ? store.since(roomId, Number(after), url.searchParams.get('limit'))
        : store.page(roomId, before === null ? undefined : Number(before), url.searchParams.get('limit'));
      return json(res, 200, { messages: rows.map(r => publicMessage(r, store)) });
    }
    const settings = roomSettingsRoute(req, res, path, { store, hub, gateway, workspacePath: config.workspacePath, bridgeConfig: config.bridgeConfig, bridge: r.bridge });
    if (settings !== undefined) return settings;
    const renamed = renameRoomRoute(req, res, path, { store, hub });
    if (renamed !== undefined) return renamed;
    const deleted = deleteWorkspaceRoute(req, res, path, { store, bridge: r.bridge });
    if (deleted !== undefined) return deleted;
    const mode = /^\/collab\/api\/rooms\/(\d+)\/mode$/.exec(path);
    if (mode !== null && req.method === 'GET') {
      const roomId = Number(mode[1]);
      if (store.room(roomId) === undefined) return json(res, 404, { error: 'room not found' });
      return json(res, 200, { dispatch_mode: store.dispatchMode(roomId) });
    }
    if (mode !== null && req.method === 'PATCH') {
      const roomId = Number(mode[1]);
      if (store.room(roomId) === undefined) return json(res, 404, { error: 'room not found' });
      return withBody(req, res, body => {
        store.setDispatchMode(roomId, body?.dispatch_mode);
        hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return store.dispatchSetting(roomId);
      });
    }
    if (m !== null && req.method === 'POST') {
      return withBody(req, res, (body) => {
        const clientKey = typeof body?.client_key === 'string' && body.client_key ? `web:${body.client_key.slice(0, 64)}` : undefined;
        const roomId = Number(m[1]);
        if (store.room(roomId) === undefined) throw new CollabError('room-missing', `room ${roomId} does not exist`);
        // #197: ids from the streamed upload endpoint, or base64 from an older client/bot.
        const attachments = files.receive(body?.attachments);
        const { message } = hub.post(roomId, { authorKind: 'user', ...speaker(req), text: String(body?.text ?? ''), clientKey,
          replyTo: Number.isInteger(body?.reply_to) ? body.reply_to : undefined, attachments });
        return { message: publicMessage(message, store) };
      }, true, MAX_MESSAGE_BODY);
    }
    const edited = ownMessageRoute(req, res, path, { store, hub, gateway, author: speaker(req).author });
    if (edited !== undefined) return edited;
    // #120/#557: owner-only (checked above) decision on a permission card (cloud-web bot or DSH member).
    const pm = /^\/collab\/api\/messages\/(\d+)\/permission$/.exec(path);
    if (pm !== null && req.method === 'POST') {
      return withBody(req, res, body => ({ message: hub.approvals.decide(Number(pm[1]), String(body?.decision ?? '')) }));
    }
    // #146: owner-only (checked above) retry on a failed message or error card.
    const rm = /^\/collab\/api\/messages\/(\d+)\/retry$/.exec(path);
    if (rm !== null && req.method === 'POST') {
      return withBody(req, res, async () => {
        const messageId = Number(rm[1]);
        const message = store.message(messageId);
        if (message === undefined) throw new CollabError('not-found', 'message not found');
        let card;
        if (message.card) {
          try { card = JSON.parse(message.card); } catch {}
        }
        let memberId = card?.member_id;
        let triggerId = card?.trigger_id;
        if (!memberId && typeof message.client_key === 'string') {
          const jm = /^dsh-job-(\d+)/.exec(message.client_key);
          if (jm !== null) {
            const job = store.job(Number(jm[1]));
            if (job !== undefined) {
              memberId = job.member_id;
              triggerId = job.trigger_id;
            }
          }
        }
        if (!memberId && message.author_kind === 'role') {
          memberId = message.author;
          triggerId = message.from_turn ?? store.lastUserMessage(message.room_id, message.id)?.id;
        }
        if (!memberId || triggerId == null) {
          throw new CollabError('invalid', 'cannot determine member or trigger message for retry');
        }
        const trigger = store.message(triggerId);
        if (trigger === undefined) {
          throw new CollabError('invalid', 'trigger message not found');
        }
        const member = hub.members.get(memberId);
        if (member === undefined) {
          throw new CollabError('invalid', `member ${memberId} not found`);
        }
        if (member.online === false) {
          throw new CollabError('offline', `${member.name} 当前不在线，无法重试`);
        }
        // #2226: still not logged in: the retry would only bring back the CLI's raw 401.
        // #2228: instead, its login is opened and the message goes to it once that is done.
        if (member.login && !(await loggedInNow(member))) {
          gateway.onLoginNeeded(member, trigger);
          if (card && card.state === 'failed') hub.edit(message.id, message.author_kind, message.author, message.text, JSON.stringify({ ...card, state: 'retried' }));
          return { ok: true, member_id: memberId, trigger_id: triggerId, login: true };
        }
        hub.setError(memberId, undefined);
        hub.setThinking(message.room_id, memberId, true);
        const retried = gateway.retry(memberId, trigger);
        if (!retried) {
          hub.setThinking(message.room_id, memberId, false);
          throw new CollabError('failed', 'failed to dispatch retry');
        }
        // The card is settled once the retry is dispatched: the outcome arrives as the
        // member's reply or as a new error card with its own retry button. A transient
        // 'retrying' state here was never cleared, so the card stayed "retrying" forever.
        if (card && (card.state === 'failed' || card.action === 'configure-model')) {
          hub.edit(message.id, message.author_kind, message.author, message.text, JSON.stringify({ ...card, state: 'retried' }));
        }
        return { ok: true, member_id: memberId, trigger_id: triggerId };
      }, false);
    }
    // #2279: the page's 重新检测: which CLIs are installed and logged in now. A member whose CLI logged in since
    // drops its 需登录 (the same check a message to it runs, loggedInNow); an installed CLI no member runs on yet
    // is added as one (as the first start's seedDefaults does), so installing it and clicking is enough.
    if (path === '/collab/api/clis/check' && req.method === 'POST') return withBody(req, res, async () => {
      await loadSupported();
      const [found, local] = await Promise.all([detectWithLogin(), bridge.localClis().catch(() => undefined)]);
      await Promise.all(store.members().filter(m => m.cli && hub.members.get(m.id)?.login).map(m => loggedInNow(m)));
      const added = await addNewClis(found);
      const one = (cli, f) => ({ cli, installed: !!f, login: f?.login ?? null });
      // #2351: `all` = every CLI the bridge supports, installed or not, by the bridge's own detection (the list the page's
      // 更多命令行 shows); `clis` = the ones that join by themselves (AUTO_CLIS).
      const all = [...SUPPORTED].map(([cli, s]) => { const l = local?.find(x => x?.agent_type === s.agent_type); return { ...one(cli, l ? { login: l.login } : (CLIS.includes(cli) ? found.find(c => c.cli === cli) : undefined)), label: CLI_NAMES[cli] ?? s.label, install: s.install, member: store.members().some(m => m.cli === cli) }; });
      return { clis: AUTO_CLIS.map(cli => one(cli, found.find(c => c.cli === cli))), all, added };
    }, false);
    // #2351: the page's 连接 for an installed CLI that does not join by itself (DSH CLI, OpenCode, Cursor …): add it as a member.
    if (path === '/collab/api/clis/connect' && req.method === 'POST') return withBody(req, res, async body => {
      await loadSupported();
      const cli = String(body?.cli ?? '');
      if (!isCli(cli)) throw new CollabError('bad-request', `cli must be one of ${cliChoices()}`);
      const { member: m, created } = await roster.ensureCli(cli);
      if (!created) return { member: m.name, added: false };
      // #2731: the first AI member connected here is the primary role until the user picks one (only one = that one),
      // so the bridge does not fall back to a role the user never connected.
      if (hub.selectedPrimaryMember() === undefined) {
        leadState.set(m.id, m.name, { auto: true });
        for (const room of store.rooms()) {
          if (room.kind !== 'chat' || store.leadId(room.id) !== null) continue;
          store.setLead(room.id, m.id);
          hub.emit({ type: 'room-settings', room_id: room.id, lead_id: m.id, effective_lead_id: hub.defaultReplyIn(room.id)?.id ?? null,
            workspace_path: store.workspacePath(room.id, config.workspacePath), max_relay: store.relaySetting(room.id).max_relay });
        }
        hub.emit({ type: 'lead', lead_id: m.id, effective_lead_id: hub.primaryMember()?.id ?? null, lead_picked: false });
      }
      return { member: m.name, added: true };
    });
    // #2279: the page's 一键登录 for a CLI shown 需登录: the same login a message to its member opens (cliLogin,
    // #2228), without a message; the line in the channel says how it went.
    if (path === '/collab/api/clis/login' && req.method === 'POST') return withBody(req, res, async body => {
      const cli = String(body?.cli ?? '');
      await loadSupported();
      if (!isCli(cli)) throw new CollabError('bad-request', `cli must be one of ${cliChoices()}`);
      const room = Number(body?.room_id) || config.rooms[0]?.id || 1;
      const name = CLI_NAMES[cli];
      let line = loginLine(room, LOGIN_ARGS[cli] ? `正在登录 ${name}：已在浏览器里打开它的登录页，确认账号就行。` : `正在登录 ${name}：正在弹出终端窗口并填好登录命令，按提示登录。`);
      cliLogin.start(cli, {
        ...(ACCOUNT_CLIS[cli] ? accounts.loginHooks(cli) : {}),
        onTerminal: () => { line = loginLine(room, `未能自动打开 ${name} 的登录页，已打开终端窗口并填入登录命令，请按提示登录。`, line); },
        ...noTerminalHooks(name, room, () => line, l => { line = l; }),
      }).then(result => {
        // #2384: tell the page the login ended, like codex app-server's account/login/completed notification: the page
        // checks again at once instead of showing 一键登录 until the user clicks 重新检测.
        hub.emit({ type: 'clis', cli, login: result });
        if (result !== 'logged_in') { line = loginLine(room, `${name} 没登录上，可以再点一次「一键登录」。`, line); return; }
        for (const m of store.members()) if (m.cli === cli) clearLogin(m.id);
        bridge.sync();
        line = loginLine(room, `${name} 已登录，现在可以 @ 它了。`, line);
      });
      return { started: true };
    });
    // #2384: the page's 接 API for a DSH CLI shown 需登录: it has no sign-in to run, most people use DeepSeek's own API or
    // a relay (cc-switch's provider = base_url + key). The bridge writes it into the user's DSH home (the one the member
    // runs on); the key goes straight there and is not logged or sent back.
    if (path === '/collab/api/clis/dsh-api' && req.method === 'POST') return withBody(req, res, async body => {
      const mode = body?.mode === 'relay' ? 'relay' : 'official';
      const answer = await bridge.api('POST', 'setup/dsh/api', { mode, api_key: String(body?.api_key ?? ''), ...(mode === 'relay' ? { base_url: String(body?.base_url ?? '') } : {}) });
      if (!answer) throw new CollabError('bridge-unreachable', '没连上本机的 Bothouse，请确认它在运行');
      if (!answer.ok) throw new CollabError('bad-request', answer.error ?? `保存失败（${answer.status}）`);
      for (const m of store.members()) if (m.cli === 'dsh') hub.setLogin(m.id, undefined);
      bridge.sync();
      // #2384: messages that waited for 接 API go to it now.
      for (const m of store.members()) if (m.cli === 'dsh') {
        const held = loginWaiting.get(m.id);
        if (held) { loginWaiting.delete(m.id); handOver(m, held); }
      }
      return { saved: true, login: answer.data?.login ?? null };
    });
    // #2348: 安装 (POST) and its progress (GET ?cli=), polled by the page while it runs.
    if (path === '/collab/api/clis/install' && req.method === 'POST') return withBody(req, res, async body => {
      const cli = String(body?.cli ?? '');
      await loadSupported();
      if (!isCli(cli)) throw new CollabError('bad-request', `cli must be one of ${cliChoices()}`);
      return cliInstall.start(cli);
    });
    if (path === '/collab/api/clis/install' && req.method === 'GET') {
      const cli = url.searchParams.get('cli') ?? '';
      await loadSupported();
      if (!isCli(cli)) return json(res, 400, { error: `cli must be one of ${cliChoices()}` });
      return json(res, 200, await cliInstall.view(cli));
    }
    if (path === '/collab/api/clis') return clisHandler(req, res);
    // #2230: the accounts of each CLI the members run on; add one (its login opens in the browser), pick one.
    if (path === '/collab/api/accounts' && req.method === 'GET') return json(res, 200, { clis: r.accounts.view(usedClis()) });
    if (path === '/collab/api/accounts/add' && req.method === 'POST') return withBody(req, res, async body => {
      const cli = String(body?.cli ?? '');
      if (!ACCOUNT_CLIS[cli]) throw new CollabError('bad-request', '只有 Claude Code、Codex CLI、Gemini CLI 能加账号');
      const room = Number(body?.room_id) || config.rooms[0]?.id || 1;
      const line = hub.post(room, { authorKind: 'system', author: 'system', name: '系统', text: `正在为 ${ACCOUNT_CLIS[cli].label} 添加账号：已在浏览器中打开登录页，请使用另一个账号登录。` }).message;
      r.accounts.add(cli).then(
        a => hub.edit(line.id, 'system', 'system', `${ACCOUNT_CLIS[cli].label} 已添加账号 ${a.email || '（未取到邮箱）'}，可在成员栏「账号与登录」中切换。`),
        e => hub.edit(line.id, 'system', 'system', `${ACCOUNT_CLIS[cli].label} 添加账号失败：${e?.message ?? e}。`));
      return { adding: true };
    });
    if (path === '/collab/api/accounts/select' && req.method === 'POST') return withBody(req, res, async body => {
      const cli = String(body?.cli ?? '');
      if (!ACCOUNT_CLIS[cli]) throw new CollabError('bad-request', '只有 Claude Code、Codex CLI、Gemini CLI 能切账号');
      let dir;
      try { dir = await r.accounts.select(cli, body?.id || null); } catch (e) { throw new CollabError('bad-request', e.message); }
      const members = store.members().filter(x => x.cli === cli);
      const took = await Promise.all(members.map(x => r.bridge.accountHome(x.id, dir)));
      return { cli, active: body?.id || null, members: members.length, applied: took.filter(Boolean).length };
    });
    if (path === '/collab/api/panel/members' && req.method === 'GET') return json(res, 200, { members: managementMembers(roster, hub) });
    if (path === '/collab/api/panel/member-quotas' && req.method === 'GET') {
      const members = [...new Set(url.searchParams.getAll('member'))].map(id => ({ id, voter: hub.members.get(id)?.voter }));
      const quotas = await r.bridge.roleQuotas(members);
      return quotas === undefined ? json(res, 503, { error: 'quota source unavailable' }) : json(res, 200, { quotas });
    }
    if (path === '/collab/api/panel/members' && req.method === 'POST') return withBody(req, res, async body => ({ member: await managementCreate(roster, body, b => managementOptions(roster, b, config.workspacePath)) }));
    const panelMember = /^\/collab\/api\/panel\/members\/([^/]+)$/.exec(path);
    if (panelMember && req.method === 'PATCH') return withBody(req, res, async body => ({ member: await managementUpdate(roster, decodeURIComponent(panelMember[1]), body, b => managementOptions(roster, b, config.workspacePath)) }));
    if (panelMember && req.method === 'DELETE') return withBody(req, res, () => { const id = decodeURIComponent(panelMember[1]); managementDelete(roster, id); hub.emit({ type: 'rooms', rooms: store.roomsView() }); return { id }; }, false);
    if (path === '/collab/api/panel/cli-options' && req.method === 'POST') return withBody(req, res, body => managementOptions(roster, body, config.workspacePath));
    if (path === '/collab/api/models' && req.method === 'GET') return json(res, 200, { routes: await roster.models() });
    if (path === '/collab/api/rooms' && req.method === 'POST') {
      return withBody(req, res, (body) => {
        const name = String(body?.name ?? '').trim().replace(/^#/, '');
        if (!name || name.length > 32 || /\s/.test(name)) throw new CollabError('invalid', 'room name must be 1-32 characters without spaces');
        const room = store.createRoom(name);
        hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { room };
      });
    }
    // #1023: open (or reopen) the private chat with one agent member.
    if (path === '/collab/api/dms' && req.method === 'POST') {
      return withBody(req, res, (body) => {
        const id = String(body?.member ?? '');
        const member = hub.members.get(id);
        if (member === undefined || member.kind === 'human') throw new CollabError('invalid', 'member must be an agent in this channel list');
        const room = store.openDm(id, member.name);
        hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { room };
      });
    }
    // #155: close a private chat (hidden from the list, history kept; opening it again restores it).
    const dmm = /^\/collab\/api\/dms\/(\d+)$/.exec(path);
    if (dmm !== null && req.method === 'DELETE') {
      return withBody(req, res, () => {
        store.closeDm(Number(dmm[1]));
        hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { ok: true };
      }, false);
    }
    if (path === '/collab/api/members' && req.method === 'POST') {
      // #321: { type: 'external', name, rooms: [channel id], mentionId? } adds an external chat bot and answers { member, credential }.
      return withBody(req, res, async body => (body?.type === 'external' ? roster.createExternal(body) : { member: await roster.create(body) }));
    }
    const heartbeatOf = /^\/collab\/api\/members\/([^/]+)\/heartbeat$/.exec(path);
    if (heartbeatOf !== null && (req.method === 'GET' || req.method === 'PATCH')) {
      const id = decodeURIComponent(heartbeatOf[1]);
      const answer = async body => ({ heartbeat: await memberHeartbeat({ bridge: r.bridge, store, voter: hub.members.get(id)?.voter }, id, body) });
      return req.method === 'GET' ? answer().then(a => json(res, 200, a)) : withBody(req, res, answer);
    }
    const credentialOf = /^\/collab\/api\/members\/([^/]+)\/credential$/.exec(path);
    if (credentialOf !== null && req.method === 'POST') {
      return withBody(req, res, () => roster.rotateExternal(decodeURIComponent(credentialOf[1])), false);
    }
    const modelOf = /^\/collab\/api\/members\/([^/]+)\/model$/.exec(path);
    if (modelOf !== null && req.method === 'GET') {
      const member = hub.members.get(decodeURIComponent(modelOf[1]));
      if (!member || member.kind === 'human') return json(res, 404, { error: 'Member not found' });
      return r.bridge.roleModel(member.id, member.voter).then(model => json(res, 200, { model }));
    }
    // #2279: a member's quota for its profile card: the bridge's cached snapshot (GET /api/v1/roles quota, no provider call).
    const quotaOf = /^\/collab\/api\/members\/([^/]+)\/quota$/.exec(path);
    if (quotaOf !== null && req.method === 'GET') {
      const id = decodeURIComponent(quotaOf[1]);
      return r.bridge.roleQuota(id, hub.members.get(id)?.voter).then(quota => json(res, 200, { quota: quota ?? null }));
    }
    const avatarResult = memberAvatarRoute(req, res, path, { roster, owner });
    if (avatarResult !== undefined) return avatarResult;
    const mm = /^\/collab\/api\/members\/([^/]+)$/.exec(path);
    if (mm !== null && req.method === 'PATCH') {
      return withBody(req, res, async body => ({ member: await roster.update(decodeURIComponent(mm[1]), body) }));
    }
    if (mm !== null && req.method === 'DELETE') {
      return withBody(req, res, () => {
        roster.remove(decodeURIComponent(mm[1]));
        hub.emit({ type: 'rooms', rooms: store.roomsView() }); // #155: its private chat leaves the list too.
        return { ok: true };
      }, false);
    }
    return json(res, 404, { error: 'not found' });
  }

  function events(req, res, shown) {
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-store', connection: 'keep-alive' });
    res.write(': connected\n\n');
    const unsubscribe = hub.subscribe(event => {
      const e = shown(event);
      if (e !== undefined) res.write(`data: ${JSON.stringify(e)}\n\n`);
    });
    const ping = setInterval(() => res.write(': ping\n\n'), 25_000);
    const end = () => { clearInterval(ping); unsubscribe(); streams.delete(end); res.end(); };
    streams.add(end);
    req.on('close', end);
  }
}

/**
 * #2800: a member's heartbeat for its card, or (body: { interval_mins, room }, 0 = off) the changed one:
 * { enabled, interval_mins, problem? }; null = it has none (an external bot). A heartbeat that is on stays in
 * its channel; switched on, or with that channel gone, it goes to `room`.
 */
export async function memberHeartbeat({ bridge, store, voter }, id, body) {
  const view = (hb) => {
    if (hb === null) return null;
    const room = /^cloud_web:room-(\d+)/.exec(hb.session_key ?? '');
    const problem = hb.problem || (hb.enabled && room !== null && store.room(Number(room[1])) === undefined ? 'channel_gone' : '');
    return { enabled: hb.enabled, interval_mins: hb.interval_mins ?? 0, ...(problem ? { problem } : {}) };
  };
  const now = view(await bridge.heartbeat(id, undefined, voter));
  if (body === undefined || now === null) return now;
  const mins = Number(body?.interval_mins);
  if (!Number.isSafeInteger(mins) || mins < 0) throw new CollabError('invalid', 'interval_mins must be a whole number');
  if (mins === 0) return view(await bridge.heartbeat(id, { enabled: false }, voter));
  const change = { enabled: true, interval_mins: mins };
  if (!now.enabled || now.problem === 'channel_gone') {
    const room = Number(body?.room);
    if (store.room(room) === undefined) throw new CollabError('invalid', 'room must be an existing channel');
    change.session_key = `cloud_web:${roomKey(store.settingsRoom(room))}`;
  }
  return view(await bridge.heartbeat(id, change, voter));
}

/**
 * #2186 审稿 P0-1: what a friend's device may do — a whitelist, so a route added later stays the
 * owner's until it is listed here. Read the chat page, its state and events, a channel's messages
 * (not a private chat with a role), post there, edit or withdraw their own message (ownMessageRoute
 * checks the author), attachments and avatars. Everything else (panel, wiki, desk, settings,
 * members, private chats, permission cards, retry, pairing) is the owner's.
 */
export function guestMay(method, path, hidden) {
  if (method === 'GET' && (path === '/collab' || path === '/collab/api/state' || path === '/collab/api/events')) return true;
  // #2404: the new channel page and its two files, open to whoever may open /collab.
  if (method === 'GET' && (path === '/collab/assets/app.js' || path === '/collab/assets/style.css')) return true;
  if (method === 'GET' && (/^\/collab\/avatars\/(uploads\/)?[a-z0-9_-]+\.png$/.test(path) || /^\/collab\/api\/attachments\/[0-9a-f-]{36}$/.test(path))) return true;
  if (method === 'POST' && path === '/collab/api/attachments') return true;
  const room = /^\/collab\/api\/rooms\/(\d+)\/(messages|mode)$/.exec(path);
  if (room !== null) return (method === 'GET' || (method === 'POST' && room[2] === 'messages')) && !hidden(Number(room[1]));
  if (/^\/collab\/api\/messages\/\d+$/.test(path)) return method === 'PATCH' || method === 'DELETE';
  return false;
}

/** #2186 二审 P1-3: a room as a friend sees it — no path on this machine, no lead settings. */
export function guestRoom(room) {
  const { workspace_path: _path, extra_paths: _extra, folder_set: _set, shared_with: _shared, access: _access, lead_id: _lead, effective_lead_id: _effective, ...rest } = room;
  return { ...rest, lead_id: null, effective_lead_id: null };
}

/** #2186 二审 P1-3: a member as a friend sees it — name, face and online; not its persona, login command or current work. */
export function guestMember(m) {
  return { id: m.id, name: m.name, kind: m.kind, online: m.online, ...(m.external ? { external: true } : {}),
    ...(m.avatar ? { avatar: m.avatar, ...(m.avatarVersion ? { avatarVersion: m.avatarVersion } : {}) } : {}) };
}

/** Event types a friend's stream carries; anything else (task board, queue, settings, joins, a type added later) stays the owner's. */
const GUEST_EVENTS = new Set(['message', 'deleted', 'members', 'thinking', 'rooms', 'guests']);

/**
 * #2186 审稿 P0-1 / 二审 P1-3: the event stream a friend sees — a whitelist of event types, nothing
 * from a hidden room (private chats, workspaces), rooms and members trimmed to what the page shows.
 */
export function guestEvent(hidden) {
  return event => {
    if (!GUEST_EVENTS.has(event?.type)) return undefined;
    if (event.type === 'rooms') return { ...event, rooms: (event.rooms ?? []).filter(r => !hidden(r.id)).map(guestRoom) };
    if (event.type === 'members') return { ...event, members: (event.members ?? []).map(guestMember) };
    const room = event.room_id ?? event.message?.room_id;
    if (room !== undefined && hidden(Number(room))) return undefined;
    return event;
  };
}

/**
 * #2751: picking a channel's folder. POST /collab/api/pick-folder opens this computer's own folder dialog,
 * so only a browser on this computer may ask (not a phone, not a request relayed from one);
 * GET /collab/api/folders?path= lists one level of folders for a phone; GET /collab/api/folders/recent
 * lists folders channels already use. Owner-only like the rest of the panel.
 */
export function folderRoute(req, res, url, { store, pick = pickFolder }) {
  const path = url.pathname.replace(/\/+$/, '');
  if (path === '/collab/api/pick-folder' && req.method === 'POST') {
    const local = !req[REMOTE_OWNER] && isLoopback(req.socket?.remoteAddress) && req.headers?.['x-forwarded-for'] === undefined;
    if (!local) return Promise.resolve(json(res, 403, { error: '只能在这台电脑上弹出选文件夹的窗口，请用「浏览」一层层点进去', code: 'not-local' }));
    return withBody(req, res, () => pick(), false);
  }
  if (path === '/collab/api/folders/recent' && req.method === 'GET') {
    return Promise.resolve(json(res, 200, { folders: recentFolders(store.boundFolders()) }));
  }
  if (path === '/collab/api/folders' && req.method === 'GET') {
    try { return Promise.resolve(json(res, 200, listFolder(url.searchParams.get('path') ?? ''))); }
    catch (error) { return Promise.resolve(json(res, error instanceof CollabError ? 400 : 500, { error: error?.message ?? String(error) })); }
  }
  return undefined;
}

/** #2751: other chat channels that use `path` as their main or an extra folder (names). */
export function sharedWith(store, roomId, path) {
  if (!path) return [];
  const self = store.settingsRoom(roomId);
  const same = p => p === path;
  return store.rooms().filter(r => r.kind !== 'workspace' && r.id !== self)
    .filter(r => { const main = store.boundPath(r.id); return main !== undefined && (same(main) || store.extraPaths(r.id).some(same)); })
    .map(r => r.name);
}

/**
 * #2751: a room's settings as the page reads them: main + extra folders, which other channels share the main one, and how
 * freely the members change files (#2841: the levels picked for this channel, with what the bridge applies for each).
 */
export function roomSettingsView({ store, hub, workspacePath, bridgeConfig, bridge }, roomId) {
  const folders = store.folderView(roomId, workspacePath);
  bridge?.touchAccess?.();
  return { lead_id: store.leadId(roomId), effective_lead_id: hub.defaultReplyIn(roomId)?.id ?? null,
    ...folders, max_relay: store.relaySetting(roomId).max_relay,
    shared_with: folders.folder_set ? sharedWith(store, roomId, folders.workspace_path) : [],
    ...(bridgeConfig ? { access: accessOf(hub.routableIn(roomId).filter(m => !m.external), bridgeConfig,
      { table: bridge?.accessTable, choices: store.accessChoices(roomId) }) } : {}) };
}

/** Owner-only channel settings; workspaces inherit their parent channel. */
export function roomSettingsRoute(req, res, path, { store, hub, gateway, workspacePath, bridgeConfig, bridge }) {
  const match = /^\/collab\/api\/rooms\/(\d+)\/(settings|renew|access)$/.exec(path);
  if (match === null) return undefined;
  const roomId = Number(match[1]);
  if (store.room(roomId) === undefined) return Promise.resolve(json(res, 404, { error: '频道不存在' }));
  const view = () => roomSettingsView({ store, hub, workspacePath, bridgeConfig, bridge }, roomId);
  if (match[2] === 'renew' && req.method === 'POST') {
    // Each role starts a fresh conversation: the bridge's own /new, sent to every bot in the room.
    return withBody(req, res, () => ({ members: gateway.renew(roomId) }), false);
  }
  // #2841: the bridge's level table is read once before the first answer, then kept fresh in the background.
  const withTable = async fn => { if (bridge && !bridge.accessAt) await bridge.refreshAccess(); else bridge?.touchAccess(); return fn(); };
  if (match[2] === 'access') {
    // PUT { level } sets the channel-wide level for every member; PUT { member, level } one member's (level null = follow the channel).
    if (req.method !== 'PUT') return undefined;
    return withBody(req, res, body => withTable(() => {
      const level = body?.level ?? null;
      if (level !== null && !ACCESS_LEVELS.includes(level)) throw new CollabError('invalid', '权限档要是 readonly、ask、edit 或 full');
      if (level === 'full' && !store.boundPath(roomId)) throw new CollabError('invalid', '请先选择频道文件夹，再开启完全访问');
      if (body?.member !== undefined) {
        if (typeof body.member !== 'string' || !hub.routableIn(roomId).some(m => m.id === body.member && !m.external)) throw new CollabError('invalid', '该成员不在本频道');
        store.setMemberAccess(roomId, body.member, level);
      } else {
        if (level === null) throw new CollabError('invalid', '请选择权限档');
        store.setChannelAccess(roomId, level);
      }
      hub.emit({ type: 'room-settings', room_id: store.settingsRoom(roomId), ...view() });
      return view();
    }));
  }
  if (match[2] !== 'settings') return undefined;
  if (req.method === 'GET') return withTable(view).then(v => json(res, 200, v));
  if (req.method !== 'PATCH') return undefined;
  return withBody(req, res, body => {
    // The settings dialog's「未选择（按原配置）」option sends the select's empty value: clear the
    // channel's own choice so the primary falls back to the instance-wide one, exactly like null.
    const leadId = body?.lead_id === '' ? null : body?.lead_id;
    if (leadId !== undefined && leadId !== null && !hub.routableIn(roomId).some(m => m.id === leadId && !m.external)) {
      throw new CollabError('invalid', '请选择本频道的主角色');
    }
    // #2751: every folder is checked before anything is written; a member's own folder is refused.
    const agents = hub.routable().filter(m => !m.external);
    const check = p => bridgeConfig ? checkFolder(p, { members: agents, bridgeConfig }) : checkFolder(p, { members: [], bridgeConfig: '' });
    let main;
    if (body?.workspace_path === null || body?.workspace_path === '') main = null;
    else if (body?.workspace_path !== undefined) main = check(body.workspace_path);
    let extras;
    if (body?.extra_paths !== undefined) {
      if (body.extra_paths !== null && !Array.isArray(body.extra_paths)) throw new CollabError('invalid', '附加文件夹要是一个列表');
      extras = (body.extra_paths ?? []).map(check);
    }
    const finalMain = main === undefined ? store.boundPath(roomId) ?? null : main;
    if (extras === undefined && main !== undefined) extras = main === null ? [] : store.extraPaths(roomId);
    if (extras !== undefined) {
      extras = [...new Set(extras)].filter(p => p !== finalMain);
      if (extras.length && finalMain === null) throw new CollabError('invalid', '先选主文件夹，再加附加文件夹');
    }
    store.transaction(() => {
      if (leadId !== undefined) store.setLead(roomId, leadId);
      if (main !== undefined) store.setWorkspacePath(roomId, main, workspacePath);
      if (extras !== undefined) store.setExtraPaths(roomId, extras);
      // #445: 6–20 only; an invalid value rolls the whole PATCH back.
      if (body?.max_relay !== undefined) store.setMaxRelay(roomId, body.max_relay);
    });
    hub.emit({ type: 'room-settings', room_id: store.settingsRoom(roomId), ...view() });
    return view();
  });
}

/** Owner-only upload endpoint, also callable in isolated HTTP regressions. */
export function memberAvatarRoute(req, res, path, { roster, owner }) {
  // #3062: the portraits uploaded before, offered again in the member dialog's picker.
  if (path === '/collab/api/avatars/uploads' && req.method === 'GET') {
    if (!owner(req)) { json(res, 401, { error: 'unauthorized' }); return Promise.resolve(); }
    json(res, 200, { avatars: roster.uploadedAvatars() });
    return Promise.resolve();
  }
  const match = /^\/collab\/api\/members\/([^/]+)\/avatar$/.exec(path);
  if (match === null || !['POST', 'DELETE'].includes(req.method)) return undefined;
  if (!owner(req)) { json(res, 401, { error: 'unauthorized' }); return Promise.resolve(); }
  return withBody(req, res, body => {
    if (req.method === 'POST' && typeof body?.png !== 'string') throw new CollabError('invalid', '请提供 PNG base64 头像数据');
    return { member: roster.setAvatar(decodeURIComponent(match[1]), req.method === 'POST' ? body.png : undefined) };
  }, req.method === 'POST', 512 * 1024);
}

/**
 * #197: one attachment streams straight to disk instead of riding base64 in the message
 * JSON, so its cap no longer comes from MAX_MESSAGE_BODY. The bytes are the raw request
 * body; the name and type travel in the query string because a header can not carry 中文.
 * The browser posts the message with the returned metadata once every file of that message
 * has arrived.
 *   POST /collab/api/attachments?name=…&mime=…  -> 201 { attachment } | 413/400 { error, code, max_upload_bytes }
 * Owner authentication is checked by browserRoute before this handler, like ownMessageRoute.
 */
export function streamUploadRoute(req, res, url, { files, maxBytes }) {
  // browserRoute normalizes trailing slashes before routing; do the same here so a stray one still lands.
  if (url.pathname.replace(/\/+$/, '') !== '/collab/api/attachments' || req.method !== 'POST') return undefined;
  const name = url.searchParams.get('name') ?? '';
  const mime = url.searchParams.get('mime') ?? String(req.headers?.['content-type'] ?? '');
  return files.saveStream(req, { name, mime, maxBytes }).then(
    attachment => json(res, 201, { attachment }),
    (error) => {
      if (!(error instanceof CollabError)) throw error;
      // Past the cap the rest of the body is drained, not cut, so the browser sees this reply
      // rather than a reset connection (same trade as readBody).
      return json(res, error.code === 'too-large' ? 413 : 400,
        { error: error.message, code: error.code, max_upload_bytes: maxBytes });
    });
}

/**
 * #1904: the owner deletes an idle workspace (DELETE /collab/api/rooms/{id}). The bridge keeps the tasks, so
 * it is asked (bridge.deleteWorkspace): it refuses a workspace with a task in work or a paused task waiting
 * there, and removes the room itself (cloudweb.mjs op delete). Owner authentication is checked by browserRoute.
 */
export function deleteWorkspaceRoute(req, res, path, { store, bridge }) {
  const match = /^\/collab\/api\/rooms\/(\d+)$/.exec(path);
  if (match === null || req.method !== 'DELETE') return undefined;
  const roomId = Number(match[1]);
  return withBody(req, res, async () => {
    const room = store.room(roomId);
    if (room === undefined) throw new CollabError('room-missing', `频道 ${roomId} 不存在`);
    if (room.kind !== 'workspace') throw new CollabError('not-workspace', '只有工作区可以删除');
    if (store.workspaceOwner(roomId) != null) throw new CollabError('workspace-busy', `${room.name} 还有活在做，做完才能删`);
    const r = await bridge.deleteWorkspace(roomKey(roomId));
    if (r.deleted === true) return { ok: true };
    if (r.reason === 'working') throw new CollabError('workspace-busy', `${room.name} 还有活在做，做完才能删`);
    if (r.reason === 'paused') throw new CollabError('workspace-paused', `${room.name} 里有暂停的活，继续或结束它之后才能删`);
    throw new CollabError('bridge-unreachable', `没有删除：问不到 bothouse（${String(r.error ?? '').slice(0, 200)}）`);
  }, false);
}

/** Owner authentication is checked by browserRoute before this handler, like ownMessageRoute. */
export function renameRoomRoute(req, res, path, { store, hub }) {
  const match = /^\/collab\/api\/rooms\/(\d+)$/.exec(path);
  if (match === null || req.method !== 'PATCH') return undefined;
  const roomId = Number(match[1]);
  if (store.room(roomId) === undefined) return json(res, 404, { error: 'room not found' });
  return withBody(req, res, async body => {
    // #176: create strips a leading '#' (the channel list shows names with one), so rename must too,
    // or '#general' gets past checkRoomName as a second "general".
    const room = store.renameRoom(roomId, typeof body?.name === 'string' ? body.name.trim().replace(/^#/, '') : body?.name);
    hub.emit({ type: 'rooms', rooms: store.roomsView() });
    return { room };
  });
}

/**
 * #148: the owner edits or withdraws a message they wrote (callers check the
 * owner). An edit changes the text only; members that already read it are not
 * asked again. Withdrawing also stops the work it started: cloud-web bots get a
 * recall (their bridge stops that turn or drops it from its queue), DSH jobs end
 * and a DSH turn already running is cancelled.
 *   PATCH  /collab/api/messages/{id}  { text }
 *   DELETE /collab/api/messages/{id}  -> { recalled: [bot ids], stopped: [names], still_running: [names] }
 */
export function ownMessageRoute(req, res, path, { store, hub, gateway, author = OWNER }) {
  const m = /^\/collab\/api\/messages\/(\d+)$/.exec(path);
  if (m === null) return undefined;
  const id = Number(m[1]);
  if (req.method === 'PATCH') {
    return withBody(req, res, (body) => {
      const row = store.editUser(id, author, body?.text);
      if (row === undefined) throw new CollabError('forbidden', 'only your own plain messages can be edited');
      const message = publicMessage(row, store); // with the store, so a reply keeps its quote
      hub.emit({ type: 'message', message });
      return { message };
    });
  }
  if (req.method === 'DELETE') {
    return withBody(req, res, () => {
      const row = hub.remove(id, 'user', author);
      if (row === undefined) throw new CollabError('forbidden', 'only your own messages can be withdrawn');
      return { ok: true, recalled: gateway.recall(row.id), stopped: [], still_running: [] };
    }, false);
  }
  return undefined;
}

const ERROR_STATUS = { unsupported: 501, 'room-missing': 404, 'member-missing': 404, 'task-missing': 404, conflict: 409, 'read-only': 403, forbidden: 403, offline: 503, 'member-busy': 409,
  'workspace-busy': 409, 'workspace-paused': 409, 'bridge-unreachable': 503 };

/** Parse a JSON body (unless `parse` is false), run fn, and map CollabError codes to HTTP statuses. */
class BodyTooLarge extends Error {}

// A bot frame carries attachments base64-encoded (x4/3) plus JSON fields; 1 MiB of
// headroom covers those. A smaller cap makes ws close the bot with 1009 after the
// sender already reported success. MAX_BOT_ATTACHMENT_BYTES lives in attachments.mjs
// because #197 also uses it to decide which files are too big to send at all.
export const BOT_WS_MAX_PAYLOAD = Math.ceil(MAX_BOT_ATTACHMENT_BYTES / 3) * 4 + 1024 * 1024;

/** Parses a single `bytes=` range against size: undefined = serve whole body, null = unsatisfiable. */
export function parseRange(header, size) {
  if (typeof header !== 'string') return undefined;
  const m = /^\s*bytes\s*=\s*(\d*)\s*-\s*(\d*)\s*$/.exec(header);
  if (m === null || (m[1] === '' && m[2] === '')) return undefined;
  if (m[1] === '') {
    const n = Number(m[2]);
    if (n === 0 || size === 0) return null;
    return { start: Math.max(0, size - n), end: size - 1 };
  }
  const start = Number(m[1]);
  if (m[2] !== '' && Number(m[2]) < start) return undefined;
  if (start >= size) return null;
  return { start, end: m[2] === '' ? size - 1 : Math.min(Number(m[2]), size - 1) };
}

/** Serves a stored attachment; honours single byte ranges so iOS Safari can play audio. */
export function sendAttachment(req, res, row, bytes) {
  // #1023: a delivered web page (`?view=page`) opens inline for the delivery card's frame. The CSP
  // sandbox gives it an opaque origin even when opened in its own tab, so its scripts never act
  // with the owner's sign-in on this origin.
  const page = /[?&]view=page(?:&|$)/.test(req.url ?? '') && (/^text\/html\b/i.test(row.mime) || /\.html?$/i.test(row.name));
  const headers = { 'content-type': page ? 'text/html; charset=utf-8' : row.mime, 'accept-ranges': 'bytes',
    'content-disposition': `${page || INLINE_IMAGE.test(row.mime) ? 'inline' : 'attachment'}; filename*=UTF-8''${encodeURIComponent(row.name)}`,
    'x-content-type-options': 'nosniff', 'cache-control': 'private, max-age=86400',
    ...(page ? { 'content-security-policy': 'sandbox allow-scripts allow-forms allow-popups allow-modals' } : {}) };
  const range = parseRange(req.headers?.range, bytes.length);
  if (range === null) {
    res.writeHead(416, { ...headers, 'content-range': `bytes */${bytes.length}`, 'content-length': 0 });
    return res.end();
  }
  if (range === undefined) {
    res.writeHead(200, { ...headers, 'content-length': bytes.length });
    return res.end(bytes);
  }
  const part = bytes.subarray(range.start, range.end + 1);
  res.writeHead(206, { ...headers, 'content-length': part.length,
    'content-range': `bytes ${range.start}-${range.end}/${bytes.length}` });
  return res.end(part);
}

export async function withBody(req, res, fn, parse = true, limit = MAX_BODY) {
  let body;
  if (parse) {
    let raw;
    try { raw = await readBody(req, limit); } catch (error) {
      if (!(error instanceof BodyTooLarge)) return json(res, 400, { error: 'request body aborted' });
      res.setHeader('connection', 'close');
      return json(res, 413, { error: `request body exceeds ${limit / 1024 / 1024} MiB`, code: 'too-large' });
    }
    try { body = JSON.parse(raw || '{}'); } catch { return json(res, 400, { error: 'invalid JSON body' }); }
  }
  try {
    return json(res, 200, await fn(body));
  } catch (error) {
    if (error instanceof CollabError) return json(res, ERROR_STATUS[error.code] ?? 400, { error: error.message, code: error.code });
    throw error;
  }
}

function json(res, status, value) { text(res, status, 'application/json; charset=utf-8', JSON.stringify(value)); }

function text(res, status, type, body) {
  res.writeHead(status, { 'content-type': type, 'cache-control': 'no-store' });
  res.end(body);
}

function readBody(req, limit = MAX_BODY) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    // Past the limit, keep reading but drop the bytes: destroying the socket here
    // makes the browser see a network error ("Failed to fetch") instead of the 413.
    req.on('data', (chunk) => {
      size += chunk.length;
      if (size > limit) { chunks.length = 0; return; }
      chunks.push(chunk);
    });
    req.on('end', () => (size > limit ? reject(new BodyTooLarge()) : resolve(Buffer.concat(chunks).toString('utf8'))));
    req.on('error', reject);
  });
}
