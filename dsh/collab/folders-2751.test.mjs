// #2751: a channel's work folders — store, checks, sharing, permission level, folder picking, bot frames.
import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Readable } from 'node:stream';
import { DatabaseSync } from 'node:sqlite';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { CloudWebGateway, folderFields } from './cloudweb.mjs';
import { folderRoute, guestRoom, roomSettingsRoute, sharedWith } from './plugin.mjs';
import { accessOf, checkFolder, defaultMode, listFolder, modeLevel, pickFolder, recentFolders } from './folders.mjs';
import { bridgeProjects } from './bridge-files.mjs';
import { parseAccessTable } from './bridge.mjs';
import { REMOTE_OWNER } from './pairing.mjs';

process.env.BOTHOUSE_CONFIG = join(tmpdir(), 'collab-no-bridge-config.toml');
process.env.BOTHOUSE_DATA_DIR = mkdtempSync(join(tmpdir(), 'collab-data-'));
delete process.env.GATE_PORT;

const quiet = { warn() {}, info() {} };
const tick = () => new Promise(r => setImmediate(r));

/** A temp bridge data dir with config.toml (ju has its own work_dir and plan mode; cc has none) and two plain folders. */
function fixture() {
  const root = mkdtempSync(join(tmpdir(), 'folders-2751-'));
  const data = join(root, 'bothouse'); mkdirSync(data);
  const juDir = join(root, 'ju-home'); mkdirSync(juDir);
  mkdirSync(join(data, 'roles', 'cc', 'notes'), { recursive: true });
  const proj = join(root, 'proj'); mkdirSync(join(proj, 'src'), { recursive: true });
  const docs = join(root, 'docs'); mkdirSync(docs);
  const bridgeConfig = join(data, 'config.toml');
  writeFileSync(bridgeConfig, [
    '[management]', 'port = 9820', '',
    '[[projects]]', 'name = "ju"', '[projects.agent]', 'type = "codex"', '[projects.agent.options]', `work_dir = ${JSON.stringify(juDir)}`, 'mode = "plan"', '',
    '[[projects]]', 'name = "cc"', '[projects.agent]', 'type = "claudecode"', '',
  ].join('\n'));
  return { root, data, juDir, proj, docs, bridgeConfig };
}

function makeHub() {
  const store = new Store(':memory:');
  store.ensureRoom(1, 'general');
  store.ensureRoom(2, 'design');
  const hub = new Hub(store, quiet);
  hub.setMember({ id: 'owner', name: '我', kind: 'human', online: true });
  hub.setMember({ id: 'ju', name: '橘', kind: 'dsh', cli: 'codex' });
  hub.setMember({ id: 'cc', name: '小克', kind: 'dsh', cli: 'claude' });
  return hub;
}

async function call(route, method, path, body, extra) {
  const req = Readable.from(body === undefined ? [] : [Buffer.from(JSON.stringify(body))]);
  req.method = method; req.headers = {}; req.socket = { remoteAddress: '127.0.0.1' };
  Object.assign(req, extra ?? {});
  let status, result;
  const res = { writeHead(s) { status = s; }, setHeader() {}, end(b) { result = JSON.parse(b); } };
  await route(req, res, path);
  return { status, result };
}

class FakeWs extends EventEmitter {
  constructor() { super(); this.sent = []; }
  send(s) { this.sent.push(JSON.parse(s)); }
  close() { this.emit('close'); }
  frame(obj) { this.emit('message', Buffer.from(JSON.stringify(obj)), false); }
  of(type) { return this.sent.filter(f => f.type === type); }
}
function connect(gateway, query) {
  const ws = new FakeWs();
  gateway.accept(ws, new URL(`http://x/cloud-web/ws?${query}`));
  ws.frame({ type: 'register', platform: 'cloud_web', client: 'cc-connect', project: 'p', transport: 'ws' });
  return ws;
}

