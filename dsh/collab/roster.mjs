// DSH member management for one owner: config members are seeds (read-only
// in the UI), UI members are created, edited and removed here. Names must be
// unique across every channel member (DSH members and cc-connect bots alike)
// because @-mentions are matched by name.
import { createHash, randomBytes } from 'node:crypto';
import { existsSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs';
import { CollabError, MAX_NAME } from './store.mjs';
import { checkAvatar } from './avatars.mjs';
// DSH's permission preset names (@deepseek-ai/dsh-base cordis.patch.yml presets), kept on the member for the panel.
const PERMISSION_PRESETS = ['read-only', 'workspace-write', 'danger-full-access'];

const MAX_PERSONA = 4000;
const RESERVED = new Set(['owner', 'user', 'system']);
const MODEL_LIST_TIMEOUT_MS = 5_000;
/**
 * Local CLI agents a member may run as (task spec 2026-10-23: cli: 'claude' | 'codex' | 'gemini'). #2279 (user
 * 12-03「应该是codex cli和antigravity cli吧」): Antigravity CLI (`agy`, the bridge's agent_type antigravity) too;
 * the defaults are Claude Code, Codex CLI, Antigravity CLI. Gemini CLI stays here so its adapter and an old member keep
 * working, but it is not added by itself nor listed (user 12-06「接入代码先保留吧 只是不展示了」, AUTO_CLIS).
 */
export const CLIS = ['claude', 'codex', 'antigravity', 'gemini'];
// #2380: the CLIs that join the channel by themselves once installed (logged in or not). DSH CLI is found by the
// bridge (its agent type dsh, also inside the DSH desktop app), not by a PATH lookup like CLIS; it joined the
// guide's four on 12-04 but stayed off this list, so it waited for 连接 while Gemini CLI joined by itself (Gemini CLI no longer does, 12-06).
export const AUTO_CLIS = [...CLIS.filter(cli => cli !== 'gemini'), 'dsh'];
/** A CLI member's automatic name (also the name it is given when seeded on the first start): the product's own name. */
export const CLI_NAMES = { claude: 'Claude Code', codex: 'Codex CLI', antigravity: 'Antigravity CLI', gemini: 'Gemini CLI' };
/**
 * #2351: every CLI bothouse has an adapter for (the bridge's own list, `bothouse setup supported`, filled in by
 * the plugin at start): cli id → { agent_type, label, bins, install }. CLIS above stay the ones added by themselves;
 * the others are added with the page's 连接 button.
 */
export const SUPPORTED = new Map();
/** Name a CLI's member gets: the product's own name; DSH's CLI is called DSH CLI so it never meets the DSH member. */
export const supportedName = (cli, label) => cli === 'dsh' ? 'DSH CLI' : String(label).replace(/\s*\(.*\)\s*$/, '');
export const isCli = cli => CLIS.includes(cli) || AUTO_CLIS.includes(cli) || SUPPORTED.has(cli);
const spacedNames = () => new Set(Object.values(CLI_NAMES));

/** Store row → the member shape DshMembers and the hub use. */
export function rowToMember(row) {
  return {
    id: row.id,
    name: row.name,
    ...(row.name_customized == null ? {} : { nameCustomized: Boolean(row.name_customized) }),
    ...(row.cli === 'claude' && row.model ? { model: row.model }
      : row.provider && row.model ? { model: { provider: row.provider, model: row.model } } : {}),
    ...(row.cli ? { cli: row.cli } : {}),
    ...(row.cli_config ? { cliConfig: JSON.parse(row.cli_config) } : {}),
    ...(row.cli_config_managed ? { cliConfigManaged: true } : {}),
    ...(row.cli && row.permission_preset ? { permissionPreset: row.permission_preset } : {}),
    persona: row.persona ?? '',
    ...(row.avatar ? { avatar: row.avatar } : {}),
    ...(row.rooms && row.rooms !== '[]' ? { rooms: JSON.parse(row.rooms) } : {}),
    source: row.source,
  };
}

/** #321: only this hash of an external member's credential is stored. */
export function credentialHash(credential) { return createHash('sha256').update(credential).digest('hex'); }

// Same size and form as the shared bot token (bridge.mjs botToken).
function newCredential() { return randomBytes(24).toString('hex'); }

/**
 * #321: store row → the hub member of an external chat bot (AstrBot, MaiBot…). It shows as an agent
 * (kind 'bot') in one channel; `external` keeps it out of the roles a channel falls back to.
 */
export function rowToExternal(row) {
  return { id: row.id, name: row.name, kind: 'bot', external: true, rooms: JSON.parse(row.rooms), mentionId: row.mention_id ?? '' };
}

export class Roster {
  /**
   * @param hub - Hub instance (member registry for uniqueness).
   * @param dsh - DshMembers (runtime routing).
   * @param llm - DSH `ctx.llm` service, or undefined to skip model checks.
   * @param avatars - Optional AvatarUploads store.
   * @param modelRoutes - Model catalog from DSH ACP when no DSH host is running.
   */
  constructor(hub, dsh, llm, avatars, modelRoutes) {
    this.avatars = avatars;
    this.hub = hub;
    this.store = hub.store;
    this.dsh = dsh;
    this.llm = llm;
    this.modelRoutes = modelRoutes;
  }

  /** Write config members as seeds, then publish every active member. */
  load(configMembers) {
    this.store.transaction(() => { for (const m of configMembers) this.store.seedMember(m); });
    // The members table has no preset columns: a config member's agentPreset and
    // permissionPreset come from the config itself, or they never reach its Sessions.
    const presets = new Map(configMembers.map(m => [m.id, {
      ...(m.agentPreset === undefined ? {} : { agentPreset: m.agentPreset }),
      ...(m.permissionPreset === undefined ? {} : { permissionPreset: m.permissionPreset }),
    }]));
    for (const row of this.store.members()) this.dsh.putMember({ ...rowToMember(row), ...(row.source === 'ui' ? {} : presets.get(row.id)) });
    // #321: external members are back after a restart, offline until their bot connects.
    for (const row of this.store.externalMembers()) this.dsh.putExternal(rowToExternal(row));
  }

  /**
   * #321: add an external chat bot as a member of one channel. Returns the member and its own
   * credential; the credential is given this once, only its hash is kept.
   */
  createExternal(input) {
    const name = String(input?.name ?? '').trim();
    if (!name || name.length > MAX_NAME || /[@<>\s]/.test(name)) throw new CollabError('invalid', `name must be 1-${MAX_NAME} characters without spaces, @ or <>`);
    const rooms = input?.rooms;
    if (!Array.isArray(rooms) || rooms.length !== 1 || !Number.isSafeInteger(rooms[0]) || this.store.room(rooms[0])?.kind !== 'chat' || this.store.dmMember(rooms[0]) !== undefined) {
      throw new CollabError('invalid', 'rooms must contain exactly one existing chat channel id');
    }
    const mentionId = String(input?.mentionId ?? '');
    if (mentionId !== '' && !/^\d+$/.test(mentionId)) throw new CollabError('invalid', 'mentionId must be digits');
    const clash = this.hub.memberList().find(m => (!m.rooms?.length || m.rooms.includes(rooms[0])) && (m.name.toLowerCase() === name.toLowerCase() || m.id.toLowerCase() === name.toLowerCase()));
    if (clash !== undefined) throw new CollabError('conflict', `名字 ${name} 已被 ${clash.name} 使用`);
    const credential = newCredential();
    const row = this.store.addExternalMember({ id: this.newId(name), name, rooms, mentionId, credentialHash: credentialHash(credential) });
    const member = rowToExternal(row);
    this.dsh.putExternal(member);
    return { member, credential };
  }

  /** #321: give an external member a new credential; the old one stops working and its connection is closed. */
  rotateExternal(id) {
    const credential = newCredential();
    const row = this.store.setCredential(id, credentialHash(credential));
    if (row === undefined) throw new CollabError('member-missing', `external member ${id} does not exist`);
    this.dsh.dropConnection(id);
    return { member: rowToExternal(row), credential };
  }

  /**
   * Add the roles the setup wizard wrote (bridge core/setup_dsh_configure.go: {"members":[{name,cli?,persona?}]})
   * as UI members, once: names already in the channel are skipped, then the file becomes *.imported.json with
   * each role's member id (the new one, or the one already holding the name), so bothouse names the role's wiki
   * after the id the member really has (bridge core/setup_dsh_wiki.go). Returns the names added.
   * A default-named role (name_customized false) reuses a DSH member a former run made for it — same CLI,
   * still automatic, named the role's name or name-N — so re-running the wizard does not add Codex-2, Codex-3…
   * (11-05 Windows report); the one named exactly the role's name goes first, then the oldest. Each member
   * serves one role per run, so two default Codex roles still get two members. The imported entry carries the
   * member's real name, which the bridge writes into gate-team.json and lead.json.
   */
  async importWizard(path, logger) {
    if (!existsSync(path)) return [];
    let members = [];
    try {
      members = JSON.parse(readFileSync(path, 'utf8'))?.members ?? [];
    } catch (error) {
      logger?.warn?.('conest-collab: cannot read %s: %s', path, error?.message ?? error);
      return [];
    }
    const added = [];
    const imported = [];
    const claimed = new Set();
    for (const m of Array.isArray(members) ? members : []) {
      const name = String(m?.name ?? '').trim();
      // Custom and legacy names stay idempotent by name (a re-import must not duplicate them).
      const same = m?.name_customized === false ? this.reusableWizardMember(name, m?.cli, claimed)
        : this.hub.memberList().find(x => x.name.toLowerCase() === name.toLowerCase());
      if (same !== undefined) {
        claimed.add(same.id);
        imported.push({ ...m, name: same.name, id: same.id });
        continue;
      }
      try {
        const avatar = m?.avatar && ['orange', 'whale', 'dragon', 'rainbow', 'lanxi', 'grok'].includes(m.avatar) ? m.avatar : undefined;
        const base = { name, persona: m?.persona ?? '', ...(m?.cli ? { cli: m.cli } : {}), ...(m?.name_customized === undefined ? {} : { nameCustomized: Boolean(m.name_customized) }), ...(avatar ? { avatar } : {}) };
        // The wizard pins a DSH-model role to the route its key belongs to (#1173); a host without that model
        // still gets the role, on its default model.
        const model = !m?.cli && m?.model?.provider && m?.model?.model ? { provider: String(m.model.provider), model: String(m.model.model) } : undefined;
        const member = model === undefined ? await this.create(base)
          : await this.create({ ...base, model }).catch(() => this.create(base));
        claimed.add(member.id);
        imported.push({ ...m, name: member.name, id: member.id });
        added.push(member.name);
      } catch (error) {
        imported.push(m);
        logger?.warn?.('conest-collab: wizard member %s not added: %s', name, error?.message ?? error);
      }
    }
    writeFileSync(path.replace(/\.json$/, '') + '.imported.json', JSON.stringify({ members: imported }, null, 2), { mode: 0o600 });
    unlinkSync(path);
    return added;
  }

  /** A UI member an earlier wizard run made for the default-named role `name` (see importWizard), or undefined. */
  reusableWizardMember(name, cli, claimed) {
    const stem = name.toLowerCase();
    // The exact name is the same role whatever its flag says: members seeded on the plugin's first start
    // (seedDefaults) and those made before name_customized was stored carry none, and skipping them
    // made every re-run add 鲸鱼娘-2 / DSH-2. A suffixed name (Codex-2) is reused only when it is marked automatic.
    const fits = this.store.members().filter(r => r.source === 'ui' && !claimed.has(r.id) && (r.cli ?? '') === (cli ?? '')
      && (r.name.toLowerCase() === stem
        || (r.name_customized != null && !Boolean(r.name_customized) && r.name.toLowerCase().replace(/-\d+$/, '') === stem)));
    // #1539: the wizard's default names changed (Codex → 小橙), so a re-run would not find the automatic
    // member an older run made; any still-automatic one on the same CLI serves the role, under its old name.
    const automatic = r => r.source === 'ui' && !claimed.has(r.id) && (r.cli ?? '') === (cli ?? '')
      && r.name_customized != null && !Boolean(r.name_customized);
    const pick = fits.find(r => r.name.toLowerCase() === stem) ?? fits[0] ?? this.store.members().find(automatic);
    return pick === undefined ? undefined : rowToMember(pick);
  }

  /**
   * Plugin-only installs (`dsh plugin add bothouse-dsh`) have no setup wizard: on the very first start,
   * with no member ever stored, add a DSH member (DSH's own default model, no persona) and one member per
   * local CLI found (Claude Code / Codex CLI / Antigravity CLI), so the channel works with one click (user 11-19「一键就能装上
   * 自动识别用户本地的cli…人设 名字 头像啥的都进阶玩法」). Avatars stay empty: the page draws each one's
   * software icon from its cli / name (client avatars.ts matchAvatarSlug). The DSH member is the primary role.
   * Runs once (marker file); a channel that ever had members, or the wizard's roles, is left alone.
   * detect: () => [{ cli }] (clis.mjs detectClis). leadState (lead-state.mjs LeadState): when no product-wide
   * primary role is selected yet, the DSH member becomes it, written before any apply can run (the apply's
   * fallback_role reads it), so the bridge does not pick a CLI member itself (#1798: lead.json said
   * claude-code while the page showed DSH). Returns the names added.
   * { dsh: false } (#2185, the page without DSH): only the CLI members; none found = a line in #general
   * saying which CLI to install.
   */
  async seedDefaults(markerPath, detect, logger, leadState = undefined, { dsh = true } = {}) {
    if (existsSync(markerPath)) return [];
    const added = [];
    if (this.store.db.prepare('SELECT COUNT(*) AS n FROM members').get().n === 0) {
      let found = [];
      try { found = await detect(); } catch (error) { logger?.warn?.('conest-collab: CLI detection failed: %s', error?.message ?? error); }
      // #2190 审查 4: the first one added becomes the primary role and the channels' default replier, so a
      // logged-in CLI goes before one whose login is unknown, and that before one not logged in (same order
      // as the wizard, bridge/core/setup_wizard.go); otherwise CLIS order.
      const rank = cli => ({ logged_in: 0, not_logged_in: 2 })[found.find(c => c.cli === cli)?.login] ?? 1;
      const clis = AUTO_CLIS.filter(cli => found.some(c => c.cli === cli)).sort((a, b) => rank(a) - rank(b));
      const wanted = [...(dsh ? [{ name: 'DSH' }] : []), ...clis.map(cli => ({ name: CLI_NAMES[cli], cli }))];
      let lead;
      for (const w of wanted) {
        try {
          const { member, created } = w.cli
            ? await this.ensureCli(w.cli)
            : { member: await this.create({ ...w, persona: '', nameCustomized: false }), created: true };
          // Right after create (its putMember only schedules the debounced apply): set before that apply reads it.
          if (lead === undefined && leadState !== undefined && leadState.selected() === undefined) leadState.set(member.id, member.name, { auto: true });
          lead ??= member;
          if (created) added.push(member.name);
        } catch (error) {
          logger?.warn?.('conest-collab: default member %s not added: %s', w.name, error?.message ?? error);
        }
      }
      // Workspaces open only through a channel's primary role; the DSH member takes channels that have none, so「交给工作区」works without a trip to the channel settings.
      if (lead !== undefined) {
        for (const room of this.store.rooms()) if (room.kind === 'chat' && this.store.leadId(room.id) === null) this.store.setLead(room.id, lead.id);
      }
    }
    // #2190 审查 9: nothing added (no CLI on this machine yet): no marker, so the CLI installed later is still found.
    if (added.length === 0 && this.store.db.prepare('SELECT COUNT(*) AS n FROM members').get().n === 0) return added;
    writeFileSync(markerPath, JSON.stringify({ added, at: new Date().toISOString() }) + '\n', { mode: 0o600 });
    return added;
  }

  /** Provider routes and their models, for the add-member picker. Slow or failing routes are reported, not fatal. */
  async models() {
    if (this.modelRoutes !== undefined) {
      try {
        return await this.modelRoutes();
      } catch (error) {
        return [{ provider: 'dsh', name: 'DSH', models: [], error: error?.message ?? String(error) }];
      }
    }
    if (this.llm === undefined) return [];
    const routes = this.llm.listProviders();
    return Promise.all(routes.map(async (route) => {
      try {
        const models = await withTimeout(this.llm.listModels(route.id), MODEL_LIST_TIMEOUT_MS);
        return { provider: route.id, name: route.name, models: models.map(m => ({ id: m.id, name: m.name })) };
      } catch (error) {
        return { provider: route.id, name: route.name, models: [], error: error?.message ?? String(error) };
      }
    }));
  }

  async create(input) {
    return this.insertMember(await this.validate(input));
  }

  async ensureCli(cli) {
    const existing = () => this.store.members().find(row => row.cli === cli);
    const current = existing();
    if (current) return { member: rowToMember(current), created: false };
    const validated = await this.validate({ name: CLI_NAMES[cli], cli, persona: '', nameCustomized: false });
    const concurrent = existing();
    if (concurrent) return { member: rowToMember(concurrent), created: false };
    return { member: this.insertMember(validated), created: true };
  }

  insertMember(validated) {
    const id = this.newId(validated.name);
    const row = this.store.addMember({ id, ...validated });
    const member = rowToMember(row);
    this.dsh.putMember(member);
    return member;
  }

  async update(id, input) {
    const existing = this.store.member(id);
    if (existing === undefined || existing.removed) throw new CollabError('member-missing', `member ${id} does not exist`);
    if (existing.source !== 'ui') throw new CollabError('read-only', `member ${id} comes from the config file and cannot be edited here`);
    if (existing.kind === 'external') throw new CollabError('read-only', `external member ${id} is changed by removing it and adding it again`);
    // Both PATCH endpoints preserve omitted fields. A backend change drops the old backend's model/config.
    const old = rowToMember(existing);
    const changedCli = Object.hasOwn(input, 'cli') && (input.cli ?? undefined) !== old.cli;
    input = { ...old, ...(changedCli ? { model: undefined, cliConfig: undefined, permissionPreset: undefined } : {}), ...input };
    const m = await this.validate({ ...input, rooms: input?.rooms === undefined ? JSON.parse(existing.rooms ?? '[]') : input.rooms }, id);
    if (input?.cliConfig === undefined && existing.cli === m.cli) {
      m.cliConfig = existing.cli_config ? JSON.parse(existing.cli_config) : undefined;
      m.cliConfigManaged = Boolean(existing.cli_config_managed);
    }
    if (input?.nameCustomized === undefined && existing.name_customized != null) m.nameCustomized = Boolean(existing.name_customized);
    // An edit that leaves out the approval tier keeps the stored one instead of falling back to the default.
    if (m.cli !== undefined && input?.permissionPreset === undefined && existing.cli && existing.permission_preset) {
      m.permissionPreset = existing.permission_preset;
    }
    // #3062: an upload picked from the dialog must exist here (no dangling upload:<file> values).
    if (m.avatar?.startsWith('upload:') && m.avatar !== old.avatar && this.avatars && !this.avatars.has(m.avatar)) {
      throw new CollabError('invalid', '所选的上传头像不存在');
    }
    const row = this.store.updateMember(id, m);
    const member = rowToMember(row);
    // #3062: a save that only changes the avatar (e.g. picking an earlier upload) is avatar-only, like setAvatar:
    // counting it as an edit restarts the bridge mid-dialog (#2878, Failed to fetch).
    const withoutAvatar = ({ avatar: _avatar, ...rest }) => JSON.stringify(rest);
    this.dsh.putMember(member, { avatarOnly: withoutAvatar(member) === withoutAvatar(old) });
    return member;
  }

  /** #3062: every portrait uploaded on this machine, newest first, for the dialog's avatar picker. */
  uploadedAvatars() {
    return this.avatars?.list() ?? [];
  }

  /** #2282: the CLIs whose member the user removed from the page: detection does not add them back. */
  removedClis() {
    return new Set(this.store.db.prepare("SELECT DISTINCT cli FROM members WHERE removed = 1 AND source = 'ui' AND cli IS NOT NULL").all().map(r => r.cli));
  }

  remove(id) {
    const existing = this.store.member(id);
    if (existing === undefined || existing.removed) throw new CollabError('member-missing', `member ${id} does not exist`);
    if (existing.source !== 'ui') throw new CollabError('read-only', `member ${id} comes from the config file and cannot be removed here`);
    // #3062: its uploaded portrait stays in the picker for other members.
    this.store.removeMember(id);
    // #176: a dead id must not linger as a channel's primary role.
    for (const roomId of this.store.clearLeadOf(id)) this.hub.emit({ type: 'room-settings', room_id: this.store.settingsRoom(roomId), lead_id: null, effective_lead_id: this.hub.defaultReplyIn(roomId)?.id ?? null });
    // #321: removing an external member is its revocation: the credential goes with the row and the bot is disconnected.
    if (existing.kind === 'external') this.dsh.dropExternal(id); else this.dsh.dropMember(id);
  }

  setAvatar(id, png) {
    const existing = this.store.member(id);
    if (existing === undefined || existing.removed) throw new CollabError('member-missing', `member ${id} does not exist`);
    if (existing.source !== 'ui') throw new CollabError('read-only', '配置文件中的成员不能在这里修改头像');
    // #3062: a reset only clears the member's choice; the uploaded file stays for the picker.
    const avatar = png === undefined ? '' : this.avatars.save(png);
    const row = this.store.updateMember(id, { ...rowToMember(existing), avatar });
    const member = rowToMember(row);
    // An avatar change alone needs no bridge restart (a restart drops the panel and the /dsh/ proxy mid-dialog).
    this.dsh.putMember(member, { avatarOnly: true });
    return member;
  }

  async resolveDSHModelRoute(inputModel) {
    if (inputModel == null) return undefined;
    const provider = String(inputModel.provider ?? '');
    const id = String(inputModel.model ?? '');
    if (!provider || !id) throw new CollabError('invalid', 'model needs provider and model');
    if (this.modelRoutes !== undefined) {
      let routes;
      try {
        routes = await this.modelRoutes();
      } catch (error) {
        throw new CollabError('bridge-unreachable', `DSH model routes unavailable: ${error?.message ?? error}`);
      }
      if (!routes.some(route => route.provider === provider && route.models.some(model => model.id === id))) {
        const failed = routes.find(route => route.error);
        if (failed) throw new CollabError('bridge-unreachable', `DSH model routes unavailable: ${failed.error}`);
        throw new CollabError('invalid', `model ${provider}/${id} is not available`);
      }
    } else if (this.llm !== undefined) {
      try {
        await this.llm.resolveModelInfo(provider, id);
      } catch (error) {
        throw new CollabError('invalid', `model ${provider}/${id} is not available: ${error?.message ?? error}`);
      }
    }
    return { provider, model: id };
  }

  async validate(input, selfId) {
    let name = String(input?.name ?? '').trim();
    const existing = selfId === undefined ? undefined : this.store.member(selfId);
    const nameCustomized = input?.nameCustomized ?? (existing?.name_customized == null ? undefined : Boolean(existing.name_customized));
    if (nameCustomized !== undefined && typeof nameCustomized !== 'boolean') throw new CollabError('invalid', 'nameCustomized must be boolean');
    const cli = input?.cli ?? existing?.cli;
    const backend = CLI_NAMES[cli] ?? 'DSH';
    // #3184: the clash check below refuses a name equal to another member's id as well (a Codex renamed to Coder
    // keeps the id codex), so the automatic name skips ids too, or a second Codex is refused instead of named Codex-2.
    const used = new Set(this.hub.memberList().filter(m => m.id !== selfId).flatMap(m => [m.name.toLowerCase(), m.id.toLowerCase()]));
    const isNew = existing === undefined;
    if (!name || (nameCustomized === false && (isNew ? used.has(name.toLowerCase()) : existing.cli !== cli))) {
      if (isNew && name) {
        // Keep the requested automatic stem (Codex, Claude Code…) and only move past collisions.
        const stem = name.replace(/-\d+$/, '');
        for (let n = 2; used.has(name.toLowerCase()); n++) name = `${stem}-${n}`;
      } else {
        name = backend;
        for (let n = 2; used.has(name.toLowerCase()); n++) name = `${backend}-${n}`;
      }
    }
    // A spaced name is allowed only as a CLI's own product name (Claude Code, Codex CLI…; #2279 user 12-03「写清楚」):
    // @-mentions match the whole name (cloudweb.mjs mentionsMember, bridge cloud-web mentions.go, longest first).
    if (!name || name.length > MAX_NAME || /[@<>\r\n\t]/.test(name) || (/\s/.test(name) && !spacedNames().has(name.replace(/-\d+$/, '')))) {
      throw new CollabError('invalid', `name must be 1-${MAX_NAME} characters without spaces (except ${Object.values(CLI_NAMES).join(', ')}), @ or <>`);
    }
    const rooms = input?.rooms ?? [];
    // A private chat holds exactly its one member (hub.membersInRoom), so listing it here would
    // store a membership the room never honours: the extra member shows nowhere, cannot be
    // dispatched to, and the add-member dialog is the only thing that creates it.
    if (!Array.isArray(rooms) || rooms.some(id => !Number.isSafeInteger(id) || this.store.room(id)?.kind !== 'chat' || this.store.dmMember(id) !== undefined)) {
      throw new CollabError('invalid', 'rooms must contain existing chat channel ids');
    }
    const clash = this.hub.memberList().find(m => m.id !== selfId && (!rooms.length || !m.rooms?.length || rooms.some(id => m.rooms.includes(id))) && (m.name.toLowerCase() === name.toLowerCase() || m.id.toLowerCase() === name.toLowerCase()));
    // #366: 这条会原样显示在成员对话框的错误条里，和同页的成员名校验一样说中文。
    if (clash !== undefined) throw new CollabError('conflict', `名字 ${name} 已被 ${clash.name} 使用`);
    const persona = String(input?.persona ?? '');
    if (persona.length > MAX_PERSONA) throw new CollabError('invalid', `persona exceeds ${MAX_PERSONA} characters`);
    let avatar;
    try { avatar = checkAvatar(input?.avatar); } catch (error) { throw new CollabError('invalid', error.message); }
    if (input?.cli != null) {
      // A local CLI member brings its own model; no provider route to check.
      const cli = String(input.cli);
      if (!isCli(cli)) throw new CollabError('invalid', `cli must be one of ${[...new Set([...CLIS, ...SUPPORTED.keys()])].join(', ')}`);
      // Tool approval tier: one of DSH's permission presets; absent = DSH's default (cli-member.mjs).
      const preset = input.permissionPreset == null || input.permissionPreset === '' ? undefined : String(input.permissionPreset);
      if (preset !== undefined && !PERMISSION_PRESETS.includes(preset)) throw new CollabError('invalid', `permissionPreset must be one of ${PERMISSION_PRESETS.join(', ')}`);
      let cliConfig;
      if (input.cliConfig != null) {
        if (cli !== 'codex' || typeof input.cliConfig !== 'object' || Array.isArray(input.cliConfig)) throw new CollabError('invalid', 'cliConfig requires a Codex member');
        cliConfig = {};
        for (const [key, value] of Object.entries(input.cliConfig)) {
          if (!['model', 'reasoningEffort'].includes(key) || (value !== null && (typeof value !== 'string' || !value.trim()))) throw new CollabError('invalid', 'invalid cliConfig');
          if (value !== null) cliConfig[key] = value;
        }
        if (!Object.keys(cliConfig).length) cliConfig = undefined;
      }
      let model;
      if (input.model != null) {
        if (cli === 'dsh') {
          model = await this.resolveDSHModelRoute(input.model);
        } else if (cli === 'claude') {
          if (typeof input.model !== 'string' || !input.model.trim()) throw new CollabError('invalid', 'Claude model must be a non-empty model id');
          model = input.model.trim();
        } else {
          throw new CollabError('invalid', 'CLI members cannot use a DSH model route');
        }
      }
      return { name, persona, avatar, nameCustomized, rooms, cli, model, cliConfig, cliConfigManaged: input.cliConfig !== undefined, ...(preset === undefined ? {} : { permissionPreset: preset }) };
    }
    if (input?.cliConfig != null) throw new CollabError('invalid', 'cliConfig requires a Codex member');
    const model = await this.resolveDSHModelRoute(input?.model);
    return { name, persona, avatar, nameCustomized, rooms, ...(model === undefined ? {} : { model }) };
  }

  /** A stable, unused member id derived from the name (ASCII) or a short random suffix. */
  newId(name) {
    const slug = name.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 24);
    // Socket-only members lose their roster entry on restart, but rows keyed by their id outlive it.
    const taken = id => RESERVED.has(id) || this.store.member(id) !== undefined || this.hub.members.has(id) || this.store.memberIdUsed(id);
    if (slug && /^[a-z0-9]/.test(slug) && !taken(slug)) return slug;
    for (;;) {
      const id = `m-${Math.random().toString(36).slice(2, 8)}`;
      if (!taken(id)) return id;
    }
  }
}

function withTimeout(promise, ms) {
  let timer;
  return Promise.race([
    promise,
    new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('timed out listing models')), ms); }),
  ]).finally(() => clearTimeout(timer));
}
