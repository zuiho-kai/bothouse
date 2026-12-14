import { expect, it, vi } from 'vitest';
import { confirmedReset } from './confirmedReset';

it('settles only the matching confirmation on its original socket and never replays it', async () => {
  const socket = Object.assign(new EventTarget(), { readyState: WebSocket.OPEN, send: vi.fn() });
  const target = { session_key: 'bridge:web-admin:harbor', session_id: 's1', revision: 'a' };
  const result = confirmedReset(socket as unknown as WebSocket, 'harbor', target);
  const frame = JSON.parse(socket.send.mock.calls[0][0]);
  expect(frame.type).toBe('confirmed_new_session');
  expect(frame.reset_target).toEqual(target);
  const reply = { type: 'session_reset_result', session_key: target.session_key, project: 'harbor',
    msg_id: frame.msg_id, ok: true, active_session_id: 's3' };
  const send = (fields: object) => socket.dispatchEvent(new MessageEvent('message', { data: JSON.stringify({ ...reply, ...fields }) }));
  send({ project: 'garden' });
  send({ msg_id: 'other' });
  send({ session_key: 'elsewhere' });
  send({ ok: false });
  expect(await result).toBeNull();
  expect(socket.send).toHaveBeenCalledTimes(1);
});

it('reports an unknown outcome on disconnect and sends no fallback command', async () => {
  const socket = Object.assign(new EventTarget(), { readyState: WebSocket.OPEN, send: vi.fn() });
  const result = confirmedReset(socket as unknown as WebSocket, 'harbor', { session_key: 'k', session_id: '', revision: 'e' });
  socket.dispatchEvent(new Event('close'));
  await expect(result).rejects.toThrow('unavailable');
  expect(socket.send).toHaveBeenCalledTimes(1);
});
