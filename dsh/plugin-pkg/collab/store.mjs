// Channel facts for the collab plugin: rooms, messages, DSH session bindings,
// and DSH delivery jobs. One SQLite file; every write is a single statement or
// an explicit transaction, so a crash leaves either the old or the new row.
import { DatabaseSync } from 'node:sqlite';
import { mkdirSync } from 'node:fs';
import { dirname } from 'node:path';


export const MAX_TEXT = 128 * 1024;
// Longest member / room name, one value for roster, the bridge gateway and DM rooms (was 32, 64, 32: #2047 item 19).
export const MAX_NAME = 64;
// Per chat channel dispatch mode (user 2026-10-24 01:25: 单模型多进程 / 完全团队 / 混合,
// 「默认混合模型」); the same names as the bridge's dispatch_mode config.
export const ACCESS_LEVELS = ['full', 'edit', 'ask', 'readonly'];
export const DISPATCH_MODES = ['solo', 'team', 'mixed'];
export const DEFAULT_DISPATCH_MODE = 'mixed';
// #445: a chat channel may set its own relay cap; the Issue's acceptance fixes the range
// (5/21 rejected, 6/20 accepted) and the default (6).
export const MIN_CHANNEL_MAX_RELAY = 6;
export const MAX_CHANNEL_MAX_RELAY = 20;
export const DEFAULT_CHANNEL_MAX_RELAY = 6;
// v7 is #133 (reply_to), v8 is #139 team mode A, v9 is #139 team mode B tasks, v10 is #177
// (room_settings.dispatch_explicit); columns are added by ensureSchema() on every open
// (checked with PRAGMA table_info), so either merge or release order ends with every column;
// user_version only records the newest schema known.
// v11 is #148 (edited_at).
const SCHEMA_VERSION = 11;
/** Columns added after v1, as [table, column, definition]; ensureSchema() adds any missing one. */
const COLUMNS = [
  ['members', 'name_customized', 'INTEGER'],
  ['members', 'cli_config', 'TEXT'],
  ['members', 'cli_config_managed', 'INTEGER NOT NULL DEFAULT 0'],
  ['bindings', 'workspace_path', 'TEXT'], // Keep a CLI conversation in its original directory until /new. // NULL keeps existing names unchanged; only new UI members opt in.

  ['jobs', 'input_id', 'TEXT'], // v2: jobs remember the id of the input they admitted, to bind its consuming turn.
  ['members', 'rooms', 'TEXT'], // NULL or [] retains legacy global visibility.
  ['members', 'cli', 'TEXT'], // v4: a member may be a local CLI agent (claude | codex | gemini) instead of a model route.
  ['members', 'avatar', 'TEXT'], // v5: a member may show an avatar (built-in slug); NULL means the initial badge.
  // A local CLI member's DSH permission preset (cli-member.mjs PERMISSION_PRESETS); NULL means DSH's default.
  ['members', 'permission_preset', 'TEXT'],
  // #321: an external chat bot (AstrBot, MaiBot…) kept as a member. kind NULL = a bothouse role, 'external' = such a bot.
  ['members', 'kind', 'TEXT'],
  ['members', 'mention_id', 'TEXT'],
  ['members', 'credential_hash', 'TEXT'], // sha256 of the member's own credential; the credential itself is not stored
  // v6 (#121): a streamed reply is stored as a draft (shown, not fanned out) until commit
  // clears the flag. Durable, so a restart between commit and finishJob never fans it out twice.
  ['messages', 'draft', 'INTEGER NOT NULL DEFAULT 0'],
  ['messages', 'reply_to', 'INTEGER'], // v7 (#133): the message a user reply quotes.
  // #144: JSON list of uploaded files ({id, name, mime, size}); bytes live under dataDir/attachments.
  ['messages', 'attachments', 'TEXT'],
  // v8 (#139 team mode A): a room is a chat channel or a workspace under one chat channel.
  ['rooms', 'kind', "TEXT NOT NULL DEFAULT 'chat' CHECK (kind IN ('chat', 'workspace'))"],
  ['rooms', 'parent_id', 'INTEGER REFERENCES rooms(id)'],
  // Team mode C (single owner, added on open like every column here): a workspace belongs to its parent_id chat channel until it
  // finishes its last task; free = 1 means released, any chat channel may claim it.
  ['rooms', 'free', 'INTEGER NOT NULL DEFAULT 0'],
  // The room's highest task id when its owner last claimed it; a claim no task followed
  // yet (the handoff is not worked on) keeps it owned when an earlier task ends (Tasks.releaseIfDone).
  ['rooms', 'claim_task', 'INTEGER'],
  ['rooms', 'claim_at', 'REAL'], // A fresh claim gets time to open its handoff before idle recovery.
  // 1 = the bridge claimed it (cloudweb.mjs op claim/create): its lead is a bridge session, so
  // only the bridge's op release (lead reset) frees it, never Tasks.releaseIfDone.
  ['rooms', 'claim_bridge', 'INTEGER NOT NULL DEFAULT 0'],
  // Id of the current claim, bumped by every claim (claimWorkspace, createWorkspace): a release
  // naming an earlier claim (the bridge's late op release) is refused ('stale-claim').
  ['rooms', 'claim_seq', 'INTEGER NOT NULL DEFAULT 0'],
  ['rooms', 'workspace_path', 'TEXT'], // Optional chat directory; workspace rooms inherit their current parent.
  ['messages', 'edited_at', 'REAL'], // v11 (#148): when the owner last edited their own message; NULL if never.
  // #1020 (no version bump, so an older build still opens the file): JSON list of the memory entries a reply used ({id, ref, page, title}); NULL when none.
  ['messages', 'memories', 'TEXT'],
  // #1023 (no version bump): a private chat is a chat room with exactly one agent member; NULL for every other room.
  ['rooms', 'dm_member', 'TEXT'],
  // #155 (no version bump): 1 = the owner closed this private chat; it stays out of the room list
  // (history kept) until openDm() brings it back.
  ['rooms', 'dm_hidden', 'INTEGER NOT NULL DEFAULT 0'],
  // #1904 (no version bump): 1 = the owner deleted this idle workspace; the row stays so its id is never
  // given to another room and its messages stay attributable, but no list, lookup or claim sees it.
  ['rooms', 'removed', 'INTEGER NOT NULL DEFAULT 0'],
  // #597 G34: when a role last changed the row in place (a streamed draft growing, a progress card
  // edited, the draft committed); NULL if never. The task watch counts it as progress (Tasks.progressed).
  ['messages', 'changed_at', 'REAL'],
];
/** Workspace rooms are named 工作区<n> (setting added in #139 team mode A, not user-specified). */
export const WORKSPACE_PREFIX = '工作区';
// Workspaces take ids from their own range, starting at 1000000, so a configured chat
// channel added later (users write small ids like 1, 2) can never collide with one.
// PM-set floor, not user-specified; bot sessions are keyed room-<id> (cloudweb.mjs roomKey),
// so a workspace id must never change once a bot has used it.
export const WORKSPACE_ID_MIN = 1000000;
// Quote excerpt length, same as Discord history (bridge/platform/discord/discord.go:1645-1650).
export const QUOTE_CHARS = 40;

