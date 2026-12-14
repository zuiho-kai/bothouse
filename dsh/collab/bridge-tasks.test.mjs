// #2404: the channels page's board is the bridge's team task board, read through GET /team/board.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { spawn } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { EventEmitter } from 'node:events';
import { boardTime, chatTasks, isBoardMessage } from './bridge-tasks.mjs';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { CloudWebGateway } from './cloudweb.mjs';

const NOW = new Date(2026, 11, 5, 12, 0);
const members = [{ id: 'longniang', name: '龙娘' }, { id: 'jingyu', name: '鲸鱼娘' }, { id: 'maomao', name: '橘' }];
// Channel 3 has workspace 7; channel 4 is another channel.
const chatOf = id => ({ 3: 3, 7: 3, 4: 4 })[id];

test('#2404 board times: MM-DD HH:MM is this year, a future date is last year', () => {
  assert.equal(boardTime('12-05 09:30', NOW), new Date(2026, 11, 5, 9, 30).getTime() / 1000);
  assert.equal(boardTime('12-06 09:30', NOW), new Date(2025, 11, 6, 9, 30).getTime() / 1000);
  assert.equal(boardTime('2026-01-02 03:04', NOW), new Date(2026, 0, 2, 3, 4).getTime() / 1000);
  assert.equal(boardTime('', NOW), null);
  assert.equal(boardTime(undefined, NOW), null);
});

test('board times preserve moments recorded in RFC 3339', () => {
  const pausedAt = Date.UTC(2026, 11, 5, 3, 0, 37) / 1000;
  assert.equal(boardTime('2026-12-05T03:00:37.192089+00:00', NOW), pausedAt);
  assert.equal(boardTime('2026-12-05T03:00:37Z', NOW), pausedAt);
  assert.equal(boardTime('2026-12-05T11:00:37+08:00', NOW), pausedAt);
});

test('chatTasks uses the recorded pause time for a parked item without a start time', () => {
  const [task] = chatTasks([
    { id: 1, state: 'paused', chats: ['cloud_web:room-3'], paused_at: '2026-12-05T03:00:37.192089+00:00' },
  ], { chatId: 3, chatOf, members }, NOW);
  const pausedAt = Date.UTC(2026, 11, 5, 3, 0, 37) / 1000;
  assert.equal(task.paused_at, pausedAt);
  assert.equal(task.created_at, pausedAt);
  assert.equal(task.updated_at, pausedAt);
});