test('store: extra folders are kept beside the main one, and a workspace uses its channel\'s', () => {
  const store = new Store(':memory:');
  try {
    store.ensureRoom(1, 'general');
    assert.deepEqual(store.folderView(1, '/fallback'), { workspace_path: '/fallback', extra_paths: [], folder_set: false });
    assert.equal(store.boundPath(1), undefined);
    store.setWorkspacePath(1, '/a', undefined);
    store.setExtraPaths(1, ['/b', '/c']);
    const ws = store.createWorkspace(1);
    assert.equal(store.boundPath(ws.id), '/a');
    assert.deepEqual(store.extraPaths(ws.id), ['/b', '/c']);
    assert.deepEqual(store.folderView(ws.id, '/fallback'), { workspace_path: '/a', extra_paths: ['/b', '/c'], folder_set: true });
    assert.deepEqual(store.boundFolders(), [
      { room_id: 1, name: 'general', path: '/a', main: true },
      { room_id: 1, name: 'general', path: '/b', main: false },
      { room_id: 1, name: 'general', path: '/c', main: false },
    ]);
    store.setExtraPaths(1, []);
    assert.deepEqual(store.extraPaths(1), []);
  } finally { store.close(); }
});

test('store: an old database without extra_paths opens and keeps its folder', () => {
  const dir = mkdtempSync(join(tmpdir(), 'folders-2751-db-'));
  const file = join(dir, 'collab.db');
  const first = new Store(file);
  first.ensureRoom(1, 'general');
  first.setWorkspacePath(1, '/old', undefined);
  first.close();
  // Drop the new column the way a database from before #2751 looks.
  const raw = new DatabaseSync(file);
  raw.exec('ALTER TABLE room_settings DROP COLUMN extra_paths');
  raw.close();
  const again = new Store(file);
  try {
    assert.equal(again.boundPath(1), '/old');
    assert.deepEqual(again.extraPaths(1), []);
    again.setExtraPaths(1, ['/x']);
    assert.deepEqual(again.extraPaths(1), ['/x']);
  } finally { again.close(); }
});

test('bridge config: projects give each role\'s own folder and permission mode', () => {
  const f = fixture();
  const projects = bridgeProjects(`[[projects]]\nname = "ju"\n[projects.agent]\ntype = "codex"\n[projects.agent.options]\nwork_dir = ${JSON.stringify(f.juDir)}\nmode = "plan"\n`);
  assert.deepEqual(projects, [{ name: 'ju', type: 'codex', mode: 'plan', workDir: f.juDir }]);
});

test('permission level: a role without a mode gets the bridge default, which requires approval', () => {
  const f = fixture();
  const defaults = JSON.parse(readFileSync(new URL('../../bridge/core/testdata/permission-defaults.json', import.meta.url), 'utf8'));
  for (const [agent, mode] of Object.entries(defaults)) assert.equal(defaultMode(agent), mode, agent);
  assert.equal(modeLevel('bypassPermissions'), 'full');
  assert.equal(modeLevel('acceptEdits'), 'edit');
  assert.equal(modeLevel('plan'), 'readonly');
  assert.equal(modeLevel('default'), 'ask');
  const access = accessOf([{ id: 'ju', name: '橘', cli: 'codex' }, { id: 'cc', name: '小克', cli: 'claude' }, { id: 'ext', name: 'Astr', external: true }], f.bridgeConfig);
  assert.equal(access.level, 'ask', 'the channel is as free as its freest member');
  assert.deepEqual(access.members, [
    { id: 'ju', name: '橘', mode: 'plan', level: 'readonly', source: 'config', switchable: false },
    { id: 'cc', name: '小克', mode: 'default', level: 'ask', source: 'default', switchable: false },
  ]);
  assert.equal(accessOf([{ id: 'new', name: '新', cli: 'gemini' }], join(f.root, 'missing.toml')).level, 'ask');
});

test('checkFolder: refuses a member\'s own folder and the bothouse data folder, allows their parents', () => {
  const f = fixture();
  const ctx = { members: [{ id: 'ju', name: '橘' }, { id: 'cc', name: '小克' }], bridgeConfig: f.bridgeConfig };
  assert.equal(checkFolder(f.proj + '/', ctx), f.proj);
  assert.throws(() => checkFolder('relative/x', ctx), /不是完整路径/);
  assert.throws(() => checkFolder(join(f.root, 'nope'), ctx), /不存在或打不开/);
  writeFileSync(join(f.root, 'file.txt'), 'x');
  assert.throws(() => checkFolder(join(f.root, 'file.txt'), ctx), /是文件，不是文件夹/);
  assert.throws(() => checkFolder(f.juDir, ctx), /这是成员 橘 自己的目录，里面放着它的人设和规则，不能当频道文件夹/);
  assert.throws(() => checkFolder(join(f.data, 'roles', 'cc'), ctx), /成员 小克 自己的目录/);
  assert.throws(() => checkFolder(join(f.data, 'roles', 'cc', 'notes'), ctx), /成员 小克 自己的目录/, 'inside a role folder too');
  assert.throws(() => checkFolder(f.data, ctx), /bothouse 自己的数据目录/);
  assert.equal(checkFolder(f.root, ctx), f.root, 'a parent of member folders is allowed');
});

