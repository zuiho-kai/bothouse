// cc-connect cloud_web gateway (server side of bridge/platform/cloud-web, WS
// transport). Ported from role-household/rh/cloudweb.py so a cc-connect
// project configured for the role-household hub connects here unchanged:
//   ws(s)://<host>/cloud-web/ws?bot=<member id>&name=<display>&mention_id=<digits>&avatar=<slug|http(s) URL>
// Rooms are addressed as "room-<id>", messages as "hub-<id>".
import { checkAvatar } from './avatars.mjs';
import { CollabError, MAX_NAME, MAX_TEXT, messageAttachments, quotePrefix } from './store.mjs';
import { oversizedNote } from './attachments.mjs';
import { ChannelApprovals, parseCard, permissionPurpose } from './approvals.mjs';
import { credentialHash, rowToExternal } from './roster.mjs';
import { isBoardMessage } from './bridge-tasks.mjs';


export const WS_PATH = '/cloud-web/ws';
// Declared to cc-connect. 'buttons' is declared so permission prompts arrive as
// a `buttons` frame (bridge platform/cloud-web SendWithButtons) instead of plain
// text (#120); cards are not declared, so cc-connect degrades them to text
// (bridge docs/cloud-web.md "Handshake").
export const CAPABILITIES = ['text', 'reconstruct_reply', 'typing', 'preview', 'update_message', 'delete_message', 'reply_in_place', 'buttons', 'dispatch_mode', 'queue'];
// Permission decisions the Channel page and text replies may send. Values are the
// button data cc-connect's sendPermissionPrompt uses (bridge core/engine.go).
/**
 * Team mode E (#139): the bridge asks for a chat room's workspaces and creates the next one
 * through `team_workspace` frames (bridge/platform/cloud-web/protocol.go), so workspaces live
 * only here. Needs team mode A's rooms.parent_id and store.createWorkspace (PR #134); without
 * them the capability is not advertised and a stray frame is answered "unsupported".
 */
export const CAP_TEAM_WORKSPACE = 'team_workspace';
export function supportsWorkspaces(store) { return typeof store?.createWorkspace === 'function'; }
/**
 * Bot -> channel images, files and voice clips (bridge platform/cloud-web SendImage /
 * SendFile / SendAudio). Advertised only when the gateway has an attachment store; the
 * bytes are saved there and shown in the Channel page like an uploaded attachment.
 */
export const MEDIA_CAPABILITIES = ['image', 'file', 'audio', 'file_receipt'];
// `format` of an audio frame (cc-connect audioFormatHint: file extension or mime subtype)
// -> mime type the page's <audio> element can play.
const AUDIO_MIME = { mp3: 'audio/mpeg', mpeg: 'audio/mpeg', wav: 'audio/wav', ogg: 'audio/ogg', opus: 'audio/ogg', oga: 'audio/ogg',
  m4a: 'audio/mp4', mp4: 'audio/mp4', aac: 'audio/aac', flac: 'audio/flac', webm: 'audio/webm', amr: 'audio/amr', silk: 'audio/silk' };