test('#2404 chatTasks keeps this channel and its workspaces, maps states and members', () => {
  const items = [
    { id: 1, name: '登录', what: '修登录', state: 'running', who: '龙娘', dispatcher: 'maomao', chats: ['cloud_web:room-3'], at: '12-05 10:00', status: '在做：Bash cd /tmp', next_ts: 1800000000 },
    { id: 2, name: '定方案', state: 'waiting', who: 'jingyu', chats: ['cloud_web:room-7', 'cloud_web:room-3'], at: '12-05 10:00', note: '等你定', status: '两版选一版' },
    { id: 3, name: '挂起的', state: 'paused', who: '龙娘', chats: ['cloud_web:room-3'], at: '12-05 08:00', paused_at: '12-05 11:00' },
    { id: 4, name: '卡住', state: 'stuck', who: '龙娘', chats: ['cloud_web:room-3'] },
    { id: 5, name: '交回待看', state: 'review', who: '龙娘', chats: ['cloud_web:room-3'], returned_at: 1790000000 },
    { id: 6, name: '做完', state: 'done', who: '龙娘', chats: ['cloud_web:room-3'], done_at: '12-05 11:30' },
    { id: 7, name: '别的频道', state: 'running', who: '龙娘', chats: ['cloud_web:room-4'] },
    { id: 8, name: 'discord 的', state: 'running', who: '龙娘', chats: ['discord:123'] },
    { id: 9, name: '没在 DSH 的人', state: 'running', who: 'grok娘', chats: ['cloud_web:room-3'] },
  ];
  const tasks = chatTasks(items, { chatId: 3, chatOf, members }, NOW);
  const by = Object.fromEntries(tasks.map(t => [t.id, t]));
  assert.deepEqual(tasks.map(t => t.id), [9, 6, 5, 4, 3, 2, 1], 'newest id first, other chats left out');
  assert.equal(by[1].status, 'accepted');
  assert.equal(by[1].owner, 'longniang');
  assert.equal(by[1].owner_name, '龙娘');
  assert.equal(by[1].created_by, 'maomao');
  assert.equal(by[1].title, '登录');
  assert.equal(by[1].next_check_at, 1800000000);
  assert.equal(by[1].paused_at, null);
  assert.equal(by[2].room_id, 7, 'a workspace item belongs to its workspace');
  assert.equal(by[2].status, 'asked');
  assert.equal(by[2].owner, 'jingyu');
  assert.equal(by[2].note, '等你定');
  assert.equal(by[2].progress, '两版选一版');
  assert.equal(by[1].progress, null, 'a tool step the bridge filled in is not progress a person can read');
  assert.equal(by[3].status, 'accepted');
  assert.equal(by[3].paused_at, new Date(2026, 11, 5, 11, 0).getTime() / 1000, 'parked work keeps its pause time');
  assert.equal(by[4].status, 'failed');
  assert.equal(by[5].status, 'returned');
  assert.equal(by[5].returned_at, 1790000000);
  assert.equal(by[6].status, 'done');
  assert.equal(by[6].updated_at, new Date(2026, 11, 5, 11, 30).getTime() / 1000);
  assert.equal(by[9].owner, 'grok娘', 'a board name with no DSH member stays as written');
  // An item with no `at` (team_task_board.go:37 is optional) never starts at epoch 0 (「用时 499020 小时」).
  assert.equal(by[5].created_at, 1790000000, 'no at: the earliest known time stands in');
  assert.equal(by[6].created_at, new Date(2026, 11, 5, 11, 30).getTime() / 1000);
  assert.equal(by[4].created_at, NOW.getTime() / 1000, 'nothing known: now');
  assert.deepEqual(chatTasks(undefined, { chatId: 3, chatOf, members }, NOW), [], 'bridge down: empty board');
});

test('#2404 board message keys', () => {
  assert.equal(isBoardMessage('preview:maomao:teamboard-cloud_web:room-3-1700'), true);
  assert.equal(isBoardMessage('preview:maomao:abc'), false);
  assert.equal(isBoardMessage(null), false);
});

async function until(f, ms = 20000) { // 抄 standalone.test.mjs until()
  for (const end = Date.now() + ms; Date.now() < end; await new Promise(r => setTimeout(r, 100))) { // 同上，100ms 一查
    const v = await f();
    if (v) return v;
  }
  throw Error('timed out');
}

test('#2404 GET /collab/api/rooms/:id/tasks forwards the bridge board with its token', { skip: process.platform === 'win32' && 'sh stand-ins' }, async () => {
  const seen = [];
  let chat = 0;
  const bridge = createServer((req, res) => {
    seen.push({ url: req.url, auth: req.headers.authorization });
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ ok: true, data: { team: true, items: [
      { id: 11, name: '板上的活', state: 'running', who: 'x', chats: [`cloud_web:room-${chat}`] },
      { id: 12, name: '别处', state: 'running', who: 'x', chats: ['discord:1'] },
    ] } }));
  });
  await new Promise(r => bridge.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'bridge-tasks-'));
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  symlinkSync(process.execPath, join(bin, 'node'));
  writeFileSync(join(bin, 'bothouse'), `#!/bin/sh\nif [ "$3" = setup ]; then cat > /dev/null; echo '{"saved":true}'; fi\n`);
  chmodSync(join(bin, 'bothouse'), 0o755); // 抄 standalone.test.mjs 的可执行位
  const config = join(dir, 'config.toml');
  writeFileSync(config, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${bridge.address().port}\ntoken = "t0k"\n`);
  const data = join(dir, 'data');
  const child = spawn(process.execPath, [new URL('./standalone.mjs', import.meta.url).pathname, '--data', data, '--port', '0'],
    { env: { HOME: join(dir, 'home'), PATH: `${bin}:/usr/bin:/bin`, BOTHOUSE_CONFIG: config }, stdio: 'ignore' });
  try {
    const state = await until(() => existsSync(join(data, 'standalone.json')) && JSON.parse(readFileSync(join(data, 'standalone.json'), 'utf8')));
    const at = p => `http://127.0.0.1:${state.port}${p}`;
    // #3257: browsers come through the panel proxy; the test calls as the local owner.
    const owner = { headers: { 'x-collab-local': JSON.parse(readFileSync(join(data, 'collab.owner.json'), 'utf8')).local.token } };
    const rooms = (await (await fetch(at('/collab/api/state'), owner)).json()).rooms;
    const room = rooms.find(r => r.kind !== 'workspace');
    assert.ok(room, 'standalone has a chat channel');
    chat = room.id;
    const res = await fetch(at(`/collab/api/rooms/${room.id}/tasks`), owner);
    assert.equal(res.status, 200);
    const body = await res.json();
    assert.equal(body.chat_id, room.id);
    assert.deepEqual(body.tasks.map(t => t.id), [11]);
    const read = seen.find(s => s.url === '/api/v1/team/board?done=1');
    assert.ok(read, 'read the board with today\'s done items');
    assert.equal(read.auth, 'Bearer t0k', 'signed with the management token');
    assert.equal((await fetch(at('/collab/api/rooms/99999/tasks'), owner)).status, 404);
    assert.equal((await fetch(at(`/collab/api/rooms/${room.id}/tasks`), { headers: { origin: 'https://evil.example' } })).status, 401);
  } finally {
    const exited = new Promise(r => child.once('exit', r));
    child.kill('SIGTERM');
    await Promise.race([exited, new Promise(r => setTimeout(r, 5000))]); // 抄 standalone.test.mjs 的 5 秒退出等待
    bridge.close();
  }
});