test('settings API: main + extra folders, checks, sharing and permission level', async () => {
  const f = fixture();
  const hub = makeHub();
  const events = []; hub.subscribe(e => events.push(e));
  const route = (req, res, path) => roomSettingsRoute(req, res, path, { store: hub.store, hub, workspacePath: '/fallback', bridgeConfig: f.bridgeConfig });
  let r = await call(route, 'GET', '/collab/api/rooms/1/settings');
  assert.equal(r.status, 200);
  assert.equal(r.result.folder_set, false);
  assert.equal(r.result.workspace_path, '/fallback');
  assert.deepEqual(r.result.extra_paths, []);
  assert.deepEqual(r.result.shared_with, []);
  assert.equal(r.result.access.level, 'ask');

  r = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { workspace_path: f.juDir });
  assert.equal(r.status, 400);
  assert.match(r.result.error, /这是成员 橘 自己的目录/);
  assert.equal(hub.store.boundPath(1), undefined, 'nothing written');

  r = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { extra_paths: [f.docs] });
  assert.equal(r.status, 400);
  assert.match(r.result.error, /先选主文件夹/);

  r = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { workspace_path: f.proj, extra_paths: [f.docs, f.docs, f.proj] });
  assert.equal(r.status, 200);
  assert.equal(r.result.workspace_path, f.proj);
  assert.deepEqual(r.result.extra_paths, [f.docs], 'deduped, the main folder left out');
  assert.equal(r.result.folder_set, true);
  assert.equal(events.at(-1).type, 'room-settings');
  assert.deepEqual(events.at(-1).extra_paths, [f.docs]);

  r = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { extra_paths: [f.data] });
  assert.equal(r.status, 400, 'an extra folder is checked too');
  assert.deepEqual(hub.store.extraPaths(1), [f.docs]);

  // Another channel on the same folder: each one names the other.
  r = await call(route, 'PATCH', '/collab/api/rooms/2/settings', { workspace_path: f.proj });
  assert.deepEqual(r.result.shared_with, ['general']);
  assert.deepEqual(r.result.extra_paths, []);
  r = await call(route, 'GET', '/collab/api/rooms/1/settings');
  assert.deepEqual(r.result.shared_with, ['design']);
  assert.deepEqual(sharedWith(hub.store, 1, f.docs), [], 'design does not use docs');

  // A workspace shows its channel's folders.
  const ws = hub.store.createWorkspace(1);
  r = await call(route, 'GET', `/collab/api/rooms/${ws.id}/settings`);
  assert.equal(r.result.workspace_path, f.proj);
  assert.deepEqual(r.result.extra_paths, [f.docs]);
  assert.deepEqual(r.result.shared_with, ['design']);

  // null clears the main folder and its extras.
  r = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { workspace_path: null });
  assert.equal(r.status, 200);
  assert.equal(r.result.folder_set, false);
  assert.deepEqual(hub.store.extraPaths(1), []);
  hub.store.close();
});

test('a friend sees no folder fields of a room', () => {
  const room = guestRoom({ id: 1, name: 'general', workspace_path: '/a', extra_paths: ['/b'], folder_set: true, shared_with: ['x'], access: { level: 'full' }, lead_id: 'x' });
  assert.deepEqual(Object.keys(room).sort(), ['effective_lead_id', 'id', 'lead_id', 'name']);
});

