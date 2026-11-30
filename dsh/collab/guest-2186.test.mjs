// #2186 审稿 P0-1/P0-4：朋友设备只拿白名单里的接口；事件流不带私聊和频道设置。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { guestEvent, guestMay } from './plugin.mjs';
import { PairHost, inviteId } from './pairing.mjs';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const isDm = id => id === 9;

test('a friend reads and posts in channels, edits or withdraws messages, and nothing else', () => {
  const yes = [['GET', '/collab'], ['GET', '/collab/api/state'], ['GET', '/collab/api/events'], ['GET', '/collab/api/rooms/1/messages'],
    ['POST', '/collab/api/rooms/1/messages'], ['GET', '/collab/api/rooms/1/mode'], ['PATCH', '/collab/api/messages/5'], ['DELETE', '/collab/api/messages/5'],
    ['POST', '/collab/api/attachments'], ['GET', '/collab/api/attachments/0b0e7c1e-1111-4222-8333-444455556666'], ['GET', '/collab/avatars/dsh.png'],
    ['GET', '/collab/avatars/uploads/a-b.png']];
  for (const [m, p] of yes) assert.equal(guestMay(m, p, isDm), true, `${m} ${p}`);
  const no = [['GET', '/collab/panel'], ['GET', '/collab/panel/api/config'], ['POST', '/collab/panel/api/restart'], ['GET', '/collab/wiki-galaxy'],
    ['GET', '/collab/desk'], ['GET', '/collab/devices'], ['POST', '/collab/api/pair/invite'], ['POST', '/collab/api/pair/joins/' + 'a'.repeat(32)],
    ['PATCH', '/collab/api/rooms/1/settings'], ['POST', '/collab/api/rooms/1/renew'], ['PATCH', '/collab/api/rooms/1/mode'], ['PATCH', '/collab/api/lead'],
    ['POST', '/collab/api/dms'], ['GET', '/collab/api/rooms/9/messages'], ['POST', '/collab/api/rooms/9/messages'], ['POST', '/collab/api/messages/5/permission'],
    ['POST', '/collab/api/messages/5/retry'], ['POST', '/collab/api/members'], ['PATCH', '/collab/api/members/x'], ['POST', '/collab/api/members/x/credential'],
    ['POST', '/collab/api/rooms'], ['DELETE', '/collab/api/rooms/1'], ['GET', '/collab/api/clis'], ['GET', '/collab/api/panel/members'], ['GET', '/collab/api/personas']];
  for (const [m, p] of no) assert.equal(guestMay(m, p, isDm), false, `${m} ${p}`);
});

test('a friend\'s event stream drops private chats, settings and join requests', () => {
  const shown = guestEvent(isDm);
  assert.equal(shown({ type: 'message', message: { room_id: 9 } }), undefined);
  assert.equal(shown({ type: 'thinking', room_id: 9 }), undefined);
  assert.equal(shown({ type: 'room-settings', room_id: 1 }), undefined);
  assert.equal(shown({ type: 'joins', joins: [] }), undefined);
  assert.deepEqual(shown({ type: 'message', message: { room_id: 1 } }), { type: 'message', message: { room_id: 1 } });
  assert.deepEqual(shown({ type: 'rooms', rooms: [{ id: 1 }, { id: 9 }] }).rooms.map(r => r.id), [1]);
});

// #2186 二审 P1-3：事件流只放白名单类型；工作区（hidden）整间不给；房间不带本机路径，成员不带人设、登录命令和在干的活。
test('a friend\'s event stream is a whitelist: no task board, no workspace, no path, no persona', () => {
  const hidden = id => id === 9 || id === 7; // 9 = a private chat, 7 = a workspace
  const shown = guestEvent(hidden);
  assert.equal(shown({ type: 'task', task: { id: 1, title: 'secret' } }), undefined);
  assert.equal(shown({ type: 'queue', room_id: 1 }), undefined);
  assert.equal(shown({ type: 'lead', lead_id: 'x' }), undefined);
  assert.equal(shown({ type: 'some-later-type' }), undefined);
  assert.equal(shown({ type: 'message', message: { room_id: 7 } }), undefined);
  assert.equal(shown({ type: 'deleted', id: 3, room_id: 7 }), undefined);
  const rooms = shown({ type: 'rooms', rooms: [{ id: 1, name: 'a', kind: 'chat', workspace_path: '/Users/me/x', lead_id: 'claude', effective_lead_id: 'claude' }, { id: 7, kind: 'workspace' }] }).rooms;
  assert.deepEqual(rooms, [{ id: 1, name: 'a', kind: 'chat', lead_id: null, effective_lead_id: null }]);
  const members = shown({ type: 'members', members: [{ id: 'c', name: 'Claude', kind: 'dsh', online: true, persona: 'p', login: 'claude login', cli: 'claude', doing: 'x', model: 'm' }] }).members;
  assert.deepEqual(members, [{ id: 'c', name: 'Claude', kind: 'dsh', online: true }]);
  assert.deepEqual(shown({ type: 'guests', guests: [{ id: 'guest-1' }] }), { type: 'guests', guests: [{ id: 'guest-1' }] });
});

// #2186 二审 P2-2：朋友被放进来、上线、下线、被踢，都通知一次，成员栏当场变。
test('pair host tells when a friend is let in, comes online, goes offline or is removed', async () => {
  const host = new PairHost({ file: join(mkdtempSync(join(tmpdir(), 'g2186-')), 'd.json') });
  let n = 0;
  host.onChange = () => { n += 1; };
  const { secret } = host.newInvite();
  const device = host.admit(inviteId(secret), { token_hash: 'a'.repeat(64), name: 'f' });
  assert.equal(n, 1, 'let in');
  const before = n;
  const listeners = [];
  const res = { on: (ev, fn) => { if (ev === 'close') listeners.push(fn); }, destroy: () => listeners.forEach(f => f()) };
  host.hold(device.id, res);
  assert.equal(n, before + 1, 'online');
  listeners.forEach(f => f());
  assert.equal(n, before + 2, 'offline');
  host.drop(device.id);
  assert.equal(n, before + 3, 'removed');
});

// #2186 二审 P1-3③：hidden（私聊 / 工作区）也挡在路由这一层，历史、发消息、派活方式都不能走。
test('a friend cannot read, post or change settings in a hidden workspace room', () => {
  const hidden = id => id === 9 || id === 7;
  for (const [m, p] of [['GET', '/collab/api/rooms/7/messages'], ['POST', '/collab/api/rooms/7/messages'], ['GET', '/collab/api/rooms/7/mode']]) {
    assert.equal(guestMay(m, p, hidden), false, `${m} ${p}`);
  }
  assert.equal(guestMay('GET', '/collab/api/rooms/1/messages', hidden), true);
});