export function audioMime(format) {
  const f = String(format ?? '').toLowerCase().replace(/^\./, '').replace(/^audio\//, '');
  return AUDIO_MIME[f] ?? (f ? `audio/${f.replace(/[^a-z0-9.+-]/g, '')}` : 'audio/mpeg');
}

export const PERM_DECISIONS = { allow: 'perm:allow', deny: 'perm:deny', allow_all: 'perm:allow_all' };
// #2841: shown beside allow_all on a bridge member's card. The page asks for it; the bridge only ever sees allow_all
// (the channel's level is set to full here first), so it is not a PERM_DECISIONS key.
export const CHANNEL_DECISION = 'allow_channel';

function normalizeBotCli(raw) {
  if (typeof raw !== 'string') return '';
  const s = raw.trim().toLowerCase();
  if (!/^[a-z0-9_-]{1,32}$/.test(s)) return '';
  if (s === 'claudecode') return 'claude';
  if (s === 'deepseek') return 'dsh';
  return s;
}

function normalizeBotModel(raw) {
  if (typeof raw !== 'string') return '';
  return raw.trim().slice(0, 128);
}
const REGISTER_TIMEOUT_MS = 10_000;
const WS_BAD_REGISTER = 4002;
const WS_REPLACED = 4003;
// cc-connect status notices that teammates never see (discord.go isBotNotice).
export const NOTICE_PREFIXES = ['📬', '✅', '↪', '⏳', '🔄', '⏹', '⏸'];
// "model · usage" footer cc-connect appends (discord.go botFooter).
const FOOTER = /(?:^|\n+)\*[^*\n]*·[^*]*\*\s*$/s;
export const PROGRESS_PREFIX = '__cc_connect_progress_card_v1__:';
// cancelled (#913): a card whose turn was cut without an outcome — a restarted bridge, a
// cancelled DSH job. page.html styles it like any other card state.
const CARD_STATES = { running: '处理中', completed: '已完成', failed: '失败', cancelled: '已取消', aborted: '已打断', stopped: '已停止' };
const RESERVED_IDS = new Set(['user', 'system']);

export function roomKey(roomId) { return `room-${roomId}`; }

/**
 * #1023: chat_type for a frame from this room — "direct" for a private chat (the bridge's
 * documented DM value, bridge/platform/cloud-web/cloudweb.go Direct), else "group".
 */
/**
 * #2751: the channel's folders for a bot's message frame: work_dir (the main folder; a workspace uses its
 * channel's) and add_dirs (extra folders, maybe []). {} when the owner chose no folder, so the bridge keeps the role's own.
 */
export function folderFields(store, roomId) {
  const main = store?.boundPath?.(roomId);
  return main ? { work_dir: main, add_dirs: store.extraPaths(roomId) } : {};
}

/**
 * #2841: the permission level chosen for this member in the channel, as the `access` field of a chat frame.
 * {} when none was chosen (the bridge then uses the member's own level) or when the bridge said the member's CLI
 * cannot switch (table = the bridge's access table, Map by member id; unknown table = send it, an old bridge ignores it).
 */
export function accessFields(store, roomId, memberId, table) {
  const level = store?.accessChoice?.(roomId, memberId);
  if (!level) return {};
  if (table !== undefined && !table.get(memberId)?.levels) return {};
  return { access: level };
}

function hasFullAccessLevel(table, memberId) {
  const levels = table?.get?.(memberId)?.levels;
  return levels !== undefined && levels !== null && typeof levels === 'object' && Object.hasOwn(levels, 'full') && Boolean(levels.full);
}

export function chatType(store, roomId) { return store?.dmMember?.(roomId) !== undefined ? 'direct' : 'group'; }

/** Room id from a frame's reply_ctx or session_key ("<platform>:room-<id>"), or undefined. */
export function roomOf(frame, store) {
  const sk = frame.session_key;
  const candidates = [frame.reply_ctx, typeof sk === 'string' && sk.includes(':') ? sk.split(':')[1] : undefined];
  for (let raw of candidates) {
    if (typeof raw !== 'string') continue;
    if (raw.startsWith('room-')) raw = raw.slice(5);
    if (/^\d+$/.test(raw) && store.room(Number(raw)) !== undefined) return Number(raw);
  }
  return undefined;
}

/** cc-connect progress card payload → { text, card } or undefined. */
export function progressCard(content) {
  if (!content.startsWith(PROGRESS_PREFIX)) return undefined;
  let p;
  try { p = JSON.parse(content.slice(PROGRESS_PREFIX.length)); } catch { return undefined; }
  if (p === null || typeof p !== 'object') return undefined;
  return progressCardOf(p);
}

/**
 * Progress card payload object ({ agent, state, steps, elapsed_sec, items }) → { text, card }.
 * Shared by bridge cards above and DSH/CLI member turns (dsh-member.mjs), so both render alike.
 */
export function progressCardOf(p) {
  const state = p.state in CARD_STATES ? p.state : 'running';
  const steps = Number.isInteger(p.steps) ? p.steps : 0;
  const sec = Number.isInteger(p.elapsed_sec) ? p.elapsed_sec : 0;
  const lines = [`第 ${steps} 步 · ${sec >= 60 ? `${Math.floor(sec / 60)}分${String(sec % 60).padStart(2, '0')}秒` : `${sec}秒`}`];
  const items = Array.isArray(p.items) ? p.items : (p.entries ?? []).filter(e => typeof e === 'string').map(text => ({ text }));
  for (const it of items) {
    const text = String(it?.text ?? '').replace(/\s+/g, ' ').trim();
    if (!text && it?.kind !== 'tool_use' && it?.kind !== 'tool_result') continue;
    const tool = String(it.tool ?? '').trim();
    lines.push(`${it.kind === 'tool_use' ? '🔧' : it.kind === 'error' ? '❌' : '•'} ${tool ? tool + (text ? ' — ' : '') : ''}${text.slice(0, 120)}`);
  }
  const agent = String(p.agent ?? 'Agent').trim() || 'Agent';
  const run = toolSteps(items);
  const isBoard = agent.startsWith('📋') && run.length === 0 && steps === 0 && sec === 0 && lines.length > 1;
  const brief = [lines[0], ...briefSteps(run, state)].join('\n');
  const chips = stepChips(run, state);
  const card = isBoard
    ? { text: lines.slice(1).join('\n'), card: JSON.stringify({ kind: 'board', title: agent, state }) }
    : { text: lines.join('\n'), card: JSON.stringify({ title: `${agent} · ${CARD_STATES[state]}`, state, steps, elapsed_sec: sec, brief, chips }) };
  // Bridge task card (cloud-web public_progress.go): its members feed the task board (tasks.mjs fromCard).
  return Array.isArray(p.task_members) ? { ...card, members: p.task_members } : card;
}

/**
 * Tool steps of a turn, in order: each tool_use opens a step, its tool_result (same tool, else
 * the last open one) closes it as succeeded/failed, an error fails the last open step. Same
 * pairing as the Discord card (bridge/platform/discord/progress.go buildDiscordProgressBrief,
 * discordProgressItemFailed). Each step keeps its call and output text for the step chips.
 */
function toolSteps(items) {
  const steps = [];
  const open = tool => {
    for (let i = steps.length - 1; i >= 0; i--) if (steps[i].state === 0 && (tool === '' || steps[i].tool === tool)) return i;
    return -1;
  };
  const failed = it => typeof it.success === 'boolean' ? !it.success
    : (Number.isInteger(it.exit_code) && it.exit_code !== 0) || ['failed', 'failure', 'error'].includes(String(it.status ?? '').trim().toLowerCase());
  // #1616: the full call and output, lines kept (a heredoc, a listing); stepChips cuts them to fit the card.
  const clip = v => String(v ?? '').replace(/\r\n?/g, '\n').trim();
  for (const it of items) {
    if (it === null || typeof it !== 'object') continue;
    const tool = String(it.tool ?? '').trim();
    // #3140: a built-in guard's denial ([hook-deny], bash-guard.py) stopped the call before
    // it ran — a rule working as intended, not a failure. State 3 keeps it out of the
    // user-visible error lines; the output drops the machine tag.
    // Only a failed call whose first line carries the tag: a command that prints or greps the
    // tag (this source, a log) keeps its own result.
    const outcome = (it, st) => {
      const output = clip(it.text);
      if (st !== 2 || !output.split('\n', 1)[0].includes('[hook-deny]')) return { state: st, output };
      return { state: 3, output: output.replace(/\[hook-deny\] ?/, '') };
    };
    if (it.kind === 'tool_use') steps.push({ tool, state: 0, input: clip(it.text), output: '' });
    else if (it.kind === 'tool_result') {
      const st = failed(it) ? 2 : 1;
      // A repeated result updates its closed step, not another execution.
      let i = open(tool);
      if (i < 0) i = steps.findLastIndex(s => tool === '' || s.tool === tool);
      const next = outcome(it, st);
      if (i >= 0) Object.assign(steps[i], next);
      else steps.push({ tool, input: '', ...next });
    } else if (it.kind === 'error') {
      const i = open('');
      if (i >= 0) Object.assign(steps[i], outcome(it, 2));
    }
  }
  return steps;
}

/**
 * The 简略 view of a progress card, one line per tool step: tool name and
 * 成功/失败 (进行中 while the turn runs), no command text or output.
 */
function briefSteps(steps, state) {
  return steps.map(s => {
    const name = (s.tool || '工具').slice(0, 120);
    if (s.state === 1) return `✅ ${name} · 成功`;
    if (s.state === 2) return `❌ ${name} · 失败`;
    if (s.state === 3) return `⛔ ${name} · 被规则拦下`;
    return state === 'running' ? `🔧 ${name} · 进行中` : `🔧 ${name}`;
  });
}

/** Step chips for the DSH page (#125, owner's 11:53 sample): tool, outcome, call and output per step. */
function stepChips(steps, state) {
  // #1616: the newest steps keep their whole call and output (opened from the step list, a long
  // output folded there); once the card would pass half a message's limit (store MAX_TEXT), older
  // steps fall back to one line of 120 characters, as before.
  let budget = MAX_TEXT / 2;
  const fit = v => {
    if (!v) return v;
    if (v.length <= budget) { budget -= v.length; return v; }
    budget = 0;
    const line = v.replace(/\s+/g, ' ');
    return line.length > 120 ? `${line.slice(0, 119)}…` : line;
  };
  const sized = steps.map(() => ({}));
  for (let i = steps.length - 1; i >= 0; i--) sized[i] = { input: fit(steps[i].input), output: fit(steps[i].output) };
  return steps.map((s, i) => ({
    tool: (s.tool || '工具').replace(/\s+/g, ' ').slice(0, 120),
    state: s.state === 1 ? 'ok' : s.state === 2 ? 'failed' : state === 'running' && s.state !== 3 ? 'running' : 'unknown',
    ...(sized[i].input ? { input: sized[i].input } : {}),
    ...(sized[i].output ? { output: sized[i].output } : {}),
  }));
}

/** reply_to_* frame fields for a reply (store.quote result); {} for a plain message. */
function replyToFields(quoted, hub, msg) {
  if (msg.reply_to == null) return {};
  const ref = hub.store.message(msg.reply_to);
  // A deleted original, or one from another room, names nobody (bridge hub_message.go reply rule).
  if (ref === undefined || ref.deleted || ref.room_id !== msg.room_id) return { reply_to_id: String(msg.reply_to), reply_to_gone: true };
  const fields = { reply_to_id: String(ref.id), reply_to_author: hub.messageAuthorName(ref), reply_to_text: ref.text ?? quoted?.text ?? '' };
  if (ref.author_kind === 'role') fields.reply_to_role_id = ref.author;
  return fields;
}

/** The room's members as the bridge reads them (bridge/platform/cloud-web/mentions.go hubMember). */
function wireMembers(members) {
  return members.map(m => (m.mentionId ? { id: m.id, name: m.name, mention_id: m.mentionId } : { id: m.id, name: m.name }));
}

export class CloudWebGateway {
  /**
   * @param hub - Hub instance.
   * @param options - { token: shared bot token (empty disables the gateway), logger }.
   */
  constructor(hub, { token, logger, files }) {
    this.hub = hub;
    /** #144: Attachments store; its wire() adds images/files to a forwarded message. */
    this.files = files;
    this.token = token;
    this.logger = logger;
    /** member id -> { ws, member } */
    this.bots = new Map();
    /** Every accepted socket, registered or not, so closeAll() reaches one still mid-register too. */
    this.sockets = new Set();
    /** Set by closeAll(): the plugin is torn down and its store closed; late frames are dropped. */
    this.closed = false;
    /** #1798: ids of messages held while the first start is prepared (hold/release); undefined = not holding. */
    this.held = undefined;
    /** #120: permission cards, shared with DSH members (approvals.mjs); meta = { gateway, bot, sessionKey } */
    this.approvals = ChannelApprovals.of(hub);
    /** Tasks (#139 B), set by the plugin; `task` frames act through it. */
    hub.onMessage(message => this.onNew(message));
  }

  /**
   * Who a request comes from: { shared: true } with the shared bot token (bothouse roles),
   * { member: row } with an external member's own credential (#321), undefined with neither.
   */
  authorize(req, url) {
    const header = req.headers.authorization ?? '';
    const bearer = header.startsWith('Bearer ') ? header.slice(7) : undefined;
    const presented = bearer ?? req.headers['x-cloud-web-token'] ?? url.searchParams.get('token');
    if (typeof presented !== 'string' || presented === '') return undefined;
    if (this.token && timingSafeEqualString(presented, this.token)) return { shared: true };
    const member = this.hub.store.memberByCredential(credentialHash(presented));
    return member === undefined ? undefined : { member };
  }

  authorized(req, url) { return this.authorize(req, url) !== undefined; }

  /** Own one upgraded socket: register handshake, then frames until close. auth: what authorize() returned. */
  accept(ws, url, auth) {
    if (this.closed) { ws.close(1001, 'server shutdown'); return; }
    this.sockets.add(ws);
    let bot;
    const timer = setTimeout(() => ws.close(WS_BAD_REGISTER, 'register timeout'), REGISTER_TIMEOUT_MS);
    ws.on('message', (data, isBinary) => {
      if (isBinary || this.closed) return;
      let frame;
      try { frame = JSON.parse(String(data)); } catch { return; }
      if (frame === null || typeof frame !== 'object') return;
      if (bot === undefined) {
        clearTimeout(timer);
        bot = this.register(ws, url, frame, auth);
        return;
      }
      if (this.bots.get(bot.member.id) !== bot) return;
      this.fromBot(bot, frame).catch((error) => {
        this.logger.warn('collab: cloud-web frame from %s failed: %s', bot.member.id, error?.message ?? error);
      });
    });
    ws.on('close', () => {
      clearTimeout(timer);
      this.sockets.delete(ws);
      if (this.closed) return;
      if (bot !== undefined && this.bots.get(bot.member.id) === bot) {
        this.bots.delete(bot.member.id);
        this.hub.setOnline(bot.member.id, false);
        // #121: a cc-connect that drops mid-stream never commits or deletes its preview.
        this.hub.dropDrafts('role', bot.member.id);
        // #1884: a member of this host went offline; the plugin checks the bridge is still there (plugin.mjs).
        if (bot.member.kind === 'dsh') this.onMemberLost?.(bot.member);
      }
    });
    ws.on('error', (error) => { this.logger.warn('collab: cloud-web socket error: %s', error?.message ?? error); });
  }

  register(ws, url, frame, auth) {
    // #321: an external member's own credential names the member; its name, channel and mention id
    // are the ones in the roster, whatever the URL says.
    if (auth?.member !== undefined) {
      if (frame.type !== 'register') {
        send(ws, { type: 'register_ack', ok: false, error: 'bad register' });
        ws.close(WS_BAD_REGISTER, 'bad register');
        return undefined;
      }
      return this.admit(ws, { ...rowToExternal(auth.member), online: true });
    }
    const project = typeof frame.project === 'string' ? frame.project : '';
    const id = clean(url.searchParams.get('bot') || project).slice(0, MAX_NAME);
    const existing = this.hub.members.get(id);
    // The shared token cannot take the place of a stored external or removed member.
    if (frame.type !== 'register' || !id || RESERVED_IDS.has(id) || existing?.external
      || (existing ? existing.kind !== 'bot' && existing.kind !== 'dsh' : this.hub.store.member(id)?.removed)) {
      send(ws, { type: 'register_ack', ok: false, error: 'bad register' });
      ws.close(WS_BAD_REGISTER, 'bad register');
      return undefined;
    }
    const roomParam = url.searchParams.get('room');
    const roomId = roomParam === null ? undefined : Number(roomParam.replace(/^room-/, ''));
    if (roomId !== undefined && (!Number.isSafeInteger(roomId) || this.hub.store.room(roomId) === undefined)) {
      send(ws, { type: 'register_ack', ok: false, error: 'unknown room' });
      ws.close(WS_BAD_REGISTER, 'unknown room');
      return undefined;
    }
    const rooms = roomId === undefined ? [] : [this.hub.store.settingsRoom(roomId)];
    const name = clean(url.searchParams.get('name') ?? '').slice(0, MAX_NAME) || existing?.name || id;
    // @-mentions resolve by name, so a bot may not reuse another member's name.
    if (this.hub.memberList().some(m => m.id !== id && (!rooms.length || !m.rooms?.length || rooms.some(r => m.rooms.includes(r))) && m.name.toLowerCase() === name.toLowerCase())) {
      send(ws, { type: 'register_ack', ok: false, error: `name ${name} is already used by another member` });
      ws.close(WS_BAD_REGISTER, 'name taken');
      return undefined;
    }
    const mentionId = url.searchParams.get('mention_id') ?? '';
    // avatar=<built-in slug> or an http(s) image URL (cc-connect's own library); anything else falls back to the initial badge.
    let avatar = '';
    try { avatar = checkAvatar(url.searchParams.get('avatar'), { allowUrl: true }); } catch { avatar = ''; }
    // voter: the bridge project, as which its agent cites memories (memvote.py CC_PROJECT; memory-sources.mjs).
    const mention = /^\d+$/.test(mentionId) ? mentionId : '';
    const cli = normalizeBotCli(frame?.metadata?.agent_type ?? frame?.metadata?.cli);
    const model = normalizeBotModel(frame?.metadata?.model);
    // #1662: a member stored here (kind 'dsh') is the bothouse role of that id: it keeps its entry and comes online.
    const member = existing?.kind === 'dsh'
      ? {
          ...existing,
          ...(cli && !existing.cli ? { cli } : {}),
          ...(model ? { model } : {}),
          mentionId: mention,
          online: true,
          voter: project || id,
        }
      : {
          id,
          name,
          rooms,
          kind: 'bot',
          mentionId: mention,
          online: true,
          ...(cli ? { cli } : {}),
          ...(model ? { model } : {}),
          ...(avatar ? { avatar } : {}),
          voter: project || id,
        };
    return this.admit(ws, member);
  }

  /** The member is who it says: take its socket (replacing an older one) and bring it online. */
  admit(ws, member) {
    const { id } = member;
    const bot = { ws, member };
    const old = this.bots.get(id);
    this.bots.set(id, bot);
    if (old !== undefined) old.ws.close(WS_REPLACED, 'replaced by new connection');
    const capabilities = [...CAPABILITIES, ...(this.files ? MEDIA_CAPABILITIES : []), ...(supportsWorkspaces(this.hub.store) ? [CAP_TEAM_WORKSPACE] : [])];
    send(ws, { type: 'register_ack', ok: true, capabilities, server: { name: 'conest-dsh-collab' } });
    this.hub.setMember(member);
    // #2230: its role runs with the account picked for its CLI (a role added or restarted since the pick).
    this.onAdmit?.(member);
    // #1662: who is who, so the bridge shows its bot's @ as names (bridge hub_message.go displayMentions).
    send(ws, { type: 'roster', members: wireMembers(this.hub.routable()) });
    // #2185: held at a fresh start that has no first-start preparation (a bridge already running): the first
    // member online takes them. While preparing, they wait for its end: the bridge restarts once more meanwhile.
    if (this.releaseOnAdmit && this.held?.length) this.release();
    // A reconnect means a restarted cc-connect; its last typing_stop may be lost.
    for (const room of this.hub.thinking.keys()) this.hub.setThinking(room, id, false);
    // ...and its half-streamed text previews (also those left by a hub restart) will never be committed.
    this.hub.dropDrafts('role', id);
    // ...and its pending permission requests are gone with the old process.
    this.approvals.expireWhere(p => p.meta?.gateway === this && p.meta.bot === id);
    // ...and the progress cards it already posted would stay 「处理中」 forever: the old
    // process held the only handle, and the turn it resumes posts a second card (#913).
    this.closeStaleCards(id);
    return bot;
  }

  /**
   * #913: close the progress cards a bot left running. A restarted cc-connect keeps no
   * message ids, so nothing will ever edit those rows again, while its resumed turn posts
   * a fresh card; the room then shows two 「处理中」 and no way to tell which is alive.
   * They are closed as 已取消 (page.html already styles that state) and keep their steps,
   * plus a line saying the turn was cut, so the history stays readable.
   *
   * Every card row this member posted is looked at, not the last page of one room: the
   * room may have carried a hundred messages since (a busy channel, a workshop), and a
   * running card there must still be closed. Only this member's own rows are touched,
   * and only rows still `running`: a card the resumed turn reopens by its own handle goes
   * back to 处理中 on the next frame.
   */
  closeStaleCards(memberId) {
    for (const row of this.hub.store.authorCards('role', memberId)) {
      let card;
      try { card = JSON.parse(row.card); } catch { continue; }
      // A permission card a hub restart left pending: its asker is gone, and next to the
      // reconnected bot's new prompt it reads as the same request asked twice (#1017).
      if (card?.kind === 'permission' && card.state === 'pending' && !this.approvals.pending.has(row.id)) {
        this.approvals.close(row.id, 'expired', row);
        continue;
      }
      if (card?.state !== 'running') continue;
      const note = '⏹ 已中断（桥重启），这一步不会再更新';
      const brief = typeof card.brief === 'string' && card.brief !== '' ? `${card.brief}\n${note}` : note;
      // The stored title is already rendered ("CC · 处理中"): swap only its state label,
      // so the card keeps its agent name.
      const label = ` · ${CARD_STATES[card.state] ?? ''}`;
      const agent = typeof card.title === 'string' && card.title.endsWith(label) ? card.title.slice(0, -label.length) : (card.title ?? 'Agent');
      // A cut turn reports no outcome for its open steps.
      const chips = Array.isArray(card.chips) ? card.chips.map(c => c?.state === 'running' ? { ...c, state: 'unknown' } : c) : card.chips;
      this.hub.edit(row.id, 'role', memberId, `${row.text}\n${note}`, JSON.stringify({ ...card, state: 'cancelled', title: `${agent} · ${CARD_STATES.cancelled}`, brief, chips }));
    }
  }

  /** #1798: the first start is being prepared: hold people's messages to rooms with no member online yet. */
  hold() { this.held ??= []; }

  /** #2185: true = the first member online also ends the hold (plugin.mjs, a fresh start). */
  releaseOnAdmit = false;

  /** #1798: the first start is over: deliver the held messages as if they were just sent. */
  release() {
    const ids = this.held ?? [];
    this.held = undefined;
    for (const id of ids) {
      const row = this.hub.store.message(id);
      if (row !== undefined) this.onNew(row);
    }
  }

  /** Forward one new channel message to every connected bot except its author. */
  onNew(msg) {
    if (msg.author_kind === 'system' || msg.card !== null) return;
    if (this.held !== undefined && msg.author_kind === 'user' && !this.hub.routableIn(msg.room_id).some(m => this.bots.has(m.id))) {
      this.held.push(msg.id);
      // #2226: no member at all (no CLI found on this machine): 「还在准备」 read as if one were coming by itself.
      const text = this.hub.routableIn(msg.room_id).length === 0
        ? '这条先记着：现在还没有成员能回话（见上面那条）。装好并登录一个命令行后，成员会自动加进来并回这条。'
        : '还在准备，准备好会接着回这条。';
      this.hub.post(msg.room_id, { authorKind: 'system', author: 'system', name: '系统', text });
      return;
    }
    // #321: a person calls an external member that is not connected: say so in the channel.
    if (msg.author_kind === 'user') {
      for (const m of this.hub.routableIn(msg.room_id)) {
        if (this.bots.has(m.id) || !mentionsMember(msg.text, m)) continue;
        if (m.external) this.hub.post(msg.room_id, { authorKind: 'system', author: 'system', name: '系统', text: `${m.name} 暂时离线，未收到这条消息。` });
        // #1797: a member of this host whose bothouse role is not connected (no model key yet, the bridge
        // stopped): the plugin says what is missing and tries again (plugin.mjs onOfflineMember).
        else if (m.kind === 'dsh') {
          if (m.login && msg.author === 'owner') this.onLoginNeeded?.(m, msg);
          else this.onOfflineMember?.(m, msg);
        }
      }
    }
    if (this.bots.size === 0) return;
    const fromAgent = msg.author_kind === 'role';
    // The owner's text reply to a pending permission prompt goes the same way as a button click.
    const answered = this.approvals.answerByText(msg);
    let text = msg.text;
    if (fromAgent) {
      if (NOTICE_PREFIXES.some(p => text.trimStart().startsWith(p))) return;
      text = text.replace(FOOTER, '').trim();
      if (!text) return;
    }
    const members = this.hub.routableIn(msg.room_id);
    const room = this.hub.store.room(msg.room_id);
    const author = this.hub.members.get(msg.author);
    const metas = messageAttachments(msg);
    const attached = metas.length && this.files ? this.files.wire(metas) : {};
    // #197: a file too big for the frame travels as its path on this machine instead.
    const tooBig = metas.length && this.files ? oversizedNote(this.files.oversized(metas)) : '';
    const quoted = this.hub.store.quote(msg);
    // The replied-to row's id (same id space as a task card's preview_handle and a reply_ack),
    // so the bridge can find the work it belongs to (core.Message.Reference, reply_task.go).
    const replyTo = replyToFields(quoted, this.hub, msg);
    const quote = quotePrefix(quoted && { ...quoted, name: replyTo.reply_to_author ?? quoted.name });
    const authorName = this.hub.messageAuthorName(msg);
    // #1798: who answers a message calling no one here (the room's primary role, or its only agent);
    // the bridge gives it that member alone (hub_message.go readHubMessage).
    const defaultReply = fromAgent ? undefined : this.hub.defaultReplyIn(msg.room_id)?.id;
    // #1662: the raw text and the room's members go to every bot in the room; the bridge decides who
    // the message calls and how each bot reads it (bridge/platform/cloud-web/hub_message.go).
    // #2226: a member whose CLI is not logged in (需登录, hub.setLogin) would answer with the CLI's raw 401:
    // it is not given the message; when it is the one called, the plugin says how to log in (onLoginNeeded).
    const needLogin = new Set(members.filter(m => m.login && !m.external).map(m => m.id));
    if (needLogin.size && msg.author_kind === 'user' && msg.author === 'owner') {
      for (const m of members) if (mentionsMember(text, m) && needLogin.has(m.id) && this.bots.has(m.id)) this.onLoginNeeded?.(m, msg);
    }
    for (const { ws, member } of this.bots.values()) {
      if (!members.some(m => m.id === member.id)) continue;
      if (needLogin.has(member.id)) continue;
      if (fromAgent && msg.author === member.id) continue;
      if (answered.has(member.id)) continue;
      const frame = {
        type: 'message', msg_id: `hub-${msg.id}`, chat_id: roomKey(msg.room_id), chat_type: chatType(this.hub.store, msg.room_id),
        user_id: msg.author, user_name: authorName, content: text, reply_ctx: roomKey(msg.room_id),
        from_bot: fromAgent, members: wireMembers(members), ...attached, ...replyTo,
        // #2751: an external bot runs elsewhere; it gets no path on this computer.
        ...(member.external ? {} : { ...folderFields(this.hub.store, msg.room_id), ...this.accessOf(msg.room_id, member.id) }),
      };
      // #2186 审稿 P0-3: a friend the owner let in. The bridge takes it on this gateway's word (allow_from
      // names the owner only) and never lets it run commands or answer permission prompts.
      if (!fromAgent && msg.author_kind === 'user' && msg.author !== 'owner') frame.guest = true;
      // #321: a bothouse role's bridge works out who is called; an external bot is told (docs/external-member.md).
      if (member.external) frame.mentioned = mentionsMember(text, member);
      if (quote) frame.quote = quote;
      if (tooBig) frame.note = tooBig;
      if (room !== undefined) frame.chat_name = room.name.replace(/\s+/g, ' ');
      if (author?.mentionId) frame.user_mention_id = author.mentionId;
      if (defaultReply !== undefined) frame.default_reply = defaultReply;
      send(ws, frame);
    }
  }

  /** #2841: the `access` field of a chat frame to `memberId` in `roomId` (see accessFields). */
  accessOf(roomId, memberId) {
    this.access?.touch?.();
    return accessFields(this.hub.store, roomId, memberId, this.access?.table?.());
  }

  /**
   * Deliver a system message to one connected bot as a mention (#139 B task
   * reminder); onNew never forwards system rows. False when the bot is offline.
   */
  nudge(memberId, msg) {
    const bot = this.bots.get(memberId);
    if (bot === undefined || !this.hub.routableIn(msg.room_id).some(m => m.id === memberId)) return false;
    const room = this.hub.store.room(msg.room_id);
    const frame = {
      type: 'message', msg_id: `hub-${msg.id}`, chat_id: roomKey(msg.room_id), chat_type: chatType(this.hub.store, msg.room_id),
      user_id: msg.author, user_name: msg.name, content: msg.text,
      reply_ctx: roomKey(msg.room_id), mentioned: true, from_bot: false, ...folderFields(this.hub.store, msg.room_id), ...this.accessOf(msg.room_id, memberId),
    };
    if (room !== undefined) frame.chat_name = room.name.replace(/\s+/g, ' ');
    send(bot.ws, frame);
    return true;
  }

  /** Answer one team_workspace frame (see CAP_TEAM_WORKSPACE): op list | create | claim | release | delete | messages. */
  teamWorkspace(d) {
    const { store } = this.hub;
    if (!supportsWorkspaces(store)) return { ok: false, error: 'unsupported' };
    const id = roomOf(d, store);
    if (id === undefined) return { ok: false, error: 'room-missing' };
    const self = store.room(id);
    const view = r => ({ id: roomKey(r.id), name: r.name });
    try {
      if (d.op === 'dispatch_mode') return { ok: true, ...store.dispatchSetting(id) };
      if (d.op === 'list') {
        // One shared pool per server: every workspace with its owner ("" = free, released after
        // its last task); active and paused stay 0: the bridge keeps the tasks (#1662), so the bridge
        // adopts only a free one and never claims a workspace another chat channel owns.
        const rooms = store.rooms().filter(r => r.kind === 'workspace' && r.id !== id).map(r => {
          const owner = store.workspaceOwner(r.id);
          return {
            ...view(r), parent_id: r.parent_id == null ? '' : roomKey(r.parent_id),
            owner: owner == null ? '' : roomKey(owner),
          };
        });
        return { ok: true, self: view(self), rooms };
      }
      if (d.op === 'claim') {
        // The chat channel handing off to a free pool workspace becomes its owner, so the unified
        // exit (team-exit.mjs) sends the workspace's asks and reports there; one another chat
        // channel owns is refused (error workspace-owned).
        const raw = String(d.workspace_id ?? '').replace(/^room-/, '');
        if (!/^\d+$/.test(raw)) return { ok: false, error: 'room-missing' };
        const w = store.claimWorkspace(id, Number(raw), { bridge: true });
        this.hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { ok: true, room: { ...view(w), claim: store.claimId(w.id) } };
      }
      if (d.op === 'release') {
        // The bridge reset the workspace lead's session after its last task: back to the pool,
        // its sessions cleared. Refused (error busy) while tasks are in work there, and (error
        // stale-claim) when d.claim names an earlier claim than the current one.
        if (self.kind !== 'workspace') return { ok: false, error: 'not-workspace' };
        const claim = d.claim == null || d.claim === '' ? null : String(d.claim);
        // park (core ParkTeamWorkspace): its tasks are paused, not finished; they stop counting first.
        const released = store.releaseWorkspace(id, claim);
        if (released) this.hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { ok: true, room: view(self) };
      }
      if (d.op === 'delete') {
        // #1904: the bridge found the workspace idle (no task in work, none paused there): it leaves
        // the list for good. Refused (error workspace-busy) when a chat channel owns it here.
        if (self.kind !== 'workspace') return { ok: false, error: 'not-workspace' };
        store.removeWorkspace(id);
        this.hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { ok: true, room: view(self) };
      }
      if (d.op === 'messages') {
        // #1788: before the bridge deletes an idle workspace it archives it, and the archive wants
        // the room's whole history. One page at a time, oldest first; `before` is the oldest id of
        // the page just read. Rows look like publicMessage rows so the bridge maps them the same way.
        const raw = d.before == null ? '' : String(d.before).replace(/^hub-/, '');
        const before = /^\d+$/.test(raw) ? Number(raw) : undefined;
        const messages = store.page(id, before, Number(d.limit) || 200).map(r => ({
          id: `hub-${r.id}`, author_kind: r.author_kind, author: r.author, name: this.hub.messageAuthorName(r),
          text: r.text, created_at: r.created_at,
          ...(messageAttachments(r).length ? { attachments: messageAttachments(r).map(a => ({ name: a.name })) } : {}),
        }));
        return { ok: true, messages };
      }
      if (d.op === 'create') {
        // A's createWorkspace numbers 工作区n+1 itself; the bridge takes the name it gets back.
        const w = store.createWorkspace(id, { bridge: true });
        this.hub.emit({ type: 'rooms', rooms: store.roomsView() });
        return { ok: true, room: { ...view(w), claim: store.claimId(w.id) } };
      }
    } catch (error) {
      return { ok: false, error: error?.code ?? String(error?.message ?? error) };
    }
    return { ok: false, error: 'bad-op' };
  }

  /**
   * Retry a previous trigger for a connected bot (#146). Clears error and delivers the message.
   */
  retry(memberId, msg) {
    const bot = this.bots.get(memberId);
    if (bot === undefined) return false;
    this.hub.setError(memberId, undefined);
    return this.nudge(memberId, msg);
  }

  /**
   * #148: the owner withdrew a message. Every connected bot gets a recall for
   * it; a bridge stops the turn that message started, or drops it from its
   * queue, and ignores it otherwise (core/engine.go handleMessageRecall).
   * Returns the ids of the bots told.
   */
  recall(msgId) {
    const told = [];
    for (const [id, { ws }] of this.bots) {
      send(ws, { type: 'message_recall', msg_id: `hub-${msgId}` });
      told.push(id);
    }
    return told;
  }

  /** The room's roles each start a fresh conversation: the bridge's /new, as an @ to every bot there. Returns their names. */
  renew(roomId) {
    const room = this.hub.store.room(roomId);
    const told = [];
    for (const { ws, member } of this.bots.values()) {
      if (!this.hub.routableIn(roomId).some(m => m.id === member.id)) continue;
      send(ws, { type: 'message', msg_id: `renew-${roomId}-${Date.now()}-${member.id}`, chat_id: roomKey(roomId), chat_type: chatType(this.hub.store, roomId),
        user_id: 'owner', user_name: 'Owner', content: '/new', reply_ctx: roomKey(roomId), mentioned: true, from_bot: false, ...(room ? { chat_name: room.name } : {}),
        ...folderFields(this.hub.store, roomId), ...this.accessOf(roomId, member.id) });
      told.push(member.name);
    }
    return told;
  }

  async fromBot(bot, d) {
    const member = this.hub.members.get(bot.member.id) ?? bot.member;
    switch (d.type) {
      case 'ping': send(bot.ws, { type: 'pong' }); return;
      case 'permission_resolved': {
        // #1662: the owner answered this bot's permission prompt in text and the bridge applied it
        // (core/engine.go handlePendingPermission); close the card shown for it.
        if (typeof d.session_key !== 'string' || !d.session_key) return;
        this.approvals.settleWhere(p => p.meta?.gateway === this && p.meta.bot === member.id && p.meta.sessionKey === d.session_key && !p.meta.question,
          String(d.decision ?? ''));
        return;
      }
      case 'question_resolved': {
        if (typeof d.session_key !== 'string' || !d.session_key || !Number.isInteger(d.question_index)) return;
        this.approvals.settleWhere(p => p.meta?.gateway === this && p.meta.bot === member.id && p.meta.sessionKey === d.session_key &&
          p.meta.question && (p.meta.questionIndex === undefined || p.meta.questionIndex === d.question_index), 'answered');
        return;
      }
      case 'reply': {
        const room = roomOf(d, this.hub.store);
        // #2618: a reply with ref_id waits in the bridge's outbox for this ack; answer "stored nothing"
        // so a reply to a room that is gone does not sit at the head of that queue.
        if (typeof d.content !== 'string' || room === undefined) { sendPostedMessageAck(bot.ws, d.ref_id); return; }
        const content = ['ask', 'report'].includes(d.kind) ? `[${d.kind}]\n${d.content}` : d.content;
        const whole = content.trim();
        if (!whole) { sendPostedMessageAck(bot.ws, d.ref_id); return; }
        // Over the store's MAX_TEXT: post it as several rows, never drop it (user 11-26: 超限照发不砍并报警).
        const parts = [];
        for (let i = 0; i < whole.length;) {
          let end = Math.min(i + MAX_TEXT, whole.length);
          // SQLite replaces isolated surrogates: keep a supplementary character in one row.
          if (end < whole.length && /[\uD800-\uDBFF]/.test(whole[end - 1]) && /[\uDC00-\uDFFF]/.test(whole[end])) end--;
          parts.push(whole.slice(i, end));
          i = end;
        }
        if (parts.length > 1) console.warn(`[collab] reply from ${member.id} is ${whole.length} chars (> ${MAX_TEXT}): posted as ${parts.length} messages`);
        const [text, ...rest] = parts;
        const refKey = typeof d.ref_id === 'string' && d.ref_id ? `reply:${member.id}:${d.ref_id}` : undefined;
        const postRest = () => {
          let id;
          for (let i = 0; i < rest.length; i++) {
            const clientKey = refKey ? `${refKey}:${i + 1}` : undefined;
            id = this.hub.post(room, { authorKind: 'role', author: member.id, name: member.name, text: rest[i], fromTurn: d.agent === true, clientKey }).message.id;
          }
          return id;
        };
        // reply_in_place (#121): the streamed preview becomes this reply; fall back to a new row if it is gone.
        // A frame with ref_id is deduplicated by clientKey (matching preview_start) and acked with the posted row's id.
        const h = d.preview_handle;
        if (typeof h === 'string' && /^\d+$/.test(h)) {
          const row = this.hub.commit(Number(h), 'role', member.id, text, d.agent === true);
          if (row !== undefined) { sendPostedMessageAck(bot.ws, d.ref_id, postRest() ?? row.id); return; }
        }
        const { message } = this.hub.post(room, { authorKind: 'role', author: member.id, name: member.name, text, fromTurn: d.agent === true, clientKey: refKey });
        sendPostedMessageAck(bot.ws, d.ref_id, postRest() ?? message.id);
        return;
      }
      case 'buttons': {
        const room = roomOf(d, this.hub.store);
        if (typeof d.content !== 'string' || room === undefined || typeof d.session_key !== 'string' || !d.session_key) return;
        const text = d.content.trim().slice(0, MAX_TEXT);
        const buttons = (Array.isArray(d.buttons) ? d.buttons.flat() : [])
          .map(b => ({ label: String(b?.Text ?? b?.text ?? ''), data: String(b?.Data ?? b?.data ?? '') }))
          .filter(b => b.label && b.data);
        const decisions = Object.entries(PERM_DECISIONS).filter(([, data]) => buttons.some(b => b.data === data));
        if (!text) return;
        if (decisions.length === 0) {
          const options = buttons.filter(b => /^askq:\d+:\d+$/.test(b.data));
          if (options.length || text.startsWith('❓')) {
            this.approvals.expireWhere(p => p.meta?.gateway === this && p.meta.bot === member.id && p.meta.sessionKey === d.session_key);
            const sessionKey = d.session_key;
            const replyCtx = typeof d.reply_ctx === 'string' ? d.reply_ctx : roomKey(room);
            this.approvals.open({ room, author: member, text, kind: 'question',
              actions: options.map(b => ({ decision: b.data, label: b.label })),
              meta: { gateway: this, bot: member.id, sessionKey, question: true,
                questionIndex: options.length ? Number(options[0].data.split(':')[1]) : undefined },
              onDecide: (answer, by, answerId) => {
                const bot = this.bots.get(member.id);
                if (bot !== undefined) {
                  if (by === 'text') send(bot.ws, { type: 'message', msg_id: `hub-${answerId}`, chat_id: roomKey(room), chat_type: 'group',
                    user_id: 'owner', user_name: 'Owner', content: answer, reply_ctx: replyCtx, mentioned: true, from_bot: false, ...folderFields(this.hub.store, room), ...this.accessOf(room, member.id) });
                  else send(bot.ws, { type: 'card_action', session_key: sessionKey, reply_ctx: replyCtx, action: answer });
                }
              },
            });
            return;
          }
          this.hub.post(room, { authorKind: 'role', author: member.id, name: member.name, text });
          return;
        }
        // cc-connect keeps one pending permission per session: a new prompt supersedes older ones.
        this.approvals.expireWhere(p => p.meta?.gateway === this && p.meta.bot === member.id && p.meta.sessionKey === d.session_key);
        this.access?.touch?.();
        const sessionKey = d.session_key;
        const replyCtx = typeof d.reply_ctx === 'string' ? d.reply_ctx : roomKey(room);
        const canAllowChannel = this.hub.store.boundPath(room) && hasFullAccessLevel(this.access?.table?.(), member.id);
        this.approvals.open({
          room, author: member, text, purpose: permissionPurpose(text),
          actions: [...decisions.map(([decision, data]) => ({ decision, label: buttons.find(b => b.data === data).label })),
            ...(canAllowChannel && decisions.some(([decision]) => decision === 'allow_all') ? [{ decision: CHANNEL_DECISION, label: '本频道不再询问' }] : [])],
          meta: { gateway: this, bot: member.id, sessionKey },
          check: () => {
            if (!this.bots.has(member.id)) throw new CollabError('offline', `${member.name} 已断线，权限请求还在等待，重连后会失效`);
          },
          mapDecision: decision => {
            if (decision === CHANNEL_DECISION) {
              if (!this.hub.store.boundPath(room)) throw new CollabError('invalid', '请先选择频道文件夹，再开启完全访问');
              if (!hasFullAccessLevel(this.access?.table?.(), member.id)) throw new CollabError('invalid', '该成员不支持按频道切换权限，不能开启本频道不再询问');
            }
            return decision;
          },
          onDecide: (decision) => {
            // #2841: "not again in this channel" = the channel's level becomes full access, then the bridge gets allow_all.
            if (decision === CHANNEL_DECISION) {
              this.hub.store.setChannelAccess(room, 'full');
              this.onAccessChanged?.(room);
              decision = 'allow_all';
            }
            const bot = this.bots.get(member.id);
            if (bot !== undefined) send(bot.ws, { type: 'card_action', session_key: sessionKey, reply_ctx: replyCtx, action: PERM_DECISIONS[decision] });
          },
        });
        return;
      }
      case 'image':
      case 'file':
      case 'audio': {
        const room = roomOf(d, this.hub.store);
        const refId = d.type === 'file' ? d.ref_id : undefined;
        if (room === undefined || this.files === undefined || typeof d.data !== 'string' || !d.data) {
          sendPostedMessageAck(bot.ws, refId);
          return;
        }
        const ext = String(d.format ?? '').toLowerCase().replace(/^\./, '').replace(/^audio\//, '').replace(/[^a-z0-9]/g, '');
        const mime = d.type === 'audio' ? audioMime(d.format) : (typeof d.mime_type === 'string' && d.mime_type) || 'application/octet-stream';
        const name = typeof d.file_name === 'string' && d.file_name ? d.file_name
          : d.type === 'audio' ? `voice.${ext || 'mp3'}` : d.type === 'image' ? `image.${mime.split('/')[1] ?? 'png'}` : 'file';
        let id;
        try {
          const attachments = this.files.save([{ name, mime, data: d.data }]);
          const { message } = this.hub.post(room, { authorKind: 'role', author: member.id, name: member.name, text: '', attachments });
          id = message.id;
        } catch (error) {
          this.logger.warn('collab: cloud-web %s frame from %s dropped: %s', d.type, member.id, error?.message ?? error);
        }
        sendPostedMessageAck(bot.ws, refId, id);
        return;
      }
      case 'queue': {
        // #1020: the owner's messages ("hub-<id>") waiting behind this bot's running turn here (bridge core/queue_report.go).
        const room = roomOf(d, this.hub.store);
        if (room === undefined || !Array.isArray(d.msg_ids)) return;
        const ids = d.msg_ids.map(x => /^hub-(\d+)$/.exec(String(x))?.[1]).filter(Boolean).map(Number);
        this.hub.setQueue(room, member.id, ids);
        return;
      }
      case 'typing_start':
      case 'typing_stop': {
        const room = roomOf(d, this.hub.store);
        if (room !== undefined) this.hub.setThinking(room, member.id, d.type === 'typing_start');
        return;
      }
      case 'preview_start': {
        if (typeof d.ref_id !== 'string') return;
        const room = roomOf(d, this.hub.store);
        const seq = cardSeq(d);
        const body = withSeq(this.body(d.content), seq);
        let handle = '';
        if (room !== undefined && body.text) {
          const { message, created } = this.hub.draft(room, {
            authorKind: 'role', author: member.id, name: member.name, text: body.text, card: body.card,
            clientKey: `preview:${member.id}:${d.ref_id}`,
          });
          // #119: a task card create retried after a lost ack finds the row it
          // made before; show the newer content instead of the first one.
          const fresh = created || newerSeq(message, seq);
          if (!created && fresh) this.hub.edit(message.id, 'role', member.id, body.text, body.card);
          handle = String(message.id);
          // A late older frame must not reopen tasks the newer card already handed back.
          // #2404: the bridge re-posts its board message when the board changes; the page re-reads its board.
          if (d.ref_id.startsWith('teamboard-')) this.boardChanged(room);
        }
        // Always ack, or cc-connect waits out its 10 s timeout.
        send(bot.ws, { type: 'preview_ack', ref_id: d.ref_id, preview_handle: handle });
        return;
      }
      case 'team_workspace': {
        if (typeof d.ref_id !== 'string') return;
        send(bot.ws, { type: 'team_workspace_ack', ref_id: d.ref_id, ...this.teamWorkspace(d) });
        return;
      }
      case 'update_message':
      case 'delete_message': {
        const h = d.preview_handle;
        if (typeof h !== 'string' || !/^\d+$/.test(h)) return;
        if (d.type === 'delete_message') {
          // #3253: the bridge removes its board message when every item left it (accepted, handed back, archived).
          // Pages only re-read the board on a board event, so say it here too — otherwise the finished row stays.
          const gone = this.hub.store.message(Number(h));
          this.hub.remove(Number(h), 'role', member.id);
          if (isBoardMessage(gone?.client_key) && gone?.room_id !== undefined) this.boardChanged(gone.room_id);
          return;
        }
        const seq = cardSeq(d);
        // #119: a delayed older task card frame must not roll the card back.
        if (seq !== undefined && !newerSeq(this.hub.store.message(Number(h)), seq)) return;
        const body = withSeq(this.body(d.content), seq);
        if (!body.text) return;
        const row = this.hub.edit(Number(h), 'role', member.id, body.text, body.card);
        if (isBoardMessage(this.hub.store.message(Number(h))?.client_key)) this.boardChanged(this.hub.store.message(Number(h)).room_id);
        return;
      }
      default:
    }
  }

  /** #2404: tell pages the bridge's task board changed in `room`'s channel (they re-read GET rooms/:id/tasks). */
  boardChanged(room) {
    this.hub.emit({ type: 'board', room_id: this.hub.store.settingsRoom(room) });
  }

  /** #120: the owner's decision on permission card `msgId` (approvals.mjs decide). */
  decidePermission(msgId, decision, by = 'button') {
    return this.approvals.decide(msgId, decision, by);
  }

  body(content) {
    if (typeof content !== 'string') return { text: '', card: null };
    const card = progressCard(content);
    if (card !== undefined) return card;
    return { text: content.trim().slice(0, MAX_TEXT), card: null };
  }

  /** #321: an external member was removed or got a new credential: its connection ends now. */
  disconnect(id, reason) {
    const bot = this.bots.get(id);
    if (bot === undefined) return;
    this.bots.delete(id);
    this.hub.setOnline(id, false);
    this.hub.dropDrafts('role', id);
    bot.ws.close(WS_BAD_REGISTER, reason);
  }

  closeAll() {
    // #1798: a plugin reload (self-update) closed only registered bots; a socket still registering then
    // reached the closed store ("statement has been finalized") and the uncaught error took DSH down.
    this.closed = true;
    for (const ws of this.sockets) ws.close(1001, 'server shutdown');
  }
}

/** The task card sequence a frame carries (bridge cloud-web EnsureTaskCard), or undefined. */
function cardSeq(d) {
  return Number.isSafeInteger(d.seq) && d.seq >= 0 ? d.seq : undefined;
}

/** Record seq in the stored card so later frames can be compared with it. */
function withSeq(body, seq) {
  if (seq === undefined || body.card == null) return body;
  const card = parseCard(body.card);
  return card === undefined ? body : { ...body, card: JSON.stringify({ ...card, seq }) };
}

/** True when seq is newer than what row's card was last written with (rows without one count as older). */
function newerSeq(row, seq) {
  if (row === undefined || seq === undefined) return false;
  const stored = parseCard(row.card)?.seq;
  return !Number.isSafeInteger(stored) || seq > stored;
}

function sendPostedMessageAck(ws, refId, id) {
  if (typeof refId === 'string' && refId) {
    send(ws, { type: 'preview_ack', ref_id: refId, preview_handle: id === undefined ? '' : String(id) });
  }
}

function send(ws, frame) {
  try { ws.send(JSON.stringify(frame)); } catch { /* socket already closing; its close handler cleans up */ }
}

/** A bridge slash command as forwarded (`/stop`, `/model x`); quoted replies keep their prefix and are not. */
export function isCommand(content) { return /^\/[a-z]/i.test(content); }

function clean(s) { return String(s ?? '').replace(/[\x00-\x1f\x7f]/g, '').trim(); }

const WORD = 'a-zA-Z0-9_';
/**
 * #321: whether text calls member m — @name, @id, <@id> or <@mention_id> — with the word boundaries
 * the bridge uses for its own roles (bridge/platform/cloud-web/mentions.go): no word character
 * before the @-form, and none right after one that ends in a word character.
 */
export function mentionsMember(text, m) {
  const forms = ['@' + m.name, '@' + m.id, `<@${m.id}>`, ...(m.mentionId ? [`<@${m.mentionId}>`, `<@!${m.mentionId}>`] : [])];
  return forms.some((form) => {
    const tail = new RegExp(`[${WORD}]$`).test(form) ? `(?![${WORD}])` : '';
    return new RegExp(`(?<![${WORD}])${form.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}${tail}`, 'i').test(text);
  });
}

function timingSafeEqualString(a, b) {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return diff === 0;
}