test('frames: every message to a bot carries work_dir and add_dirs once the channel has a folder; none before', async () => {
  const hub = makeHub();
  hub.setMember({ id: 'ext', name: 'Astr', kind: 'bot', external: true, mentionId: 'astr' });
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  const ju = connect(gw, 'bot=ju&name=橘');
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: '在吗' });
  await tick();
  let frame = ju.of('message').at(-1);
  assert.equal('work_dir' in frame, false);
  assert.equal('add_dirs' in frame, false);

  hub.store.setWorkspacePath(1, '/proj', undefined);
  hub.store.setExtraPaths(1, ['/docs']);
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: '改一下' });
  await tick();
  frame = ju.of('message').at(-1);
  assert.equal(frame.work_dir, '/proj');
  assert.deepEqual(frame.add_dirs, ['/docs']);

  // A workspace room: the parent channel's folders.
  const ws = hub.store.createWorkspace(1);
  hub.post(ws.id, { authorKind: 'user', author: 'owner', name: '我', text: '工作区里' });
  await tick();
  frame = ju.of('message').at(-1);
  assert.equal(frame.chat_id.endsWith(String(ws.id)) || frame.chat_id.includes(String(ws.id)), true);
  assert.equal(frame.work_dir, '/proj');
  assert.deepEqual(frame.add_dirs, ['/docs']);

  // /new and a reminder carry them too.
  gw.renew(1);
  frame = ju.of('message').at(-1);
  assert.equal(frame.content, '/new');
  assert.equal(frame.work_dir, '/proj');
  const sys = hub.store.append(1, { authorKind: 'system', author: 'system', name: '系统', text: '提醒' }).message;
  assert.equal(gw.nudge('ju', sys), true);
  frame = ju.of('message').at(-1);
  assert.equal(frame.work_dir, '/proj');
  assert.deepEqual(frame.add_dirs, ['/docs']);

  // Main folder only: add_dirs is an empty list.
  hub.store.setExtraPaths(1, []);
  assert.deepEqual(folderFields(hub.store, 1), { work_dir: '/proj', add_dirs: [] });
  assert.deepEqual(folderFields(hub.store, 2), {});
  hub.store.close();
});

test('pick-folder: only a browser on this computer opens the dialog; cancel is not an error', async () => {
  const hub = makeHub();
  let opened = 0;
  const route = (req, res) => folderRoute(req, res, new URL(`http://x${req.url}`), { store: hub.store, pick: async () => { opened++; return { cancelled: true }; } });
  const at = (extra) => call((req, res) => { req.url = '/collab/api/pick-folder'; return route(req, res); }, 'POST', '', undefined, extra);
  let r = await at({ socket: { remoteAddress: '192.168.1.5' } });
  assert.equal(r.status, 403); assert.equal(r.result.code, 'not-local');
  r = await at({ [REMOTE_OWNER]: true });
  assert.equal(r.status, 403, 'a phone request replayed on loopback');
  r = await at({ headers: { 'x-forwarded-for': '1.2.3.4' } });
  assert.equal(r.status, 403);
  assert.equal(opened, 0);
  r = await at({ socket: { remoteAddress: '::ffff:127.0.0.1' } });
  assert.equal(r.status, 200); assert.deepEqual(r.result, { cancelled: true });
  assert.equal(opened, 1);
  hub.store.close();
});

test('pickFolder: macOS dialog path, cancel, a second dialog at once', async () => {
  const got = await pickFolder({ platform: 'darwin', run: async (file, args) => { assert.equal(file, 'osascript'); assert.match(args.join(' '), /choose folder/); return { code: 0, stdout: '/Users/me/proj/\n' }; } });
  assert.deepEqual(got, { path: '/Users/me/proj' });
  assert.deepEqual(await pickFolder({ platform: 'darwin', run: async () => ({ code: 1, stdout: '', stderr: 'User canceled. (-128)' }) }), { cancelled: true });
  assert.deepEqual(await pickFolder({ platform: 'win32', run: async (file) => { assert.equal(file, 'powershell.exe'); return { code: 0, stdout: 'C:\\Work\\proj\r\n' }; } }), { path: 'C:\\Work\\proj' });
  let release;
  const first = pickFolder({ platform: 'darwin', run: () => new Promise(r => { release = r; }) });
  await assert.rejects(pickFolder({ platform: 'darwin', run: async () => ({ code: 0, stdout: '/x' }) }), /已经开着/);
  release({ code: 1, stdout: '' });
  assert.deepEqual(await first, { cancelled: true });
});