export class Store {
  /**
   * @param path - SQLite file, or ':memory:'.
   * @param options - { maxRelay? } instance default for channels that never set one (#445);
   *   kept configurable so instances that run a tighter loop keep working.
   */
  constructor(path, { maxRelay = DEFAULT_CHANNEL_MAX_RELAY } = {}) {
    this.relayDefault = maxRelay;
    if (path !== ':memory:') mkdirSync(dirname(path), { recursive: true });
    this.db = new DatabaseSync(path);
    this.closed = false;
    /** transaction() nesting depth; > 0 means the outermost BEGIN IMMEDIATE is open. */
    this.depth = 0;
    this.db.exec('PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON;');
    let version = this.db.prepare('PRAGMA user_version').get().user_version;
    if (version > SCHEMA_VERSION) throw Error(`collab: store schema ${version} is newer than ${SCHEMA_VERSION}`);
    this.ensureSchema(version);
    this.q = {
      room: this.db.prepare('SELECT id, name, kind, parent_id FROM rooms WHERE id = ? AND removed = 0'),
      rooms: this.db.prepare('SELECT id, name, kind, parent_id FROM rooms WHERE removed = 0 ORDER BY id'),
      dms: this.db.prepare('SELECT id, dm_member FROM rooms WHERE dm_member IS NOT NULL'),
      // #155: private chats the room list leaves out — closed by the owner, or with a member
      // since removed (a removed member keeps its row). Members that never had a row (bridge
      // roles joining over cloud_web) are not matched, so a reconnect does not hide their chat.
      hiddenDms: this.db.prepare(`SELECT r.id FROM rooms r LEFT JOIN members m ON m.id = r.dm_member
        WHERE r.dm_member IS NOT NULL AND (r.dm_hidden = 1 OR m.removed = 1)`),
      children: this.db.prepare("SELECT id, name FROM rooms WHERE kind = 'workspace' AND parent_id = ? AND removed = 0 ORDER BY id"),
      // A new workspace is claimed with no task yet (claim_task 0): its first task is the handoff.
      createWorkspace: this.db.prepare(`INSERT INTO rooms (id, name, kind, parent_id, claim_task, claim_bridge, claim_at)
        SELECT MAX(${WORKSPACE_ID_MIN}, COALESCE((SELECT MAX(id) + 1 FROM rooms WHERE id >= ${WORKSPACE_ID_MIN}), ${WORKSPACE_ID_MIN})),
          ?, 'workspace', ?, 0, ?, unixepoch() RETURNING id, name, kind, parent_id`),
      ensureRoom: this.db.prepare('INSERT INTO rooms (id, name, workspace_path) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET name = excluded.name, workspace_path = excluded.workspace_path'),
      workspacePath: this.db.prepare(`SELECT COALESCE(parent.workspace_path, room.workspace_path) AS path
        FROM rooms room LEFT JOIN rooms parent ON room.kind = 'workspace' AND parent.id = room.parent_id WHERE room.id = ?`),
      insert: this.db.prepare(`INSERT INTO messages (room_id, author_kind, author, name, text, created_at, from_turn, card, client_key, draft, reply_to, attachments)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *`),
      byKey: this.db.prepare('SELECT * FROM messages WHERE client_key = ?'),
      byId: this.db.prepare('SELECT * FROM messages WHERE id = ? AND deleted = 0'),
      edit: this.db.prepare('UPDATE messages SET text = ?, card = ?, changed_at = ? WHERE id = ? AND author_kind = ? AND author = ? AND deleted = 0 RETURNING *'),
      commit: this.db.prepare('UPDATE messages SET text = ?, from_turn = ?, attachments = ?, draft = 0, changed_at = ? WHERE id = ? AND author_kind = ? AND author = ? AND deleted = 0 AND card IS NULL AND draft = 1 RETURNING *'),
      setMemories: this.db.prepare('UPDATE messages SET memories = ? WHERE id = ? RETURNING *'),
      editUser: this.db.prepare(`UPDATE messages SET text = ?, edited_at = ? WHERE id = ? AND author_kind = 'user' AND author = ?
        AND deleted = 0 AND draft = 0 AND card IS NULL RETURNING *`),
      del: this.db.prepare('UPDATE messages SET deleted = 1 WHERE id = ? AND author_kind = ? AND author = ? AND deleted = 0 RETURNING *'),
      before: this.db.prepare('SELECT * FROM messages WHERE room_id = ? AND id < ? AND deleted = 0 ORDER BY id DESC LIMIT ?'),
      after: this.db.prepare('SELECT * FROM messages WHERE room_id = ? AND id > ? AND deleted = 0 ORDER BY id ASC LIMIT ?'),
      authorDrafts: this.db.prepare(`SELECT * FROM messages WHERE author_kind = ? AND author = ?
        AND draft = 1 AND deleted = 0 AND card IS NULL ORDER BY id`),
      // #913: every live card row one author posted, in every room. A restarted bridge
      // holds no handle on them, so they must be found without a message window.
      authorCards: this.db.prepare(`SELECT * FROM messages WHERE author_kind = ? AND author = ?
        AND card IS NOT NULL AND deleted = 0 ORDER BY id`),
      memberIdUsed: this.db.prepare(`SELECT EXISTS (SELECT 1 FROM messages WHERE author_kind = 'role' AND author = ?1)
        OR EXISTS (SELECT 1 FROM room_access WHERE member_id = ?1) OR EXISTS (SELECT 1 FROM bindings WHERE member_id = ?1)
        OR EXISTS (SELECT 1 FROM jobs WHERE member_id = ?1) AS used`),
      lastUserMessage: this.db.prepare("SELECT * FROM messages WHERE room_id = ? AND id < ? AND author_kind = 'user' AND deleted = 0 ORDER BY id DESC LIMIT 1"),
      createRoom: this.db.prepare("INSERT INTO rooms (name, kind) VALUES (?, 'chat') RETURNING id, name, kind, parent_id"),
      members: this.db.prepare('SELECT * FROM members WHERE removed = 0 AND kind IS NULL ORDER BY created_at, id'),
      externalMembers: this.db.prepare("SELECT * FROM members WHERE removed = 0 AND kind = 'external' ORDER BY created_at, id"),
      memberByCredential: this.db.prepare("SELECT * FROM members WHERE removed = 0 AND kind = 'external' AND credential_hash = ?"),
      addExternalMember: this.db.prepare(`INSERT INTO members (id, name, persona, rooms, source, kind, mention_id, credential_hash, created_at, removed)
        VALUES (?, ?, '', ?, 'ui', 'external', ?, ?, ?, 0) RETURNING *`),
      setCredential: this.db.prepare("UPDATE members SET credential_hash = ? WHERE id = ? AND kind = 'external' AND removed = 0 RETURNING *"),
      member: this.db.prepare('SELECT * FROM members WHERE id = ?'),
      seedMember: this.db.prepare(`INSERT INTO members (id, name, provider, model, cli, persona, avatar, permission_preset, rooms, source, created_at, removed)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'config', ?, 0)
        ON CONFLICT(id) DO UPDATE SET name = excluded.name, provider = excluded.provider, model = excluded.model,
          cli = excluded.cli, persona = excluded.persona, avatar = excluded.avatar, permission_preset = excluded.permission_preset, rooms = excluded.rooms, source = 'config', removed = 0`),
      addMember: this.db.prepare(`INSERT INTO members (id, name, provider, model, cli, persona, avatar, permission_preset, name_customized, rooms, cli_config, cli_config_managed, source, created_at, removed)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'ui', ?, 0) RETURNING *`),
      updateMember: this.db.prepare(`UPDATE members SET name = ?, provider = ?, model = ?, cli = ?, persona = ?, avatar = ?, permission_preset = ?, name_customized = ?, rooms = ?, cli_config = ?, cli_config_managed = ?
        WHERE id = ? AND source = 'ui' AND removed = 0 RETURNING *`),
      removeMember: this.db.prepare("UPDATE members SET removed = 1 WHERE id = ? AND source = 'ui' AND removed = 0 RETURNING *"),
    };
  }