// 抄 collab.test.mjs 的 FakeWs / connect / makeHub。
class FakeWs extends EventEmitter {
  constructor() { super(); this.sent = []; }
  send(s) { this.sent.push(JSON.parse(s)); }
  close() { this.emit('close'); }
  frame(obj) { this.emit('message', Buffer.from(JSON.stringify(obj)), false); }
  of(type) { return this.sent.filter(f => f.type === type); }
}
const quiet = { info() {}, warn() {}, error() {}, debug() {} };

test('#2404 the bridge posting or editing its board message tells pages to re-read the board', () => {
  const store = new Store(':memory:');
  store.ensureRoom(1, 'general');
  const hub = new Hub(store, quiet);
  hub.setMember({ id: 'owner', name: '我', kind: 'human', online: true });
  const gw = new CloudWebGateway(hub, { token: 't', logger: quiet });
  const ju = new FakeWs();
  gw.accept(ju, new URL('http://x/cloud-web/ws?bot=ju&name=橘'));
  ju.frame({ type: 'register', platform: 'cloud_web', client: 'cc-connect', project: 'p', transport: 'ws' });
  const events = [];
  hub.subscribe(e => events.push(e));
  ju.frame({ type: 'preview_start', ref_id: 'teamboard-cloud_web:room-1-1', reply_ctx: 'room-1', content: '任务板' });
  assert.deepEqual(events.filter(e => e.type === 'board'), [{ type: 'board', room_id: 1 }]);
  const handle = ju.of('preview_ack').at(-1).preview_handle;
  ju.frame({ type: 'update_message', preview_handle: handle, content: '任务板 2' });
  assert.equal(events.filter(e => e.type === 'board').length, 2, 'an edit of the board message also tells');
  ju.frame({ type: 'preview_start', ref_id: 'r9', reply_ctx: 'room-1', content: '普通预览' });
  ju.frame({ type: 'update_message', preview_handle: ju.of('preview_ack').at(-1).preview_handle, content: '普通预览 2' });
  assert.equal(events.filter(e => e.type === 'board').length, 2, 'other previews do not');
  // #3253: the board message is removed when every item left it (accepted, handed back, archived); pages have
  // to hear about that too, or the finished row stays on the board until they are reloaded.
  ju.frame({ type: 'delete_message', preview_handle: handle });
  assert.equal(events.filter(e => e.type === 'board').length, 3, 'removing the board message also tells');
  assert.equal(store.message(Number(handle)), undefined, 'the board message is gone');
  ju.frame({ type: 'delete_message', preview_handle: String(ju.of('preview_ack').at(-1).preview_handle) });
  assert.equal(events.filter(e => e.type === 'board').length, 3, 'removing another preview does not');
});