test('folders list and recent folders: folders only, with the parent', async () => {
  const f = fixture();
  writeFileSync(join(f.root, 'note.txt'), 'x');
  mkdirSync(join(f.root, '.hidden'));
  const list = listFolder(f.root);
  assert.equal(list.path, f.root);
  assert.equal(typeof list.parent, 'string');
  assert.deepEqual(list.dirs.map(d => d.name), ['bothouse', 'docs', 'ju-home', 'proj']);
  assert.equal(listFolder('/').parent, null);
  assert.throws(() => listFolder('rel'), /不是完整路径/);

  const hub = makeHub();
  hub.store.setWorkspacePath(1, f.proj, undefined);
  hub.store.setExtraPaths(1, [f.docs, join(f.root, 'gone')]);
  hub.store.setWorkspacePath(2, f.proj, undefined);
  assert.deepEqual(recentFolders(hub.store.boundFolders()), [
    { path: f.proj, name: 'proj', rooms: ['general', 'design'] },
    { path: f.docs, name: 'docs', rooms: ['general'] },
  ]);
  const route = (req, res, path) => folderRoute(req, res, new URL(`http://x${path}`), { store: hub.store });
  let r = await call(route, 'GET', '/collab/api/folders/recent');
  assert.equal(r.result.folders.length, 2);
  r = await call(route, 'GET', `/collab/api/folders?path=${encodeURIComponent(f.root)}`);
  assert.equal(r.status, 200); assert.equal(r.result.dirs.length, 4);
  r = await call(route, 'GET', `/collab/api/folders?path=${encodeURIComponent(join(f.root, 'nope'))}`);
  assert.equal(r.status, 400);
  hub.store.close();
});

const TABLE = new Map([['ju', { own: { mode: 'plan', level: 'readonly', fence: 'full' }, levels: {
  readonly: { mode: 'plan', level: 'readonly', fence: 'full' }, ask: { mode: 'default', level: 'ask', fence: 'full' },
  edit: { mode: 'acceptEdits', level: 'edit', fence: 'half' }, full: { mode: 'bypassPermissions', level: 'full' } } }]]);

test('access choices: stored per channel, a workspace follows its channel, a member pick wins', () => {
  const hub = makeHub();
  const st = hub.store;
  st.setChannelAccess(1, 'ask');
  st.setMemberAccess(1, 'ju', 'edit');
  const ws = st.createWorkspace(1);
  const c = st.accessChoices(ws.id);
  assert.equal(c.channel, 'ask');
  assert.equal(c.members.get('ju'), 'edit');
  st.setMemberAccess(1, 'ju', null);
  assert.equal(st.accessChoices(1).members.has('ju'), false);
  st.setChannelAccess(1, null);
  assert.equal(st.accessChoices(1).channel, 'readonly');
  st.close();
});

test('accessOf with a bridge table: pick, channel level and fence', () => {
  const f = fixture();
  const members = [{ id: 'ju', name: '橘', cli: 'codex' }];
  let a = accessOf(members, f.bridgeConfig, { table: TABLE, choices: { channel: 'edit', members: new Map() } });
  assert.equal(a.level, 'edit'); assert.equal(a.choice, 'edit'); assert.equal(a.fence, 'half');
  assert.equal(a.members[0].source, 'channel'); assert.equal(a.members[0].switchable, true);
  a = accessOf(members, f.bridgeConfig, { table: TABLE, choices: { channel: 'edit', members: new Map([['ju', 'ask']]) } });
  assert.equal(a.members[0].level, 'ask'); assert.equal(a.members[0].source, 'member'); assert.equal(a.choice, null);
  a = accessOf(members, f.bridgeConfig, { table: TABLE, choices: { channel: 'full', members: new Map() } });
  assert.equal(a.level, 'full'); assert.equal(a.fence, undefined);
  a = accessOf(members, f.bridgeConfig, { table: undefined, choices: { channel: 'full', members: new Map() } });
  assert.equal(a.members[0].level, 'readonly', 'no table: the member keeps its own level');
  assert.equal(a.members[0].switchable, false);
});

test('PUT access: channel level, member level, validation and the room-settings event', async () => {
  const f = fixture();
  const hub = makeHub();
  const events = []; hub.subscribe(e => events.push(e));
  const bridge = { accessTable: TABLE, accessAt: Date.now(), touchAccess() {}, refreshAccess: async () => {} };
  const route = (req, res, path) => roomSettingsRoute(req, res, path, { store: hub.store, hub, workspacePath: '/x', bridgeConfig: f.bridgeConfig, bridge });
  let r = await call(route, 'PUT', '/collab/api/rooms/1/access', { level: 'ask' });
  assert.equal(r.status, 200); assert.equal(r.result.access.choice, 'ask');
  assert.equal(events.at(-1).type, 'room-settings');
  r = await call(route, 'PUT', '/collab/api/rooms/1/access', { member: 'ju', level: 'edit' });
  assert.equal(r.result.access.members.find(m => m.id === 'ju').level, 'edit');
  r = await call(route, 'PUT', '/collab/api/rooms/1/access', { member: 'ju', level: null });
  assert.equal(r.result.access.members.find(m => m.id === 'ju').level, 'ask');
  r = await call(route, 'PUT', '/collab/api/rooms/1/access', { level: 'bogus' });
  assert.equal(r.status, 400);
  r = await call(route, 'PUT', '/collab/api/rooms/1/access', { member: 'nobody', level: 'ask' });
  assert.equal(r.status, 400);
  r = await call(route, 'PUT', '/collab/api/rooms/9/access', { level: 'ask' });
  assert.equal(r.status, 404);
  hub.store.close();
});