  /**
   * Bring any older database up to date. Idempotent and run on every open: tables and
   * columns are created only when missing, so the version number never gates a column.
   */
  ensureSchema(version) {
    this.transaction(() => {
      if (version < 1) this.createV1();
      this.db.exec("CREATE INDEX IF NOT EXISTS messages_role_author ON messages (author) WHERE author_kind = 'role'");
      // v3: DSH members live in the database; config rows are seeds the UI cannot edit.
      // A removed member keeps its row (and id) so old messages and bindings stay attributable.
      this.db.exec(`CREATE TABLE IF NOT EXISTS members (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        provider TEXT,
        model TEXT,
        persona TEXT NOT NULL DEFAULT '',
        source TEXT NOT NULL CHECK (source IN ('config', 'ui')),
        created_at REAL NOT NULL,
        removed INTEGER NOT NULL DEFAULT 0)`);
      const has = new Map();
      const added = new Set();
      for (const [table, column, definition] of COLUMNS) {
        if (!has.has(table)) has.set(table, new Set(this.db.prepare(`PRAGMA table_info(${table})`).all().map(c => c.name)));
        if (!has.get(table).has(column)) {
          this.db.exec(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
          added.add(`${table}.${column}`);
        }
      }
      this.migrateWorkspaceIds();
      this.dedupeWorkspaceNames();
      // Team mode C upgrade: before it a workspace's parent_id only named the last chat channel
      // that handed off, never cleared; put such workspaces in the pool. (#1662: the task board is the
      // bridge's; the plugin keeps no tasks table.)
      if (added.has('rooms.free')) this.db.exec("UPDATE rooms SET free = 1 WHERE kind = 'workspace'");
      // Team mode C: where a released workspace's fresh sessions start reading (releaseWorkspace).
      this.db.exec(`CREATE TABLE IF NOT EXISTS room_resets (
        room_id INTEGER PRIMARY KEY REFERENCES rooms(id) ON DELETE CASCADE,
        message_id INTEGER NOT NULL)`);
      this.db.exec(`CREATE TABLE IF NOT EXISTS room_settings (
        room_id INTEGER PRIMARY KEY REFERENCES rooms(id) ON DELETE CASCADE,
        dispatch_mode TEXT NOT NULL DEFAULT '${DEFAULT_DISPATCH_MODE}'
          CHECK (dispatch_mode IN (${DISPATCH_MODES.map(m => `'${m}'`).join(', ')})))`);
      const settingColumns = this.db.prepare('PRAGMA table_info(room_settings)').all();
      if (!settingColumns.some(c => c.name === 'dispatch_explicit')) {
        this.db.exec('ALTER TABLE room_settings ADD COLUMN dispatch_explicit INTEGER NOT NULL DEFAULT 0');
        // Old mixed rows were also generated by reads, so they are not explicit choices.
        this.db.exec("UPDATE room_settings SET dispatch_explicit = 1 WHERE dispatch_mode <> 'mixed'");
      }
      if (!settingColumns.some(c => c.name === 'lead_id')) this.db.exec('ALTER TABLE room_settings ADD COLUMN lead_id TEXT');
      if (!settingColumns.some(c => c.name === 'workspace_path')) this.db.exec('ALTER TABLE room_settings ADD COLUMN workspace_path TEXT');
      // #2751 (no version bump): JSON list of extra folders the channel's members also work in, beside workspace_path.
      if (!settingColumns.some(c => c.name === 'extra_paths')) this.db.exec('ALTER TABLE room_settings ADD COLUMN extra_paths TEXT');
      // #445: NULL means the channel never set a cap, so the instance default applies.
      if (!settingColumns.some(c => c.name === 'max_relay')) this.db.exec('ALTER TABLE room_settings ADD COLUMN max_relay INTEGER');
      // #2841: per-channel permission level; member_id '' is the channel-wide level, else one member's own.
      this.db.exec(`CREATE TABLE IF NOT EXISTS room_access (
        room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
        member_id TEXT NOT NULL DEFAULT '',
        level TEXT NOT NULL CHECK (level IN (${ACCESS_LEVELS.map(l => `'${l}'`).join(', ')})),
        PRIMARY KEY (room_id, member_id))`);
      this.db.exec('DROP TABLE IF EXISTS collab_settings');
      if (version < SCHEMA_VERSION) this.db.exec(`PRAGMA user_version = ${SCHEMA_VERSION}`);
    });
  }

  /**
   * Move workspaces still on the old shared sequence (id < WORKSPACE_ID_MIN) into the
   * workspace range, repointing their messages, bindings and jobs. This exists only for
   * unreleased dev databases from before the separate range: no bot session has used
   * them yet, and it is the only place a room id is ever changed. Released databases
   * never hit this (no workspace was ever shipped on the shared sequence).
   */
  migrateWorkspaceIds() {
    const old = this.db.prepare(`SELECT id FROM rooms WHERE kind = 'workspace' AND id < ? ORDER BY id`).all(WORKSPACE_ID_MIN);
    if (!old.length) return;
    const next = this.db.prepare(`SELECT MAX(?, COALESCE((SELECT MAX(id) + 1 FROM rooms WHERE id >= ?), ?)) AS id`)
      .get(WORKSPACE_ID_MIN, WORKSPACE_ID_MIN, WORKSPACE_ID_MIN).id;
    for (const [i, { id }] of old.entries()) {
      const to = next + i;
      const cols = this.db.prepare('PRAGMA table_info(rooms)').all().map(c => c.name).filter(c => c !== 'id');
      this.db.prepare(`INSERT INTO rooms (id, ${cols}) SELECT ?, ${cols} FROM rooms WHERE id = ?`).run(to, id);
      for (const table of ['messages', 'bindings', 'jobs']) this.db.prepare(`UPDATE ${table} SET room_id = ? WHERE room_id = ?`).run(to, id);
      this.db.prepare('UPDATE rooms SET parent_id = ? WHERE parent_id = ?').run(to, id);
      this.db.prepare('DELETE FROM rooms WHERE id = ?').run(id);
    }
  }

  /**
   * Before the shared pool each chat channel numbered its own 工作区1..n, so two chat
   * channels can both have a 「工作区1」. Workspace numbers are now unique across the server:
   * the oldest room keeps its name, every later duplicate becomes 工作区(max+1). Idempotent.
   */
  dedupeWorkspaceNames() {
    const re = new RegExp(`^${WORKSPACE_PREFIX}(\\d+)$`);
    const all = this.db.prepare("SELECT id, name FROM rooms WHERE kind = 'workspace' ORDER BY id").all();
    let top = Math.max(0, ...all.map(w => Number(re.exec(w.name)?.[1] ?? 0)));
    const seen = new Set();
    const rename = this.db.prepare('UPDATE rooms SET name = ? WHERE id = ?');
    for (const w of all) {
      if (!re.test(w.name)) continue;
      if (!seen.has(w.name)) { seen.add(w.name); continue; }
      top += 1;
      rename.run(`${WORKSPACE_PREFIX}${top}`, w.id);
    }
  }

  createV1() {
    this.db.exec(`
      CREATE TABLE rooms (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
      CREATE TABLE messages (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        room_id INTEGER NOT NULL REFERENCES rooms(id),
        author_kind TEXT NOT NULL CHECK (author_kind IN ('user', 'role', 'system')),
        author TEXT NOT NULL,
        name TEXT NOT NULL,
        text TEXT NOT NULL,
        created_at REAL NOT NULL,
        from_turn INTEGER,
        card TEXT,
        client_key TEXT UNIQUE,
        deleted INTEGER NOT NULL DEFAULT 0);
      CREATE INDEX messages_room ON messages (room_id, id);
      CREATE TABLE bindings (
        member_id TEXT NOT NULL,
        room_id INTEGER NOT NULL REFERENCES rooms(id),
        session_id TEXT NOT NULL UNIQUE,
        context_cursor INTEGER NOT NULL,
        PRIMARY KEY (member_id, room_id));
      CREATE TABLE jobs (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        member_id TEXT NOT NULL,
        room_id INTEGER NOT NULL REFERENCES rooms(id),
        trigger_id INTEGER NOT NULL REFERENCES messages(id),
        state TEXT NOT NULL CHECK (state IN ('pending', 'sent', 'done', 'failed', 'interrupted')),
        session_id TEXT,
        seq_before INTEGER,
        reply_id INTEGER,
        created_at REAL NOT NULL,
        UNIQUE (member_id, trigger_id));`);
  }

  close() {
    if (this.closed) return;
    this.db.close();
    this.closed = true;
  }

  /**
   * Run fn in one write transaction; a throw rolls back every statement it made.
   * Called inside an open transaction (a planner runs in hub.post's), it becomes a
   * savepoint, so a method like claimWorkspace may be used from either side.
   */
  transaction(fn) {
    if (this.depth > 0) {
      const name = `collab_sp_${this.depth}`;
      this.depth++;
      this.db.exec(`SAVEPOINT ${name}`);
      try {
        const result = fn();
        this.db.exec(`RELEASE ${name}`);
        return result;
      } catch (error) {
        this.db.exec(`ROLLBACK TO ${name}; RELEASE ${name}`);
        throw error;
      } finally {
        this.depth--;
      }
    }
    this.db.exec('BEGIN IMMEDIATE');
    this.depth = 1;
    try {
      const result = fn();
      this.db.exec('COMMIT');
      return result;
    } catch (error) {
      this.db.exec('ROLLBACK');
      throw error;
    } finally {
      this.depth = 0;
    }
  }

  /**
   * Upsert a configured chat channel. Config ids are user-written small numbers; workspaces
   * live at WORKSPACE_ID_MIN and up, so a config id can only be a workspace if the database
   * predates that range or someone configured an id inside it. Refuse loudly instead of
   * moving the workspace: bot sessions are keyed room-<id> and must never see it change.
   */
  ensureRoom(id, name, workspacePath) {
    this.transaction(() => {
      if (this.q.room.get(id)?.kind === 'workspace') {
        throw new CollabError('workspace-id-conflict',
          `config room id ${id} collides with workspace room ${id}; workspace ids start at ${WORKSPACE_ID_MIN} and cannot be reassigned`);
      }
      const saved = this.db.prepare('SELECT workspace_path FROM room_settings WHERE room_id = ?').get(id)?.workspace_path;
      this.q.ensureRoom.run(id, name, saved || workspacePath || null);
    });
  }
  /**
   * A chat channel name must be new: the sidebar shows names only (no ids), and 工作区<n> is how a
   * workspace is addressed, so a duplicate or a workspace-shaped name is refused with 'conflict'.
   */
  checkRoomName(name, selfId) {
    // #366: 这两句会原样显示在客户端改名/新建对话框的错误条里，因此和同页其它校验一样说中文。
    if (new RegExp(`^${WORKSPACE_PREFIX}\\d+$`).test(name)) throw new CollabError('conflict', `${name} 是工作区保留名，换个名字`);
    // A private chat is named after its member and listed with its avatar, so it does not clash.
    const clash = this.rooms().find(r => r.id !== selfId && r.kind === 'chat' && r.dm_member == null && r.name.toLowerCase() === name.toLowerCase());
    if (clash !== undefined) throw new CollabError('conflict', `频道名 ${name} 已被占用`);
  }
  /** Rename the channel without changing any room, message or session identity. */
  renameRoom(id, name) {
    if (typeof name !== 'string' || !name || name.length > 32 || /\s/.test(name)) {
      throw new CollabError('invalid', '频道名 1–32 个字符，且不能有空格');
    }
    const room = this.room(id);
    if (room === undefined) throw new CollabError('room-missing', `频道 ${id} 不存在`);
    // 工作区名是系统分配的（工作区<n>），改名会和一个地址撞名，所以服务端直接拒绝。
    if (room.kind === 'workspace') throw new CollabError('invalid', '工作区名称由系统分配，不能修改');
    this.checkRoomName(name, id);
    return this.db.prepare('UPDATE rooms SET name = ? WHERE id = ? RETURNING id, name, kind, parent_id').get(name, id);
  }
  /** Create a chat channel; its first workspace is made on the first createWorkspace() call. */
  createRoom(name) {
    const room = this.transaction(() => {
      this.checkRoomName(name);
      return this.q.createRoom.get(name);
    });
    this.ensureRoomSettings(room.id);
    return room;
  }
  /**
   * #1023: the private chat with one agent member — its existing room, or a new chat room whose
   * only agent is that member (Hub.membersInRoom). Same room every time, so the session carries on.
   */
  openDm(memberId, name) {
    if (typeof memberId !== 'string' || memberId === '') throw new CollabError('invalid', 'member id required');
    const room = this.transaction(() => {
      const found = this.db.prepare('SELECT id FROM rooms WHERE dm_member = ? ORDER BY id LIMIT 1').get(memberId);
      if (found !== undefined) {
        this.db.prepare('UPDATE rooms SET dm_hidden = 0 WHERE id = ?').run(found.id); // #155: reopening shows a closed chat again.
        return { ...this.q.room.get(found.id), dm_member: memberId };
      }
      const created = this.q.createRoom.get(String(name || memberId).replace(/\s+/g, '').slice(0, MAX_NAME) || memberId);
      this.db.prepare('UPDATE rooms SET dm_member = ? WHERE id = ?').run(memberId, created.id);
      return { ...created, dm_member: memberId };
    });
    this.ensureRoomSettings(room.id);
    return room;
  }
  /** #155: close a private chat: it leaves the room list, its messages stay, openDm() restores it. */
  closeDm(roomId) {
    if (this.dmMember(roomId) === undefined) throw new CollabError('invalid', `room ${roomId} is not a private chat`);
    this.db.prepare('UPDATE rooms SET dm_hidden = 1 WHERE id = ?').run(roomId);
  }
  /** #1023: the agent member a private chat room is with; undefined for every other room. */
  dmMember(roomId) { return this.db.prepare('SELECT dm_member FROM rooms WHERE id = ?').get(roomId)?.dm_member ?? undefined; }
  /**
   * Give a chat channel its next workspace: the lowest-numbered free 工作区<k> of its own
   * (rooms.parent_id is this chat channel, released after its last task) if there is one, else a
   * new 工作区<n+1>, n being the highest existing 工作区<k> of any chat channel (numbers stay
   * unique across chat channels). A workspace never moves to another chat channel: that moved the
   * room with its history in the sidebar, and left a task paused there unable to resume (#762).
   * Called on a workspace, it works for that workspace's chat channel.
   */
  createWorkspace(roomId, { bridge = false } = {}) {
    return this.transaction(() => {
      const room = this.q.room.get(roomId);
      if (room === undefined) throw new CollabError('room-missing', `room ${roomId} does not exist`);
      const parent = room.kind === 'workspace' ? room.parent_id : room.id;
      const re = new RegExp(`^${WORKSPACE_PREFIX}(\\d+)$`);
      // Numbers are unique across every chat channel's workspaces; reuse stays within this one.
      const all = this.db.prepare("SELECT id, name, free, parent_id FROM rooms WHERE kind = 'workspace' AND removed = 0").all();
      const num = w => Number(re.exec(w.name)?.[1] ?? 0);
      const free = all.filter(w => w.free && w.parent_id === parent && num(w) > 0).sort((a, b) => num(a) - num(b))[0];
      if (free !== undefined) {
        return this.db.prepare(`UPDATE rooms SET free = 0, claim_bridge = ?, claim_seq = claim_seq + 1,
          claim_task = 0, claim_at = unixepoch() WHERE id = ? RETURNING id, name, kind, parent_id`)
          .get(bridge ? 1 : 0, free.id);
      }
      const n = Math.max(0, ...all.map(num));
      return this.q.createWorkspace.get(`${WORKSPACE_PREFIX}${n + 1}`, parent, bridge ? 1 : 0);
    });
  }

  /**
   * Record chatId as the owner of workspace workspaceId, so the unified exit (team-exit.mjs,
   * by rooms.parent_id) sends its asks and reports there. A workspace belongs to the chat channel
   * it was made for (rooms.parent_id), free or not: one of another chat channel is refused with
   * 'workspace-owned' (#762; the caller makes its own with createWorkspace).
   * chatId may be a workspace (then its chat channel is used). bridge: the claim comes from the
   * bridge (cloudweb.mjs), whose lead session the bridge releases itself. handoff: the task this
   * claim is for when it already exists (a paused task resumed, Tasks.resumeClaim), so handoffDone
   * waits for that task instead of one dispatched later. Returns the workspace room.
   */
  claimWorkspace(chatId, workspaceId, { bridge = false, handoff = null } = {}) {
    return this.transaction(() => {
      const chat = this.q.room.get(chatId);
      const ws = this.q.room.get(workspaceId);
      if (chat === undefined || ws === undefined) throw new CollabError('room-missing', `room ${chat === undefined ? chatId : workspaceId} does not exist`);
      if (ws.kind !== 'workspace') throw new CollabError('not-workspace', `room ${workspaceId} is not a workspace`);
      const parent = chat.kind === 'workspace' ? chat.parent_id : chat.id;
      if (ws.parent_id != null && ws.parent_id !== parent) {
        throw new CollabError('workspace-owned', `workspace ${ws.name} belongs to room ${ws.parent_id}`);
      }
      return this.db.prepare(`UPDATE rooms SET parent_id = ?, free = 0, claim_bridge = ?, claim_seq = claim_seq + 1,
        claim_task = ?, claim_at = unixepoch() WHERE id = ? RETURNING id, name, kind, parent_id`)
        .get(parent, bridge ? 1 : 0, handoff == null ? 0 : Number(handoff) - 1, ws.id);
    });
  }

  /** The id of workspace roomId's current claim (claim_seq), named by the bridge's op release. */
  claimId(roomId) {
    return String(this.db.prepare('SELECT claim_seq FROM rooms WHERE id = ?').get(roomId)?.claim_seq ?? 0);
  }

  /** The chat channel that owns workspace roomId now; null = free (released) or no owner. */
  workspaceOwner(roomId) {
    const r = this.db.prepare('SELECT parent_id, free FROM rooms WHERE id = ?').get(roomId);
    return r === undefined || r.free ? null : r.parent_id;
  }

  /**
   * Release workspace roomId after its last task: it goes back to the pool (free) for any chat
   * channel (the bridge's op release; the bridge knows when its work there is done).
   * Returns false if roomId is no owned workspace (already free, or a chat channel). claim (from
   * the bridge's op release): the claim being ended; refused with 'stale-claim' once the
   * workspace was claimed again, so a late release never frees the new claim. null = any claim.
   */
  releaseWorkspace(roomId, claim = null) {
    const released = this.transaction(() => {
      const ws = this.q.room.get(roomId);
      if (ws === undefined) throw new CollabError('room-missing', `room ${roomId} does not exist`);
      if (ws.kind !== 'workspace' || this.workspaceOwner(ws.id) == null) return false;
      if (claim != null && String(claim) !== this.claimId(ws.id)) {
        throw new CollabError('stale-claim', `workspace ${ws.name} was claimed again since claim ${claim}`);
      }
      // claim_task stays: it tells a claim back for this claim's own task from a new one (claimWorkspace).
      this.db.prepare('UPDATE rooms SET free = 1, claim_bridge = 0 WHERE id = ?').run(ws.id);
      return true;
    });
    return released;
  }

  /**
   * #1904: take a free workspace out for good: it leaves every list and can no longer be claimed.
   * The row stays (removed = 1), as a removed member's does. Refused ('workspace-busy') while a chat
   * channel owns it (a task is in work there). The bridge keeps the tasks, so it checks for paused
   * ones before it asks for this (cloudweb.mjs op delete).
   */
  removeWorkspace(roomId) {
    return this.transaction(() => {
      const ws = this.q.room.get(roomId);
      if (ws === undefined) throw new CollabError('room-missing', `room ${roomId} does not exist`);
      if (ws.kind !== 'workspace') throw new CollabError('not-workspace', `room ${roomId} is not a workspace`);
      if (this.workspaceOwner(ws.id) != null) throw new CollabError('workspace-busy', `workspace ${ws.name} has a task in work`);
      this.db.prepare('UPDATE rooms SET removed = 1 WHERE id = ?').run(ws.id);
      return ws;
    });
  }

  ensureRoomSettings(roomId) {
    this.db.prepare('INSERT OR IGNORE INTO room_settings (room_id) VALUES (?)').run(roomId);
  }

  /** The chat channel whose setting a room uses: a workspace's parent (needs rooms.parent_id), else itself. */
  settingsRoom(roomId) {
    if (!this.db.prepare('PRAGMA table_info(rooms)').all().some(c => c.name === 'parent_id')) return roomId;
    const parent = this.db.prepare('SELECT parent_id FROM rooms WHERE id = ?').get(roomId)?.parent_id;
    return parent == null || parent === roomId ? roomId : parent;
  }

  /** Dispatch mode of a room; a workspace inherits its chat channel's (PR #138 review 6). */
  dispatchMode(roomId) {
    roomId = this.settingsRoom(roomId);
    this.ensureRoomSettings(roomId);
    return this.db.prepare('SELECT dispatch_mode FROM room_settings WHERE room_id = ?').get(roomId).dispatch_mode;
  }

  dispatchSetting(roomId) {
    roomId = this.settingsRoom(roomId);
    this.ensureRoomSettings(roomId);
    const row = this.db.prepare('SELECT dispatch_mode, dispatch_explicit FROM room_settings WHERE room_id = ?').get(roomId);
    return { dispatch_mode: row.dispatch_mode, dispatch_explicit: Boolean(row.dispatch_explicit) };
  }

  setDispatchMode(roomId, mode) {
    if (!DISPATCH_MODES.includes(mode)) throw new CollabError('invalid', `dispatch mode must be ${DISPATCH_MODES.join(', ')}`);
    roomId = this.settingsRoom(roomId); // set on a workspace = set on its chat channel
    this.ensureRoomSettings(roomId);
    this.db.prepare('UPDATE room_settings SET dispatch_mode = ?, dispatch_explicit = 1 WHERE room_id = ?').run(mode, roomId);
    return mode;
  }

  /** A channel's saved relay cap (a workspace reads its chat channel); null when it never set one (#445). */
  savedMaxRelay(roomId) {
    const row = this.db.prepare('SELECT max_relay FROM room_settings WHERE room_id = ?').get(this.settingsRoom(roomId));
    return row?.max_relay ?? null;
  }

  /** The setting the client shows: the saved cap, else the instance default (#445). */
  relaySetting(roomId) {
    return { max_relay: this.savedMaxRelay(roomId) ?? this.relayDefault };
  }

  /** Set a chat channel's relay cap; only 6–20 (Issue #445), stored on the channel so its workspaces share it. */
  setMaxRelay(roomId, value) {
    if (!Number.isInteger(value) || value < MIN_CHANNEL_MAX_RELAY || value > MAX_CHANNEL_MAX_RELAY) {
      throw new CollabError('invalid', `接力上限必须是 ${MIN_CHANNEL_MAX_RELAY}–${MAX_CHANNEL_MAX_RELAY} 的整数`);
    }
    roomId = this.settingsRoom(roomId); // set on a workspace = set on its chat channel
    this.ensureRoomSettings(roomId);
    this.db.prepare('UPDATE room_settings SET max_relay = ? WHERE room_id = ?').run(value, roomId);
    return value;
  }

  /** Keep legacy members visible in all channels, including future ones. */
  migrateMemberRooms() {
    return this.db.prepare("UPDATE members SET rooms = '[]' WHERE rooms IS NULL").run().changes > 0;
  }

  /** Active DSH members, config seeds and UI-created alike. External members (#321) are not in this list. */
  members() { return this.q.members.all(); }
  /** #321: external chat bots stored as members. */
  externalMembers() { return this.q.externalMembers.all(); }
  /** #321: the external member a credential hash belongs to, or undefined. */
  memberByCredential(hash) { return this.q.memberByCredential.get(hash); }
  addExternalMember(m, now = Date.now() / 1000) {
    return this.q.addExternalMember.get(m.id, m.name, JSON.stringify(m.rooms), m.mentionId || null, m.credentialHash, now);
  }
  setCredential(id, hash) { return this.q.setCredential.get(hash, id); }
  member(id) { return this.q.member.get(id); }
  /** Whether any stored row (messages, channel levels, bindings, jobs) still refers to this member id. */
  memberIdUsed(id) { return this.q.memberIdUsed.get(id).used === 1; }
  /** Upsert a config member; config always wins for its own ids. */
  seedMember(m, now = Date.now() / 1000) {
    this.q.seedMember.run(m.id, m.name, m.model?.provider ?? null, typeof m.model === 'string' ? m.model : m.model?.model ?? null, m.cli ?? null, m.persona ?? '', m.avatar || null, m.permissionPreset ?? null, JSON.stringify(m.rooms ?? []), now);
  }
  addMember(m, now = Date.now() / 1000) {
    return this.q.addMember.get(m.id, m.name, m.model?.provider ?? null, typeof m.model === 'string' ? m.model : m.model?.model ?? null, m.cli ?? null, m.persona ?? '', m.avatar || null, m.permissionPreset ?? null, m.nameCustomized == null ? null : Number(m.nameCustomized), JSON.stringify(m.rooms ?? []), m.cliConfig ? JSON.stringify(m.cliConfig) : null, Number(Boolean(m.cliConfigManaged)), now);
  }
  /** Edit a UI-created member; config members and removed ones are refused (undefined). */
  updateMember(id, m) {
    return this.q.updateMember.get(m.name, m.model?.provider ?? null, typeof m.model === 'string' ? m.model : m.model?.model ?? null, m.cli ?? null, m.persona ?? '', m.avatar || null, m.permissionPreset ?? null, m.nameCustomized == null ? null : Number(m.nameCustomized), JSON.stringify(m.rooms ?? []), m.cliConfig ? JSON.stringify(m.cliConfig) : null, Number(Boolean(m.cliConfigManaged)), id);
  }
  removeMember(id) { return this.q.removeMember.get(id); }
  leadId(roomId) {
    return this.db.prepare('SELECT lead_id FROM room_settings WHERE room_id = ?').get(this.settingsRoom(roomId))?.lead_id ?? null;
  }
  setLead(roomId, id) {
    roomId = this.settingsRoom(roomId);
    this.ensureRoomSettings(roomId);
    this.db.prepare('UPDATE room_settings SET lead_id = ? WHERE room_id = ?').run(id, roomId);
  }
  /**
   * #176: forget a member as a channel's chosen primary. A removed member keeps its row (old
   * messages stay attributable) but can never be picked again — hub.primaryIn() stops matching it,
   * so a leftover id is a choice the UI can neither show nor clear.
   */
  clearLeadOf(id) {
    return this.db.prepare('UPDATE room_settings SET lead_id = NULL WHERE lead_id = ? RETURNING room_id').all(id).map(row => row.room_id);
  }
  setWorkspacePath(roomId, path, fallback) {
    roomId = this.settingsRoom(roomId);
    const previous = this.workspacePath(roomId, fallback);
    const wasBound = this.boundPath(roomId) !== undefined;
    if (previous) this.db.prepare(`UPDATE bindings SET workspace_path = ? WHERE workspace_path IS NULL AND
      (room_id = ? OR room_id IN (SELECT id FROM rooms WHERE parent_id = ?))`).run(previous, roomId, roomId);
    this.ensureRoomSettings(roomId);
    this.db.prepare('UPDATE room_settings SET workspace_path = ? WHERE room_id = ?').run(path, roomId);
    this.db.prepare('UPDATE rooms SET workspace_path = ? WHERE id = ?').run(path, roomId);
    if (!path || !wasBound) {
      // Clearing the main folder, or binding a previously unbound room that still has legacy full rows,
      // permanently clears full access so re-binding never silently restores it.
      this.db.prepare("UPDATE room_access SET level = 'readonly' WHERE room_id = ? AND member_id = '' AND level = 'full'").run(roomId);
      this.db.prepare("DELETE FROM room_access WHERE room_id = ? AND member_id != '' AND level = 'full'").run(roomId);
    }
  }
  workspacePath(roomId, fallback) {
    const saved = this.db.prepare('SELECT workspace_path FROM room_settings WHERE room_id = ?').get(this.settingsRoom(roomId))?.workspace_path;
    return saved || this.q.workspacePath.get(roomId)?.path || fallback;
  }
  /** #2751: the folder the owner bound to the room (a workspace uses its chat channel's); undefined when none was chosen. */
  boundPath(roomId) { return this.workspacePath(roomId, undefined) || undefined; }
  /** #2751: the extra folders bound beside the main one; a workspace uses its chat channel's. */
  extraPaths(roomId) {
    const raw = this.db.prepare('SELECT extra_paths FROM room_settings WHERE room_id = ?').get(this.settingsRoom(roomId))?.extra_paths;
    if (!raw) return [];
    try {
      const list = JSON.parse(raw);
      return Array.isArray(list) ? list.filter(p => typeof p === 'string' && p) : [];
    } catch { return []; }
  }
  setExtraPaths(roomId, paths) {
    roomId = this.settingsRoom(roomId);
    this.ensureRoomSettings(roomId);
    this.db.prepare('UPDATE room_settings SET extra_paths = ? WHERE room_id = ?').run(paths.length ? JSON.stringify(paths) : null, roomId);
  }
  /** #2841: the channel-wide level and each member's own pick for a room (a workspace uses its chat channel's). */
  accessChoices(roomId) {
    const rows = this.db.prepare('SELECT member_id, level FROM room_access WHERE room_id = ?').all(this.settingsRoom(roomId));
    const members = new Map();
    let channel = 'readonly';
    const bound = this.boundPath(roomId) !== undefined;
    for (const r of rows) {
      const level = !bound && r.level === 'full' ? 'readonly' : r.level;
      if (r.member_id === '') channel = level; else members.set(r.member_id, level);
    }
    return { channel, members };
  }
  /** #2841: the level chosen for one member in a room: its own pick, else the channel-wide one, defaulting to read-only. */
  accessChoice(roomId, memberId) {
    const { channel, members } = this.accessChoices(roomId);
    return members.get(memberId) ?? channel;
  }
  /** #2841: set the channel-wide level for every member: clears the members' own picks. level null clears all. */
  setChannelAccess(roomId, level) {
    roomId = this.settingsRoom(roomId);
    this.transaction(() => {
      this.db.prepare('DELETE FROM room_access WHERE room_id = ?').run(roomId);
      if (level != null) this.db.prepare("INSERT INTO room_access (room_id, member_id, level) VALUES (?, '', ?)").run(roomId, level);
    });
  }
  /** #2841: set one member's level in a room; null removes the pick. */
  setMemberAccess(roomId, memberId, level) {
    roomId = this.settingsRoom(roomId);
    if (level == null) this.db.prepare('DELETE FROM room_access WHERE room_id = ? AND member_id = ?').run(roomId, memberId);
    else this.db.prepare(`INSERT INTO room_access (room_id, member_id, level) VALUES (?, ?, ?)
      ON CONFLICT(room_id, member_id) DO UPDATE SET level = excluded.level`).run(roomId, memberId, level);
  }
  /** #2751: what a room's folders look like to the page: the effective main folder, the extras, and whether the owner chose one. */
  folderView(roomId, fallback) {
    const bound = this.boundPath(roomId);
    return { workspace_path: bound ?? fallback, extra_paths: bound ? this.extraPaths(roomId) : [], folder_set: bound !== undefined };
  }
  /** #2751: every folder a chat channel is bound to: [{ room_id, name, path, main }]. Workspaces use their channel's, so they are not listed. */
  boundFolders() {
    const out = [];
    for (const r of this.rooms()) {
      if (r.kind === 'workspace') continue;
      const main = this.boundPath(r.id);
      if (!main) continue;
      out.push({ room_id: r.id, name: r.name, path: main, main: true });
      for (const path of this.extraPaths(r.id)) out.push({ room_id: r.id, name: r.name, path, main: false });
    }
    return out;
  }
  room(id) { return this.q.room.get(id); }
  rooms() {
    // #1023: only a private chat carries dm_member, so every other room keeps its old shape.
    const dms = new Map(this.q.dms.all().map(r => [r.id, r.dm_member]));
    return this.q.rooms.all().map(r => (dms.has(r.id) ? { ...r, dm_member: dms.get(r.id) } : r));
  }
  /** Rooms for clients: each carries kind, parent_id and its channel settings. */
  roomsView() {
    const hidden = new Set(this.q.hiddenDms.all().map(r => r.id));
    // #1904: a workspace says whether it is free (no chat channel owns it), so the list offers to delete only those.
    return this.rooms().filter(r => !hidden.has(r.id))
      .map(r => ({ ...r, ...(r.kind === 'workspace' ? { free: this.workspaceOwner(r.id) == null } : {}), ...this.dispatchSetting(r.id), ...this.relaySetting(r.id) }));
  }

  /**
   * Append one message. A repeated non-null clientKey returns the stored row
   * with `created: false` instead of inserting twice.
   */
  append(roomId, m, now = Date.now() / 1000) {
    if (this.room(roomId) === undefined) throw new CollabError('room-missing', `room ${roomId} does not exist`);
    const text = String(m.text ?? '');
    const attachments = Array.isArray(m.attachments) && m.attachments.length ? m.attachments : null;
    if (!text.trim() && m.card == null && attachments === null) throw new CollabError('empty', 'message text is empty');
    if (text.length > MAX_TEXT) throw new CollabError('too-long', `message exceeds ${MAX_TEXT} characters`);
    if (m.clientKey != null) {
      const existing = this.q.byKey.get(m.clientKey);
      if (existing !== undefined) return { message: existing, created: false };
    }
    let replyTo = null;
    if (m.replyTo != null) {
      const ref = this.message(Number(m.replyTo));
      // Only a live message of the same room can be quoted; anything else would leak or dangle.
      if (ref === undefined || ref.room_id !== roomId) throw new CollabError('reply-missing', 'the message being replied to does not exist');
      replyTo = ref.id;
    }
    const row = this.q.insert.get(roomId, m.authorKind, m.author, m.name, text, now,
      m.fromTurn == null ? null : (m.fromTurn ? 1 : 0), m.card ?? null, m.clientKey ?? null, m.draft ? 1 : 0, replyTo,
      attachments === null ? null : JSON.stringify(attachments));
    return { message: row, created: true };
  }

  message(id) { return this.q.byId.get(id); }

  /** #1020: record the memory entries a reply used; returns the updated row. */
  setMemories(id, items) { return this.q.setMemories.get(items?.length ? JSON.stringify(items) : null, id); }

  /**
   * What a reply quotes: undefined for a plain message; `{ id, deleted: true }`
   * when the original is gone (no author or text leaks); else id, author, and
   * a QUOTE_CHARS excerpt.
   */
  quote(row) {
    if (row.reply_to == null) return undefined;
    const ref = this.message(row.reply_to);
    if (ref === undefined || ref.room_id !== row.room_id) return { id: row.reply_to, deleted: true };
    const chars = [...ref.text];
    const text = chars.length > QUOTE_CHARS ? chars.slice(0, QUOTE_CHARS).join('') + '…' : ref.text;
    return { id: ref.id, author_kind: ref.author_kind, author: ref.author, name: ref.name, text };
  }
  /** Edit or delete only a row the same author wrote; returns the row or undefined. */
  /** #144: {id, name, mime, size} of a stored attachment, or undefined when no live message carries it. */
  attachmentMeta(id) {
    const row = this.db.prepare("SELECT attachments FROM messages WHERE deleted = 0 AND attachments LIKE ? LIMIT 1").get(`%"${id}"%`);
    return messageAttachments(row).find(a => a.id === id);
  }

  edit(id, authorKind, author, text, card, now = Date.now() / 1000) { return this.q.edit.get(text, card ?? null, now, id, authorKind, author); }
  /**
   * Finish a streamed draft row with its complete text (#121). Returns
   * { message, first }: first is true only when this call turned the draft
   * into a reply (the caller fans out once). A row already committed gets the
   * text and first = false. undefined if it is not that author's live text row.
   */
  commit(id, authorKind, author, text, fromTurn, attachments, now = Date.now() / 1000) {
    if ((!text.trim() && !attachments?.length) || text.length > MAX_TEXT) return undefined;
    const row = this.q.commit.get(text, fromTurn == null ? null : (fromTurn ? 1 : 0), attachments?.length ? JSON.stringify(attachments) : null, now, id, authorKind, author);
    if (row !== undefined) return { message: row, first: true };
    const old = this.message(id);
    if (old === undefined || old.card != null) return undefined;
    const again = this.edit(id, authorKind, author, text, undefined, now);
    return again === undefined ? undefined : { message: again, first: false };
  }
  /** #148: a person edits their own plain message; returns the row, or undefined if it is not theirs. */
  editUser(id, author, text, now = Date.now() / 1000) {
    text = String(text ?? '');
    if (!text.trim()) throw new CollabError('empty', 'message text is empty');
    if (text.length > MAX_TEXT) throw new CollabError('too-long', `message exceeds ${MAX_TEXT} characters`);
    return this.q.editUser.get(text, now, id, author);
  }
  remove(id, authorKind, author) { return this.q.del.get(id, authorKind, author); }
  /** One author's live text drafts (#121), oldest first. */
  drafts(authorKind, author) {
    // WebSocket close events may arrive after plugin teardown has closed SQLite.
    return this.closed ? [] : this.q.authorDrafts.all(authorKind, author);
  }
  /** Every live progress-card row one author posted (#913), oldest first. */
  authorCards(authorKind, author) {
    return this.closed ? [] : this.q.authorCards.all(authorKind, author);
  }

  /** Up to `limit` messages before `beforeId` (exclusive), oldest first. */
  page(roomId, beforeId, limit) {
    return this.q.before.all(roomId, beforeId ?? Number.MAX_SAFE_INTEGER, clampLimit(limit)).reverse();
  }

  /** Up to `limit` messages after `afterId` (exclusive), oldest first. */
  since(roomId, afterId, limit) { return this.q.after.all(roomId, afterId ?? 0, clampLimit(limit)); }

  lastUserMessage(roomId, beforeId) {
    return this.q.lastUserMessage.get(roomId, beforeId);
  }
}

export class CollabError extends Error {
  constructor(code, message) { super(message); this.code = code; this.name = 'CollabError'; }
}

function clampLimit(limit) {
  const n = Number.parseInt(limit, 10);
  return Number.isFinite(n) && n > 0 ? Math.min(n, 200) : 50;
}

/**
 * Public JSON row for browsers and the cloud-web history endpoint (rh/hub.py field names).
 * With a store, a reply carries `reply_to` = store.quote(row).
 */
export function publicMessage(row, store) {
  const out = {
    id: row.id, room_id: row.room_id, author_kind: row.author_kind, author: row.author, name: row.name,
    text: row.text, created_at: row.created_at, card: row.card, from_turn: row.from_turn,
    ...(row.edited_at != null ? { edited_at: row.edited_at } : {}),
    // #1355: one message keeps its id for life; revision moves on every in-place edit or
    // commit (changed_at), so a consumer can tell an update from a new message. `draft`
    // marks a streamed reply that has not settled yet.
    revision: row.changed_at ?? row.created_at,
    ...(row.draft ? { draft: true } : {}),
  };
  const quote = store?.quote(row);
  if (quote !== undefined) out.reply_to = quote;
  const attachments = messageAttachments(row);
  if (attachments.length) out.attachments = attachments;
  const memories = messageMemories(row);
  if (memories.length) out.memories = memories;
  return out;
}

/** #1020: the memory entries a reply used ([] when none or unreadable). */
export function messageMemories(row) {
  if (!row?.memories) return [];
  try { const list = JSON.parse(row.memories); return Array.isArray(list) ? list : []; } catch { return []; }
}

/** #144: the uploaded files a message carries ([] when none or unreadable). */
export function messageAttachments(row) {
  if (!row?.attachments) return [];
  try { const list = JSON.parse(row.attachments); return Array.isArray(list) ? list : []; } catch { return []; }
}

/** Discord-style quote prefix for agent prompts: `[回复 作者：前40字…] ` (discord.go:1645-1650). */
export function quotePrefix(quote) {
  if (quote === undefined) return '';
  if (quote.deleted) return '[回复 原消息已删除] ';
  return `[回复 ${quote.name}：${quote.text}] `;
}
