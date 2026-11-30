// #2186 审稿 P0-1/P0-4：朋友设备只拿白名单里的接口；事件流不带私聊和频道设置。
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { guestEvent, guestMay } from './plugin.mjs';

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
  assert.deepEqual(shown({ type: 'rooms', rooms: [{ id: 1 }, { id: 9 }] }).rooms, [{ id: 1 }]);
});