test('frames carry the default read-only level or the channel and member choices', async () => {
  const hub = makeHub();
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  const ju = connect(gw, 'bot=ju&name=橘');
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: 'a' });
  await tick();
  assert.equal(ju.of('message').at(-1).access, 'readonly', 'no pick uses read-only');
  hub.store.setChannelAccess(1, 'ask');
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: 'b' });
  await tick();
  assert.equal(ju.of('message').at(-1).access, 'ask');
  hub.store.setMemberAccess(1, 'ju', 'edit');
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: 'c' });
  await tick();
  assert.equal(ju.of('message').at(-1).access, 'edit', 'the member pick wins');
  gw.access = { table: () => new Map() };
  hub.post(1, { authorKind: 'user', author: 'owner', name: '我', text: 'd' });
  await tick();
  assert.equal('access' in ju.of('message').at(-1), false, 'a bridge without the level table gets no field');
  hub.store.close();
});

test('permission card: allow_channel switches the channel to full access and answers the bridge allow_all', async () => {
  const hub = makeHub();
  hub.store.setWorkspacePath(1, '/project');
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  gw.access = { table: () => TABLE };
  const changed = []; gw.onAccessChanged = r => changed.push(r);
  const bot = connect(gw, 'bot=ju&name=橘');
  hub.store.setChannelAccess(1, 'ask');
  bot.frame({ type: 'buttons', session_key: 'cloud_web:room-1', reply_ctx: 'room-1', content: '权限请求 run', buttons: [[{ Text: '允许', Data: 'perm:allow' }, { Text: '拒绝', Data: 'perm:deny' }], [{ Text: '允许所有', Data: 'perm:allow_all' }]] });
  await tick();
  const msg = hub.store.page(1).at(-1);
  assert.deepEqual(JSON.parse(msg.card).actions.map(a => a.decision), ['allow', 'deny', 'allow_all', 'allow_channel']);
  const out = gw.decidePermission(msg.id, 'allow_channel');
  assert.equal(JSON.parse(out.card).state, 'allowed_channel');
  assert.equal(hub.store.accessChoices(1).channel, 'full');
  assert.deepEqual(changed, [1]);
  assert.deepEqual(bot.of('card_action').map(a => a.action), ['perm:allow_all']);
  hub.store.close();
});

test('#2841: parseAccessTable reads the projects list the bridge api unwraps from {ok,data:{projects}}', () => {
  const answer = { ok: true, data: { projects: [{ project: 'cc', own: { mode: 'default', level: 'ask', fence: 'full' }, levels: { full: { mode: 'bypassPermissions', level: 'full', fence: 'off' } } }, { project: 'ds', own: { mode: 'yolo', level: 'full', fence: 'off' } }] } };
  const table = parseAccessTable(answer.data);
  assert.deepEqual([...table.keys()], ['cc', 'ds']);
  assert.ok(table.get('cc').levels);
  assert.equal(table.get('ds').levels, undefined);
  assert.equal(parseAccessTable(answer), undefined);
  assert.equal(parseAccessTable(undefined), undefined);
});

test('unbound channels use least access in settings and outgoing tool requests', async () => {
  const f = fixture();
  const hub = makeHub();
  try {
    const levels = { readonly: { mode: 'plan', level: 'readonly', fence: 'half' }, full: { mode: 'bypassPermissions', level: 'full' } };
    const table = new Map([['cc', { own: levels.full, levels }]]);
    const gateway = new CloudWebGateway(hub, quiet, { token: 'test' });
    gateway.access = { table: () => table };
    assert.equal(hub.store.accessChoice(1, 'cc'), 'readonly');
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'readonly' });
    const route = (req, res, path) => roomSettingsRoute(req, res, path, { store: hub.store, hub, workspacePath: '/fallback', bridgeConfig: f.bridgeConfig, bridge: { accessTable: table, accessAt: 1, touchAccess() {} } });
    const view = await call(route, 'GET', '/collab/api/rooms/1/settings');
    assert.equal(view.result.access.members.find(m => m.id === 'cc').level, 'readonly');
    const full = await call(route, 'PUT', '/collab/api/rooms/1/access', { level: 'full' });
    assert.equal(full.status, 400);
    hub.store.setWorkspacePath(1, f.proj);
    const allowed = await call(route, 'PUT', '/collab/api/rooms/1/access', { level: 'full' });
    assert.equal(allowed.status, 200);
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'full' });
    const cleared = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { workspace_path: null });
    assert.equal(cleared.status, 200);
    assert.equal(cleared.result.folder_set, false);
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'readonly' });
    // Re-binding a new folder must not silently restore full access from before clearing.
    const rebound = await call(route, 'PATCH', '/collab/api/rooms/1/settings', { workspace_path: f.docs });
    assert.equal(rebound.status, 200);
    assert.equal(rebound.result.access.choice, 'readonly');
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'readonly' });
    // Member-level full access is cleared too when the main folder is removed.
    hub.store.setChannelAccess(1, 'ask');
    hub.store.setMemberAccess(1, 'cc', 'full');
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'full' });
    hub.store.setWorkspacePath(1, null);
    hub.store.setWorkspacePath(1, f.proj);
    assert.equal(hub.store.accessChoices(1).channel, 'ask');
    assert.equal(hub.store.accessChoices(1).members.has('cc'), false);
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'ask' });
  } finally { hub.store.close(); }
});

test('binding an unbound channel clears stale legacy full access rows', async () => {
  const f = fixture();
  const hub = makeHub();
  try {
    const levels = { readonly: { mode: 'plan', level: 'readonly', fence: 'half' }, ask: { mode: 'default', level: 'ask', fence: 'half' }, full: { mode: 'bypassPermissions', level: 'full' } };
    const table = new Map([['cc', { own: levels.readonly, levels }], ['ju', { own: levels.readonly, levels }]]);
    const gateway = new CloudWebGateway(hub, quiet, { token: 'test' });
    gateway.access = { table: () => table };
    // Simulate a legacy DB where an unbound channel still holds channel-level full access.
    hub.store.setChannelAccess(1, 'full');
    assert.equal(hub.store.boundPath(1), undefined);
    assert.equal(hub.store.accessChoices(1).channel, 'readonly');
    hub.store.setWorkspacePath(1, f.proj, '/fallback');
    assert.equal(hub.store.accessChoices(1).channel, 'readonly');
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'readonly' });

    // Simulate stale member-level full access beside a channel-level ask on an unbound channel.
    hub.store.setChannelAccess(2, 'ask');
    hub.store.setMemberAccess(2, 'cc', 'full');
    assert.equal(hub.store.boundPath(2), undefined);
    hub.store.setWorkspacePath(2, f.docs, '/fallback');
    assert.equal(hub.store.accessChoices(2).channel, 'ask');
    assert.equal(hub.store.accessChoices(2).members.has('cc'), false);
    assert.deepEqual(gateway.accessOf(2, 'cc'), { access: 'ask' });

    // Rebinding an already-bound channel preserves a freshly granted full level.
    hub.store.setChannelAccess(1, 'full');
    hub.store.setWorkspacePath(1, f.docs, '/fallback');
    assert.equal(hub.store.accessChoices(1).channel, 'full');
    assert.deepEqual(gateway.accessOf(1, 'cc'), { access: 'full' });
  } finally { hub.store.close(); }
});

test('permission cards cannot grant channel-wide full access without a folder', async () => {
  const hub = makeHub();
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  gw.access = { table: () => TABLE };
  const bot = connect(gw, 'bot=ju&name=Agent');
  const prompt = () => bot.frame({ type: 'buttons', session_key: 'cloud_web:room-1', reply_ctx: 'room-1', content: 'Permission', buttons: [[{ Text: 'Allow all', Data: 'perm:allow_all' }]] });
  try {
    prompt();
    await tick();
    let msg = hub.store.page(1).at(-1);
    assert.equal(JSON.parse(msg.card).actions.some(a => a.decision === 'allow_channel'), false);
    assert.throws(() => gw.decidePermission(msg.id, 'allow_channel'));
    hub.store.setWorkspacePath(1, '/project');
    prompt();
    await tick();
    msg = hub.store.page(1).at(-1);
    hub.store.setWorkspacePath(1, null);
    assert.throws(() => gw.decidePermission(msg.id, 'allow_channel'), /选择频道文件夹/);
    assert.equal(JSON.parse(hub.store.message(msg.id).card).state, 'pending');
    assert.equal(bot.of('card_action').length, 0);
  } finally { hub.store.close(); }
});

test('permission cards gate allow_channel on bridge access levels.full', async () => {
  const hub = makeHub();
  hub.store.setWorkspacePath(1, '/project');
  hub.store.setChannelAccess(1, 'ask');
  let table;
  let touches = 0;
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  gw.access = { table: () => table, touch: () => { touches++; } };
  const changed = []; gw.onAccessChanged = r => changed.push(r);
  const bot = connect(gw, 'bot=ag&name=AG');
  const prompt = () => bot.frame({ type: 'buttons', session_key: 'cloud_web:room-1', reply_ctx: 'room-1', content: 'Permission', buttons: [[{ Text: 'Allow', Data: 'perm:allow' }, { Text: 'Deny', Data: 'perm:deny' }], [{ Text: 'Allow all', Data: 'perm:allow_all' }]] });
  const assertBlocked = async (label, nextTable) => {
    table = nextTable;
    hub.store.setChannelAccess(1, 'ask');
    prompt();
    await tick();
    const msg = hub.store.page(1).at(-1);
    assert.equal(JSON.parse(msg.card).actions.some(a => a.decision === 'allow_channel'), false, label);
    assert.throws(() => gw.decidePermission(msg.id, 'allow_channel'), label);
    assert.equal(hub.store.accessChoices(1).channel, 'ask', `${label}: channel access unchanged`);
    assert.equal(JSON.parse(hub.store.message(msg.id).card).state, 'pending', `${label}: card stays pending`);
    assert.equal(bot.of('card_action').length, 0, `${label}: no card_action sent`);
  };
  try {
    await assertBlocked('unknown access table', undefined);
    await assertBlocked('member absent from table', new Map());
    await assertBlocked('non-switchable member without levels', new Map([['ag', { own: { mode: 'default', level: 'ask', fence: 'full' } }]]));
    await assertBlocked('member with levels missing full', new Map([['ag', { own: { mode: 'default', level: 'ask', fence: 'full' }, levels: { ask: { mode: 'default', level: 'ask', fence: 'full' }, readonly: { mode: 'read-only', level: 'readonly', fence: 'full' } } }]]));
    assert.ok(touches > 0, 'permission button frame refreshes access table');

    // Switchable member with levels.full gets allow_channel, unless revoked before click.
    table = new Map([['ag', { own: { mode: 'default', level: 'ask', fence: 'full' }, levels: { full: { mode: 'bypassPermissions', level: 'full', fence: 'off' } } }]]);
    prompt();
    await tick();
    const msg = hub.store.page(1).at(-1);
    assert.equal(JSON.parse(msg.card).actions.some(a => a.decision === 'allow_channel'), true);
    table = new Map([['ag', { own: { mode: 'default', level: 'ask', fence: 'full' } }]]);
    assert.throws(() => gw.decidePermission(msg.id, 'allow_channel'), /不支持按频道切换权限/);
    assert.equal(hub.store.accessChoices(1).channel, 'ask');
    assert.equal(JSON.parse(hub.store.message(msg.id).card).state, 'pending');
    assert.equal(bot.of('card_action').length, 0);

    // Still switchable at decision time -> persists full and answers allow_all.
    table = new Map([['ag', { own: { mode: 'default', level: 'ask', fence: 'full' }, levels: { full: { mode: 'bypassPermissions', level: 'full', fence: 'off' } } }]]);
    const out = gw.decidePermission(msg.id, 'allow_channel');
    assert.equal(JSON.parse(out.card).state, 'allowed_channel');
    assert.equal(hub.store.accessChoices(1).channel, 'full');
    assert.deepEqual(changed, [1]);
    assert.deepEqual(bot.of('card_action').map(a => a.action), ['perm:allow_all']);
  } finally { hub.store.close(); }
});
